package acquire

import (
	"fmt"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/coretest"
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
