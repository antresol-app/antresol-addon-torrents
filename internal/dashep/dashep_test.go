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
