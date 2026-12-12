// Code copied from the core by tools/corecopy.sh. DO NOT EDIT.

// Package animeseason turns an anime's own season numbering into TMDB's.
//
// TMDB often lists an anime in one long season (season 1, episodes 1–59)
// while its releases name the anime's seasons («S03E01-11», «[Group] Show
// S3 - 05», «Show 3rd Season - 05»). The title's TMDB episode group of
// seasons (a «Seasons» group of the production type) says which TMDB
// episodes each anime season holds; a Map built from it translates a
// name's season and episode when TMDB itself has no such episode. Only
// animation of Japanese, Chinese or Korean origin gets a Map: other series
// are never translated.
package animeseason

import (
	"context"
	"slices"
)

// Season is one season of the anime as its releases count them.
type Season struct {
	// Number: the anime's season (1, 2, 3, …); Name: the group's name
	// as TMDB gives it («Season 3»).
	Number int
	Name   string
	// Episodes: the TMDB {season, episode} of the season's episodes 1, 2, …
	Episodes [][2]int
}

// Map is a title's anime seasons with what TMDB lists. A nil Map
// translates nothing.
type Map struct {
	TMDBID  int
	Seasons []Season
	// Listed: TMDB's own seasons, each with its episode count (from the
	// title's details).
	Listed map[int]int
}

// season is the anime season n (nil when the map has none).
func (m *Map) season(n int) *Season {
	if m == nil {
		return nil
	}
	for i := range m.Seasons {
		if m.Seasons[i].Number == n {
			return &m.Seasons[i]
		}
	}
	return nil
}

// tmdbHas: TMDB lists episode ep of season n (counts: episodes 1..count).
func (m *Map) tmdbHas(n, ep int) bool {
	c, ok := m.Listed[n]
	return ok && ep >= 1 && ep <= c
}

// oneTMDBSeason is the TMDB season every episode of s lies in (0: several
// or none).
func oneTMDBSeason(s *Season) int {
	t := 0
	for _, k := range s.Episodes {
		if t != 0 && k[0] != t {
			return 0
		}
		t = k[0]
	}
	return t
}

// Episode is the TMDB {season, episode} of a name's season and episode.
// TMDB's own numbering wins: an episode TMDB lists, a season 0 or a title
// with no Map comes back as it is. Else the anime season's episode n; an n
// past the season's end in a season that lies in one TMDB season is that
// season's absolute number («S2 - 30» of a 24-episode first season: TMDB
// season 1, episode 30).
func (m *Map) Episode(season, ep int) (int, int) {
	if m == nil || season <= 0 || ep <= 0 || m.tmdbHas(season, ep) {
		return season, ep
	}
	s := m.season(season)
	if s == nil {
		return season, ep
	}
	if ep <= len(s.Episodes) {
		k := s.Episodes[ep-1]
		return k[0], k[1]
	}
	if t := oneTMDBSeason(s); t > 0 && m.tmdbHas(t, ep) && len(s.Episodes) > 0 && ep >= s.Episodes[0][1] {
		return t, ep
	}
	return season, ep
}

// Range is Episode of first..last: the TMDB season and the range in it,
// when every episode of it lands in one TMDB season one after another;
// else the first's alone (last = its episode), or the range as it is when
// nothing translates.
func (m *Map) Range(season, first, last int) (int, int, int) {
	last = max(last, first)
	s, f := m.Episode(season, first)
	if s == season && f == first {
		return season, first, last
	}
	l := f
	for e := first + 1; e <= last; e++ {
		ts, te := m.Episode(season, e)
		if ts != s || te != l+1 {
			return s, f, f
		}
		l = te
	}
	return s, f, l
}

// Keys are the TMDB {season, episode} of a name's season and episodes
// first..last, each by Episode.
func (m *Map) Keys(season, first, last int) [][2]int {
	last = max(last, first)
	out := make([][2]int, 0, min(last-first+1, 500))
	for e := first; e <= last && e-first < 500; e++ {
		s, n := m.Episode(season, e)
		out = append(out, [2]int{s, n})
	}
	return out
}

// Pack is the TMDB episodes of the whole anime season n («Show 3rd
// Season», «S03» without episodes) when TMDB has no season n; nil
// otherwise (TMDB's season n is the season).
func (m *Map) Pack(n int) [][2]int {
	if m == nil || n <= 0 {
		return nil
	}
	if _, ok := m.Listed[n]; ok {
		return nil
	}
	s := m.season(n)
	if s == nil {
		return nil
	}
	return slices.Clone(s.Episodes)
}

// TMDBSeason is the TMDB season the whole anime season n lies in when TMDB
// has no season n (0: TMDB has it, the map does not know it, or its
// episodes span TMDB seasons).
func (m *Map) TMDBSeason(n int) int {
	if m.Pack(n) == nil {
		return 0
	}
	return oneTMDBSeason(m.season(n))
}

// SeasonOf is the anime season holding TMDB episode k (0: none).
func (m *Map) SeasonOf(k [2]int) int {
	if m == nil {
		return 0
	}
	for _, s := range m.Seasons {
		if slices.Contains(s.Episodes, k) {
			return s.Number
		}
	}
	return 0
}

// Static is a Source of fixed maps by TMDB id.
type Static map[int]*Map

// Map is the map of tmdbID (nil: none).
func (s Static) Map(_ context.Context, tmdbID int) *Map { return s[tmdbID] }
