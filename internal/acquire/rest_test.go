package acquire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/library"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/tmdb"
)

// «Докачать остальное»: the state of each aired season of a series (what the
// library has, what downloads, what is left) and the quality the rest is
// downloaded in.

// restToday is "today" of these tests; episodes dated before it have aired.
var restToday = time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)

// restShow is Anna and Boris' show (TMDB 42): specials, S1 of 10 and S2 of 8
// episodes, all aired; S3 of 6 episodes, 4 aired; S4 of 4, none aired yet.
func restShow() map[int]tmdb.SeasonDetails {
	season := func(n, aired, future int) tmdb.SeasonDetails {
		s := tmdb.SeasonDetails{Number: n, AirDate: "2024-01-01"}
		for i := 1; i <= aired; i++ {
			s.Episodes = append(s.Episodes, tmdb.Episode{Number: i, AirDate: fmt.Sprintf("2024-01-%02d", i)})
		}
		for i := aired + 1; i <= aired+future; i++ {
			s.Episodes = append(s.Episodes, tmdb.Episode{Number: i, AirDate: fmt.Sprintf("2024-07-%02d", i)})
		}
		return s
	}
	return map[int]tmdb.SeasonDetails{0: season(0, 2, 0), 1: season(1, 10, 0), 2: season(2, 8, 0), 3: season(3, 4, 2), 4: season(4, 0, 4)}
}

// restMeta is TMDB for restShow; the errors are what TV and Season fail with.
type restMeta struct {
	fakeMeta
	seasons            map[int]tmdb.SeasonDetails
	tvErr, seasonErr   error
	seasonCalls        *atomic.Int32
	seasonErrForSeason int // 0: every season fails with seasonErr
}

func (m restMeta) TV(_ context.Context, id int) (tmdb.Details, error) {
	if m.tvErr != nil {
		return tmdb.Details{}, m.tvErr
	}
	d := tmdb.Details{ID: id, Title: "Show", OriginalTitle: "Show"}
	for n := 0; n < len(m.seasons); n++ {
		d.Seasons = append(d.Seasons, tmdb.SeasonCount{Number: n, Episodes: len(m.seasons[n].Episodes)})
	}
	return d, nil
}

func (m restMeta) Season(_ context.Context, _, n int) (tmdb.SeasonDetails, error) {
	if m.seasonCalls != nil {
		m.seasonCalls.Add(1)
	}
	if m.seasonErr != nil && (m.seasonErrForSeason == 0 || m.seasonErrForSeason == n) {
		return tmdb.SeasonDetails{}, m.seasonErr
	}
	return m.seasons[n], nil
}

// restLib is the core's library for the show: the episodes it has and the
// files of the series item (their probes tell the quality).
type restLib struct {
	*fakeLib
	have    map[[2]int]bool
	haveErr error
	noItem  bool
	files   []library.File
}

func (l restLib) HaveEpisodes(context.Context, int64) (map[[2]int]bool, error) {
	return l.have, l.haveErr
}

func (l restLib) ItemByTMDB(_ context.Context, kind string, id int64) (library.Item, error) {
	if l.noItem || kind != KindSeries {
		return library.Item{}, library.ErrNotFound
	}
	return library.Item{ID: 7, Kind: library.KindSeries, TmdbID: id}, nil
}

func (l restLib) ItemFiles(_ context.Context, id int64) ([]library.File, error) {
	if id != 7 {
		return nil, library.ErrNotFound
	}
	return l.files, nil
}

// probeOf is a library file of a w×h picture ("" probe: not probed yet).
func probeOf(w, h int) library.File {
	if w == 0 {
		return library.File{Path: "/s/x.mkv"}
	}
	return library.File{Path: "/s/x.mkv", ProbeJSON: fmt.Sprintf(`{"Container":"matroska","Video":{"Codec":"h264","Width":%d,"Height":%d}}`, w, h)}
}

// restEnv is an env whose TMDB knows restShow and whose library has the
// episodes have.
func restEnv(t *testing.T, have map[[2]int]bool) (*env, *restLib) {
	t.Helper()
	e := newEnv(t)
	e.svc.o.Metadata = restMeta{seasons: restShow()}
	lib := &restLib{fakeLib: e.lib, have: have}
	e.svc.o.Library = lib
	return e, lib
}

func eps(season int, nums ...int) map[[2]int]bool {
	m := map[[2]int]bool{}
	for _, n := range nums {
		m[[2]int{season, n}] = true
	}
	return m
}

func rng(from, to int) []int {
	var out []int
	for i := from; i <= to; i++ {
		out = append(out, i)
	}
	return out
}

func merge(ms ...map[[2]int]bool) map[[2]int]bool {
	out := map[[2]int]bool{}
	for _, m := range ms {
		for k := range m {
			out[k] = true
		}
	}
	return out
}

func restNow() time.Time { return restToday }

func jsonOf(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func (e *env) rest(t *testing.T, x RestExtras) SeriesRest {
	t.Helper()
	x.Now = restNow
	got, err := e.svc.SeriesRest(context.Background(), 42, x)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// bySeason is the seasons of r as {season: [aired, have, pending, status, missing]}.
func bySeason(r SeriesRest) map[int]string {
	out := map[int]string{}
	for _, s := range r.Seasons {
		out[s.Season] = fmt.Sprintf("%d/%d/%d %s %v", s.Aired, s.Have, s.Pending, s.Status, s.Missing)
	}
	return out
}

func wantSeasons(t *testing.T, r SeriesRest, want map[int]string) {
	t.Helper()
	got := bySeason(r)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("seasons\n got  %v\n want %v", got, want)
	}
	// the seasons come in order
	for i := 1; i < len(r.Seasons); i++ {
		if r.Seasons[i-1].Season >= r.Seasons[i].Season {
			t.Fatalf("not in season order: %+v", r.Seasons)
		}
	}
}

// Everything that has aired is in the library: every season is «have», and
// nothing is left to download. Season 0 and a season nothing has aired in
// are not listed.
func TestSeriesRest_FullyHeld(t *testing.T) {
	e, _ := restEnv(t, merge(eps(1, rng(1, 10)...), eps(2, rng(1, 8)...), eps(3, rng(1, 4)...)))
	r := e.rest(t, RestExtras{})
	wantSeasons(t, r, map[int]string{1: "10/10/0 have []", 2: "8/8/0 have []", 3: "4/4/0 have []"})
}

// Some episodes are in the library: the season is «partial» and lists
// what is left; a season with none is «none». An episode that has not aired
// is neither wanted nor counted.
func TestSeriesRest_PartlyHeld(t *testing.T) {
	e, _ := restEnv(t, eps(1, 1, 2, 3, 4, 5, 6))
	r := e.rest(t, RestExtras{})
	wantSeasons(t, r, map[int]string{
		1: "10/6/0 partial [7 8 9 10]",
		2: "8/0/0 none [1 2 3 4 5 6 7 8]",
		3: "4/0/0 none [1 2 3 4]",
	})
	if s := r.Seasons[0]; s.Total != 10 || !s.Complete || r.Seasons[2].Complete || r.Seasons[2].Total != 6 {
		t.Fatalf("what the POST needs of the seasons: %+v", r.Seasons)
	}
}

// A file the library has of an episode that has not aired is not counted
// (the season is not «have» by it), and an episode numbered beyond the
// season (S02E113) is nobody's.
func TestSeriesRest_HeldCountsAiredEpisodesOfTheSeason(t *testing.T) {
	e, _ := restEnv(t, merge(eps(3, 1, 2, 3, 5, 6), eps(2, 113)))
	r := e.rest(t, RestExtras{})
	if got := bySeason(r)[3]; got != "4/3/0 partial [4]" {
		t.Fatalf("S3: %s", got)
	}
	if got := bySeason(r)[2]; got != "8/0/0 none [1 2 3 4 5 6 7 8]" {
		t.Fatalf("S2: %s", got)
	}
}

// Held plus running: what runs is not «missing» again; a season whose rest
// all runs is «downloading», one with something else left stays «partial».
func TestSeriesRest_HeldAndRunning(t *testing.T) {
	e, _ := restEnv(t, merge(eps(1, rng(1, 6)...), eps(3, 1, 2)))
	execAll(t, e,
		`INSERT INTO torrents (infohash, name, mode, save_dir) VALUES ('e7','Show.S01E07.1080p','download','/t'),('e8','Show.S01E08.1080p','download','/t'),
			('e9','Show.S01E09.1080p','download','/t'),('e10','Show.S01E10.1080p','download','/t'),('p2','Show.S02.1080p','download','/t'),
			('e3','Show.S03E03.1080p','download','/t')`,
		`INSERT INTO acquisitions (infohash, kind, tmdb_id, title, season, episode) VALUES ('e7','series',42,'Show',1,7),('e8','series',42,'Show',1,8),
			('e9','series',42,'Show',1,9),('e10','series',42,'Show',1,10),('p2','series',42,'Show',2,0),('e3','series',42,'Show',3,3)`)
	r := e.rest(t, RestExtras{})
	wantSeasons(t, r, map[int]string{
		1: "10/6/4 downloading []",
		2: "8/0/8 downloading []",
		3: "4/2/1 partial [4]",
	})
}

// Another title's downloads, a stream and an organized download cover nothing.
func TestSeriesRest_OnlyThisSeriesRunningDownloadsCover(t *testing.T) {
	e, _ := restEnv(t, nil)
	execAll(t, e,
		`INSERT INTO torrents (infohash, name, mode, save_dir) VALUES ('o','Other.S01.1080p','download','/t'),('st','Show.S01.1080p','stream','/t'),
			('dn','Show.S02.1080p','seed','/t')`,
		`INSERT INTO acquisitions (infohash, kind, tmdb_id, title, season, episode) VALUES ('o','series',43,'Other',1,0),('st','series',42,'Show',1,0)`,
		`INSERT INTO acquisitions (infohash, kind, tmdb_id, title, season, episode, organized_at) VALUES ('dn','series',42,'Show',2,0,'2024-01-01T00:00:00Z')`)
	wantSeasons(t, e.rest(t, RestExtras{}), map[int]string{
		1: "10/0/0 none [1 2 3 4 5 6 7 8 9 10]",
		2: "8/0/0 none [1 2 3 4 5 6 7 8]",
		3: "4/0/0 none [1 2 3 4]",
	})
}

// A whole-series pack (an acquisition of season 0) running covers every
// season; what the library has stays «have».
func TestSeriesRest_WholeSeriesPackRunning(t *testing.T) {
	e, _ := restEnv(t, eps(1, rng(1, 10)...))
	execAll(t, e,
		`INSERT INTO torrents (infohash, name, mode, save_dir) VALUES ('all','Show.Complete.Series.1080p','download','/t')`,
		`INSERT INTO acquisitions (infohash, kind, tmdb_id, title, season, episode) VALUES ('all','series',42,'Show',0,0)`)
	wantSeasons(t, e.rest(t, RestExtras{}), map[int]string{
		1: "10/10/0 have []",
		2: "8/0/8 downloading []",
		3: "4/0/4 downloading []",
	})
}

// A season pack running covers the season's missing episodes only (what the
// library has stays held), and a paused one covers as well.
func TestSeriesRest_SeasonPackCoversTheRest(t *testing.T) {
	e, _ := restEnv(t, eps(2, 1, 2, 3))
	execAll(t, e,
		`INSERT INTO torrents (infohash, name, mode, save_dir) VALUES ('p2','Show.S02.1080p','download','/t')`,
		`INSERT INTO acquisitions (infohash, kind, tmdb_id, title, season, episode) VALUES ('p2','series',42,'Show',2,0)`)
	if got := bySeason(e.rest(t, RestExtras{}))[2]; got != "8/3/5 downloading []" {
		t.Fatalf("S2: %s", got)
	}
}

// The pinned release holds episodes too (its download gets them).
func TestSeriesRest_PinnedCoverage(t *testing.T) {
	e, _ := restEnv(t, eps(1, 1, 2))
	r := e.rest(t, RestExtras{Covered: func(_ context.Context, id int64) (map[[2]int]bool, error) {
		if id != 42 {
			t.Errorf("pinned release of %d", id)
		}
		return merge(eps(1, rng(3, 10)...), eps(2, rng(1, 8)...)), nil
	}})
	wantSeasons(t, r, map[int]string{
		1: "10/2/8 downloading []",
		2: "8/0/8 downloading []",
		3: "4/0/0 none [1 2 3 4]",
	})
	// the pin cannot be read: logged, the state goes on without it
	r = e.rest(t, RestExtras{Covered: func(context.Context, int64) (map[[2]int]bool, error) { return nil, errors.New("boom") }})
	if got := bySeason(r)[2]; got != "8/0/0 none [1 2 3 4 5 6 7 8]" {
		t.Fatalf("pin failed: %s", got)
	}
}

// Nothing is in the library and nothing downloads.
func TestSeriesRest_NothingHeld(t *testing.T) {
	e, _ := restEnv(t, nil)
	r := e.rest(t, RestExtras{})
	wantSeasons(t, r, map[int]string{
		1: "10/0/0 none [1 2 3 4 5 6 7 8 9 10]",
		2: "8/0/0 none [1 2 3 4 5 6 7 8]",
		3: "4/0/0 none [1 2 3 4]",
	})
	for _, s := range r.Seasons {
		if s.Missing == nil {
			t.Fatalf("missing must be a list, not null: %+v", s)
		}
	}
}

// The seasons' wire shape: what the web reads.
func TestSeriesRest_Shape(t *testing.T) {
	e, _ := restEnv(t, eps(1, rng(1, 10)...))
	r := e.rest(t, RestExtras{})
	b, err := jsonOf(r)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"seasons":[{"season":1,"aired":10,"have":10,"pending":0,"status":"have","missing":[],"pack":false},` +
		`{"season":2,"aired":8,"have":0,"pending":0,"status":"none","missing":[1,2,3,4,5,6,7,8],"pack":true},` +
		`{"season":3,"aired":4,"have":0,"pending":0,"status":"none","missing":[1,2,3,4],"pack":false}],"quality":"1080p","qualityFrom":"default"}`
	if b != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
}

// A title TMDB lists no season of has none to offer: an empty list, not an error.
func TestSeriesRest_NoSeasons(t *testing.T) {
	e, _ := restEnv(t, nil)
	e.svc.o.Metadata = restMeta{seasons: map[int]tmdb.SeasonDetails{}}
	r := e.rest(t, RestExtras{})
	if r.Seasons == nil || len(r.Seasons) != 0 {
		t.Fatalf("seasons: %#v", r.Seasons)
	}
}

// TMDB cannot be asked (or has no key, or the library does not answer):
// ErrUnavailable, whatever step failed; a series TMDB does not know is
// ErrNotFound; nothing is guessed.
func TestSeriesRest_Errors(t *testing.T) {
	down := errors.New("tmdb down")
	for name, c := range map[string]struct {
		setup func(e *env, l *restLib)
		want  error
	}{
		"TV fails":     {func(e *env, _ *restLib) { e.svc.o.Metadata = restMeta{seasons: restShow(), tvErr: down} }, ErrUnavailable},
		"Season fails": {func(e *env, _ *restLib) { e.svc.o.Metadata = restMeta{seasons: restShow(), seasonErr: down} }, ErrUnavailable},
		"one season": {func(e *env, _ *restLib) {
			e.svc.o.Metadata = restMeta{seasons: restShow(), seasonErr: down, seasonErrForSeason: 2}
		}, ErrUnavailable},
		"unknown title": {func(e *env, _ *restLib) { e.svc.o.Metadata = restMeta{seasons: restShow(), tvErr: tmdb.ErrNotFound} }, ErrNotFound},
		"no TMDB":       {func(e *env, _ *restLib) { e.svc.o.Metadata = nil }, ErrUnavailable},
		"library down":  {func(_ *env, l *restLib) { l.haveErr = errors.New("core down") }, ErrUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			e, lib := restEnv(t, nil)
			c.setup(e, lib)
			_, err := e.svc.SeriesRest(context.Background(), 42, RestExtras{Now: restNow})
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
			if msg, ok := UserMessage(err); !ok || msg == "" {
				t.Fatalf("no message for the person: %v", err)
			}
		})
	}
	// a season TMDB has no page for (yet) is left out, as the follow does
	e, _ := restEnv(t, nil)
	e.svc.o.Metadata = restMeta{seasons: restShow(), seasonErr: tmdb.ErrNotFound, seasonErrForSeason: 3}
	if got := bySeason(e.rest(t, RestExtras{})); got[3] != "" || got[1] == "" {
		t.Fatalf("a season TMDB lacks: %v", got)
	}
	// a cancelled request is its own error, not «unavailable»
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.svc.SeriesRest(ctx, 42, RestExtras{Now: restNow}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	if _, err := e.svc.SeriesRest(context.Background(), 0, RestExtras{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no id: %v", err)
	}
}

// Every season's page is read once (all aired counts come from them).
func TestSeriesRest_ReadsEachSeasonOnce(t *testing.T) {
	e, _ := restEnv(t, nil)
	var calls atomic.Int32
	e.svc.o.Metadata = restMeta{seasons: restShow(), seasonCalls: &calls}
	e.rest(t, RestExtras{})
	if n := calls.Load(); n != 4 { // seasons 1-4; the specials are not asked
		t.Fatalf("%d season pages", n)
	}
}

// The quality of the rest: what most of the library's files are, else the
// pinned release's, else the follow's, else 1080p.
func TestSeriesRest_Quality(t *testing.T) {
	pin := func(q string) func(context.Context, int64) (string, error) {
		return func(_ context.Context, id int64) (string, error) {
			if id != 42 {
				t.Errorf("pin of %d", id)
			}
			return q, nil
		}
	}
	for name, c := range map[string]struct {
		files        []library.File
		noItem       bool
		pin, follow  string
		want, wantBy string
	}{
		"library majority":       {files: []library.File{probeOf(1920, 1080), probeOf(1920, 1080), probeOf(1280, 720)}, want: "1080p", wantBy: "library"},
		"library 720":            {files: []library.File{probeOf(1280, 720), probeOf(1280, 720), probeOf(1920, 1080)}, want: "720p", wantBy: "library"},
		"library 4K":             {files: []library.File{probeOf(3840, 2160), probeOf(3840, 1600), probeOf(1920, 1080)}, want: "2160p", wantBy: "library"},
		"a tie takes the higher": {files: []library.File{probeOf(1280, 720), probeOf(1920, 1080)}, want: "1080p", wantBy: "library"},
		"a wide film by width":   {files: []library.File{probeOf(1920, 800), probeOf(1280, 536)}, want: "1080p", wantBy: "library"},
		"unprobed files":         {files: []library.File{probeOf(0, 0), probeOf(1280, 720), probeOf(0, 0)}, want: "720p", wantBy: "library"},
		"an SD library":          {files: []library.File{probeOf(720, 480), probeOf(720, 576)}, want: "720p", wantBy: "library"},
		"library beats the pin":  {files: []library.File{probeOf(1280, 720)}, pin: "2160p", follow: "1080p", want: "720p", wantBy: "library"},
		"no files: the pin":      {pin: "2160p", follow: "720p", want: "2160p", wantBy: "pinned"},
		"all unprobed: the pin":  {files: []library.File{probeOf(0, 0)}, pin: "720p", want: "720p", wantBy: "pinned"},
		"no item: the pin":       {noItem: true, pin: "1080p", want: "1080p", wantBy: "pinned"},
		"a pin of 576p":          {pin: "576p", want: "720p", wantBy: "pinned"},
		"a pin of no quality":    {pin: "", follow: "2160p", want: "2160p", wantBy: "follow"},
		"the follow":             {follow: "720p", want: "720p", wantBy: "follow"},
		"the follow of no taste": {follow: "", want: "1080p", wantBy: "default"},
		"nothing":                {want: "1080p", wantBy: "default"},
	} {
		t.Run(name, func(t *testing.T) {
			e, lib := restEnv(t, eps(1, 1))
			lib.files, lib.noItem = c.files, c.noItem
			x := RestExtras{PinQuality: pin(c.pin), FollowQuality: func(_ context.Context, id int64) (string, error) { return c.follow, nil }}
			r := e.rest(t, x)
			if r.Quality != c.want || r.QualityFrom != c.wantBy {
				t.Fatalf("quality %s from %s, want %s from %s", r.Quality, r.QualityFrom, c.want, c.wantBy)
			}
		})
	}
	// a source that fails is passed over
	e, _ := restEnv(t, nil)
	r := e.rest(t, RestExtras{
		PinQuality:    func(context.Context, int64) (string, error) { return "", errors.New("boom") },
		FollowQuality: func(context.Context, int64) (string, error) { return "720p", nil }})
	if r.Quality != "720p" || r.QualityFrom != "follow" {
		t.Fatalf("pin failed: %+v", r)
	}
}

// Whether a season is fetched as a pack or episode by episode is follow's
// rule: a season that has fully aired and lacks more than half of its
// episodes is one.
func TestSeasonGaps_Pack(t *testing.T) {
	seasons := []tmdb.SeasonDetails{restShow()[1], restShow()[3]}
	gs := SeasonGaps(seasons, eps(1, 1, 2, 3, 4, 5), restToday, nil)
	if len(gs) != 2 {
		t.Fatalf("gaps: %+v", gs)
	}
	if g := gs[0]; g.Season != 1 || g.Total != 10 || g.Aired != 10 || g.Held != 5 || !reflect.DeepEqual(g.Missing, rng(6, 10)) || !g.Complete || g.Pack() {
		t.Fatalf("half missing is not a pack: %+v", g)
	}
	gs = SeasonGaps(seasons, eps(1, 1, 2, 3, 4), restToday, nil)
	if !gs[0].Pack() {
		t.Fatalf("more than half missing is a pack: %+v", gs[0])
	}
	if g := gs[1]; g.Season != 3 || g.Total != 6 || g.Aired != 4 || g.Complete || g.Pack() {
		t.Fatalf("an airing season is never a pack: %+v", g)
	}
}

// GET's pack is the POST's: a season whose rest goes as one season download
// says pack, any other goes per episode; the plan of "all" agrees row by row.
func TestSeriesRest_PackIsWhatThePostQueues(t *testing.T) {
	// S1: 5 of 10 held (half missing: per episode); S2: 2 of 8 held (more
	// than half missing, fully aired: a pack); S3 airing, nothing held (per episode)
	e, _ := restEnv(t, merge(eps(1, rng(1, 5)...), eps(2, 1, 2)))
	r := e.rest(t, RestExtras{})
	got := map[int]bool{}
	for _, s := range r.Seasons {
		got[s.Season] = s.Pack
	}
	if want := map[int]bool{1: false, 2: true, 3: false}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pack %v, want %v", got, want)
	}
	plan := PlanRest(r, true, nil)
	for _, st := range plan.Queue {
		if whole := len(st.Episodes) == 0; whole != got[st.Season] {
			t.Fatalf("season %d: plan whole=%v, GET pack=%v", st.Season, whole, got[st.Season])
		}
	}
	if len(plan.Queue) != 3 {
		t.Fatalf("plan %+v", plan.Queue)
	}
	// nothing held: the fully aired seasons are packs, the airing one is not
	e, _ = restEnv(t, nil)
	for _, s := range e.rest(t, RestExtras{}).Seasons {
		if s.Pack != (s.Season != 3) {
			t.Fatalf("nothing held, season %d pack=%v", s.Season, s.Pack)
		}
	}
}

// TMDB's season pages are reused for seasonPageTTL: a second GET reads none;
// a failed page is not kept.
func TestSeriesRest_SeasonPagesCached(t *testing.T) {
	e, _ := restEnv(t, nil)
	var calls atomic.Int32
	e.svc.o.Metadata = restMeta{seasons: restShow(), seasonCalls: &calls}
	e.rest(t, RestExtras{})
	e.rest(t, RestExtras{})
	if n := calls.Load(); n != 4 {
		t.Fatalf("%d season pages over two reads, want 4", n)
	}

	e, _ = restEnv(t, nil)
	calls.Store(0)
	e.svc.o.Metadata = restMeta{seasons: restShow(), seasonCalls: &calls, seasonErr: errors.New("tmdb down"), seasonErrForSeason: 2}
	if _, err := e.svc.SeriesRest(context.Background(), 42, RestExtras{Now: restNow}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	calls.Store(0)
	e.svc.o.Metadata = restMeta{seasons: restShow(), seasonCalls: &calls}
	e.rest(t, RestExtras{})
	if n := calls.Load(); n != 1 { // only the failed season is asked again
		t.Fatalf("%d season pages after a failure, want 1", n)
	}
}

func TestSeasonCache_ExpiresAndKeys(t *testing.T) {
	var c seasonCache
	t0 := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	c.put([2]int{42, 1}, tmdb.SeasonDetails{Number: 1}, t0)
	if p, ok := c.get([2]int{42, 1}, t0.Add(seasonPageTTL)); !ok || p.Number != 1 {
		t.Fatalf("within the TTL: %v %v", p, ok)
	}
	if _, ok := c.get([2]int{42, 1}, t0.Add(seasonPageTTL+time.Second)); ok {
		t.Fatal("kept past the TTL")
	}
	if _, ok := c.get([2]int{42, 2}, t0); ok {
		t.Fatal("another season answered")
	}
	if _, ok := c.get([2]int{43, 1}, t0); ok {
		t.Fatal("another series answered")
	}
	for i := 0; i < seasonPageMax+10; i++ {
		c.put([2]int{1000 + i, 1}, tmdb.SeasonDetails{}, t0.Add(time.Duration(i)*time.Millisecond))
	}
	if len(c.m) > seasonPageMax {
		t.Fatalf("%d pages kept", len(c.m))
	}
}
