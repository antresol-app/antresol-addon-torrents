package find

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/choice"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/tmdb"
	"github.com/antresol-app/antresol-addon-torrents/internal/httpx"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol-addon-torrents/internal/store"
	"github.com/antresol-app/antresol/addonkit"
)

// Three adult profiles of one household.
const (
	annaU  = `{"id":2,"uid":"uid-anna","name":"Анна","lang":"ru"}`
	borisU = `{"id":3,"uid":"uid-boris","name":"Борис","lang":"ru"}`
	veraU  = `{"id":4,"uid":"uid-vera","name":"Вера","lang":"ru"}`
)

// choiceAcq starts what it is asked; a start of failLink fails (the release
// is gone). Each start answers its own infohash.
type choiceAcq struct {
	*fakeAcq
	failLink string
}

func (a *choiceAcq) Acquire(ctx context.Context, req acquire.AcquireRequest) (acquire.AcquireResult, error) {
	a.mu.Lock()
	a.acquired = append(a.acquired, req)
	a.mu.Unlock()
	if a.failLink != "" && req.ReleaseLink == a.failLink {
		return acquire.AcquireResult{}, errors.New("release gone")
	}
	ih := "server-pick"
	if req.ReleaseLink != "" {
		ih = "ih-" + req.ReleaseLink[len(req.ReleaseLink)-1:]
	}
	return acquire.AcquireResult{InfoHash: ih, FileIndex: req.Episode}, nil
}

type choiceEnv struct {
	releaseName func(ih string) string
	acq         *choiceAcq
	api         http.Handler
	choices     *choice.Store
	pin         string // the pinned release's link ("" = no pin)
	pinPlays    int
	watched     []string
	episodes    map[string][][2]int // by infohash: what ReleaseEpisodes answers
}

func newChoiceEnv(t *testing.T) *choiceEnv {
	t.Helper()
	d, err := store.Open(filepath.Join(t.TempDir(), "torrents.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	e := &choiceEnv{acq: &choiceAcq{fakeAcq: &fakeAcq{}}, choices: &choice.Store{DB: d}, episodes: map[string][][2]int{}}
	deps := AppDeps{
		Deps: Deps{Acquire: e.acq, Choices: e.choices,
			ReleaseEpisodes: func(_ context.Context, tmdbID, season int, ih string) [][2]int {
				if tmdbID != 10 || season != 1 {
					return nil
				}
				return e.episodes[ih]
			},
			ReleaseName: func(ih string) string {
				if e.releaseName == nil {
					return ""
				}
				return e.releaseName(ih)
			},
		},
		HasSources:  func(context.Context) (bool, error) { return true, nil },
		HasMetadata: func() bool { return true },
		Seasons: func(context.Context, int) ([]tmdb.SeasonCount, error) {
			return []tmdb.SeasonCount{{Number: 1, Episodes: 3}, {Number: 2, Episodes: 2}}, nil
		},
		PlayPinned: func(context.Context, addonkit.User, string, int64, int, int) (string, bool, error) {
			if e.pin == "" {
				return "", false, nil
			}
			e.pinPlays++
			return "pin-input", true, nil
		},
		PinnedLink: func(context.Context, addonkit.User, string, int64) (string, bool, error) {
			return e.pin, e.pin != "", nil
		},
		Watch: func(_ context.Context, _ addonkit.User, ih string, idx int) (string, error) {
			e.watched = append(e.watched, ih)
			return "in-" + ih, nil
		},
		WatchError: func(w http.ResponseWriter, r *http.Request, _ string, err error) {
			httpx.WriteErr(w, r, http.StatusBadGateway, err.Error())
		},
	}
	mux := http.NewServeMux()
	RegisterApp(mux, deps)
	e.api = mux
	return e
}

// setReleaseName sets what ReleaseName answers.
func (e *choiceEnv) setReleaseName(f func(ih string) string) { e.releaseName = f }

// pick runs «Смотреть сейчас» of episode ep of season 1 from the release
// link, chosen in the list, as user.
func (e *choiceEnv) pick(t *testing.T, user string, ep int, link string) {
	t.Helper()
	ref := appRef{K: refRelease, S: 1, E: ep, L: link, Src: 4}.encode()
	if w := do(e.api, "POST", "/api/app/run", user, refBody("watch", "series", 10, ref, "")); w.Code != 200 {
		t.Fatalf("pick %s: %d %s", link, w.Code, w.Body)
	}
}

// quick runs «Смотреть сейчас» of season s episode ep at once (what an
// app's next episode does) as user and says which release it started:
// its link, "" for the server's pick, "pin" for the pinned release.
func (e *choiceEnv) quick(t *testing.T, user string, s, ep int) string {
	t.Helper()
	before := len(e.acq.acquired)
	w := do(e.api, "POST", "/api/app/run", user, `{"way":"watch","kind":"series","tmdbId":10,"season":`+itoa(s)+`,"episode":`+itoa(ep)+`,"quick":true}`)
	if w.Code != 200 {
		t.Fatalf("quick S%dE%d: %d %s", s, ep, w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "pin-input") {
		return "pin"
	}
	if len(e.acq.acquired) == before {
		t.Fatalf("quick S%dE%d started nothing: %s", s, ep, w.Body)
	}
	last := e.acq.acquired[len(e.acq.acquired)-1]
	if last.Season != s || last.Episode != ep || last.Mode != acquire.ModeStream {
		t.Fatalf("quick S%dE%d asked %+v", s, ep, last)
	}
	return last.ReleaseLink
}

const (
	relA = "http://tracker.example/a"
	relB = "http://tracker.example/b"
)

// A release one profile chose is the household's default: another profile's
// next episode plays it; a profile's own choice wins for it only; the
// default follows the last choice.
func TestChoice_DefaultAndOwn(t *testing.T) {
	e := newChoiceEnv(t)
	e.episodes["ih-a"] = [][2]int{{1, 1}, {1, 2}, {1, 3}}
	e.episodes["ih-b"] = [][2]int{{1, 1}, {1, 2}, {1, 3}}
	if got := e.quick(t, veraU, 1, 2); got != "" {
		t.Fatalf("nothing chosen yet: the server picks, got %q", got)
	}
	e.pick(t, annaU, 1, relA)
	if got := e.quick(t, annaU, 1, 2); got != relA {
		t.Fatalf("Anna's next episode: %q", got)
	}
	if got := e.quick(t, borisU, 1, 3); got != relA {
		t.Fatalf("Boris gets the household's default: %q", got)
	}
	if last := e.acq.acquired[len(e.acq.acquired)-1]; last.SourceID != 4 || !last.CheckLink || last.UserUID != "uid-boris" {
		t.Fatalf("the default starts as Boris, checked: %+v", last)
	}
	e.pick(t, borisU, 1, relB)
	if got := e.quick(t, annaU, 1, 3); got != relA {
		t.Fatalf("Anna's own choice stays hers: %q", got)
	}
	if got := e.quick(t, borisU, 1, 2); got != relB {
		t.Fatalf("Boris's own: %q", got)
	}
	if got := e.quick(t, veraU, 1, 1); got != relB {
		t.Fatalf("Vera gets the last choice: %q", got)
	}
}

// A choice is used only for the episodes its release holds; another season
// is the server's pick.
func TestChoice_OnlyItsEpisodes(t *testing.T) {
	e := newChoiceEnv(t)
	e.episodes["ih-a"] = [][2]int{{1, 1}, {1, 2}}
	e.pick(t, annaU, 1, relA)
	if got := e.quick(t, annaU, 1, 3); got != "" {
		t.Fatalf("E3 is not in the release: %q", got)
	}
	if got := e.quick(t, annaU, 2, 1); got != "" {
		t.Fatalf("season 2 is not in the release: %q", got)
	}
	// a release whose episodes are not known is not kept
	e.pick(t, borisU, 1, relB)
	if got := e.quick(t, borisU, 1, 1); got != relA {
		t.Fatalf("Boris's unknown release is not a choice, the default stays Anna's: %q", got)
	}
}

// The household's pinned release wins over the default, a profile's own
// choice over the pin; the list of releases marks and lifts what a quick
// start plays.
func TestChoice_PinAndCurrentRow(t *testing.T) {
	e := newChoiceEnv(t)
	e.episodes["ih-a"] = [][2]int{{1, 1}, {1, 2}, {1, 3}}
	e.acq.relResp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relL("Pin", "http://tracker.example/p"), relL("B", relB), relL("A", relA)}}
	current := func(user string) string {
		t.Helper()
		w := do(e.api, "POST", "/api/app/step", user, `{"way":"watch","kind":"series","tmdbId":10,"season":1,"episode":2}`)
		var s stepAnswer
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &s) != nil || len(s.Rows) != 3 {
			t.Fatalf("step: %d %s", w.Code, w.Body)
		}
		n := 0
		for _, r := range s.Rows {
			if r.Current {
				n++
			}
		}
		if n > 1 || (n == 1 && !s.Rows[0].Current) {
			t.Fatalf("one current row, first: %+v", s.Rows)
		}
		if n == 0 {
			return ""
		}
		return s.Rows[0].Label
	}
	if got := current(veraU); got != "" {
		t.Fatalf("nothing chosen: %q marked", got)
	}
	e.pick(t, annaU, 1, relA)
	if got := current(veraU); got == "" {
		t.Fatal("the default is not marked")
	}
	e.pin = "http://tracker.example/p"
	if got := e.quick(t, veraU, 1, 2); got != "pin" || e.pinPlays != 1 {
		t.Fatalf("Vera: the pin wins over the default: %q", got)
	}
	if got := e.quick(t, annaU, 1, 2); got != relA || e.pinPlays != 1 {
		t.Fatalf("Anna: her own choice wins over the pin: %q", got)
	}
	vera, anna := current(veraU), current(annaU)
	if vera == "" || anna == "" || vera == anna {
		t.Fatalf("Vera's list marks the pin, Anna's her own: %q %q", vera, anna)
	}
}

// A chosen release that no longer starts leaves the server's pick; a
// download is no choice.
func TestChoice_FallbackAndDownloads(t *testing.T) {
	e := newChoiceEnv(t)
	e.episodes["ih-a"] = [][2]int{{1, 1}, {1, 2}}
	e.pick(t, annaU, 1, relA)
	e.acq.failLink = relA
	before := len(e.acq.acquired)
	if got := e.quick(t, borisU, 1, 2); got != "" {
		t.Fatalf("the server's pick after the chosen release failed: %q", got)
	}
	if n := len(e.acq.acquired) - before; n != 2 || e.acq.acquired[before].ReleaseLink != relA {
		t.Fatalf("tried the choice first, then picked: %+v", e.acq.acquired[before:])
	}
	e.acq.failLink = ""
	ref := appRef{K: refRelease, S: 1, L: relB, Src: 4}.encode()
	if w := do(e.api, "POST", "/api/app/run", borisU, refBody("keep", "series", 10, ref, "")); w.Code != 200 {
		t.Fatalf("keep: %d %s", w.Code, w.Body)
	}
	if got := e.quick(t, veraU, 1, 1); got != relA {
		t.Fatalf("a download changed the default: %q", got)
	}
}

// A Dolby Vision only release (profile 5) one adult chose is not the
// household's default for the others (the core refuses it on a screen
// without Dolby Vision): they get the server's pick and their list marks
// nothing; the adult who chose it keeps it. Its name comes with the row's
// ref, else from the torrent itself.
func TestChoice_DolbyVisionOnlyIsNoDefault(t *testing.T) {
	e := newChoiceEnv(t)
	e.episodes["ih-a"] = [][2]int{{1, 1}, {1, 2}, {1, 3}}
	e.acq.relResp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relL("A", relA), relL("B", relB)}}
	ref := appRef{K: refRelease, S: 1, E: 1, L: relA, Src: 4, T: "Сериал.S01.2160p.WEB-DL.DV"}.encode()
	if w := do(e.api, "POST", "/api/app/run", annaU, refBody("watch", "series", 10, ref, "")); w.Code != 200 {
		t.Fatalf("pick: %d %s", w.Code, w.Body)
	}
	if got := e.quick(t, annaU, 1, 2); got != relA {
		t.Fatalf("Anna keeps her own choice: %q", got)
	}
	if got := e.quick(t, borisU, 1, 2); got != "" {
		t.Fatalf("Boris: the server picks, not a Dolby Vision only default: %q", got)
	}
	w := do(e.api, "POST", "/api/app/step", borisU, `{"way":"watch","kind":"series","tmdbId":10,"season":1,"episode":2}`)
	if w.Code != 200 || strings.Contains(w.Body.String(), `"current":true`) {
		t.Fatalf("Boris's list marks no row: %d %s", w.Code, w.Body)
	}

	// the same through the torrent's own name (no title in the ref)
	e.episodes["ih-b"] = [][2]int{{1, 1}, {1, 2}, {1, 3}}
	names := map[string]string{"ih-b": "Serial.S01.2160p.WEB-DL.DoVi.x265"}
	e.setReleaseName(func(ih string) string { return names[ih] })
	e.pick(t, veraU, 1, relB)
	if got := e.quick(t, borisU, 1, 3); got != "" {
		t.Fatalf("Boris after Vera's pick: %q", got)
	}
	// an HDR10 copy is a default again
	names["ih-b"] = "Serial.S01.2160p.WEB-DL.DV.HDR10.x265"
	e.pick(t, veraU, 1, relB)
	if got := e.quick(t, borisU, 1, 3); got != relB {
		t.Fatalf("a DV HDR10 default: %q", got)
	}
}
