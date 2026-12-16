package acquire

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/antresol-app/antresol-addon-torrents/internal/organize"
)

// WatchTitle is the title a «Смотреть сейчас» input of file (its path in
// the torrent) belongs to: the acquisition's kind, TMDB id, season and
// episode. A series' episode is the one the file's own name holds (as
// PickFile reads it, an anime's own season turned into TMDB's), else the
// acquisition's: the acquisition keeps the episode first asked of the
// torrent, and a later episode of the same pack is another file. false:
// the torrent has no acquisition of a movie or series.
func (s *Service) WatchTitle(ctx context.Context, ih, file string) (kind string, tmdbID, season, episode int, ok bool) {
	a, err := s.acquisition(ctx, strings.ToLower(ih))
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			s.log.Warn("watch title", "infohash", ih, "err", err)
		}
		return "", 0, 0, 0, false
	}
	if a.TMDBID <= 0 || (a.Kind != KindMovie && a.Kind != KindSeries) {
		return "", 0, 0, 0, false
	}
	season, episode = a.Season, a.Episode
	if a.Kind == KindSeries {
		if eps := fileEpisodes(file, max(a.Season, 1), s.animeMap(ctx, a.Kind, a.TMDBID)); len(eps) > 0 {
			season, episode = eps[0][0], eps[0][1]
		}
	}
	return a.Kind, a.TMDBID, season, episode, true
}

// ReleaseEpisodes are the [season, episode] pairs the videos of torrent ih
// hold by their names (fileEpisodes, defaultSeason for a file that names
// none, an anime's own seasons turned into TMDB's), sorted, each once; nil
// when the engine does not have it or no video names an episode.
func (s *Service) ReleaseEpisodes(ctx context.Context, tmdbID, defaultSeason int, ih string) [][2]int {
	files := s.StreamFiles(strings.ToLower(ih))
	if len(files) == 0 {
		return nil
	}
	m := s.animeMap(ctx, KindSeries, tmdbID)
	seen := map[[2]int]bool{}
	var out [][2]int
	for _, f := range files {
		if !organize.IsVideo(f.Path) {
			continue
		}
		for _, k := range fileEpisodes(f.Path, max(defaultSeason, 1), m) {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	slices.SortFunc(out, func(a, b [2]int) int {
		if a[0] != b[0] {
			return a[0] - b[0]
		}
		return a[1] - b[1]
	})
	return out
}

// ReleaseName is torrent ih's own name; "" when the engine does not have
// it.
func (s *Service) ReleaseName(ih string) string {
	h, ok := s.o.Engine.Get(strings.ToLower(ih))
	if !ok {
		return ""
	}
	return h.Status().Name
}

// SetOnRemoved sets the function called with a download's key after
// Remove took it away (a torrent or a direct download): the watch inputs
// of it are dropped there.
func (s *Service) SetOnRemoved(fn func(key string)) { s.onRemoved.Store(&fn) }

func (s *Service) removed(key string) {
	s.releases.Delete(key)
	if fn := s.onRemoved.Load(); fn != nil {
		(*fn)(strings.ToLower(key))
	}
}

// RequestTitleInfo is a catalog title the addon knows from its own
// downloads (requests.title).
type RequestTitleInfo struct {
	Title, Creator string
	Year           int
	Poster         string // a catalog's cover URL ("" = none)
}

// RequestTitle names the album, book, audiobook or comic of catalog id
// extID from the newest acquisition of it; false: the addon never got it
// (its catalogs have no lookup by id; the core keeps the kid's text then).
func (s *Service) RequestTitle(ctx context.Context, kind, extID string) (RequestTitleInfo, bool) {
	if extID == "" || kind == KindMovie || kind == KindSeries {
		return RequestTitleInfo{}, false
	}
	a, err := scanAcquisition(s.o.DB.QueryRowContext(ctx, `SELECT `+acquisitionCols+` FROM acquisitions WHERE kind=? AND ext_id=? ORDER BY created_at DESC LIMIT 1`, kind, extID))
	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			s.log.Warn("request title", "kind", kind, "extId", extID, "err", err)
		}
		return RequestTitleInfo{}, false
	}
	out := RequestTitleInfo{Title: a.Title, Creator: a.Meta.Author, Year: a.Year, Poster: s.RequestPoster(kind, extID, "")}
	if kind == KindMusic {
		out.Creator = a.Meta.Artist
	}
	if out.Year == 0 {
		out.Year = a.Meta.Year
	}
	if out.Title == "" {
		return RequestTitleInfo{}, false
	}
	return out, true
}
