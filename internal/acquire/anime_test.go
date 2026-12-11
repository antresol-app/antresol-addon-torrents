package acquire

import (
	"context"
	"fmt"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/tmdb"
	"github.com/antresol-app/antresol-addon-torrents/internal/coretest"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol-addon-torrents/internal/organize"
	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

// animeFiles are the files of a release of the anime's third season (11
// episodes) under its folder, each named by pattern (%d: the episode).
func animeFiles(folder, pattern string) []torrent.FileEntry {
	var out []torrent.FileEntry
	for e := 1; e <= 11; e++ {
		out = append(out, torrent.FileEntry{Index: e - 1, Path: folder + "/" + fmt.Sprintf(pattern, e), Size: 1000})
	}
	return out
}

var animeNamings = []struct{ folder, pattern string }{
	{"Kusuriya no Hitorigoto S03E01-11 1080p", "Kusuriya.no.Hitorigoto.S03E%02d.1080p.mkv"},
	{"[Grp] Kusuriya no Hitorigoto S3 [01-11]", "[Grp] Kusuriya no Hitorigoto S3 - %02d [1080p].mkv"},
	{"[Grp] Show 3rd Season", "[Grp] Show 3rd Season - %02d [1080p].mkv"},
	{"Show Season 3 (01-11)", "[Grp] Show - %02d [1080p].mkv"},
}

// The files of an anime season named its own way are TMDB's episodes:
// season 3, episode 5 of a title TMDB lists in one season is S01E53.
func TestAnimeEpisodesOf(t *testing.T) {
	m := coretest.AnimeMap()
	for _, n := range animeNamings {
		eps := AnimeEpisodesOf(animeFiles(n.folder, n.pattern), 1, m)
		if len(eps) != 11 || len(eps[[2]int{1, 49}]) != 1 || eps[[2]int{1, 53}][0] != 4 || len(eps[[2]int{1, 59}]) != 1 {
			t.Errorf("%s: %v", n.folder, eps)
		}
		// an episode asked for by TMDB's number takes that file
		if got, err := episodeFiles(animeFiles(n.folder, n.pattern), 1, 53, m); err != nil || fmt.Sprint(got) != "[4]" {
			t.Errorf("%s: episode 53: %v %v", n.folder, got, err)
		}
	}
	// absolute numbers stay as they are
	abs := []torrent.FileEntry{{Index: 0, Path: "Show/[Grp] Show - 49.mkv"}, {Index: 1, Path: "Show/[Grp] Show - 50.mkv"}}
	if eps := AnimeEpisodesOf(abs, 1, m); len(eps) != 2 || eps[[2]int{1, 49}] == nil || eps[[2]int{1, 50}] == nil {
		t.Errorf("absolute: %v", eps)
	}
	// without a map (no anime) S03 stays season 3
	if eps := AnimeEpisodesOf(animeFiles(animeNamings[0].folder, animeNamings[0].pattern), 1, nil); eps[[2]int{3, 5}] == nil {
		t.Errorf("no map: %v", eps)
	}
}

// A pack of the anime's seasons each in its folder is one TMDB season: a
// season request takes all of it.
func TestAnimeSeasonFilesOneTMDBSeason(t *testing.T) {
	entries := []torrent.FileEntry{{Index: 0, Path: "Show/Season 1/Show - 01.mkv"}, {Index: 1, Path: "Show/Season 2/Show - 01.mkv"},
		{Index: 2, Path: "Show/Season 3/Show - 01.mkv"}}
	if got, err := seasonFiles(entries, 1, coretest.AnimeMap()); err != nil || got != nil {
		t.Errorf("anime: %v %v (want the whole torrent)", got, err)
	}
	if got, err := seasonFiles(entries, 1, nil); err != nil || fmt.Sprint(got) != "[0]" {
		t.Errorf("no map: %v %v", got, err)
	}
}

// What a download not organized yet holds, by its release name: an
// anime's own season is TMDB's episodes.
func TestAnimeCoverage(t *testing.T) {
	m := coretest.AnimeMap()
	for _, c := range []struct {
		name                string
		season, episode     int // the request
		wantS, wantE, wantL int
	}{
		{"Kusuriya no Hitorigoto S03E01-11 1080p", 1, 0, 1, 49, 59},
		{"[Grp] Kusuriya no Hitorigoto S3 - 08 [1080p]", 1, 56, 1, 56, 0},
		{"[Grp] Show S3 - 05 [1080p]", 0, 0, 1, 53, 0},
		{"Show 3rd Season - 05", 1, 53, 1, 53, 0},
		{"Show Season 3 (01-11)", 1, 0, 1, 49, 59},
		{"[Grp] Show 3rd Season [1080p]", 1, 0, 1, 49, 59},
		{"[Grp] Show - 49-59 [1080p]", 1, 0, 1, 0, 0}, // no season named: as before
	} {
		p := PendingAcquisition{Kind: KindSeries, TMDBID: coretest.AnimeTMDBID, Season: c.season, Episode: c.episode}
		coverage(&p, c.name, "", m)
		if p.Season != c.wantS || p.Episode != c.wantE || p.EpisodeEnd != c.wantL {
			t.Errorf("%q: S%d E%d-%d, want S%d E%d-%d", c.name, p.Season, p.Episode, p.EpisodeEnd, c.wantS, c.wantE, c.wantL)
		}
	}
	// no anime: S03 of a request for season 3 stays season 3
	p := PendingAcquisition{Kind: KindSeries, TMDBID: 100, Season: 3}
	coverage(&p, "Show.S03E01-E05.1080p", "", nil)
	if p.Season != 3 || p.Episode != 1 || p.EpisodeEnd != 5 {
		t.Errorf("non-anime: %+v", p)
	}
}

// organize places those files as the TMDB episodes (SeriesEpisodes is what
// it will place).
func TestAnimeSeriesEpisodes(t *testing.T) {
	m := coretest.AnimeMap()
	for _, n := range append(animeNamings, struct{ folder, pattern string }{"[Grp] Show", "[Grp] Show - %d [1080p].mkv"}) {
		var paths []string
		for _, f := range animeFiles(n.folder, n.pattern) {
			paths = append(paths, f.Path)
		}
		if n.folder == "[Grp] Show" { // absolute numbers 49–59
			paths = nil
			for e := 49; e <= 59; e++ {
				paths = append(paths, fmt.Sprintf("[Grp] Show/[Grp] Show - %d [1080p].mkv", e))
			}
		}
		got := organize.SeriesEpisodes(paths, 1, 0, m)
		if len(got) != 11 || got[0] != [3]int{1, 49, 49} || got[10] != [3]int{1, 59, 59} {
			t.Errorf("%s: %v", n.folder, got)
		}
	}
}

func TestAnimeQueries(t *testing.T) {
	d := tmdb.Details{Title: "Монолог фармацевта", OriginalTitle: "薬屋のひとりごと",
		AltTitles: []string{"Kusuriya no Hitorigoto", "The Apothecary Diaries", "Монолог фармацевта"}}
	for _, c := range []struct {
		n    int
		want string
	}{
		{3, `["Kusuriya no Hitorigoto 3rd Season" "Kusuriya no Hitorigoto S3" "Монолог фармацевта" "Kusuriya no Hitorigoto" "The Apothecary Diaries 3rd Season" "The Apothecary Diaries Season 3"]`},
		{2, `["Kusuriya no Hitorigoto 2nd Season" "Kusuriya no Hitorigoto S2" "Монолог фармацевта" "Kusuriya no Hitorigoto" "The Apothecary Diaries 2nd Season" "The Apothecary Diaries Season 2"]`},
		{1, `["Kusuriya no Hitorigoto" "The Apothecary Diaries" "Монолог фармацевта"]`},
	} {
		if got := fmt.Sprintf("%q", animeQueries(d, c.n)); got != c.want {
			t.Errorf("season %d:\n got %s\nwant %s", c.n, got, c.want)
		}
	}
	if ordinal(1) != "1st" || ordinal(11) != "11th" || ordinal(22) != "22nd" || ordinal(13) != "13th" {
		t.Error("ordinal")
	}
}

func TestAnimeCovers(t *testing.T) {
	m := coretest.AnimeMap()
	for _, c := range []struct {
		name string
		n    int
		want string
	}{
		{"Kusuriya no Hitorigoto S03E01-11 1080p", 3, "&{1 49 59}"},
		{"[Grp] Kusuriya no Hitorigoto S3 - 05 [1080p]", 3, "&{1 53 0}"},
		{"Kusuriya no Hitorigoto 3rd Season - 05", 0, "&{1 53 0}"},
		{"Kusuriya no Hitorigoto Season 3 (01-11)", 3, "&{1 49 59}"},
		{"[Grp] Kusuriya no Hitorigoto 2nd Season [1080p]", 0, "&{1 25 48}"},
		{"[Grp] Kusuriya no Hitorigoto - 49 [1080p]", 3, "&{1 49 0}"},
		{"Монолог фармацевта (3 сезон) [2026, WEB-DL 1080p] серии 1-11 из 11", 3, "&{1 49 59}"},
		{"Kusuriya no Hitorigoto S01 1080p", 0, "&{1 0 0}"},
		{"Kusuriya no Hitorigoto 1080p", 0, "<nil>"},
	} {
		if got := fmt.Sprint(animeCovers(c.name, c.n, m)); got != c.want {
			t.Errorf("%q: %s, want %s", c.name, got, c.want)
		}
	}
}

// Searching an anime's own season asks with its season and the names its
// releases use; the answer's releases are tagged with TMDB's episodes.
func TestReleasesAnimeSeason(t *testing.T) {
	e := newEnv(t)
	e.svc.o.Seasons = coretest.AnimeSeasons()
	req := ReleaseRequest{Kind: KindSeries, TMDBID: coretest.AnimeTMDBID, AnimeSeason: 3}
	if _, err := e.svc.Releases(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	q := e.idx.requests[0]
	if q.Season != 3 || len(q.Queries) == 0 || q.Queries[0] != "Shōgun 3rd Season" {
		t.Fatalf("request %+v", q)
	}
	resp := indexer.SearchResponse{Releases: []indexer.ScoredRelease{relx("Shogun S3 - 05 [1080p]", "l", 1, 1)}}
	e.svc.AnimeTagger(context.Background(), req)(&resp)
	if c := resp.Releases[0].Covers; c == nil || c.Season != 1 || c.Episode != 53 {
		t.Fatalf("covers %+v", c)
	}
	// a title with no anime seasons: as before, no tags
	if _, err := e.svc.Releases(context.Background(), ReleaseRequest{Kind: KindSeries, TMDBID: 1405, Season: 2, AnimeSeason: 3}); err != nil {
		t.Fatal(err)
	}
	if q := e.idx.requests[1]; q.Season != 2 || q.Queries != nil {
		t.Fatalf("non-anime request %+v", q)
	}
	if e.svc.AnimeTagger(context.Background(), ReleaseRequest{Kind: KindSeries, TMDBID: 1405}) != nil {
		t.Fatal("a tagger for a non-anime")
	}
	if got := e.svc.AnimeSeasons(context.Background(), coretest.AnimeTMDBID); len(got) != 3 || got[2].From != [2]int{1, 49} || got[2].Episodes != 11 {
		t.Fatalf("seasons %+v", got)
	}
}

// «Смотреть сейчас» of TMDB's S01E53 from a pack of the anime's own third
// season plays that season's episode 5, however the pack names it.
func TestPickFileAnimeSeason(t *testing.T) {
	m := coretest.AnimeMap()
	for _, n := range animeNamings {
		var files []torrent.FileInfo
		for _, f := range animeFiles(n.folder, n.pattern) {
			files = append(files, torrent.FileInfo{Index: f.Index, Path: f.Path, Size: 1000 + int64(f.Index)})
		}
		if i := PickFile(files, 1, 53, m); i != 4 {
			t.Errorf("%s: picked %d, want 4", n.folder, i)
		}
		if i := PickFile(files, 1, 60, m); i != -1 {
			t.Errorf("%s: picked %d for an episode the pack lacks", n.folder, i)
		}
	}
	// absolute numbers in an anime pack, and plain dash numbers without a map
	abs := []torrent.FileInfo{{Index: 0, Path: "Show/[Grp] Show - 49.mkv", Size: 9}, {Index: 1, Path: "Show/[Grp] Show - 53.mkv", Size: 1}}
	if i := PickFile(abs, 1, 53, m); i != 1 {
		t.Errorf("absolute: picked %d", i)
	}
	if i := PickFile(abs, 1, 53, nil); i != 1 {
		t.Errorf("absolute, no map: picked %d", i)
	}
	// no map: S03E05 is season 3, never TMDB's S01E53
	s3 := []torrent.FileInfo{{Index: 0, Path: "Show/Show.S03E05.mkv", Size: 9}, {Index: 1, Path: "Show/Show.S03E06.mkv", Size: 1}}
	if i := PickFile(s3, 1, 53, nil); i != -1 {
		t.Errorf("non-anime: picked %d", i)
	}
	if i := PickFile(s3, 3, 6, nil); i != 1 {
		t.Errorf("non-anime S03E06: picked %d", i)
	}
}

func TestAcquireStreamAnimePack(t *testing.T) {
	e := newEnv(t)
	e.svc.o.Seasons = coretest.AnimeSeasons()
	ih := "dddddddddddddddddddddddddddddddddddddddd"
	e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relx("[Grp] Show S3 [01-11] [1080p]", "magnet:?xt=urn:btih:"+ih, 1, 5)}}
	e.eng.nextIH = ih
	e.eng.nextFiles = []torrent.FileInfo{
		{Index: 0, Path: "[Grp] Show S3/[Grp] Show S3 - 04 [1080p].mkv", Size: 900},
		{Index: 1, Path: "[Grp] Show S3/[Grp] Show S3 - 05 [1080p].mkv", Size: 800},
		{Index: 2, Path: "[Grp] Show S3/[Grp] Show S3 - 06 [1080p].mkv", Size: 700},
	}
	res, err := e.svc.Acquire(context.Background(), AcquireRequest{TMDBID: coretest.AnimeTMDBID, Kind: KindSeries, Season: 1, Episode: 53, Mode: ModeStream})
	if err != nil {
		t.Fatal(err)
	}
	if res.FileIndex != 1 {
		t.Fatalf("result %+v", res)
	}
}
