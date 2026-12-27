package find

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/coreadapt"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/tmdb"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
	"github.com/antresol-app/antresol/addonkit"
)

// episode is a release of a series as a Russian source gives it.
func episode(title, link string, mb, seeders int) indexer.ScoredRelease {
	r := found(title, link, 0, seeders)
	r.Size = int64(mb) << 20
	return r
}

// fakeVoices is the server's memory: the habit is the voice of that name.
type fakeVoices struct {
	mu      sync.Mutex
	habit   string
	watched []coreadapt.VoiceWatched
	asked   int
}

func (f *fakeVoices) Match(_ context.Context, _ int64, _ int, names []coreadapt.VoiceName) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	return slices.IndexFunc(names, func(n coreadapt.VoiceName) bool { return n.Voice != "" && n.Voice == f.habit }), nil
}

func (f *fakeVoices) Watched(_ context.Context, w coreadapt.VoiceWatched) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watched = append(f.watched, w)
	return nil
}

const (
	sLost = "Сёгун / Shogun S01E02 WEB-DL 720p | MVO (LostFilm)"
	sNew  = "Сёгун / Shogun S01E02 WEB-DL 1080p | MVO (NewStudio)"
)

func saying(t *testing.T, a addonkit.OffersAnswer) string {
	t.Helper()
	var out []string
	for _, o := range a.Offers {
		s := refOf(t, o).L
		if o.Live {
			s += "+live"
		}
		out = append(out, s)
	}
	return strings.Join(out, " ")
}

// live is said of what people share now and a home line takes in.
func TestOffersLive(t *testing.T) {
	const low = "Сёгун / Shogun S01E02 WEB-DL 1080p"
	pack := "Сёгун / Shogun Сезон 1 серии 1-10 WEB-DL "
	hash := strings.Repeat("a", 40)
	for i, c := range []struct {
		name  string
		rel   indexer.ScoredRelease
		swarm *torrent.Status
		live  bool
	}{
		{"shared, small", episode(low, "l", 2000, 10), nil, true},
		{"too few share it", episode(low, "l", 2000, 9), nil, false},
		{"too heavy a bitrate", episode(low, "l", 30_000, 40), nil, false},
		{"a season's pack says no bitrate", episode(pack+"1080p", "l", 30_000, 40), nil, true},
		{"a 4K pack of unknown bitrate", episode(pack+"2160p", "l", 90_000, 40), nil, false},
		{"the engine's swarm is unseen", episode(low, "l", 2000, 40), &torrent.Status{Liveness: torrent.LivenessUnseen}, false},
		{"stalled in the engine", episode(low, "l", 2000, 40), &torrent.Status{Stalled: torrent.StalledNoPeers}, false},
		{"paused in the engine", episode(low, "l", 2000, 40), &torrent.Status{Status: torrent.StatusPaused, Seeds: 5}, false},
		{"the engine sees seeds the search did not", episode(low, "l", 2000, 2), &torrent.Status{Seeds: 3}, true},
		{"in the engine, nobody connected", episode(low, "l", 2000, 2), &torrent.Status{}, false},
	} {
		e := newOffEnv(t)
		e.o.d.Swarm = func(ih string) (torrent.Status, bool) {
			if c.swarm == nil || ih != hash {
				return torrent.Status{}, false
			}
			return *c.swarm, true
		}
		c.rel.InfoHash = hash
		e.acq.found = []indexer.ScoredRelease{c.rel}
		a := e.ask(t, annaU, episodeAsk(100+i, 1, 2))
		if len(a.Offers) != 1 || a.Offers[0].Live != c.live {
			t.Errorf("%s: %+v", c.name, a.Offers)
		}
	}
	// a ready file plays at once: live says nothing of it
	e := newOffEnv(t)
	r := episode(low, "l", 2000, 40)
	r.InfoHash = hash
	e.ready[hash] = true
	e.acq.found = []indexer.ScoredRelease{r}
	if a := e.ask(t, annaU, episodeAsk(1, 1, 2)); a.Offers[0].Start != addonkit.OfferNow || a.Offers[0].Live {
		t.Errorf("ready: %+v", a.Offers)
	}
}

// The release in the habit's voice is offered first, one that plays while it
// downloads before the others, saying that voice.
func TestOffersHabit(t *testing.T) {
	releases := []indexer.ScoredRelease{
		episode(sNew, "new", 2000, 40),
		episode("Сёгун / Shogun S01E02 WEB-DL 1080p x265 | MVO (LostFilm)", "lost-few", 2000, 3),
		episode(sLost, "lost", 1000, 12),
	}
	e := newOffEnv(t)
	e.acq.found = releases
	v := &fakeVoices{habit: "LostFilm"}
	if a := e.ask(t, annaU, episodeAsk(1, 1, 2)); saying(t, a) != "new+live lost+live" || v.asked != 0 {
		t.Fatalf("no memory: %s", saying(t, a))
	}
	e.o.d.Voices = v
	a := e.ask(t, annaU, episodeAsk(1, 1, 2))
	if got := saying(t, a); got != "lost+live new+live" {
		t.Fatalf("habit: %s", got)
	}
	if a.Offers[0].Studio != "LostFilm" || a.Offers[0].VoiceLang != "ru" || a.Offers[0].Dub != addonkit.OfferMultiVoice {
		t.Errorf("voice: %+v", a.Offers[0])
	}
	// a voice nobody has: the offers as without one
	v.habit = "Кубик в Кубе"
	if got := saying(t, e.ask(t, annaU, episodeAsk(1, 1, 2))); got != "new+live lost+live" {
		t.Errorf("not here: %s", got)
	}
	// a film asks nothing
	v.habit, v.asked = "LostFilm", 0
	e.ask(t, annaU, movieAsk(2))
	if v.asked != 0 {
		t.Error("a film asked for a habit")
	}
	// the studio of several that is the habit is the one said
	e.acq.found = []indexer.ScoredRelease{episode("Сёгун / Shogun S01E03 WEB-DL 1080p | MVO (NewStudio, LostFilm)", "both", 2000, 40)}
	if a := e.ask(t, annaU, episodeAsk(3, 1, 3)); a.Offers[0].Studio != "LostFilm" {
		t.Errorf("studio: %+v", a.Offers[0])
	}
}

// habitEnv is an env whose input "in" plays S01E02 of a release, the next
// episode made ready by fetched.
type habitEnv struct {
	*offEnv
	v       *fakeVoices
	p       Playing
	held    bool
	fetched chan string
	pos     int
}

const packIH = "cccccccccccccccccccccccccccccccccccccccc"

func newHabitEnv(t *testing.T) *habitEnv {
	e := &habitEnv{offEnv: newOffEnv(t), v: &fakeVoices{habit: "LostFilm"}, held: true, fetched: make(chan string, 8),
		p: Playing{UserID: 2, IH: packIH, Kind: "series", TMDBID: 7, Season: 1, Episode: 2,
			Release: "Сёгун / Shogun Сезон 1 WEB-DL 1080p | MVO (LostFilm)", Stream: true}}
	e.o.d.Voices = e.v
	e.o.d.Playing = func(id string) (Playing, bool) { return e.p, id == "in" }
	e.o.d.Seasons = func(context.Context, int) ([]tmdb.SeasonCount, error) {
		return []tmdb.SeasonCount{{Number: 1, Episodes: 3}, {Number: 2, Episodes: 8}}, nil
	}
	e.o.d.EpisodeFile = func(_ context.Context, ih string, _, _, season, ep int) (int, bool) { return ep, e.held }
	e.o.d.Prefetch = func(_ context.Context, ih string, idx int) error {
		e.fetched <- ih + "/" + strconv.Itoa(idx)
		return nil
	}
	e.o.d.Swarm = func(ih string) (torrent.Status, bool) { return torrent.Status{}, ih == packIH || ih == "abc" }
	return e
}

// at saves position pos (seconds of 2400) of the input, the clock moved on as
// far as the position.
func (e *habitEnv) at(t *testing.T, user string, pos int) {
	t.Helper()
	e.pass(time.Duration(max(pos-e.pos, 0)) * time.Second)
	e.pos = pos
	id := 2
	if user == borisU {
		id = 3
	}
	body, _ := json.Marshal(addonkit.PlayProgress{InputID: "in", UserID: int64(id), PositionSec: float64(pos), DurationSec: 2400})
	if w := do(e.h, "POST", "/hooks/play.progress", user, string(body)); w.Code != http.StatusNoContent {
		t.Fatalf("play.progress: %d %s", w.Code, w.Body)
	}
}

// wait is what was fetched ahead; "" when nothing comes.
func (e *habitEnv) wait(d time.Duration) string {
	select {
	case f := <-e.fetched:
		return f
	case <-time.After(d):
		return ""
	}
}

const none = 150 * time.Millisecond

// The voice an episode plays in is reported as it goes on, when the release
// has only one it can be.
func TestProgressVoice(t *testing.T) {
	e := newHabitEnv(t)
	for _, pos := range []int{10, 30, 50, 900, 920} { // 900 is a seek
		e.at(t, annaU, pos)
	}
	var ms []int64
	for _, w := range e.v.watched {
		ms = append(ms, w.PlayedMs)
		if w.Voice != "LostFilm" || w.Lang != "ru" || w.Dub != addonkit.OfferMultiVoice || w.UserID != 2 || w.TMDBID != 7 || w.Season != 1 || w.Episode != 2 || w.Kind != "series" {
			t.Fatalf("%+v", w)
		}
	}
	if !slices.Equal(ms, []int64{20000, 40000, 60000}) {
		t.Fatalf("played %v", ms)
	}
	for name, p := range map[string]Playing{
		"two studios":          {UserID: 2, Kind: "series", TMDBID: 7, Season: 1, Episode: 2, Release: "S01 | MVO (LostFilm, NewStudio)"},
		"a dub and more":       {UserID: 2, Kind: "series", TMDBID: 7, Season: 1, Episode: 2, Release: "Сёгун | Dub, MVO"},
		"a voice with no name": {UserID: 2, Kind: "series", TMDBID: 7, Season: 1, Episode: 2, Release: "Сёгун | MVO"},
		"a film":               {UserID: 2, Kind: "movie", TMDBID: 7, Release: "Дюна | MVO (LostFilm)"},
		"another's":            {UserID: 9, Kind: "series", TMDBID: 7, Season: 1, Episode: 2, Release: sLost},
	} {
		e.v.watched, e.p, e.pos = nil, p, 0
		e.o.heard = heardPlays{}
		e.at(t, annaU, 10)
		e.at(t, annaU, 30)
		if len(e.v.watched) != 0 {
			t.Errorf("%s: %+v", name, e.v.watched)
		}
	}
	// a full dub of no named studio is one voice too
	e.p = Playing{UserID: 2, Kind: "series", TMDBID: 7, Season: 1, Episode: 2, Release: "Сёгун | Дубляж"}
	e.at(t, annaU, 10)
	e.at(t, annaU, 30)
	if len(e.v.watched) != 1 || e.v.watched[0].Voice != "Дубляж" || e.v.watched[0].Dub != addonkit.OfferDub {
		t.Errorf("dub: %+v", e.v.watched)
	}
	// for a profile that hears English first the player starts elsewhere
	e.v.watched, e.o.heard = nil, heardPlays{}
	e.o.Languages = func(context.Context, int64) []string { return []string{"en", "ru"} }
	e.at(t, annaU, 100)
	e.at(t, annaU, 120)
	if len(e.v.watched) != 0 {
		t.Errorf("english first: %+v", e.v.watched)
	}
}

// Near the end of an episode in the habit's voice the next one's start is
// fetched from the same release, once; it is then the live offer, and what
// «the next episode» starts.
func TestNextEpisodeOfTheSameRelease(t *testing.T) {
	e := newHabitEnv(t)
	e.at(t, annaU, 1000)
	if f := e.wait(none); f != "" {
		t.Fatalf("far from the end: %s", f)
	}
	e.at(t, annaU, 2100)
	if f := e.wait(2 * time.Second); f != packIH+"/3" {
		t.Fatalf("fetched %q", f)
	}
	e.at(t, annaU, 2120)
	e.at(t, annaU, 2400)
	if f := e.wait(none); f != "" {
		t.Fatalf("twice: %s", f)
	}
	if len(e.acq.acquired) != 0 {
		t.Fatalf("started a download: %+v", e.acq.acquired)
	}
	for start := time.Now(); time.Since(start) < 2*time.Second; time.Sleep(5 * time.Millisecond) {
		if _, ok := e.o.d.Prepared.release(preparedKey{"uid-anna", 7, 1, 3}); ok {
			break
		}
	}
	// no source answers for it: it is offered all the same, and live
	a := e.ask(t, annaU, episodeAsk(7, 1, 3))
	magnet := "magnet:?xt=urn:btih:" + packIH
	if len(a.Offers) != 1 || !a.Offers[0].Live || a.Offers[0].Studio != "LostFilm" || refOf(t, a.Offers[0]).L != magnet {
		t.Fatalf("offers: %+v", a.Offers)
	}
	// «Смотреть сейчас» of it with no release chosen plays the prepared one
	if w := do(e.app, "POST", "/api/app/run", annaU, `{"way":"watch","kind":"series","tmdbId":7,"season":1,"episode":3,"quick":true}`); w.Code != http.StatusOK {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	if got := e.acq.acquired; len(got) != 1 || got[0].ReleaseLink != magnet {
		t.Fatalf("run: %+v", got)
	}
}

// The release of one episode: the next one's is searched for, in the habit's
// voice and live, and started as a stream that is nobody's choice.
func TestNextEpisodeOfAnotherRelease(t *testing.T) {
	e := newHabitEnv(t)
	e.held = false
	e.p.Release = sLost
	e.acq.found = []indexer.ScoredRelease{
		episode("Сёгун / Shogun S01E03 WEB-DL 1080p | MVO (NewStudio)", "new", 2000, 90),
		episode("Сёгун / Shogun S01E03 WEB-DL 1080p | MVO (LostFilm)", "lost-hd", 2000, 40),
		episode("Сёгун / Shogun S01E03 WEB-DL 720p | MVO (LostFilm)", "lost", 1000, 40),
	}
	e.at(t, annaU, 2100)
	if f := e.wait(2 * time.Second); f != "abc/0" {
		t.Fatalf("fetched %q", f)
	}
	got := e.acq.acquired
	// the current one's picture (720p) first
	if len(got) != 1 || got[0].ReleaseLink != "lost" || got[0].Mode != "stream" || got[0].Season != 1 || got[0].Episode != 3 || got[0].SourceID != 4 {
		t.Fatalf("acquired %+v", got)
	}
	if _, ok, err := e.choices.Latest(context.Background(), "series", 7, ""); ok || err != nil {
		t.Fatalf("kept a choice: %v %v", ok, err)
	}
}

func TestNextEpisodeNot(t *testing.T) {
	for name, set := range map[string]func(*habitEnv){
		"another voice":        func(e *habitEnv) { e.v.habit = "NewStudio" },
		"no habit":             func(e *habitEnv) { e.v.habit = "" },
		"saved to the library": func(e *habitEnv) { e.p.Stream = false },
		"the library has it":   func(e *habitEnv) { e.library = true },
		"the last episode":     func(e *habitEnv) { e.p.Season, e.p.Episode = 2, 8 },
		"nobody shares it now": func(e *habitEnv) {
			e.held, e.acq.found = false, []indexer.ScoredRelease{episode("Сёгун S01E03 1080p | MVO (LostFilm)", "l", 2000, 3)}
		},
		"only in another voice": func(e *habitEnv) {
			e.held, e.acq.found = false, []indexer.ScoredRelease{episode("Сёгун S01E03 1080p | MVO (NewStudio)", "n", 2000, 40)}
		},
	} {
		e := newHabitEnv(t)
		set(e)
		e.at(t, annaU, 2100)
		if f := e.wait(300 * time.Millisecond); f != "" || len(e.acq.acquired) != 0 {
			t.Errorf("%s: %q %+v", name, f, e.acq.acquired)
		}
	}
}

// After the last episode of a season comes the first of the next.
func TestNextEpisodeOfTheNextSeason(t *testing.T) {
	e := newHabitEnv(t)
	e.p.Episode = 3
	e.at(t, annaU, 2100)
	if f := e.wait(2 * time.Second); f != packIH+"/1" {
		t.Fatalf("fetched %q", f)
	}
	for start := time.Now(); ; time.Sleep(5 * time.Millisecond) {
		if _, ok := e.o.d.Prepared.release(preparedKey{"uid-anna", 7, 2, 1}); ok {
			return
		}
		if time.Since(start) > 2*time.Second {
			t.Fatal("season 2 is not the prepared one")
		}
	}
}
