package acquire

import (
	"fmt"
	"reflect"
	"testing"
)

// «Докачать остальное»: what a POST of a series' rest queues, from the state
// SeriesRest reads (the same one the GET tells).

// planOf is the plan for "all" or the seasons ns over the state of the show
// (TMDB 42) as it is now.
func planOf(t *testing.T, e *env, all bool, ns ...int) RestPlan {
	t.Helper()
	return PlanRest(e.rest(t, RestExtras{}), all, ns)
}

func steps(p RestPlan) string { return fmt.Sprint(p.Queue) }

func skips(p RestPlan) map[int]string {
	out := map[int]string{}
	for _, s := range p.Skipped {
		out[s.Season] = s.Reason
	}
	return out
}

// startDownload is what a queued download of the step leaves for the
// state: a torrent and its acquisition (as the acquire path writes them).
func startDownload(t *testing.T, e *env, q AcquireRequest, n int) {
	t.Helper()
	ih := fmt.Sprintf("h%d", n)
	execAll(t, e,
		fmt.Sprintf(`INSERT INTO torrents (infohash, name, mode, save_dir) VALUES ('%s','Show.%d.1080p','download','/t')`, ih, n),
		fmt.Sprintf(`INSERT INTO acquisitions (infohash, kind, tmdb_id, title, season, episode) VALUES ('%s','%s',%d,'Show',%d,%d)`,
			ih, q.Kind, q.TMDBID, q.Season, q.Episode))
}

// A season partly in the library and partly downloading: only what neither
// has is queued (no episode twice); a season whose rest all downloads is
// left alone; a season lacking more than half is one download, the others
// go episode by episode, and a season still airing never is a pack.
func TestRestPlan_PartlyHeldAndDownloading(t *testing.T) {
	e, _ := restEnv(t, merge(eps(1, 1, 2, 3), eps(2, 1), eps(3, 1)))
	execAll(t, e,
		`INSERT INTO torrents (infohash, name, mode, save_dir) VALUES ('e4','Show.S01E04.1080p','download','/t'),('e5','Show.S01E05.1080p','download','/t'),
			('p2','Show.S02.1080p','download','/t')`,
		`INSERT INTO acquisitions (infohash, kind, tmdb_id, title, season, episode) VALUES ('e4','series',42,'Show',1,4),('e5','series',42,'Show',1,5),
			('p2','series',42,'Show',2,0)`)
	p := planOf(t, e, true)
	// S1: 3 held, E4 and E5 downloading, E6..E10 left (half of 10: not a pack);
	// S2: a season pack downloads; S3: 4 of 6 aired, E1 held
	if got, want := steps(p), "[{1 [6 7 8 9 10]} {3 [2 3 4]}]"; got != want {
		t.Fatalf("queue %s want %s", got, want)
	}
	if got, want := skips(p), map[int]string{2: RestSkipDownloading}; !reflect.DeepEqual(got, want) {
		t.Fatalf("skipped %v want %v", got, want)
	}
}

// A season that has fully aired and lacks more than half of its episodes is
// one season download (follow's rule), also when something of it is held
// or runs; an airing season, even with nothing held, goes by episode.
func TestRestPlan_SeasonPackOrEpisodes(t *testing.T) {
	e, _ := restEnv(t, eps(1, 1, 2))
	p := planOf(t, e, true)
	if got, want := steps(p), "[{1 []} {2 []} {3 [1 2 3 4]}]"; got != want {
		t.Fatalf("queue %s want %s", got, want)
	}
	if len(p.Skipped) != 0 {
		t.Fatalf("skipped: %+v", p.Skipped)
	}
	// the whole season is one request, the airing one a request per episode
	if got := p.Queue[0].Requests(42, "1080p"); len(got) != 1 || got[0].Season != 1 || got[0].Episode != 0 {
		t.Fatalf("season: %+v", got)
	}
	got := p.Queue[2].Requests(42, "1080p")
	if len(got) != 4 || got[0].Episode != 1 || got[3].Episode != 4 || got[3].Season != 3 {
		t.Fatalf("episodes: %+v", got)
	}
}

// A whole-series pack running (an acquisition of season 0): every season
// counts as downloading, nothing is queued (what the library has is «have»).
func TestRestPlan_WholeSeriesPackRunning(t *testing.T) {
	e, _ := restEnv(t, eps(1, rng(1, 10)...))
	execAll(t, e,
		`INSERT INTO torrents (infohash, name, mode, save_dir) VALUES ('all','Show.Complete.Series.1080p','download','/t')`,
		`INSERT INTO acquisitions (infohash, kind, tmdb_id, title, season, episode) VALUES ('all','series',42,'Show',0,0)`)
	p := planOf(t, e, true)
	if len(p.Queue) != 0 || p.Queue == nil {
		t.Fatalf("queued %+v", p.Queue)
	}
	want := map[int]string{1: RestSkipHave, 2: RestSkipDownloading, 3: RestSkipDownloading}
	if got := skips(p); !reflect.DeepEqual(got, want) {
		t.Fatalf("skipped %v want %v", got, want)
	}
	// asked for by number the same
	if p := planOf(t, e, false, 2, 3); len(p.Queue) != 0 {
		t.Fatalf("queued %+v", p.Queue)
	}
}

// A second identical POST queues nothing: what the first queued is, once
// started, what the state counts as downloading.
func TestRestPlan_SecondTimeQueuesNothing(t *testing.T) {
	e, _ := restEnv(t, eps(1, 1, 2, 3, 4, 5, 6, 7))
	first := planOf(t, e, true)
	if got, want := steps(first), "[{1 [8 9 10]} {2 []} {3 [1 2 3 4]}]"; got != want {
		t.Fatalf("first: %s want %s", got, want)
	}
	n := 0
	for _, s := range first.Queue {
		for _, q := range s.Requests(42, "720p") {
			n++
			startDownload(t, e, q, n)
		}
	}
	if n != 3+1+4 {
		t.Fatalf("%d requests", n)
	}
	second := planOf(t, e, true)
	if len(second.Queue) != 0 {
		t.Fatalf("second queued %+v", second.Queue)
	}
	want := map[int]string{1: RestSkipDownloading, 2: RestSkipDownloading, 3: RestSkipDownloading}
	if got := skips(second); !reflect.DeepEqual(got, want) {
		t.Fatalf("skipped %v want %v", got, want)
	}
}

// «Все недостающее» is every aired season with something left (the
// others are skipped with why); the chosen seasons are those alone, in
// season order, each once; one that has nothing to download or that TMDB
// does not list is skipped with the reason.
func TestRestPlan_AllOrChosenSeasons(t *testing.T) {
	e, _ := restEnv(t, eps(2, rng(1, 8)...))
	all := planOf(t, e, true)
	if got, want := steps(all), "[{1 []} {3 [1 2 3 4]}]"; got != want {
		t.Fatalf("all: %s want %s", got, want)
	}
	if got, want := skips(all), map[int]string{2: RestSkipHave}; !reflect.DeepEqual(got, want) {
		t.Fatalf("all skipped %v want %v", got, want)
	}
	chosen := planOf(t, e, false, 3, 1, 3)
	if got, want := steps(chosen), "[{1 []} {3 [1 2 3 4]}]"; got != want {
		t.Fatalf("chosen: %s want %s", got, want)
	}
	if len(chosen.Skipped) != 0 {
		t.Fatalf("a season that was not asked for is not told: %+v", chosen.Skipped)
	}
	one := planOf(t, e, false, 3)
	if got, want := steps(one), "[{3 [1 2 3 4]}]"; got != want {
		t.Fatalf("one: %s want %s", got, want)
	}
	odd := planOf(t, e, false, 2, 0, 4, 9, -1)
	if len(odd.Queue) != 0 {
		t.Fatalf("queued %+v", odd.Queue)
	}
	// season 0 (the specials), season 4 (nothing has aired) and a season there
	// is none of are not seasons of the rest
	want := map[int]string{-1: RestSkipUnknown, 0: RestSkipUnknown, 2: RestSkipHave, 4: RestSkipUnknown, 9: RestSkipUnknown}
	if got := skips(odd); !reflect.DeepEqual(got, want) {
		t.Fatalf("skipped %v want %v", got, want)
	}
	for i := 1; i < len(odd.Skipped); i++ {
		if odd.Skipped[i-1].Season >= odd.Skipped[i].Season {
			t.Fatalf("not in season order: %+v", odd.Skipped)
		}
	}
}

// Nothing to download at all: both lists are lists (not null).
func TestRestPlan_NothingLeft(t *testing.T) {
	e, _ := restEnv(t, merge(eps(1, rng(1, 10)...), eps(2, rng(1, 8)...), eps(3, rng(1, 4)...)))
	p := planOf(t, e, true)
	b, err := jsonOf(p)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"queued":[],"skipped":[{"season":1,"reason":"have"},{"season":2,"reason":"have"},{"season":3,"reason":"have"}]}`
	if b != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
	// no seasons at all
	if p := PlanRest(SeriesRest{Seasons: []RestSeason{}}, true, nil); p.Queue == nil || p.Skipped == nil || len(p.Queue)+len(p.Skipped) != 0 {
		t.Fatalf("%+v", p)
	}
}

// The wire shape of what is queued: a whole season has no episodes.
func TestRestPlan_Shape(t *testing.T) {
	e, _ := restEnv(t, eps(1, 1, 2))
	b, err := jsonOf(planOf(t, e, false, 1, 3))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"queued":[{"season":1},{"season":3,"episodes":[1,2,3,4]}],"skipped":[]}`
	if b != want {
		t.Fatalf("got  %s\nwant %s", b, want)
	}
}

// Each queued download is the ordinary acquisition of the series: in the
// quality asked (both as the quality and the resolution the pick ranks
// by), a download, searched in the background.
func TestRestStep_Requests(t *testing.T) {
	for _, q := range []string{"720p", "1080p", "2160p", ""} {
		got := RestStep{Season: 2}.Requests(42, q)
		want := []AcquireRequest{{TMDBID: 42, Kind: KindSeries, Season: 2, Mode: ModeDownload, Quality: q, Resolution: q, Background: true, OnlyMissing: true}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: %+v", q, got)
		}
	}
	got := RestStep{Season: 3, Episodes: []int{2, 4}}.Requests(7, "720p")
	want := []AcquireRequest{
		{TMDBID: 7, Kind: KindSeries, Season: 3, Episode: 2, Mode: ModeDownload, Quality: "720p", Resolution: "720p", Background: true, OnlyMissing: true},
		{TMDBID: 7, Kind: KindSeries, Season: 3, Episode: 4, Mode: ModeDownload, Quality: "720p", Resolution: "720p", Background: true, OnlyMissing: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

// A run is bounded: the plan is cut to the downloads a run makes, the rest
// is counted for a later POST (a season is one download, an episode one).
func TestRestPlan_Limit(t *testing.T) {
	plan := RestPlan{
		Queue:   []RestStep{{Season: 1, Episodes: []int{7, 8, 9, 10}}, {Season: 2}, {Season: 3, Episodes: []int{2, 3, 4}}},
		Skipped: []RestSkip{{Season: 4, Reason: RestSkipHave}},
	}
	for _, c := range []struct {
		n     int
		queue string
		later int
	}{
		{100, "[{1 [7 8 9 10]} {2 []} {3 [2 3 4]}]", 0},
		{8, "[{1 [7 8 9 10]} {2 []} {3 [2 3 4]}]", 0},
		{7, "[{1 [7 8 9 10]} {2 []} {3 [2 3]}]", 1},
		{6, "[{1 [7 8 9 10]} {2 []} {3 [2]}]", 2},
		{5, "[{1 [7 8 9 10]} {2 []}]", 3},
		{3, "[{1 [7 8 9]}]", 5},
		{0, "[]", 8},
	} {
		got, later := plan.Limit(c.n)
		if fmt.Sprint(got.Queue) != c.queue || later != c.later || got.Queue == nil {
			t.Errorf("Limit(%d): %v, %d later; want %s, %d", c.n, got.Queue, later, c.queue, c.later)
		}
		if !reflect.DeepEqual(got.Skipped, plan.Skipped) {
			t.Errorf("Limit(%d) lost the skipped: %v", c.n, got.Skipped)
		}
	}
	// the plan itself is not touched
	if fmt.Sprint(plan.Queue) != "[{1 [7 8 9 10]} {2 []} {3 [2 3 4]}]" {
		t.Fatalf("the plan was cut: %v", plan.Queue)
	}
}
