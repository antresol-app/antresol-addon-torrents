package acquire

import (
	"context"
	"sync"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/tmdb"
)

// seasonPageTTL: how long a TMDB season page GET x/series/{id}/rest read
// is reused (air dates and episode lists rarely change within minutes; the
// library's and the downloads' side is read fresh every time).
const seasonPageTTL = 10 * time.Minute

// seasonPageMax bounds the pages kept (the oldest goes first).
const seasonPageMax = 512

type cachedSeason struct {
	page tmdb.SeasonDetails
	at   time.Time
}

// seasonCache maps {tmdbId, season} to TMDB's season page, in memory.
type seasonCache struct {
	mu sync.Mutex
	m  map[[2]int]cachedSeason
}

func (c *seasonCache) get(k [2]int, now time.Time) (tmdb.SeasonDetails, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[k]
	if !ok || now.Sub(v.at) > seasonPageTTL {
		return tmdb.SeasonDetails{}, false
	}
	return v.page, true
}

func (c *seasonCache) put(k [2]int, page tmdb.SeasonDetails, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[[2]int]cachedSeason{}
	}
	for key, e := range c.m {
		if now.Sub(e.at) > seasonPageTTL {
			delete(c.m, key)
		}
	}
	for len(c.m) >= seasonPageMax {
		var oldest [2]int
		first := true
		for key, e := range c.m {
			if first || e.at.Before(c.m[oldest].at) {
				oldest, first = key, false
			}
		}
		delete(c.m, oldest)
	}
	c.m[k] = cachedSeason{page: page, at: now}
}

// seasonPage is TMDB's page of season n of series tmdbID, from the cache
// when read in the last seasonPageTTL; a failure is never kept.
func (s *Service) seasonPage(ctx context.Context, tmdbID, n int) (tmdb.SeasonDetails, error) {
	k := [2]int{tmdbID, n}
	if p, ok := s.seasonPages.get(k, time.Now()); ok {
		return p, nil
	}
	p, err := s.o.Metadata.Season(ctx, tmdbID, n)
	if err != nil {
		return p, err
	}
	s.seasonPages.put(k, p, time.Now())
	return p, nil
}
