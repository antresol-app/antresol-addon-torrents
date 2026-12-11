package acquire

import (
	"errors"
	"fmt"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

func TestEpisodeFiles(t *testing.T) {
	entries := func(name string, paths ...string) []torrent.FileEntry {
		out := make([]torrent.FileEntry, len(paths))
		for i, p := range paths {
			out[i] = torrent.FileEntry{Index: i, Path: name + "/" + p, Size: 1000}
		}
		return out
	}
	for _, tc := range []struct {
		name            string
		entries         []torrent.FileEntry
		season, episode int
		want            string // fmt of the selection; "error" = refused
	}{
		{"a season's pack: the episode's video and subtitles, not the .nfo",
			entries("Show S01", "Show.nfo", "Show.S01E01.mkv", "Show.S01E01.srt", "Show.S01E02.mkv", "Show.S01E02.ru.srt", "Show.S01E03.mkv"), 1, 2, "[3 4]"},
		{"a pack of seasons: that season's episode", entries("Show S1-S2", "Season 1/Show.S01E01.mkv", "Season 1/Show.S01E02.mkv", "Season 2/Show.S02E01.mkv", "Season 2/Show.S02E02.mkv"), 2, 2, "[3]"},
		{"a file of two episodes is each of them", entries("Show S01", "Show.S01E01.mkv", "Show.S01E02-E03.mkv", "Show.S01E04.mkv"), 1, 3, "[1]"},
		{"anime-style numbers", entries("Show S02", "Show - 01.mkv", "Show - 02.mkv", "Show - 03.mkv"), 2, 3, "[2]"},
		{"episodes without a season are the request's", entries("Show", "Show - 01.mkv", "Show - 02.mkv"), 1, 2, "[1]"},
		{"the pack lacks the episode", entries("Show S01", "Show.S01E01.mkv", "Show.S01E02.mkv"), 1, 5, "error"},
		{"a release of one episode: the whole torrent", entries("Show S01E05", "Show.S01E05.mkv", "Show.S01E05.srt", "Show.nfo"), 1, 5, "[]"},
		{"names that tell no episode: the whole torrent", entries("Show", "a.mkv", "b.mkv"), 1, 2, "[]"},
		{"single file", []torrent.FileEntry{{Index: 0, Path: "Show.S01E05.mkv", Size: 1}}, 1, 5, "[]"},
		{"padding is left out", append(entries("Show S01", "Show.S01E01.mkv", "Show.S01E02.mkv"), torrent.FileEntry{Index: 2, Path: "Show S01/.pad/2.mkv", Padding: true}), 1, 2, "[1]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := episodeFiles(tc.entries, tc.season, tc.episode, nil)
			if tc.want == "error" {
				if !errors.Is(err, ErrNoFiles) {
					t.Fatalf("got %v, %v: want ErrNoFiles", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(got) != tc.want && !(got == nil && tc.want == "[]") {
				t.Fatalf("got %v want %s", got, tc.want)
			}
		})
	}
}

// A season request keeps selecting whole seasons; an episode request whose
// release names no episodes falls back to them.
func TestRequestFiles(t *testing.T) {
	entries := func(paths ...string) []torrent.FileEntry {
		out := make([]torrent.FileEntry, len(paths))
		for i, p := range paths {
			out[i] = torrent.FileEntry{Index: i, Path: "Show/" + p, Size: 1000}
		}
		return out
	}
	multi := entries("S01/01.mkv", "S01/02.mkv", "S02/01.mkv", "S02/02.mkv")
	season := AcquireRequest{Kind: KindSeries, Season: 2, Mode: ModeDownload}
	episode := season
	episode.Episode = 2
	if files, per, err := requestFiles(multi, season, nil); err != nil || per || fmt.Sprint(files) != "[2 3]" {
		t.Fatalf("season: %v %v %v", files, per, err)
	}
	// season folders and bare numbers: the files name no episode, so the
	// whole season is taken, as for a season request
	if files, per, err := requestFiles(multi, episode, nil); err != nil || per || fmt.Sprint(files) != "[2 3]" {
		t.Fatalf("episode of numbered files: %v %v %v", files, per, err)
	}
	// with the episodes in the names, the episode's files only
	coded := entries("S01/Show.S01E01.mkv", "S01/Show.S01E02.mkv", "S02/Show.S02E01.mkv", "S02/Show.S02E02.mkv")
	if files, per, err := requestFiles(coded, episode, nil); err != nil || !per || fmt.Sprint(files) != "[3]" {
		t.Fatalf("episode of coded files: %v %v %v", files, per, err)
	}
}

func TestMayBePackFor(t *testing.T) {
	ep := AcquireRequest{Kind: KindSeries, Season: 1, Episode: 7}
	season := AcquireRequest{Kind: KindSeries, Season: 1}
	for _, tc := range []struct {
		req   AcquireRequest
		title string
		want  bool
	}{
		{ep, "Show S01E07 1080p", false},
		{ep, "Show S01 1080p", true},
		{ep, "Show S01E07-E10 1080p", true},
		{ep, "Show S1-S3 1080p", true},
		{season, "Show S01 1080p", false},
		{season, "Show S01E07 1080p", false},
	} {
		if got := mayBePackFor(tc.req, tc.title); got != tc.want {
			t.Errorf("%+v %q: %v, want %v", tc.req.Episode, tc.title, got, tc.want)
		}
	}
}
