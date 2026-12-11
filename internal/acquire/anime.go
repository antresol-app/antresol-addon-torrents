package acquire

import (
	"context"

	"github.com/antresol-app/antresol-addon-torrents/internal/animeseason"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/release"
	"github.com/antresol-app/antresol-addon-torrents/internal/dashep"
)

// animeMap is the anime seasons of series tmdbID (Options.Seasons): nil
// for a film, a title with none, or without the option.
func (s *Service) animeMap(ctx context.Context, kind string, tmdbID int) *animeseason.Map {
	if s.o.Seasons == nil || kind != KindSeries || tmdbID <= 0 {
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
