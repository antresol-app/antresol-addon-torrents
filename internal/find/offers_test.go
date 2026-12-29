package find

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/choice"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer/cardigann"
	"github.com/antresol-app/antresol-addon-torrents/internal/store"
	"github.com/antresol-app/antresol/addonkit"
)

// offAcq answers the searches of the hook: per title, held while gate is
// open, with one partial answer first when partial is set.
type offAcq struct {
	*fakeAcq
	mu2      sync.Mutex
	found    []indexer.ScoredRelease
	partial  []indexer.ScoredRelease
	gate     chan struct{}
	searches []offSearch
	err      error
}

type offSearch struct {
	req                           acquire.ReleaseRequest
	background, gentle, cacheOnly bool
}

func (a *offAcq) Releases(ctx context.Context, req acquire.ReleaseRequest, progress func(indexer.Progress)) (indexer.SearchResponse, error) {
	a.mu2.Lock()
	a.searches = append(a.searches, offSearch{req, indexer.IsBackground(ctx), cardigann.IsGentle(ctx), indexer.IsCacheOnly(ctx)})
	gate, found, partial, err := a.gate, a.found, a.partial, a.err
	a.mu2.Unlock()
	if partial != nil && progress != nil {
		progress(indexer.Progress{SearchResponse: indexer.SearchResponse{Releases: partial}})
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return indexer.SearchResponse{}, ctx.Err()
		}
	}
	return indexer.SearchResponse{Releases: found}, err
}

func (a *offAcq) asked() []offSearch {
	a.mu2.Lock()
	defer a.mu2.Unlock()
	return slices.Clone(a.searches)
}

// found is a release as a Russian tracker's search gives it.
func found(title, link string, sizeGB, seeders int) indexer.ScoredRelease {
	r := indexer.Named(title)
	r.Link, r.Size, r.Seeders, r.SourceID, r.Russian = link, int64(sizeGB)<<30, seeders, 4, true
	return r
}

type offEnv struct {
	o       *offers
	h       http.Handler
	acq     *offAcq
	app     http.Handler
	choices *choice.Store
	now     time.Time
	nowMu   sync.Mutex
	pin     *choice.Choice
	library bool
	ready   map[string]bool
	idle    chan struct{} // closed: nobody searches
	watched []string
	added   int
}

func (e *offEnv) clock() time.Time {
	e.nowMu.Lock()
	defer e.nowMu.Unlock()
	return e.now
}

func (e *offEnv) pass(d time.Duration) {
	e.nowMu.Lock()
	defer e.nowMu.Unlock()
	e.now = e.now.Add(d)
}

func newOffEnv(t *testing.T) *offEnv {
	t.Helper()
	d, err := store.Open(filepath.Join(t.TempDir(), "torrents.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	idle := make(chan struct{})
	close(idle)
	e := &offEnv{acq: &offAcq{fakeAcq: &fakeAcq{}}, choices: &choice.Store{DB: d}, idle: idle, ready: map[string]bool{},
		now: time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)}
	app := AppDeps{
		Deps: Deps{Acquire: e.acq, Choices: e.choices, Added: func() { e.added++ }, Prepared: &Prepared{now: e.clock},
			ReleaseEpisodes: func(context.Context, int, int, string) [][2]int { return [][2]int{{1, 1}, {1, 2}} }},
		HasSources: func(context.Context) (bool, error) { return true, nil },
		Watch: func(_ context.Context, _ addonkit.User, ih string, idx int) (string, error) {
			e.watched = append(e.watched, ih)
			return "in-1", nil
		},
	}
	deps := OffersDeps{
		AppDeps: app,
		PinnedRelease: func(context.Context, addonkit.User, string, int64, int, int) (choice.Choice, bool, error) {
			if e.pin == nil {
				return choice.Choice{}, false, nil
			}
			return *e.pin, true, nil
		},
		InLibrary: func(context.Context, string, int, int, int) (bool, error) { return e.library, nil },
		Facts:     func(context.Context, string, int) (int, string, error) { return 120, "en", nil },
		Ready:     func(ih string, _, _ int) bool { return e.ready[ih] },
		Idle: func(ctx context.Context) error {
			select {
			case <-e.idle:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
		Run: ctx, Now: e.clock, Wait: 150 * time.Millisecond,
	}
	m := &addonkit.HookMux{}
	e.o = newOffers(deps)
	m.Handle("ways.offers", e.o.hook)
	m.Handle("play.progress", e.o.progress)
	e.h = m
	mux := http.NewServeMux()
	RegisterApp(mux, app)
	e.app = mux
	return e
}

// ask asks the hook as user; a 204 is the empty answer.
func (e *offEnv) ask(t *testing.T, user, body string) addonkit.OffersAnswer {
	t.Helper()
	w := do(e.h, "POST", "/hooks/ways.offers", user, body)
	var a addonkit.OffersAnswer
	switch w.Code {
	case http.StatusNoContent:
	case http.StatusOK:
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
			t.Fatalf("answer %s: %v", w.Body, err)
		}
	default:
		t.Fatalf("hook %s: %d %s", body, w.Code, w.Body)
	}
	return a
}

func movieAsk(id int) string {
	return `{"kind":"movie","tmdbId":` + strconv.Itoa(id) + `,"caps":{},"langs":["ru","en"]}`
}

func episodeAsk(id, s, e int) string {
	return `{"kind":"series","tmdbId":` + strconv.Itoa(id) + `,"season":` + strconv.Itoa(s) + `,"episode":` + strconv.Itoa(e) + `,"caps":{},"langs":["ru"]}`
}

func refOf(t *testing.T, o addonkit.Offer) appRef {
	t.Helper()
	a, ok := parseRef(o.Ref)
	if !ok || a == nil {
		t.Fatalf("bad ref %q", o.Ref)
	}
	return *a
}

func links(t *testing.T, a addonkit.OffersAnswer) []string {
	t.Helper()
	var out []string
	for _, o := range a.Offers {
		out = append(out, refOf(t, o).L)
	}
	return out
}

const (
	uhd  = "Дюна / Dune (2021) UHD BDRemux 2160p HEVC HDR10 Dolby Vision | Dub, Original"
	fhd  = "Дюна / Dune (2021) BDRip 1080p x264 | Dub (LostFilm), Sub Rus"
	fhd2 = "Дюна / Dune (2021) BDRip 1080p | MVO"
	hd   = "Дюна / Dune (2021) WEB-DL 720p | AVO"
	sd   = "Дюна / Dune (2021) DVDRip 480p"
	dv   = "Дюна / Dune (2021) WEB-DL 2160p DV | Dub"
)

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			t.Fatal("never: " + what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestOffers_BestOfEachResolution(t *testing.T) {
	e := newOffEnv(t)
	e.acq.found = []indexer.ScoredRelease{
		found(fhd, "http://t/fhd", 12, 30), found(fhd2, "http://t/fhd2", 8, 90), found(uhd, "http://t/uhd", 60, 20),
		found(dv, "http://t/dv", 20, 40), found(hd, "http://t/hd", 4, 1), // one source: not offered
		found("Дюна / Dune (2021) WEB-DL 720p | MVO", "http://t/hd2", 3, 6), found(sd, "http://t/sd", 2, 5),
	}
	a := e.ask(t, annaU, movieAsk(1))
	if a.More {
		t.Fatal("more after a finished search")
	}
	if got, want := links(t, a), []string{"http://t/fhd", "http://t/uhd", "http://t/hd2", "http://t/sd"}; !slices.Equal(got, want) {
		t.Fatalf("offers %v, want %v", got, want)
	}
	o := a.Offers[0]
	if o.Way != "watch" || o.Start != "prepare" || !o.Server || o.Height != 1080 || o.Codec != "h264" || o.HDR || o.DV ||
		o.SizeBytes != 12<<30 || o.BitrateKbps != 14316 || o.VoiceLang != "ru" || o.Dub != "dub" ||
		o.Studio != "LostFilm" || o.Original || o.Note != "12,9 ГБ" || o.Voice != "" {
		t.Fatalf("1080: %+v", o)
	}
	if o := a.Offers[1]; o.Height != 2160 || o.Codec != "hevc" || !o.HDR || !o.DV || o.VoiceLang != "ru" {
		t.Fatalf("2160: %+v", o)
	}
	if o := a.Offers[3]; o.Codec != "" || o.VoiceLang != "" || o.Dub != "" {
		t.Fatalf("unknown is left out: %+v", o)
	}
	s := e.acq.asked()
	if len(s) != 1 || !s[0].background || !s[0].gentle || s[0].cacheOnly {
		t.Fatalf("searches %+v", s)
	}
}

// The voice is the first of the profile's languages the release has.
func TestOffers_Voice(t *testing.T) {
	for _, c := range []struct {
		title, lang, dub string
		original         bool
		russian          bool
		langs            []string
	}{
		{uhd, "ru", "dub", false, true, []string{"ru", "en"}},
		{uhd, "en", "", true, true, []string{"en", "ru"}},
		{"Dune (2021) 1080p German Dubbed", "de", "", false, false, []string{"de"}},
		{"Dune (2021) 1080p Dubbed", "", "", false, false, []string{"ru"}},
		{"Dune (2021) 1080p Eng", "en", "", true, false, []string{"ru"}},
		{"Дюна (2021) 1080p MVO", "ru", "multi", false, false, []string{"en"}},
		{"Дюна (2021) 1080p AVO", "ru", "single", false, false, nil},
	} {
		e := newOffEnv(t)
		r := found(c.title, "http://t/x", 5, 9)
		r.Russian = c.russian
		e.acq.found = []indexer.ScoredRelease{r}
		langs, _ := json.Marshal(c.langs)
		a := e.ask(t, annaU, `{"kind":"movie","tmdbId":1,"caps":{},"langs":`+string(langs)+`}`)
		if len(a.Offers) != 1 {
			t.Fatalf("%s: %+v", c.title, a)
		}
		if o := a.Offers[0]; o.VoiceLang != c.lang || o.Dub != c.dub || o.Original != c.original {
			t.Errorf("%s for %v: lang %q dub %q original %v", c.title, c.langs, o.VoiceLang, o.Dub, o.Original)
		}
	}
}

// Dolby Vision without a base layer is not offered to a screen that says it
// does not show it, and «Качество вне дома» leaves out what is taller.
func TestOffers_DeviceAndOutsideHome(t *testing.T) {
	e := newOffEnv(t)
	e.acq.found = []indexer.ScoredRelease{found(dv, "http://t/dv", 20, 40), found(fhd, "http://t/fhd", 12, 30)}
	a := e.ask(t, annaU, `{"kind":"movie","tmdbId":1,"caps":{"dvProfiles":[8]},"langs":["ru"]}`)
	if got := links(t, a); !slices.Equal(got, []string{"http://t/fhd"}) {
		t.Fatalf("no profile 5: %v", got)
	}
	a = e.ask(t, annaU, `{"kind":"movie","tmdbId":1,"caps":{"dvProfiles":[5]},"langs":["ru"]}`)
	if got := links(t, a); len(got) != 2 || !a.Offers[0].DV || a.Offers[0].HDR {
		t.Fatalf("profile 5: %v %+v", got, a.Offers)
	}
	a = e.ask(t, `{"id":2,"uid":"uid-anna","lang":"ru","maxHeight":1080}`, movieAsk(1))
	if got := links(t, a); !slices.Equal(got, []string{"http://t/fhd"}) {
		t.Fatalf("outside: %v", got)
	}
}

// A season's pack says nothing of an episode's size.
func TestOffers_Episode(t *testing.T) {
	e := newOffEnv(t)
	e.acq.found = []indexer.ScoredRelease{found("Сёгун / Shogun / Сезон 1 [2024, WEB-DL 1080p] MVO", "http://t/pack", 40, 30)}
	a := e.ask(t, annaU, episodeAsk(7, 1, 2))
	if len(a.Offers) != 1 || a.Offers[0].SizeBytes != 0 || a.Offers[0].BitrateKbps != 0 || a.Offers[0].Note != "весь сезон · 42,9 ГБ" {
		t.Fatalf("%+v", a)
	}
	if r := refOf(t, a.Offers[0]); r.S != 1 || r.E != 2 || r.L != "http://t/pack" || r.Src != 4 || !r.O {
		t.Fatalf("ref %+v", r)
	}
	if s := e.acq.asked(); len(s) != 1 || s[0].req.Season != 1 || s[0].req.Episode != 2 || s[0].req.TMDBID != 7 {
		t.Fatalf("searches %+v", s)
	}
}

// The remembered release is offered without any search: a series as a whole
// searches nothing, and its offer starts the episode the app names, as
// «quick» does.
func TestOffers_RememberedWithoutSearch(t *testing.T) {
	e := newOffEnv(t)
	if a := e.ask(t, annaU, `{"kind":"series","tmdbId":10,"caps":{},"langs":["ru"]}`); len(a.Offers) != 0 || a.More {
		t.Fatalf("nothing remembered: %+v", a)
	}
	if err := e.choices.Record(context.Background(), "series", 10, "uid-boris",
		choice.Choice{Link: "http://t/b", SourceID: 4, ReleaseTitle: "Сёгун S01 1080p MVO", Episodes: [][2]int{{1, 1}}}); err != nil {
		t.Fatal(err)
	}
	a := e.ask(t, annaU, `{"kind":"series","tmdbId":10,"caps":{},"langs":["ru"]}`)
	if len(a.Offers) != 1 || a.More || a.Offers[0].Height != 1080 || a.Offers[0].VoiceLang != "ru" {
		t.Fatalf("%+v", a)
	}
	if len(e.acq.asked()) != 0 {
		t.Fatalf("searched: %+v", e.acq.asked())
	}
	w := do(e.app, "POST", "/api/app/run", annaU, `{"way":"watch","kind":"series","tmdbId":10,"season":1,"episode":1,"ref":"`+a.Offers[0].Ref+`"}`)
	if w.Code != 200 || len(e.acq.acquired) != 1 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	if got := e.acq.acquired[0]; got.Episode != 1 || got.Season != 1 || got.ReleaseLink != "http://t/b" {
		t.Fatalf("run asked %+v", got)
	}
	// without an episode there is nothing to start yet
	w = do(e.app, "POST", "/api/app/run", annaU, `{"way":"watch","kind":"series","tmdbId":10,"ref":"`+a.Offers[0].Ref+`"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"pick":true`) {
		t.Fatalf("run without an episode: %d %s", w.Code, w.Body)
	}
}

// The remembered release comes first, described by what the search found of
// it, and stands for its resolution; the order is own, pinned, household's.
func TestOffers_RememberedFirst(t *testing.T) {
	e := newOffEnv(t)
	ctx := context.Background()
	e.acq.found = []indexer.ScoredRelease{found(fhd, "http://t/fhd", 12, 30), found(uhd, "http://t/uhd", 60, 20), found(fhd2, "http://t/mine", 8, 1)}
	e.pin = &choice.Choice{Link: "http://t/pin", SourceID: 4, ReleaseTitle: "Дюна 720p"}
	if err := e.choices.Record(ctx, "movie", 1, "uid-boris", choice.Choice{Link: "http://t/house", SourceID: 4, ReleaseTitle: "Дюна 1080p"}); err != nil {
		t.Fatal(err)
	}
	a := e.ask(t, annaU, movieAsk(1))
	if got := links(t, a); !slices.Equal(got, []string{"http://t/pin", "http://t/fhd", "http://t/uhd"}) {
		t.Fatalf("pinned first: %v", got)
	}
	if err := e.choices.Record(ctx, "movie", 1, "uid-anna", choice.Choice{Link: "http://t/mine", SourceID: 4, ReleaseTitle: "Дюна"}); err != nil {
		t.Fatal(err)
	}
	a = e.ask(t, annaU, movieAsk(1))
	if got := links(t, a); !slices.Equal(got, []string{"http://t/mine", "http://t/uhd"}) {
		t.Fatalf("own first: %v", got)
	}
	if o := a.Offers[0]; o.Height != 1080 || o.Dub != "multi" || o.SizeBytes != 8<<30 {
		t.Fatalf("described by the search: %+v", o)
	}
}

// A search slower than the answer goes on after it: what there is comes at
// once with more, the whole later, from one search.
func TestOffers_SlowSearch(t *testing.T) {
	e := newOffEnv(t)
	e.acq.gate = make(chan struct{})
	e.acq.partial = []indexer.ScoredRelease{found(fhd, "http://t/fhd", 12, 30)}
	e.acq.found = []indexer.ScoredRelease{found(fhd, "http://t/fhd", 12, 30), found(uhd, "http://t/uhd", 60, 20)}
	began := time.Now()
	a := e.ask(t, annaU, movieAsk(1))
	if !a.More || !slices.Equal(links(t, a), []string{"http://t/fhd"}) {
		t.Fatalf("partial: %+v", a)
	}
	if d := time.Since(began); d > time.Second {
		t.Fatalf("answered after %v", d)
	}
	close(e.acq.gate)
	eventually(t, "the whole answer", func() bool {
		a = e.ask(t, annaU, movieAsk(1))
		return !a.More
	})
	if len(a.Offers) != 2 || len(e.acq.asked()) != 1 {
		t.Fatalf("%+v, searches %d", a, len(e.acq.asked()))
	}
}

func TestOffers_NothingYet(t *testing.T) {
	e := newOffEnv(t)
	e.acq.gate = make(chan struct{})
	w := do(e.h, "POST", "/hooks/ways.offers", annaU, movieAsk(1))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"offers":[],"more":true}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestOffers_EqualQuestionsJoin(t *testing.T) {
	e := newOffEnv(t)
	e.acq.gate = make(chan struct{})
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() { do(e.h, "POST", "/hooks/ways.offers", annaU, movieAsk(1)) })
	}
	wg.Wait()
	close(e.acq.gate)
	if n := len(e.acq.asked()); n != 1 {
		t.Fatalf("%d searches", n)
	}
}

// One search of a title in half an hour: another episode reads the answers
// kept, the same one the offers kept.
func TestOffers_OneSearchATitle(t *testing.T) {
	e := newOffEnv(t)
	e.ask(t, annaU, episodeAsk(7, 1, 1))
	e.ask(t, annaU, episodeAsk(7, 1, 1))
	e.ask(t, annaU, episodeAsk(7, 1, 2))
	e.ask(t, annaU, episodeAsk(7, 2, 1))
	s := e.acq.asked()
	if len(s) != 3 || s[0].cacheOnly || !s[1].cacheOnly || !s[2].cacheOnly {
		t.Fatalf("%+v", s)
	}
	// nothing found: asked again a minute later, still not of the trackers
	e.pass(2 * time.Minute)
	e.ask(t, annaU, episodeAsk(7, 1, 1))
	if s = e.acq.asked(); len(s) != 4 || !s[3].cacheOnly {
		t.Fatalf("%+v", s)
	}
	e.pass(offersKeep)
	e.ask(t, annaU, episodeAsk(7, 1, 1))
	if s = e.acq.asked(); len(s) != 5 || s[4].cacheOnly {
		t.Fatalf("after half an hour: %+v", s)
	}
}

// One search at a time, four waiting, the oldest dropped.
func TestOffers_Queue(t *testing.T) {
	e := newOffEnv(t)
	e.o.d.Wait = 20 * time.Millisecond
	e.acq.gate = make(chan struct{})
	e.ask(t, annaU, movieAsk(1))
	eventually(t, "the first runs", func() bool { return len(e.acq.asked()) == 1 })
	for id := 2; id <= 6; id++ {
		if a := e.ask(t, annaU, movieAsk(id)); !a.More {
			t.Fatalf("movie %d: %+v", id, a)
		}
	}
	if n := len(e.acq.asked()); n != 1 {
		t.Fatalf("%d searches at once", n)
	}
	close(e.acq.gate)
	eventually(t, "the queue drains", func() bool { return len(e.acq.asked()) == 5 })
	time.Sleep(50 * time.Millisecond)
	var ids []int
	for _, s := range e.acq.asked() {
		ids = append(ids, s.req.TMDBID)
	}
	if !slices.Equal(ids, []int{1, 3, 4, 5, 6}) {
		t.Fatalf("searched %v", ids)
	}
}

// A person's search goes first.
func TestOffers_AfterThePersonsSearch(t *testing.T) {
	e := newOffEnv(t)
	e.idle = make(chan struct{})
	if a := e.ask(t, annaU, movieAsk(1)); !a.More || len(e.acq.asked()) != 0 {
		t.Fatalf("searched at once: %+v", a)
	}
	close(e.idle)
	eventually(t, "the search", func() bool { return len(e.acq.asked()) == 1 })
}

// The library's title plays its own file: no tracker is asked.
func TestOffers_LibraryTitle(t *testing.T) {
	e := newOffEnv(t)
	e.library = true
	if a := e.ask(t, annaU, movieAsk(1)); len(a.Offers) != 0 || a.More || len(e.acq.asked()) != 0 {
		t.Fatalf("%+v", a)
	}
}

// A copy the server has in full plays at once, whoever shares it now.
func TestOffers_Ready(t *testing.T) {
	e := newOffEnv(t)
	hash := strings.Repeat("ab", 20)
	r := found(fhd, "", 12, 0)
	r.Magnet = "magnet:?xt=urn:btih:" + strings.ToUpper(hash)
	e.acq.found = []indexer.ScoredRelease{r}
	e.ready[hash] = true
	a := e.ask(t, annaU, movieAsk(1))
	if len(a.Offers) != 1 || a.Offers[0].Start != "now" {
		t.Fatalf("%+v", a)
	}
}

// An offer's ref runs that release, and is no choice by hand.
func TestOffers_RefRunsAndKeepsNoChoice(t *testing.T) {
	e := newOffEnv(t)
	e.acq.found = []indexer.ScoredRelease{found("Сёгун S01E02 WEB-DL 1080p MVO", "http://t/ep", 3, 30)}
	a := e.ask(t, annaU, episodeAsk(10, 1, 2))
	if len(a.Offers) != 1 {
		t.Fatalf("%+v", a)
	}
	// asking changed nothing
	if len(e.acq.acquired) != 0 || len(e.watched) != 0 || e.added != 0 {
		t.Fatalf("asking started something: %+v %v", e.acq.acquired, e.watched)
	}
	none := func() {
		t.Helper()
		for _, uid := range []string{"", "uid-anna"} {
			if _, ok, err := e.choices.Latest(context.Background(), "series", 10, uid); ok || err != nil {
				t.Fatalf("a choice kept for %q (%v)", uid, err)
			}
		}
	}
	none()
	w := do(e.app, "POST", "/api/app/run", annaU, `{"way":"watch","kind":"series","tmdbId":10,"season":1,"episode":2,"ref":"`+a.Offers[0].Ref+`"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"input":"in-1"`) || len(e.acq.acquired) != 1 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	got := e.acq.acquired[0]
	if got.ReleaseLink != "http://t/ep" || got.SourceID != 4 || got.Season != 1 || got.Episode != 2 || got.Mode != acquire.ModeStream || !got.CheckLink {
		t.Fatalf("run asked %+v", got)
	}
	none()
	// the same release picked in the list is a choice
	hand := refOf(t, a.Offers[0])
	hand.O = false
	do(e.app, "POST", "/api/app/run", annaU, refBody("watch", "series", 10, hand.encode(), ""))
	if _, ok, _ := e.choices.Latest(context.Background(), "series", 10, "uid-anna"); !ok {
		t.Fatal("a choice by hand was not kept")
	}
	// an offer is a way to watch, not to download
	if w := do(e.app, "POST", "/api/app/run", annaU, refBody("keep", "series", 10, a.Offers[0].Ref, "")); w.Code != 400 {
		t.Fatalf("keep: %d %s", w.Code, w.Body)
	}
}

func TestOffers_NobodyElse(t *testing.T) {
	e := newOffEnv(t)
	for _, c := range []struct{ user, body string }{
		{kidU, movieAsk(1)}, {"", movieAsk(1)}, {annaU, `{"kind":"music","tmdbId":1}`}, {annaU, `{"kind":"movie","tmdbId":0}`},
	} {
		if w := do(e.h, "POST", "/hooks/ways.offers", c.user, c.body); w.Code != http.StatusNoContent {
			t.Errorf("%s %s: %d %s", c.user, c.body, w.Code, w.Body)
		}
	}
	if len(e.acq.asked()) != 0 {
		t.Fatal("searched")
	}
}
