package organize

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/library"
	"github.com/antresol-app/antresol-addon-torrents/internal/coretest"
)

// An anime's third season named its own way is placed as the TMDB
// episodes it is (TMDB lists the anime in one season of 59): S01E49–E51.
func TestOrganizeAnimeSeasonAsTMDBEpisodes(t *testing.T) {
	for _, pattern := range []string{
		"Show.S03E%02d.1080p.mkv",
		"[Grp] Show S3 - %02d [1080p].mkv",
		"[Grp] Show 3rd Season - %02d [1080p].mkv",
		"[Grp] Show Season 3 (%02d) [1080p].mkv",
	} {
		root := t.TempDir()
		var srcs []string
		for e := 1; e <= 3; e++ {
			srcs = append(srcs, writeFile(t, root, "torrents/x/"+fmt.Sprintf(pattern, e), "e"))
		}
		series := filepath.Join(root, "media/series")
		paths, err := Organize(context.Background(), Job{
			Kind: library.KindSeries, Title: "Шоу", TMDBID: coretest.AnimeTMDBID, Season: 1,
			Files: fileInfos(srcs...), SeriesDir: series, Seasons: coretest.AnimeMap(),
		})
		want := fmt.Sprint([]string{
			filepath.Join(series, "Шоу", "Season 01", "Шоу - S01E49.mkv"),
			filepath.Join(series, "Шоу", "Season 01", "Шоу - S01E50.mkv"),
			filepath.Join(series, "Шоу", "Season 01", "Шоу - S01E51.mkv"),
		})
		if err != nil || fmt.Sprint(paths) != want {
			t.Errorf("%s: %v %v", pattern, paths, err)
		}
	}
}
