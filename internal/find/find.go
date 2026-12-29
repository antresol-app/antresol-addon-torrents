// Package find is «Найти и добавить» for adult profiles: the title
// search, its releases (NDJSON as the sources answer), the add, a title's
// download progress and its cancel, «На сервер» of a stream, and two
// admin routes (a release's files, the seeding figures) that main mounts
// under /api/admin/. Shapes as the core served them before the move.
package find

import (
	"context"
	"net/http"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/choice"
	"github.com/antresol-app/antresol-addon-torrents/internal/httpx"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol-addon-torrents/internal/rating"
	"github.com/antresol-app/antresol/addonkit"
)

// Acquire is what the routes use of acquire.Service (Service adapts it).
type Acquire interface {
	Discover(ctx context.Context, q string) ([]acquire.Candidate, error)
	DiscoverMedia(ctx context.Context, kind, q string) ([]acquire.Candidate, error)
	// Releases calls progress (when set) as the sources answer.
	Releases(ctx context.Context, req acquire.ReleaseRequest, progress func(indexer.Progress)) (indexer.SearchResponse, error)
	Acquire(ctx context.Context, req acquire.AcquireRequest) (acquire.AcquireResult, error)
	TitleProgress(ctx context.Context, kind string, tmdbID, season int) (acquire.TitleProgress, bool)
	TitlesProgress(ctx context.Context, keys []acquire.TitleKey) map[acquire.TitleKey]acquire.TitleProgress
	EpisodesProgress(ctx context.Context, tmdbID int) []acquire.EpisodeProgress
	CancelTitle(ctx context.Context, kind string, tmdbID, season int, keep string) (int, error)
	Promote(ctx context.Context, ih string, force bool) (string, error)
	WatchTitle(ctx context.Context, ih, file string) (kind string, tmdbID, season, episode int, ok bool)
	ReleaseFiles(ctx context.Context, req acquire.ReleaseFilesRequest) (acquire.ReleaseFiles, error)
	Torrents() []acquire.TorrentView
}

// Service is Acquire over the addon's acquire.Service.
type Service struct{ *acquire.Service }

// An anime with seasons of its own has each release tagged with the TMDB
// episodes it holds (acquire.Service.AnimeTagger), in every answer.
func (s Service) Releases(ctx context.Context, req acquire.ReleaseRequest, progress func(indexer.Progress)) (indexer.SearchResponse, error) {
	tag := s.AnimeTagger(ctx, req)
	if progress != nil {
		if tag != nil {
			send := progress
			progress = func(p indexer.Progress) {
				tag(&p.SearchResponse)
				send(p)
			}
		}
		ctx = indexer.WithProgress(ctx, progress)
	}
	resp, err := s.Service.Releases(ctx, req)
	if err == nil && tag != nil {
		tag(&resp)
	}
	return resp, err
}

// Deps are what the routes need.
type Deps struct {
	Acquire Acquire
	// Prepared are the next episodes made ready (nil: none are).
	Prepared *Prepared
	// Languages is the profile's «Языки» (coreadapt.Profiles): the
	// subtitles a release lists are cut to them. nil or empty: the
	// profile's interface language alone.
	Languages func(ctx context.Context, userID int64) []string
	// Approve (optional): after an admin's download, the kids' requests of
	// it are approved (Client.ApproveRequests); a failure is logged.
	Approve func(ctx context.Context, a addonkit.ApproveRequest) (int, error)
	// Added (optional): a download was added (the holds go out at once).
	Added func()
	// AnimeSeasons (optional) lists an anime's own seasons
	// (acquire.Service.AnimeSeasons); without it the route answers none.
	AnimeSeasons func(ctx context.Context, tmdbID int) []acquire.AnimeSeason
	// SeriesRest (optional) is the state of a series' rest (acquire.Service's
	// SeriesRest with the pins' and follows' extras); without it the route
	// is not served.
	SeriesRest func(ctx context.Context, tmdbID int) (acquire.SeriesRest, error)
	// RestPause (optional) is the least time between the starts of two
	// acquisitions of the series' rest (each asks a tracker for its release),
	// across titles: 0 = 2 s, negative = none (tests).
	RestPause time.Duration
	// Choices (optional) keeps the releases chosen to watch a title by: a
	// stream of a release chosen by hand is kept as the household's
	// default and the profile's own choice, and a stream asked for without
	// a release plays the profile's own choice, else the default, when it
	// holds the episode (choices.go). nil: the server picks every time.
	Choices *choice.Store
	// ReleaseEpisodes (optional) are the episodes a series' torrent holds
	// (acquire.Service.ReleaseEpisodes), kept with a choice; without it a
	// series' choice holds none and is never used.
	ReleaseEpisodes func(ctx context.Context, tmdbID, defaultSeason int, ih string) [][2]int
	// ReleaseName (optional) is torrent ih's own name
	// (acquire.Service.ReleaseName), kept with a choice made without the
	// source's title (the web page, an own .torrent file) so a Dolby Vision
	// only release is known as one.
	ReleaseName func(ih string) string
	// Rating hides the movies and series above a profile's rating limit.
	Rating *rating.Gate
}

// Register adds the adults' routes to mux (the /api/ routes served once
// the addon is ready).
func Register(mux *http.ServeMux, d Deps) {
	h := &handlers{d}
	mux.Handle("GET /api/discover", httpx.Adults(http.HandlerFunc(h.discover)))
	mux.Handle("GET /api/releases", httpx.Adults(http.HandlerFunc(h.releases)))
	mux.Handle("GET /api/series/{tmdbId}/downloading", httpx.Adults(http.HandlerFunc(h.episodesProgress)))
	mux.Handle("GET /api/series/{tmdbId}/anime-seasons", httpx.Adults(http.HandlerFunc(h.animeSeasons)))
	mux.Handle("POST /api/acquire", httpx.Adults(http.HandlerFunc(h.acquire)))
	mux.Handle("GET /api/acquire/progress", httpx.Adults(http.HandlerFunc(h.titleProgress)))
	mux.Handle("GET /api/acquire/progress/batch", httpx.Adults(http.HandlerFunc(h.titlesProgress)))
	mux.Handle("POST /api/acquire/cancel", httpx.Adults(http.HandlerFunc(h.cancelTitle)))
	mux.Handle("POST /api/torrents/{ih}/promote", httpx.Adults(http.HandlerFunc(h.promote)))
	if d.SeriesRest != nil {
		mux.Handle("GET /api/series/{tmdbId}/rest", httpx.Adults(http.HandlerFunc(h.seriesRest)))
		rest := &restHandlers{handlers: h, runs: newRestRuns(d.restGap())}
		mux.Handle("POST /api/series/{tmdbId}/rest", httpx.Adults(http.HandlerFunc(rest.queue)))
	}
}

// Admin is the admin routes' handlers, for admin.Deps (main mounts every
// /api/admin/ path there, behind RequireAdmin): POST
// /api/admin/acquire/files and GET /api/admin/stats.
func Admin(d Deps) (files, stats http.Handler) {
	h := &handlers{d}
	return http.HandlerFunc(h.releaseFiles), http.HandlerFunc(h.stats)
}

type handlers struct{ Deps }

// user is the request's profile (adults let only those through).
func user(r *http.Request) addonkit.User {
	if u, ok := addonkit.UserFrom(r); ok {
		return *u
	}
	return addonkit.User{}
}

// titleVisible: the request's profile may reach the title by its rating
// limit; false: the answer is written. Music and books have no TMDB rating
// and pass.
func (h *handlers) titleVisible(w http.ResponseWriter, r *http.Request, kind string, tmdbID int) bool {
	if kind != acquire.KindMovie && kind != acquire.KindSeries {
		return true
	}
	return httpx.TitleVisible(w, r, h.Rating, kind, tmdbID)
}

// visibleTitles is cs without the movies and series u may not see.
func (h *handlers) visibleTitles(ctx context.Context, u addonkit.User, cs []acquire.Candidate) []acquire.Candidate {
	return rating.Filter(ctx, h.Rating, u, cs, func(c acquire.Candidate) (string, int) { return c.Kind, c.TMDBID })
}

// myLanguages is the profile's «Языки», its interface language when
// the core gives none.
func (h *handlers) myLanguages(r *http.Request) []string {
	u := user(r)
	if h.Languages != nil {
		if l := h.Languages(r.Context(), u.ID); len(l) > 0 {
			return l
		}
	}
	if u.Lang != "" {
		return []string{u.Lang}
	}
	return nil
}
