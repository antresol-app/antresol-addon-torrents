package acquire

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/library"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/tmdb"
)

// The rest of a series: «Скачать всё недостающее» and «Выбрать сезоны» of a
// series' download sheet. SeriesRest says, for each season that has aired,
// what the library has, what already downloads and what is left, and the
// quality the rest is downloaded in (the quality of what the library
// has). The gaps are follow's (SeasonGaps) and the downloads are what
// follow counts as had (CoverOf over Pending), so a queue started from
// here does not queue what a follow's download holds, nor the reverse. A
// follow imported from another service may count more as had
// (follow.importedHave): what it leaves out, this may still queue.

// A season's status.
const (
	RestHave        = "have"        // every aired episode is in the library
	RestPartial     = "partial"     // some are in the library or download, some are left
	RestNone        = "none"        // none is in the library or downloads
	RestDownloading = "downloading" // the rest all downloads (a queued download or the pinned release)
)

// Where the quality of the rest comes from (SeriesRest.QualityFrom).
const (
	QualityFromLibrary = "library" // what most of the library's files of the title are
	QualityFromPinned  = "pinned"  // the title's pinned release
	QualityFromFollow  = "follow"  // the title's follow
	QualityFromDefault = "default" // nothing tells
)

// DefaultQuality is the rest's quality when the library, the pin and the
// follow say none.
const DefaultQuality = "1080p"

// msgLibraryDown: the library did not answer (nothing is told of what it
// has: every season would look missing).
const msgLibraryDown = "Медиатека сейчас недоступна. Попробуйте позже"

// RestSeason is one aired season of a series. Aired = Have + Pending +
// len(Missing).
type RestSeason struct {
	Season int `json:"season"`
	// Aired: episodes that have aired by today; Have: of them in the
	// library; Pending: of them not in the library that a queued download
	// or the pinned release holds.
	Aired   int `json:"aired"`
	Have    int `json:"have"`
	Pending int `json:"pending"`
	// Status: RestHave, RestPartial, RestNone or RestDownloading.
	Status string `json:"status"`
	// Missing: the aired episodes nothing holds or downloads, ascending
	// ([] when none): what a download of the rest would queue.
	Missing []int `json:"missing"`
	// Pack: the rest of the season goes as one season download (IsPack),
	// else episode by episode; what the POST queues for it.
	Pack bool `json:"pack"`

	// Total: the episodes TMDB lists in the season, aired or not;
	// Complete: all of them have aired. Not sent.
	Total    int  `json:"-"`
	Complete bool `json:"-"`
}

// IsPack: the rest of the season is one download (a season pack) and not
// episode by episode: the season has fully aired and lacks more than
// half of its episodes, follow's rule (SeasonGap.Pack).
func (s RestSeason) IsPack() bool {
	return SeasonGap{Total: s.Total, Complete: s.Complete, Missing: s.Missing}.Pack()
}

// SeriesRest is the state of a series' rest: its aired seasons in order
// (none: an empty list), and the quality to download the rest in (one of
// 720p, 1080p, 2160p) with where it came from (QualityFrom…).
type SeriesRest struct {
	Seasons     []RestSeason `json:"seasons"`
	Quality     string       `json:"quality"`
	QualityFrom string       `json:"qualityFrom"`
}

// Why a season is left alone by the download of the rest (RestSkip.Reason).
const (
	RestSkipHave        = RestHave        // the library has all of it
	RestSkipDownloading = RestDownloading // all that is left downloads
	RestSkipUnknown     = "unknown"       // not a season of the rest (the specials, none has aired, none such)
)

// RestStep is what one season's share of a download of the rest is:
// the whole season as one download (no Episodes), or the listed episodes
// one by one.
type RestStep struct {
	Season   int   `json:"season"`
	Episodes []int `json:"episodes,omitempty"`
}

// RestSkip is a season a download of the rest leaves alone, and why.
type RestSkip struct {
	Season int    `json:"season"`
	Reason string `json:"reason"`
}

// RestPlan is what a download of the rest queues, in season order, and
// what it leaves alone (both lists, never null).
type RestPlan struct {
	Queue   []RestStep `json:"queued"`
	Skipped []RestSkip `json:"skipped"`
}

// PlanRest plans the download of st's rest: all of its seasons, or the
// seasons asked for (once each, in season order). A season is queued by what
// nothing holds or downloads (its Missing): as one season when it is a pack
// (RestSeason.IsPack, follow's rule), else episode by episode; one with nothing
// missing is skipped (RestSkipHave, RestSkipDownloading), as is a number that
// is no season of st (RestSkipUnknown, only when asked for by number).
func PlanRest(st SeriesRest, all bool, seasons []int) RestPlan {
	by := make(map[int]RestSeason, len(st.Seasons))
	for _, s := range st.Seasons {
		by[s.Season] = s
	}
	want := slices.Clone(seasons)
	if all {
		want = want[:0]
		for _, s := range st.Seasons {
			want = append(want, s.Season)
		}
	}
	sort.Ints(want)
	want = slices.Compact(want)
	p := RestPlan{Queue: []RestStep{}, Skipped: []RestSkip{}}
	for _, n := range want {
		s, ok := by[n]
		switch {
		case !ok:
			p.Skipped = append(p.Skipped, RestSkip{Season: n, Reason: RestSkipUnknown})
		case len(s.Missing) == 0 && s.Pending > 0:
			p.Skipped = append(p.Skipped, RestSkip{Season: n, Reason: RestSkipDownloading})
		case len(s.Missing) == 0:
			p.Skipped = append(p.Skipped, RestSkip{Season: n, Reason: RestSkipHave})
		case s.IsPack():
			p.Queue = append(p.Queue, RestStep{Season: n})
		default:
			p.Queue = append(p.Queue, RestStep{Season: n, Episodes: slices.Clone(s.Missing)})
		}
	}
	return p
}

// Limit cuts the plan to n downloads (a season is one, an episode is one),
// in order, and says how many it left for a later POST (a run searches
// release after release, follow's check starts at most maxPerCheck: the
// rest comes on the next). The season a cut falls in keeps its first
// episodes. p itself is not changed.
func (p RestPlan) Limit(n int) (RestPlan, int) {
	out := RestPlan{Queue: []RestStep{}, Skipped: p.Skipped}
	left, later := max(n, 0), 0
	for _, s := range p.Queue {
		need := max(len(s.Episodes), 1)
		switch {
		case left >= need:
			out.Queue = append(out.Queue, s)
			left -= need
		case len(s.Episodes) > 0 && left > 0:
			out.Queue = append(out.Queue, RestStep{Season: s.Season, Episodes: slices.Clone(s.Episodes[:left])})
			later += need - left
			left = 0
		default:
			later += need
		}
	}
	return out, later
}

// Requests are the acquisitions of the step for the series tmdbID: the
// ordinary download of a season, or of an episode, in the quality asked (as
// the quality and as the resolution the pick ranks by), searched in the
// background (one acquisition runs the pick, the voice-over order, the
// household's release preferences and the title's lock as any other). The
// caller adds the profile.
func (s RestStep) Requests(tmdbID int, quality string) []AcquireRequest {
	one := func(episode int) AcquireRequest {
		return AcquireRequest{TMDBID: tmdbID, Kind: KindSeries, Season: s.Season, Episode: episode, Mode: ModeDownload,
			Quality: quality, Resolution: quality, Background: true, OnlyMissing: true}
	}
	if len(s.Episodes) == 0 {
		return []AcquireRequest{one(0)}
	}
	out := make([]AcquireRequest, 0, len(s.Episodes))
	for _, e := range s.Episodes {
		out = append(out, one(e))
	}
	return out
}

// RestExtras are what the household's other services tell of a series (each
// optional: an unset one, or one that fails, tells nothing; a failure is
// logged).
type RestExtras struct {
	// Covered: the episodes the title's pinned release holds
	// (pinned.Service.Covered).
	Covered func(ctx context.Context, tmdbID int64) (map[[2]int]bool, error)
	// PinQuality: the quality of the title's pinned release, "" for none
	// (pinned.Service.Quality).
	PinQuality func(ctx context.Context, tmdbID int64) (string, error)
	// FollowQuality: the quality the title's follow prefers, "" for none
	// (follow.Service.Resolution).
	FollowQuality func(ctx context.Context, tmdbID int64) (string, error)
	// Now is today (nil: the clock).
	Now func() time.Time
}

// SeriesRest reads the state of the series tmdbID's rest. Only the seasons
// with an aired episode are listed; the specials (season 0) never. Errors:
// ErrInvalid (no such id), ErrNotFound (TMDB has no such series),
// ErrUnavailable (TMDB or the library does not answer, or there is no TMDB
// key); the person gets the message.
func (s *Service) SeriesRest(ctx context.Context, tmdbID int, x RestExtras) (SeriesRest, error) {
	if err := ctx.Err(); err != nil {
		return SeriesRest{}, err
	}
	d, err := s.title(ctx, KindSeries, tmdbID)
	if err != nil {
		return SeriesRest{}, err
	}
	seasons, err := s.restSeasons(ctx, tmdbID, d.Seasons)
	if err != nil {
		return SeriesRest{}, err
	}
	have, err := s.restHave(ctx, tmdbID)
	if err != nil {
		return SeriesRest{}, err
	}
	pending, err := s.Pending(ctx)
	if err != nil {
		return SeriesRest{}, err
	}
	cover := CoverOf(pending, tmdbID)
	covered := maps.Clone(cover.Episodes)
	if x.Covered != nil {
		pinned, err := x.Covered(ctx, int64(tmdbID))
		if err != nil {
			if ctx.Err() != nil {
				return SeriesRest{}, ctx.Err()
			}
			s.log.Warn("acquire: rest: the pinned release's episodes", "tmdb", tmdbID, "err", err)
		}
		maps.Copy(covered, pinned)
	}
	for _, sd := range seasons {
		if cover.Whole || cover.Packs[sd.Number] {
			for _, e := range sd.Episodes {
				covered[[2]int{sd.Number, e.Number}] = true
			}
		}
	}
	now := time.Now()
	if x.Now != nil {
		now = x.Now()
	}
	out := SeriesRest{Seasons: []RestSeason{}}
	for _, g := range SeasonGaps(seasons, have, now, covered) {
		if g.Aired == 0 {
			continue
		}
		rs := RestSeason{Season: g.Season, Aired: g.Aired, Have: g.Held, Pending: g.Covered, Missing: g.Missing, Total: g.Total, Complete: g.Complete}
		if rs.Missing == nil {
			rs.Missing = []int{}
		}
		rs.Pack = rs.IsPack()
		switch {
		case len(g.Missing) == 0 && g.Covered == 0:
			rs.Status = RestHave
		case len(g.Missing) == 0:
			rs.Status = RestDownloading
		case g.Held+g.Covered == 0:
			rs.Status = RestNone
		default:
			rs.Status = RestPartial
		}
		out.Seasons = append(out.Seasons, rs)
	}
	out.Quality, out.QualityFrom = s.restQuality(ctx, tmdbID, x)
	return out, nil
}

// restSeasons reads TMDB's page of every regular season that has episodes
// (their air dates tell what has aired), in season order, all at once (the
// client keeps to its own limit of requests). A season TMDB has no page
// for is left out; any other failure is ErrUnavailable.
func (s *Service) restSeasons(ctx context.Context, tmdbID int, counts []tmdb.SeasonCount) ([]tmdb.SeasonDetails, error) {
	var want []tmdb.SeasonCount
	for _, sc := range counts {
		if sc.Number > 0 && sc.Episodes > 0 {
			want = append(want, sc)
		}
	}
	sort.Slice(want, func(i, j int) bool { return want[i].Number < want[j].Number })
	got := make([]tmdb.SeasonDetails, len(want))
	errs := make([]error, len(want))
	var wg sync.WaitGroup
	for i, sc := range want {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], errs[i] = s.seasonPage(ctx, tmdbID, sc.Number)
		}()
	}
	wg.Wait()
	out := make([]tmdb.SeasonDetails, 0, len(want))
	for i, sc := range want {
		switch err := errs[i]; {
		case err == nil:
			if got[i].Number == 0 {
				got[i].Number = sc.Number
			}
			out = append(out, got[i])
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case errors.Is(err, tmdb.ErrNotFound):
			// no page (yet): nothing is known of its episodes
		default:
			return nil, wrapErr(ErrUnavailable, "TMDB сейчас недоступен. Попробуйте позже", err)
		}
	}
	return out, nil
}

// restHave is the episodes the library has; ErrUnavailable when it does not
// say (a season would look missing, and be downloaded again).
func (s *Service) restHave(ctx context.Context, tmdbID int) (map[[2]int]bool, error) {
	if s.o.Library == nil {
		return nil, nil
	}
	have, err := s.o.Library.HaveEpisodes(ctx, int64(tmdbID))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, wrapErr(ErrUnavailable, msgLibraryDown, err)
	}
	return have, nil
}

// restQuality is the quality the rest is downloaded in: what most of the
// title's library files are, else its pinned release's, else its follow's,
// else DefaultQuality. A source that fails is passed over (logged).
func (s *Service) restQuality(ctx context.Context, tmdbID int, x RestExtras) (quality, from string) {
	if q, err := s.libraryQuality(ctx, tmdbID); err != nil {
		if ctx.Err() == nil {
			s.log.Warn("acquire: rest: library quality", "tmdb", tmdbID, "err", err)
		}
	} else if q != "" {
		return q, QualityFromLibrary
	}
	for _, src := range []struct {
		get  func(ctx context.Context, tmdbID int64) (string, error)
		from string
	}{{x.PinQuality, QualityFromPinned}, {x.FollowQuality, QualityFromFollow}} {
		if src.get == nil {
			continue
		}
		q, err := src.get(ctx, int64(tmdbID))
		if err != nil {
			if ctx.Err() == nil {
				s.log.Warn("acquire: rest: quality", "tmdb", tmdbID, "from", src.from, "err", err)
			}
			continue
		}
		if q = qualityOf(q); q != "" {
			return q, src.from
		}
	}
	return DefaultQuality, QualityFromDefault
}

// libraryQuality is the quality most of the series' library files have (a
// tie: the higher); "" when the library has no such series or none of its
// files is probed.
func (s *Service) libraryQuality(ctx context.Context, tmdbID int) (string, error) {
	if s.o.Library == nil {
		return "", nil
	}
	it, err := s.o.Library.ItemByTMDB(ctx, KindSeries, int64(tmdbID))
	if errors.Is(err, library.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	files, err := s.o.Library.ItemFiles(ctx, it.ID)
	if errors.Is(err, library.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	count := map[string]int{}
	for _, f := range files {
		if r := fileQuality(f.ProbeJSON); r != "" {
			count[r]++
		}
	}
	best, n := "", 0
	for _, r := range []string{"2160p", "1080p", "720p"} {
		if count[r] > n {
			best, n = r, count[r]
		}
	}
	return best, nil
}

// fileQuality is the quality of a library file by the picture its probe
// says; "" for a file with none.
func fileQuality(probe string) string {
	if probe == "" {
		return ""
	}
	var p struct{ Video *struct{ Width, Height int } }
	if json.Unmarshal([]byte(probe), &p) != nil || p.Video == nil || (p.Video.Width <= 0 && p.Video.Height <= 0) {
		return ""
	}
	return qualityOfPicture(p.Video.Width, p.Video.Height)
}

// qualityOfPicture is the download quality (720p, 1080p or 2160p, the ones
// offered) nearest a picture of w×h. A wide film is cut from the width:
// 1920×800 is 1080p. Anything under 720p is 720p.
func qualityOfPicture(w, h int) string {
	switch {
	case w >= 3200 || h >= 1800:
		return "2160p"
	case w >= 1800 || h >= 900:
		return "1080p"
	}
	return "720p"
}

// qualityOf is a release's quality label ("1080p", "576p"; a pinned
// release's) as one of the qualities offered; "" for none.
func qualityOf(label string) string {
	n, err := strconv.Atoi(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(label)), "p"))
	if err != nil || n <= 0 {
		return ""
	}
	return qualityOfPicture(0, n)
}
