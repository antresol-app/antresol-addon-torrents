package pinned

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/animeseason"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/release"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/tracking"
	"github.com/antresol-app/antresol-addon-torrents/internal/dashep"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
)

// Torrent scanner defaults.
const (
	defaultTop     = 5
	torrentCadence = 24 * time.Hour
	// defaultSearchPause spaces the scanner's searches, as follow spaces
	// its own (each one asks every tracker)
	defaultSearchPause = 10 * time.Second
)

// searcher is what the torrent scanner asks of the sources
// (*indexer.Manager).
type searcher interface {
	Search(ctx context.Context, q indexer.SearchRequest) (indexer.SearchResponse, error)
}

// errNoSourceAnswered is the answer of a scan of which every source failed
// (the core logs it and keeps the title's rows).
var errNoSourceAnswered = errors.New("pinned: no torrent source answered the search")

// torrentScanner is the tracking scanner of kind "torrent".
type torrentScanner struct {
	search searcher
	pins   *Service
	top    int
	// pause: the least time between two searches, across titles (0: none)
	pause time.Duration

	mu   sync.Mutex
	last map[int64]time.Time // when each title was searched (this process)
	// searched: when the last search was sent (wall clock); searchMu
	// keeps the searches one at a time
	searchMu sync.Mutex
	searched time.Time
}

// NewTorrentScanner is the tracking scanner of the torrent search: once a
// day per title it searches the title (a series: its latest aired season)
// and keeps the top (0 = 5) releases by score (its searches 10 s apart); one Source per episode a
// release's name covers (a season pack: the season's aired episodes), Ref
// its link (or magnet), Provider its source. For a magnet-only pin it
// stores a Suggestion of a release of the same family (parsed title,
// resolution and group) holding more episodes; it never replaces the pin.
func NewTorrentScanner(m *indexer.Manager, p *Service, top int) Scanner {
	if top <= 0 {
		top = defaultTop
	}
	sc := &torrentScanner{pins: p, top: top, pause: defaultSearchPause, last: map[int64]time.Time{}}
	if m != nil {
		sc.search = m
	}
	return sc
}

func (*torrentScanner) Kind() string { return "torrent" }

// Scan returns ErrUnchanged for a title searched within the day
// (by this process, or by the last_seen of its torrent rows). A search that
// not one source answered counts as no search: it is an error, and the title
// is searched again by the next round. When some sources failed and others
// answered, the rows of those that failed are returned as they were (see
// settle), the answering sources' rows replaced by what they found.
func (c *torrentScanner) Scan(ctx context.Context, t tracking.Title, eps []tracking.Episode) ([]tracking.Source, error) {
	if c.search == nil || strings.TrimSpace(t.Name) == "" {
		return nil, nil
	}
	ctx = indexer.Background(ctx) // the core's round of scans: no one waits on its searches
	now := c.pins.now()
	all, err := c.pins.Tracking.Sources(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	prev := ofKind(all, "torrent")
	if c.recent(t.ID, prev, now) {
		return nil, ErrUnchanged
	}
	q := indexer.SearchRequest{Text: t.Name, Kind: "movie"}
	today := now.Format(time.DateOnly)
	am := c.pins.animeMap(ctx, t)
	if t.Kind != "movie" {
		// an anime whose releases count their own seasons: its latest
		// season as they count it (TMDB's season would refuse them)
		q.Kind, q.Season = "series", latestAnimeSeason(eps, today, am)
	}
	res, err := c.paced(ctx, q)
	if err != nil {
		return nil, err
	}
	if len(res.Failed) > 0 && res.Answered == 0 {
		// no source looked (all failed, or were paused): that is no «nothing
		// found». The title is not marked as searched (the next round asks
		// again, the sources that are paused still answer at once), and the
		// core is not told an empty list, which would delete the rows it
		// holds and set the kind's baseline; an error keeps both.
		return nil, errNoSourceAnswered
	}
	// a source that failed while others answered keeps its earlier rows
	// (the core replaces the title's rows with what this returns)
	keep, err := c.settle(ctx, t.ID, res, prev, now)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.last[t.ID] = now
	c.mu.Unlock()

	// a release with no link is no source: left out before the top
	ranked := slices.DeleteFunc(slices.Clone(res.Releases), func(r indexer.ScoredRelease) bool { return releaseRef(r) == "" })
	slices.SortStableFunc(ranked, func(a, b indexer.ScoredRelease) int { return b.Score - a.Score })
	var out []tracking.Source
	seen := map[[2]int]map[string]bool{}
	for _, r := range ranked[:min(c.top, len(ranked))] {
		ref := releaseRef(r)
		info := parseName(r.Title)
		labels := slices.Concat(info.Audio, info.Studios, info.Subs)
		meta := tracking.SourceMeta{SourceID: strconv.FormatInt(r.SourceID, 10), Lang: release.AudioLang(r.Title, info),
			Studios: info.Studios, Subs: info.Subs}
		if len(info.Studios) > 0 {
			meta.Voice = info.Studios[0]
		}
		if len(info.Audio) > 0 {
			meta.Audio = info.Audio[0]
		}
		for _, k := range covered(t, info, eps, q.Season, today, am) {
			if seen[k] == nil {
				seen[k] = map[string]bool{}
			}
			if seen[k][ref] {
				continue
			}
			seen[k][ref] = true
			out = append(out, tracking.Source{TitleID: t.ID, Season: k[0], Episode: k[1], Kind: "torrent",
				Ref: ref, Provider: r.SourceName, Quality: qualityOf(r.Title), Labels: labels, Meta: meta})
		}
	}
	if t.Kind == "movie" {
		out = keepPrev(out, prev, keep)
	} else {
		// only one season is searched: the others keep their rows (an
		// anime's own season searched: the TMDB episodes it holds)
		given := map[int]bool{q.Season: true}
		for _, x := range out {
			given[x.Season] = true
		}
		searched := func(x tracking.Source) bool { return given[x.Season] }
		if pk := am.Pack(q.Season); pk != nil {
			in := map[[2]int]bool{}
			for _, k := range pk {
				in[k] = true
			}
			for _, x := range out {
				in[[2]int{x.Season, x.Episode}] = true
			}
			searched = func(x tracking.Source) bool { return in[[2]int{x.Season, x.Episode}] }
		}
		out = keepPrev(out, prev, func(x tracking.Source) bool { return !searched(x) || keep(x) })
		if err := c.suggest(ctx, t, eps, res.Releases, q.Season, today, am); err != nil && ctx.Err() == nil {
			c.pins.log().Warn("pinned: suggestion", "title", t.ID, "err", err)
		}
	}
	return out, nil
}

// paced sends q once pause has passed since the last search (ctx ending
// first: its error, nothing sent).
func (c *torrentScanner) paced(ctx context.Context, q indexer.SearchRequest) (indexer.SearchResponse, error) {
	c.searchMu.Lock()
	defer c.searchMu.Unlock()
	if wait := c.pause - time.Since(c.searched); !c.searched.IsZero() && wait > 0 {
		tm := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			tm.Stop()
			return indexer.SearchResponse{}, ctx.Err()
		case <-tm.C:
		}
	}
	defer func() { c.searched = time.Now() }()
	return c.search.Search(ctx, q)
}

// recent: the title was searched less than a day before now (by this
// process, or by the last_seen of its torrent rows prev).
func (c *torrentScanner) recent(titleID int64, prev []tracking.Source, now time.Time) bool {
	c.mu.Lock()
	at, ok := c.last[titleID]
	c.mu.Unlock()
	if ok && now.Sub(at) < torrentCadence {
		return true
	}
	for _, s := range prev {
		if now.Sub(s.LastSeen) < torrentCadence {
			return true
		}
	}
	return false
}

func releaseRef(r indexer.ScoredRelease) string {
	if r.Link != "" {
		return r.Link
	}
	return r.Magnet
}

// aired: an episode out by today (an unknown air date is not).
func aired(e tracking.Episode, today string) bool { return e.AirDate != "" && e.AirDate <= today }

// latestSeason is the latest season with an aired episode (else the latest
// listed; 0 for none).
func latestSeason(eps []tracking.Episode, today string) int {
	latest, listed := 0, 0
	for _, e := range eps {
		listed = max(listed, e.Season)
		if aired(e, today) {
			latest = max(latest, e.Season)
		}
	}
	if latest == 0 {
		return listed
	}
	return latest
}

// covered are the episodes a release's name covers: a film (0, 0); a
// series its SxxEyy range (those the title's list has, when it has any: an
// anime's absolute numbers past the season are left out), or for a season
// pack the season's aired episodes (a name with no season is of season);
// none when it names neither. m (nil: none) is the title's anime seasons:
// a name's season TMDB lacks («S03E01-11», «S3 - 05», a «3rd Season»
// pack) covers the TMDB episodes that season holds, and with season one
// of them, a name with no season counts TMDB's absolute numbers («- 49»).
func covered(t tracking.Title, info release.Info, eps []tracking.Episode, season int, today string, m *animeseason.Map) [][2]int {
	if t.Kind == "movie" {
		return [][2]int{{0, 0}}
	}
	named := info.Season > 0
	if named {
		season = info.Season
	}
	if season <= 0 {
		season = 1
	}
	var out [][2]int
	switch {
	case info.Episode > 0:
		listed := listedEpisodes(eps)
		es := season
		if ts := m.TMDBSeason(season); !named && ts > 0 {
			es = ts // «[Group] Show - 49» found for an anime season: TMDB's number
		}
		for _, k := range m.Keys(es, info.Episode, max(info.EpisodeEnd, info.Episode)) {
			if listed == nil || listed[k] {
				out = append(out, k)
			}
		}
	case info.Season > 0 || info.IsSeasonPack:
		if pk := m.Pack(season); pk != nil {
			on := map[[2]int]bool{}
			for _, e := range eps {
				if e.Number > 0 && aired(e, today) {
					on[[2]int{e.Season, e.Number}] = true
				}
			}
			for _, k := range pk {
				if on[k] {
					out = append(out, k)
				}
			}
			return out
		}
		for _, e := range eps {
			if e.Season == season && e.Number > 0 && aired(e, today) {
				out = append(out, [2]int{season, e.Number})
			}
		}
	}
	return out
}

// latestAnimeSeason is latestSeason, as an anime's releases count it (m):
// the anime season of TMDB's latest aired episode when TMDB lacks that
// season; else latestSeason.
func latestAnimeSeason(eps []tracking.Episode, today string, m *animeseason.Map) int {
	latest := latestSeason(eps, today)
	if m == nil {
		return latest
	}
	var last [2]int
	for _, e := range eps {
		if e.Season > 0 && e.Number > 0 && aired(e, today) && (e.Season > last[0] || e.Season == last[0] && e.Number > last[1]) {
			last = [2]int{e.Season, e.Number}
		}
	}
	if n := m.SeasonOf(last); n > 0 && m.Pack(n) != nil {
		return n
	}
	return latest
}

// reAnimeName: an anime-style release name, «[Group] Show - 01-08
// [1080p]», «[Group] Show (01-08) (1080p)», «[Group] Show - 08 (1080p)».
var reAnimeName = regexp.MustCompile(`^\s*\[([^\]]+)\]\s*(.+?)\s*(?:-\s*(\d{1,4})(?:v\d)?(?:\s*[-~]\s*(\d{1,4}))?|\((\d{1,4})\s*[-~]\s*(\d{1,4})\))(?:\s|\[|\(|$)`)

// reLeadGroup: a leading «[Group]».
var reLeadGroup = regexp.MustCompile(`^\s*\[([^\]]+)\]`)

// parseName is release.Parse with the anime style added: a leading
// «[Group]» is the group when the name has no «-GRP», an anime's own season
// («S3 - 05», «3rd Season», dashep.SeasonEpisodes) is the season, and a
// « - 01-08» or «(01-08)» after the title is its episodes (the title
// without them).
func parseName(name string) release.Info {
	info := release.Parse(name)
	if info.Group == "" {
		if m := reLeadGroup.FindStringSubmatch(name); m != nil {
			info.Group = strings.TrimSpace(m[1])
		}
	}
	if info.Episode == 0 {
		// «[Group] Show S3 - 05», «Show 3rd Season - 01-11», «Show Season 3
		// (01-11)», «Show 2nd Season»: the anime's own season and episodes
		if se, f, l := dashep.SeasonEpisodes(name); se > 0 && (info.Season == 0 || info.Season == se) {
			info.Season = se
			if f > 0 {
				info.Episode, info.IsSeasonPack = f, false
				if l > f {
					info.EpisodeEnd = l
				}
			} else {
				info.IsSeasonPack = true
			}
			return info
		}
	}
	if info.Episode > 0 || info.Season > 0 {
		return info
	}
	m := reAnimeName.FindStringSubmatch(name)
	if m == nil {
		return info
	}
	first, last := m[3], m[4]
	if first == "" {
		first, last = m[5], m[6]
	}
	info.Title = strings.TrimSpace(m[2])
	info.Episode, _ = strconv.Atoi(first)
	info.EpisodeEnd, _ = strconv.Atoi(last)
	return info
}

// listedEpisodes is the set of the title's episodes (nil: none listed).
func listedEpisodes(eps []tracking.Episode) map[[2]int]bool {
	if len(eps) == 0 {
		return nil
	}
	out := make(map[[2]int]bool, len(eps))
	for _, e := range eps {
		out[[2]int{e.Season, e.Number}] = true
	}
	return out
}

// magnetOnly: a pin no source refreshes (a magnet, an own .torrent file),
// e.g. a bitmagnet find.
func magnetOnly(p Pin) bool { return p.SourceID == "" || isMagnet(p.Link) }

func sameFamily(a, b release.Info) bool {
	return a.Title != "" && a.Group != "" && strings.EqualFold(a.Title, b.Title) &&
		a.Resolution == b.Resolution && strings.EqualFold(a.Group, b.Group)
}

// holdsAll: every episode of want is in have.
func holdsAll(have, want [][2]int) bool {
	set := make(map[[2]int]bool, len(have))
	for _, k := range have {
		set[k] = true
	}
	for _, k := range want {
		if !set[k] {
			return false
		}
	}
	return true
}

// suggest offers, for a magnet-only pin, the release of its family holding
// every episode the pin holds and the most more (the pin itself
// is never changed here). An offer of the same link and count is kept.
func (c *torrentScanner) suggest(ctx context.Context, t tracking.Title, eps []tracking.Episode, rs []indexer.ScoredRelease, season int, today string, am *animeseason.Map) error {
	p, ok, err := c.pins.ByTitle(ctx, t.ID)
	if err != nil || !ok || !magnetOnly(p) {
		return err
	}
	pi := parseName(p.ReleaseTitle)
	// the pin's episodes (those the title lists, when it lists any)
	listed := listedEpisodes(eps)
	var pe [][2]int
	for k := range c.pins.Episodes(ctx, t, p.Files, eps) {
		if listed == nil || listed[k] {
			pe = append(pe, k)
		}
	}
	var best *indexer.ScoredRelease
	bestN := len(pe)
	for i, r := range rs {
		ri := parseName(r.Title)
		ref := releaseRef(r)
		if ref == "" || (r.InfoHash != "" && strings.EqualFold(r.InfoHash, p.InfoHash)) || !sameFamily(pi, ri) {
			continue
		}
		// an update holds every episode of the pin and more (another
		// season of the same family is no update)
		rc := covered(t, ri, eps, season, today, am)
		if !holdsAll(rc, pe) {
			continue
		}
		n := len(rc)
		if n > bestN || (n == bestN && best != nil && r.Score > best.Score) {
			best, bestN = &rs[i], n
		}
	}
	if best == nil {
		return nil
	}
	ref := releaseRef(*best)
	if sg := p.Suggestion; sg != nil && sg.Link == ref && sg.Episodes == bestN {
		return nil
	}
	srcID := ""
	if !isMagnet(ref) {
		srcID = strconv.FormatInt(best.SourceID, 10)
	}
	return c.pins.SetSuggestion(ctx, t.ID, &Suggestion{Link: ref, SourceID: srcID, ReleaseTitle: best.Title,
		InfoHash: strings.ToLower(best.InfoHash), Episodes: bestN, Found: c.pins.now().UTC().Truncate(time.Second)})
}
