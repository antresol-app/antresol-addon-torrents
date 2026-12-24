package organize

import (
	"fmt"
	"testing"
)

func TestDotEpisode(t *testing.T) {
	for name, want := range map[string]string{
		"5.01 ● House M.D..mkv":    "5 1 0",
		"6.01-02 ● House M.D..mkv": "6 1 2",
		"1.22.mkv":                 "1 22 0",
		"10.02.2020 News.mkv":      "0 0 0",
		"03. Title.mkv":            "0 0 0",
		"5.1 Mix.mkv":              "0 0 0",
		"1.00 Extras.mkv":          "0 0 0",
	} {
		s, e, l := dotEpisode(name)
		if got := fmt.Sprint(s, e, l); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
	if s := FileSeason("Show/Season 3/1.05 Title.mkv"); s != 3 {
		t.Errorf("the folder's season: %d", s)
	}
}

func TestSeriesEpisodesDotPack(t *testing.T) {
	const dir = "House M.D. (2004-2012)/House M.D. "
	got := SeriesEpisodes([]string{dir + "(2004-2005)/1.01 ● House M.D..mkv", dir + "(2009-2010)/6.01-02 ● House M.D..mkv", dir + "(2011-2012)/8.22 ● House M.D..mkv"}, 0, 0, nil)
	if fmt.Sprint(got) != "[[1 1 1] [6 1 2] [8 22 22]]" {
		t.Fatal(got)
	}
}
