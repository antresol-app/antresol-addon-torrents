package animeseason

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/tmdb"
)

// groupJSON is a «Seasons» group of a title TMDB lists in one season of 59
// episodes: specials, then seasons of 24, 24 and 11 episodes.
func groupJSON() string {
	var parts []string
	ep := func(s, e, o int) string {
		return fmt.Sprintf(`{"season_number":%d,"episode_number":%d,"order":%d}`, s, e, o)
	}
	parts = append(parts, `{"name":"Specials","order":0,"episodes":[`+ep(0, 1, 0)+`,`+ep(0, 2, 1)+`]}`)
	for i, r := range [][2]int{{1, 24}, {25, 48}, {49, 59}} {
		var eps []string
		// listed out of order: the order field decides
		for e := r[1]; e >= r[0]; e-- {
			eps = append(eps, ep(1, e, e-r[0]))
		}
		parts = append(parts, fmt.Sprintf(`{"name":"Season %d","order":%d,"episodes":[%s]}`, i+1, i+1, strings.Join(eps, ",")))
	}
	return `{"id":"g6","name":"Seasons","type":6,"groups":[` + strings.Join(parts, ",") + `]}`
}

const listJSON = `{"results":[{"id":"g7","name":"Cours","type":7,"group_count":4},{"id":"g6","name":"Seasons","type":6,"group_count":4},{"id":"g2","name":"Absolute","type":2,"group_count":1}]}`

type fakeTMDB struct {
	d     tmdb.Details
	calls atomic.Int32
}

func (f *fakeTMDB) TV(context.Context, int) (tmdb.Details, error) {
	f.calls.Add(1)
	return f.d, nil
}

func (f *fakeTMDB) Raw(_ context.Context, p string, _ url.Values) (int, string, []byte, error) {
	f.calls.Add(1)
	switch p {
	case "/tv/220542/episode_groups":
		return http.StatusOK, "application/json", []byte(listJSON), nil
	case "/tv/episode_group/g6":
		return http.StatusOK, "application/json", []byte(groupJSON()), nil
	}
	return http.StatusNotFound, "application/json", []byte(`{}`), nil
}

func animeDetails() tmdb.Details {
	return tmdb.Details{ID: 220542, GenreIDs: []int{16, 18}, OriginalLanguage: "ja",
		Seasons: []tmdb.SeasonCount{{Number: 0, Episodes: 2}, {Number: 1, Episodes: 59}}}
}

func loaded(t *testing.T) *Map {
	t.Helper()
	m := (&Loader{TMDB: &fakeTMDB{d: animeDetails()}}).Map(context.Background(), 220542)
	if m == nil {
		t.Fatal("no map")
	}
	return m
}

func TestLoaderBuildsSeasons(t *testing.T) {
	m := loaded(t)
	if len(m.Seasons) != 3 {
		t.Fatalf("seasons %+v", m.Seasons)
	}
	for i, want := range [][3]int{{1, 1, 24}, {2, 25, 48}, {3, 49, 59}} {
		s := m.Seasons[i]
		if s.Number != want[0] || s.Episodes[0] != [2]int{1, want[1]} || s.Episodes[len(s.Episodes)-1] != [2]int{1, want[2]} {
			t.Errorf("season %d: %d %v..%v", i, s.Number, s.Episodes[0], s.Episodes[len(s.Episodes)-1])
		}
	}
}

func TestLoaderCachesAndSkipsNonAnime(t *testing.T) {
	f := &fakeTMDB{d: animeDetails()}
	l := &Loader{TMDB: f}
	l.Map(context.Background(), 220542)
	n := f.calls.Load()
	l.Map(context.Background(), 220542)
	if f.calls.Load() != n {
		t.Fatalf("asked again: %d → %d", n, f.calls.Load())
	}
	for _, d := range []tmdb.Details{
		{ID: 1, GenreIDs: []int{18}, OriginalLanguage: "ja"},     // a drama
		{ID: 2, GenreIDs: []int{16}, OriginalLanguage: "en"},     // a western cartoon
		{ID: 3, GenreIDs: []int{16, 35}, OriginalLanguage: "en"}, // also with groups
	} {
		g := &fakeTMDB{d: d}
		if m := (&Loader{TMDB: g}).Map(context.Background(), 220542); m != nil {
			t.Errorf("%+v: got a map", d)
		}
		if g.calls.Load() != 1 {
			t.Errorf("%+v: %d calls, want only the details", d, g.calls.Load())
		}
	}
}

func TestPickGroup(t *testing.T) {
	for _, c := range []struct {
		gs   []GroupInfo
		want string
	}{
		{[]GroupInfo{{ID: "c", Name: "Cours", Type: 7}, {ID: "s", Name: "Seasons", Type: 6}}, "s"},
		{[]GroupInfo{{ID: "a", Name: "Absolute", Type: 2}, {ID: "t", Name: "TV Seasons", Type: 7}}, "t"},
		{[]GroupInfo{{ID: "c", Name: "Cours", Type: 6}, {ID: "x", Name: "Story arcs", Type: 5}}, ""},
		{nil, ""},
	} {
		if got := PickGroup(c.gs); got != c.want {
			t.Errorf("%+v: %q, want %q", c.gs, got, c.want)
		}
	}
}

func TestBuildIdentityIsNil(t *testing.T) {
	var g group
	_ = json.Unmarshal([]byte(`{"groups":[{"name":"Season 1","order":1,"episodes":[{"season_number":1,"episode_number":1,"order":0}]},{"name":"Season 2","order":2,"episodes":[{"season_number":2,"episode_number":1,"order":0}]}]}`), &g)
	if m := build(1, g, map[int]int{1: 1, 2: 1}); m != nil {
		t.Fatalf("a group TMDB's seasons match: %+v", m)
	}
}

func TestEpisode(t *testing.T) {
	m := loaded(t)
	for _, c := range []struct{ s, e, ws, we int }{
		{1, 5, 1, 5},   // TMDB has it
		{1, 30, 1, 30}, // absolute within TMDB's season
		{1, 49, 1, 49},
		{2, 1, 1, 25},
		{2, 24, 1, 48},
		{2, 30, 1, 30}, // past season 2's end: absolute
		{3, 1, 1, 49},
		{3, 11, 1, 59},
		{3, 12, 3, 12}, // no such episode
		{4, 1, 4, 1},   // no such season
		{0, 1, 0, 1},   // specials
	} {
		if s, e := m.Episode(c.s, c.e); s != c.ws || e != c.we {
			t.Errorf("S%dE%d → S%dE%d, want S%dE%d", c.s, c.e, s, e, c.ws, c.we)
		}
	}
	var none *Map
	if s, e := none.Episode(3, 1); s != 3 || e != 1 {
		t.Errorf("nil map translated: %d %d", s, e)
	}
}

func TestRangeKeysPack(t *testing.T) {
	m := loaded(t)
	if s, f, l := m.Range(3, 1, 11); s != 1 || f != 49 || l != 59 {
		t.Errorf("Range S3 1-11: %d %d-%d", s, f, l)
	}
	if s, f, l := m.Range(2, 20, 30); s != 1 || f != 44 || l != 44 {
		// 20–24 are 44–48, 25 is past the end (absolute 25): not one run
		t.Errorf("Range S2 20-30: %d %d-%d", s, f, l)
	}
	if s, f, l := m.Range(1, 1, 12); s != 1 || f != 1 || l != 12 {
		t.Errorf("Range S1 1-12: %d %d-%d", s, f, l)
	}
	keys := m.Keys(3, 1, 11)
	if len(keys) != 11 || keys[0] != [2]int{1, 49} || keys[10] != [2]int{1, 59} {
		t.Errorf("Keys S3: %v", keys)
	}
	if p := m.Pack(3); len(p) != 11 || p[0] != [2]int{1, 49} {
		t.Errorf("Pack 3: %v", p)
	}
	if p := m.Pack(1); p != nil {
		t.Errorf("Pack 1 (TMDB has it): %v", p)
	}
	if n := m.TMDBSeason(2); n != 1 {
		t.Errorf("TMDBSeason 2: %d", n)
	}
	if n := m.SeasonOf([2]int{1, 50}); n != 3 {
		t.Errorf("SeasonOf 1x50: %d", n)
	}
	if !slices.Equal(m.Keys(5, 1, 2), [][2]int{{5, 1}, {5, 2}}) {
		t.Errorf("unknown season changed")
	}
}
