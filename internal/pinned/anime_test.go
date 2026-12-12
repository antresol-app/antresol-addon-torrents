package pinned

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/animeseason"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/tracking"
	"github.com/antresol-app/antresol-addon-torrents/internal/coretest"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer/cardigann"
)

// animeEps is TMDB's list of coretest.AnimeMap's title: one season of 59
// aired episodes.
func animeEps() []tracking.Episode { return season1(59) }

// span is the keys {1, from}..{1, to} as covered gives them.
func span(from, to int) string {
	var ks [][2]int
	for e := from; e <= to; e++ {
		ks = append(ks, [2]int{1, e})
	}
	return fmt.Sprint(ks)
}

func TestCoveredAnimeSeasons(t *testing.T) {
	anime := tracking.Title{Kind: "series", TMDBID: coretest.AnimeTMDBID}
	m := coretest.AnimeMap()
	today := "2026-12-11"
	for _, c := range []struct {
		name   string
		season int // the searched season
		want   string
	}{
		{"Kusuriya no Hitorigoto S03E01-11 1080p WEB-DL", 3, span(49, 59)},
		{"[Grp] Kusuriya no Hitorigoto S3 - 01", 3, span(49, 49)},
		{"[Grp] Show S3 - 05 [1080p]", 3, span(53, 53)},
		{"Show 3rd Season - 05", 3, span(53, 53)},
		{"Show Season 3 (01-11)", 3, span(49, 59)},
		{"[Grp] Show S3 [01-11] [1080p]", 3, span(49, 59)},
		{"[Grp] Show 3rd Season [1080p]", 3, span(49, 59)}, // the whole season
		{"[Grp] Show 2nd Season - 01-24 [1080p]", 3, span(25, 48)},
		{"Монолог фармацевта (3 сезон) [2026, WEB-DL 1080p] серии 1-11 из 11", 3, span(49, 59)},
		{"[Grp] Kusuriya no Hitorigoto - 49 [1080p]", 3, span(49, 49)}, // absolute
		{"[Grp] Kusuriya no Hitorigoto - 49-59 [1080p]", 1, span(49, 59)},
		{"Kusuriya.no.Hitorigoto.S01E05.1080p", 3, span(5, 5)}, // TMDB has it
	} {
		got := covered(anime, parseName(c.name), animeEps(), c.season, today, m)
		if fmt.Sprint(got) != c.want {
			t.Errorf("%q:\n got %v\nwant %s", c.name, got, c.want)
		}
	}
}

// A series that is no anime keeps TMDB's seasons: S03 of a three-season
// list is season 3, and a season TMDB lacks covers nothing.
func TestCoveredNonAnimeUnchanged(t *testing.T) {
	show := tracking.Title{Kind: "series", TMDBID: 100}
	var eps []tracking.Episode
	for s := 1; s <= 3; s++ {
		for e := 1; e <= 10; e++ {
			eps = append(eps, tracking.Episode{Season: s, Number: e, AirDate: "2025-01-01"})
		}
	}
	for _, c := range []struct{ name, want string }{
		{"Show.S03E01-E03.1080p", "[[3 1] [3 2] [3 3]]"},
		{"Show S03 1080p", "[[3 1] [3 2] [3 3] [3 4] [3 5] [3 6] [3 7] [3 8] [3 9] [3 10]]"},
		{"Show.S04E01.1080p", "[]"},
	} {
		if got := covered(show, parseName(c.name), eps, 3, "2026-12-11", nil); fmt.Sprint(got) != c.want {
			t.Errorf("%q: got %v, want %s", c.name, got, c.want)
		}
	}
}

// A pin of the anime's third season, named season by season, holds TMDB's
// episodes 49–59: the scanner gives a source for each, as TMDB numbers it.
func TestScannerAnimePinCoversTMDBEpisodes(t *testing.T) {
	for _, files := range [][]string{
		{"Show S03E01.mkv", "Show S03E02.mkv", "Show S03E11.mkv"},
		{"[Grp] Show S3 - 01 [1080p].mkv", "[Grp] Show S3 - 02 [1080p].mkv", "[Grp] Show S3 - 11 [1080p].mkv"},
		{"[Grp] Show 3rd Season - 01.mkv", "[Grp] Show 3rd Season - 02.mkv", "[Grp] Show 3rd Season - 11.mkv"},
		{"Show Season 3/[Grp] Show - 01.mkv", "Show Season 3/[Grp] Show - 02.mkv", "Show Season 3/[Grp] Show - 11.mkv"},
		{"[Grp] Show - 49.mkv", "[Grp] Show - 50.mkv", "[Grp] Show - 59.mkv"},
	} {
		e, ctx := newEnv(t), context.Background()
		e.svc.Seasons = animeseason.Static{int(e.title.TMDBID): coretest.AnimeMap()}
		name := "[Grp] Show S3 [01-11] [1080p]"
		e.idx.downloads["https://tracker.test/dl/1"] = cardigann.DownloadResult{Torrent: metafile(t, name, files...)}
		if _, err := e.svc.PinRelease(ctx, e.title.ID, "3", "https://tracker.test/dl/1", "", name, by(e.users[0])); err != nil {
			t.Fatal(err)
		}
		e.now = e.now.Add(time.Hour)
		srcs, err := e.svc.Scanner().Scan(ctx, e.title, animeEps())
		if err != nil {
			t.Fatal(err)
		}
		var got [][2]int
		for _, s := range srcs {
			got = append(got, [2]int{s.Season, s.Episode})
		}
		if fmt.Sprint(got) != "[[1 49] [1 50] [1 59]]" {
			t.Errorf("%v: sources %v", files, got)
		}
		cov, err := e.svc.Covered(ctx, e.title.TMDBID)
		if err != nil || !cov[[2]int{1, 49}] || !cov[[2]int{1, 59}] || cov[[2]int{3, 1}] {
			t.Errorf("%v: covered %v %v", files, cov, err)
		}
	}
}

// The scanner searches an anime by its own latest season (TMDB's season 1
// would refuse the «S3» releases) and gives their TMDB episodes.
func TestTorrentScannerAnimeSearchesOwnSeason(t *testing.T) {
	e, ctx := newEnv(t), context.Background()
	e.svc.Seasons = animeseason.Static{int(e.title.TMDBID): coretest.AnimeMap()}
	f := &fakeSearcher{answered: 1, releases: []indexer.ScoredRelease{
		rel("[Grp] Show S3 - 05 [1080p]", "https://tracker.test/dl/5", 50),
		rel("Show S03E01-11 1080p", "https://tracker.test/dl/pack", 40),
	}}
	got, err := newTorrentScanner(e, f, 0).Scan(ctx, tracking.Title{ID: e.title.ID, TMDBID: e.title.TMDBID, Kind: "series", Name: "Show"}, animeEps())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.reqs) != 1 || f.reqs[0].Season != 3 {
		t.Fatalf("requests %+v", f.reqs)
	}
	n := map[string]int{}
	for _, s := range got {
		if s.Season != 1 || s.Episode < 49 || s.Episode > 59 {
			t.Fatalf("source %+v", s)
		}
		n[s.Ref]++
	}
	if n["https://tracker.test/dl/5"] != 1 || n["https://tracker.test/dl/pack"] != 11 {
		t.Fatalf("sources per release %v", n)
	}
}
