package acquire

import (
	"sort"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/tmdb"
)

// What a series lacks, as «Следить» (follow) and «Докачать остальное» (the
// series' rest) tell it: one reading of the library, the downloads and TMDB's
// air dates, so the two never disagree on what is missing.

// SeasonGap is what the library and the downloads leave of one regular
// season (season 0, the specials, has none).
type SeasonGap struct {
	Season int
	// Total: the episodes TMDB lists in the season; Aired: those that have
	// aired by today.
	Total, Aired int
	// Held: aired episodes in the library; Covered: aired episodes not in
	// the library that something else downloads (a queued download, the
	// pinned release).
	Held, Covered int
	// Missing: aired episodes in neither, ascending.
	Missing []int
	// Complete: every episode of the season has aired.
	Complete bool
}

// Pack: the season is one download (a season pack, as «На сервер»
// downloads series), not episode by episode: it has fully aired and lacks
// more than half of its episodes.
func (g SeasonGap) Pack() bool { return g.Complete && len(g.Missing)*2 > g.Total }

// SeasonGaps lists, for every regular season (seasons with no episode
// numbered are left out), the episodes that aired by today (AirDate ≤ today)
// and are not in have (the library), nor in covered (downloads the title's
// pinned release or a queue holds: they get them). An episode without a date
// has not aired, unless its season began over a year ago (old shows often
// lack episode dates). Specials (season 0) are skipped. An episode counts
// toward its season only if TMDB lists it there: a pack numbered absolutely
// (S02E113) holds no episode of any season.
func SeasonGaps(seasons []tmdb.SeasonDetails, have map[[2]int]bool, today time.Time, covered map[[2]int]bool) []SeasonGap {
	day := today.Format("2006-01-02")
	yearAgo := today.AddDate(-1, 0, 0).Format("2006-01-02")
	var out []SeasonGap
	for _, s := range seasons {
		if s.Number <= 0 {
			continue
		}
		g := SeasonGap{Season: s.Number, Complete: true}
		old := s.AirDate != "" && s.AirDate <= yearAgo
		for _, e := range s.Episodes {
			if e.Number <= 0 {
				continue
			}
			g.Total++
			if (e.AirDate == "" && !old) || e.AirDate > day {
				g.Complete = false
				continue
			}
			g.Aired++
			switch k := [2]int{s.Number, e.Number}; {
			case have[k]:
				g.Held++
			case covered[k]:
				g.Covered++
			default:
				g.Missing = append(g.Missing, e.Number)
			}
		}
		sort.Ints(g.Missing)
		out = append(out, g)
	}
	return out
}

// Cover is what the not yet organized downloads of one series hold (see
// Pending): what a check treats as had.
type Cover struct {
	// Whole: a whole-series download whose files are not known yet holds
	// every season.
	Whole bool
	// Packs: seasons queued as a whole.
	Packs map[int]bool
	// Episodes: [season, episode] queued one by one or as a range.
	Episodes map[[2]int]bool
}

// CoverOf is the cover of the series tmdbID in pending (Service.Pending).
func CoverOf(pending []PendingAcquisition, tmdbID int) Cover {
	c := Cover{Packs: map[int]bool{}, Episodes: map[[2]int]bool{}}
	for _, p := range pending {
		if p.Kind != KindSeries || p.TMDBID != tmdbID {
			continue
		}
		switch {
		case p.Season == 0 && p.Episode == 0:
			c.Whole = true
		case p.Episode == 0:
			c.Packs[p.Season] = true
		default:
			for e := p.Episode; e <= max(p.Episode, p.EpisodeEnd); e++ {
				c.Episodes[[2]int{p.Season, e}] = true
			}
		}
	}
	return c
}
