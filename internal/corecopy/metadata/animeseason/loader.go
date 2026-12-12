// Code copied from the core by tools/corecopy.sh. DO NOT EDIT.

package animeseason

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/tmdb"
)

// TMDB is what the loader asks of *tmdb.Client.
type TMDB interface {
	TV(ctx context.Context, id int) (tmdb.Details, error)
	Raw(ctx context.Context, p string, q url.Values) (status int, contentType string, body []byte, err error)
}

// Source gives a title's Map (nil: none, or not an anime split into
// seasons TMDB lacks). *Loader is one; tests give their own.
type Source interface {
	Map(ctx context.Context, tmdbID int) *Map
}

// How long a loaded map (or the answer that the title has none) is kept,
// and how long a failed load is.
const (
	keepFor     = 24 * time.Hour
	retryAfter  = 30 * time.Minute
	loadTimeout = 20 * time.Second
)

// Loader builds a title's Map from TMDB (its details, its episode groups
// and the group of seasons) and keeps it a day. Loads of one title share
// one request.
type Loader struct {
	TMDB TMDB
	Now  func() time.Time
	Log  *slog.Logger

	mu    sync.Mutex
	cache map[int]*entry
}

type entry struct {
	ready chan struct{}
	m     *Map
	until time.Time
}

func (l *Loader) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// Map is the title's anime seasons (nil: none, no TMDB, or TMDB failed:
// asked again after a while).
func (l *Loader) Map(ctx context.Context, tmdbID int) *Map {
	if l == nil || l.TMDB == nil || tmdbID <= 0 {
		return nil
	}
	l.mu.Lock()
	if l.cache == nil {
		l.cache = map[int]*entry{}
	}
	e := l.cache[tmdbID]
	if e != nil {
		select {
		case <-e.ready:
			if l.now().Before(e.until) {
				l.mu.Unlock()
				return e.m
			}
			e = nil // stale: load again
		default:
		}
	}
	if e != nil {
		l.mu.Unlock()
		select {
		case <-e.ready:
			return e.m
		case <-ctx.Done():
			return nil
		}
	}
	e = &entry{ready: make(chan struct{})}
	l.cache[tmdbID] = e
	l.mu.Unlock()

	// the load outlives a caller that gives up: the next one gets it
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), loadTimeout)
	m, err := l.load(lctx, tmdbID)
	cancel()
	e.m, e.until = m, l.now().Add(keepFor)
	if err != nil {
		e.m, e.until = nil, l.now().Add(retryAfter)
		if l.Log != nil {
			l.Log.Warn("animeseason: load", "tmdb", tmdbID, "err", err)
		}
	}
	close(e.ready)
	return e.m
}

// load asks TMDB: the details (an anime? its seasons), the episode groups,
// the group of seasons.
func (l *Loader) load(ctx context.Context, id int) (*Map, error) {
	d, err := l.TMDB.TV(ctx, id)
	if err != nil {
		return nil, err
	}
	if !IsAnime(d) {
		return nil, nil
	}
	var list groupList
	if err := l.raw(ctx, fmt.Sprintf("/tv/%d/episode_groups", id), &list); err != nil {
		return nil, err
	}
	gid := PickGroup(list.Results)
	if gid == "" {
		return nil, nil
	}
	var g group
	if err := l.raw(ctx, "/tv/episode_group/"+url.PathEscape(gid), &g); err != nil {
		return nil, err
	}
	listed := map[int]int{}
	for _, s := range d.Seasons {
		listed[s.Number] = s.Episodes
	}
	return build(id, g, listed), nil
}

func (l *Loader) raw(ctx context.Context, p string, out any) error {
	status, _, body, err := l.TMDB.Raw(ctx, p, nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return nil // no groups: an empty answer
	}
	if status != http.StatusOK {
		return &tmdb.StatusError{Code: status}
	}
	return json.Unmarshal(body, out)
}

// IsAnime: animation (TMDB genre 16) of Japanese, Chinese or Korean origin.
func IsAnime(d tmdb.Details) bool {
	if !slices.Contains(d.GenreIDs, 16) {
		return false
	}
	switch strings.ToLower(d.OriginalLanguage) {
	case "ja", "zh", "ko":
		return true
	}
	for _, c := range d.Countries {
		switch strings.ToUpper(c) {
		case "JP", "CN", "KR", "TW":
			return true
		}
	}
	return false
}

// groupList is /tv/{id}/episode_groups.
type groupList struct {
	Results []GroupInfo `json:"results"`
}

// GroupInfo is one episode group of a title. Type: TMDB's (1 original air
// date, 2 absolute, 3 DVD, 4 digital, 5 story arc, 6 production, 7 TV).
type GroupInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Type       int    `json:"type"`
	GroupCount int    `json:"group_count"`
}

// group is /tv/episode_group/{id}.
type group struct {
	Groups []groupPart `json:"groups"`
}

type groupPart struct {
	Name     string    `json:"name"`
	Order    int       `json:"order"`
	Episodes []groupEp `json:"episodes"`
}

type groupEp struct {
	Season  int `json:"season_number"`
	Episode int `json:"episode_number"`
	Order   int `json:"order"`
}

var (
	reSeasonsGroup = regexp.MustCompile(`(?i)season|сезон`)
	reNotSeasons   = regexp.MustCompile(`(?i)\bcours?\b|\barcs?\b|absolute|part|кур|арк`)
	reSpecials     = regexp.MustCompile(`(?i)special|extra|\bova\b|\bona\b|movie|спецвыпуск|спешл`)
	reGroupNumber  = regexp.MustCompile(`(\d{1,2})`)
)

// PickGroup is the id of the title's group of seasons: a group named for
// seasons («Seasons»), production first, then TV, digital, DVD, original
// air date; never cours, arcs or absolute order. "" when none.
func PickGroup(gs []GroupInfo) string {
	rank := map[int]int{6: 5, 7: 4, 4: 3, 3: 2, 1: 1}
	best, bestRank := "", 0
	for _, g := range gs {
		r := rank[g.Type]
		if r == 0 || !reSeasonsGroup.MatchString(g.Name) || reNotSeasons.MatchString(g.Name) {
			continue
		}
		if r > bestRank {
			best, bestRank = g.ID, r
		}
	}
	return best
}

// build makes a Map of a group of seasons: its groups in order, the
// specials left out, each numbered by its name («Season 3») or else by
// its place; listed is TMDB's seasons and their episode counts. Nil when
// no season of it is one TMDB lacks (the map would change nothing).
func build(tmdbID int, g group, listed map[int]int) *Map {
	gs := slices.Clone(g.Groups)
	slices.SortStableFunc(gs, func(a, b groupPart) int { return a.Order - b.Order })
	m := &Map{TMDBID: tmdbID, Listed: listed}
	place := 0
	useful := false
	for _, gr := range gs {
		eps := slices.Clone(gr.Episodes)
		slices.SortStableFunc(eps, func(a, b groupEp) int { return a.Order - b.Order })
		var keys [][2]int
		for _, e := range eps {
			if e.Season > 0 && e.Episode > 0 {
				keys = append(keys, [2]int{e.Season, e.Episode})
			}
		}
		if len(keys) == 0 || reSpecials.MatchString(gr.Name) {
			continue
		}
		place++
		n := place
		if mm := reGroupNumber.FindStringSubmatch(gr.Name); mm != nil {
			if v, _ := strconv.Atoi(mm[1]); v > 0 {
				n = v
			}
		}
		if m.season(n) != nil {
			continue // two groups of one number: the first
		}
		m.Seasons = append(m.Seasons, Season{Number: n, Name: strings.TrimSpace(gr.Name), Episodes: keys})
		if _, ok := listed[n]; !ok {
			useful = true
		}
	}
	if !useful {
		return nil
	}
	slices.SortFunc(m.Seasons, func(a, b Season) int { return a.Number - b.Number })
	return m
}
