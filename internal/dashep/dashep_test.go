package dashep

import "testing"

func TestDashEpisodes(t *testing.T) {
	for _, c := range []struct {
		name        string
		first, last int
	}{
		{"[Group] Show - 08 [1080p].mkv", 8, 8},
		{"Show - 09-10v2 (1080p).mkv", 9, 10},
		{`dir\Show - 03.mkv`, 3, 3},
		{"Planet Earth - 2006 [BDRip].mkv", 0, 0},
		{"Show.S01E02.mkv", 0, 0},
		{"Show - 00.mkv", 0, 0},
		{"Show - 10-05.mkv", 10, 10},
	} {
		if f, l := DashEpisodes(c.name); f != c.first || l != c.last {
			t.Errorf("%q: got %d..%d, want %d..%d", c.name, f, l, c.first, c.last)
		}
	}
}

func TestSeasonEpisodes(t *testing.T) {
	for _, c := range []struct {
		name                string
		season, first, last int
	}{
		{"[Grp] Kusuriya no Hitorigoto S3 - 01", 3, 1, 1},
		{"[Grp] Show S3 - 05 [1080p].mkv", 3, 5, 5},
		{"[Grp] Show S3 - 01-11 [1080p]", 3, 1, 11},
		{"Show 3rd Season - 05", 3, 5, 5},
		{"[Grp] Show 2nd Season - 05v2 (1080p).mkv", 2, 5, 5},
		{"Show Season 3 (01-11)", 3, 1, 11},
		{"Show 3rd Season [01-11] [1080p]", 3, 1, 11},
		{"[Grp] Show S3 [01-11] [1080p]", 3, 1, 11},
		{"Show 2nd Season [1080p]", 2, 0, 0},
		{"Show Season 2 (2024)", 2, 0, 0},
		{"Show - 49 [1080p]", 0, 0, 0},
		{"Show.S03E05.1080p.mkv", 0, 0, 0},
		{"Seasons Greetings - 05", 0, 0, 0},
	} {
		if s, f, l := SeasonEpisodes(c.name); s != c.season || f != c.first || l != c.last {
			t.Errorf("%q: got S%d %d..%d, want S%d %d..%d", c.name, s, f, l, c.season, c.first, c.last)
		}
	}
}
