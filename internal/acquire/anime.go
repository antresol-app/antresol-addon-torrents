package acquire

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/animeseason"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/tmdb"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/release"
	"github.com/antresol-app/antresol-addon-torrents/internal/dashep"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
)

// animeMap is the anime seasons of series tmdbID (Options.Seasons): nil
// for a film, a title with none, or without the option.
func (s *Service) animeMap(ctx context.Context, kind string, tmdbID int) *animeseason.Map {
	if s == nil || s.o.Seasons == nil || kind != KindSeries || tmdbID <= 0 {
		return nil
	}
	return s.o.Seasons.Map(ctx, tmdbID)
}

// animeInfo is info of a release named title with the anime way of naming
// a season read («S3 - 05», «3rd Season - 01-11», «Season 3 (01-11)»,
// «2nd Season»: dashep.SeasonEpisodes) and, with m, its season and
// episodes in TMDB's numbering: an episode range that lands in one TMDB
// season one after another is that range, a whole anime season TMDB lacks
// is the range of TMDB episodes it holds.
func animeInfo(info release.Info, title string, m *animeseason.Map) release.Info {
	if info.Episode == 0 {
		if se, f, l := dashep.SeasonEpisodes(title); se > 0 && (info.Season == 0 || info.Season == se) {
			info.Season = se
			if f > 0 {
				info.Episode, info.EpisodeEnd, info.IsSeasonPack = f, l, false
			}
		}
	}
	if m == nil || info.Season <= 0 {
		return info
	}
	if info.Episode > 0 {
		s, f, l := m.Range(info.Season, info.Episode, info.EpisodeEnd)
		if s != info.Season || f != info.Episode {
			info.Season, info.Episode, info.EpisodeEnd = s, f, l
		}
		return info
	}
	if pk := m.Pack(info.Season); len(pk) > 0 {
		run := true
		for i := 1; i < len(pk); i++ {
			if pk[i][0] != pk[0][0] || pk[i][1] != pk[i-1][1]+1 {
				run = false
			}
		}
		if run {
			info.Season, info.Episode, info.EpisodeEnd, info.IsSeasonPack = pk[0][0], pk[0][1], pk[len(pk)-1][1], false
		}
	}
	return info
}

// AnimeSeason is one season of an anime as its releases count it, with
// the TMDB episodes it holds (From..To, Episodes of them).
type AnimeSeason struct {
	Season   int    `json:"season"`
	Name     string `json:"name"`
	From     [2]int `json:"from"`
	To       [2]int `json:"to"`
	Episodes int    `json:"episodes"`
}

// AnimeSeasons lists the seasons of anime series tmdbID as its releases
// count them, when TMDB lists them otherwise (nil: no such seasons).
func (s *Service) AnimeSeasons(ctx context.Context, tmdbID int) []AnimeSeason {
	m := s.animeMap(ctx, KindSeries, tmdbID)
	if m == nil {
		return nil
	}
	var out []AnimeSeason
	for _, x := range m.Seasons {
		if len(x.Episodes) == 0 {
			continue
		}
		out = append(out, AnimeSeason{Season: x.Number, Name: x.Name, From: x.Episodes[0], To: x.Episodes[len(x.Episodes)-1], Episodes: len(x.Episodes)})
	}
	return out
}

// animeQueries are the searches of anime season n: the names its releases
// use, «Show 3rd Season», «Show S3», «Show Season 3» of the title's Latin
// names, and the plain titles (a Cyrillic one: Russian trackers say «3
// сезон», which the score reads; a Latin one: releases numbered
// absolutely, «Show - 49»), the likeliest first.
func animeQueries(d tmdb.Details, n int) []string {
	var latin, other []string
	seen := map[string]bool{}
	for _, t := range append([]string{d.Title, d.OriginalTitle}, d.AltTitles...) {
		t = strings.TrimSpace(t)
		k := release.Normalize(t)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		if isLatin(t) {
			latin = append(latin, t)
		} else if hasCyrillic(t) {
			other = append(other, t)
		}
	}
	var out []string
	add := func(q ...string) { out = append(out, q...) }
	if n <= 1 {
		for _, t := range latin[:min(2, len(latin))] {
			add(t)
		}
		for _, t := range other[:min(1, len(other))] {
			add(t)
		}
		return out
	}
	if len(latin) > 0 {
		add(fmt.Sprintf("%s %s Season", latin[0], ordinal(n)), fmt.Sprintf("%s S%d", latin[0], n))
	}
	if len(other) > 0 {
		add(other[0])
	}
	if len(latin) > 0 {
		add(latin[0])
	}
	if len(latin) > 1 {
		add(fmt.Sprintf("%s %s Season", latin[1], ordinal(n)), fmt.Sprintf("%s Season %d", latin[1], n))
	} else if len(latin) > 0 {
		add(fmt.Sprintf("%s Season %d", latin[0], n))
	}
	return out
}

// ordinal is «1st», «2nd», «3rd», «4th», «11th», «22nd».
func ordinal(n int) string {
	suffix := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return strconv.Itoa(n) + suffix
}

// isLatin: every letter of t is a Latin one.
func isLatin(t string) bool {
	letters := 0
	for _, r := range t {
		if unicode.IsLetter(r) {
			if !unicode.In(r, unicode.Latin) {
				return false
			}
			letters++
		}
	}
	return letters > 0
}

// animeCovers is the TMDB episodes a release named title holds, of an
// anime with seasons of its own (m), searched for its season n (0: all):
// a season and episodes it names, its own season translated; numbers with
// no season, those of the TMDB season holding season n (or of TMDB's only
// season); nil when that is not known.
func animeCovers(title string, n int, m *animeseason.Map) *indexer.Covers {
	info := animeInfo(release.Parse(title), title, m)
	if info.Season > 0 {
		if _, ok := m.Listed[info.Season]; !ok {
			return nil // a season TMDB does not know
		}
		c := &indexer.Covers{Season: info.Season, Episode: info.Episode}
		if info.EpisodeEnd > info.Episode {
			c.EpisodeEnd = info.EpisodeEnd
		}
		return c
	}
	first, last := dashep.DashEpisodes(title)
	if first <= 0 {
		return nil
	}
	ts := m.TMDBSeason(n)
	if ts == 0 {
		regular := 0
		for s := range m.Listed {
			if s > 0 {
				if regular != 0 {
					return nil // several TMDB seasons: which one is not known
				}
				regular = s
			}
		}
		ts = regular
	}
	if ts == 0 {
		return nil
	}
	c := &indexer.Covers{Season: ts, Episode: first}
	if last > first {
		c.EpisodeEnd = last
	}
	return c
}

// AnimeTagger tags the releases of a search for req with the TMDB episodes
// each holds (ScoredRelease.Covers) when req's title is an anime with
// seasons of its own; nil for any other.
func (s *Service) AnimeTagger(ctx context.Context, req ReleaseRequest) func(*indexer.SearchResponse) {
	m := s.animeMap(ctx, req.Kind, req.TMDBID)
	if m == nil {
		return nil
	}
	return func(resp *indexer.SearchResponse) {
		for _, list := range [][]indexer.ScoredRelease{resp.Releases, resp.Rejected} {
			for i := range list {
				list[i].Covers = animeCovers(list[i].Title, req.AnimeSeason, m)
			}
		}
	}
}

// firstOf is the first TMDB episode of anime season n ({0, 0}: none).
func firstOf(m *animeseason.Map, n int) [2]int {
	for _, x := range m.Seasons {
		if x.Number == n && len(x.Episodes) > 0 {
			return x.Episodes[0]
		}
	}
	return [2]int{}
}
