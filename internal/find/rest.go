package find

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/httpx"
	"github.com/antresol-app/antresol/addonkit"
)

// CodeUnavailable is the "code" of the 503 of a series' rest the server
// cannot tell now (TMDB or the library does not answer, or TMDB has no key):
// the web recognises it and goes on with choosing one season.
const CodeUnavailable = "unavailable"

// GET /api/series/{tmdbId}/rest (the web's x/series/{tmdbId}/rest): what of a
// series is left to download: its aired seasons with what the library has,
// what downloads and what is missing, and the quality of the rest
// (acquire.SeriesRest). Any adult profile, as the download itself.
//
//	{"seasons":[{"season":1,"aired":10,"have":6,"pending":1,"status":"partial","missing":[8,9,10]}],
//	 "quality":"1080p","qualityFrom":"library"}
//
// Errors are the usual {"error"}: 400 for a bad id, 404 for a series TMDB
// does not have, 503 with {"code": CodeUnavailable} when it cannot be told.
func (h *handlers) seriesRest(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.IDParam(w, r, "tmdbId")
	if !ok {
		return
	}
	st, err := h.SeriesRest(r.Context(), int(id))
	if err != nil {
		h.restErr(w, r, id, err)
		return
	}
	addonkit.WriteJSON(w, http.StatusOK, st)
}

// restErr writes the error of reading the state of series id's rest (the
// GET's, and the POST's that reads it as well).
func (h *handlers) restErr(w http.ResponseWriter, r *http.Request, id int64, err error) {
	if msg, ok := acquire.UserMessage(err); ok && errors.Is(err, acquire.ErrUnavailable) {
		if r.Context().Err() == nil {
			slog.Warn("find: series rest", "tmdbId", id, "err", err)
			addonkit.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": httpx.Message(r, msg, err), "code": CodeUnavailable})
		}
		return
	}
	httpx.AcquireErr(w, r, "find", "series rest", err)
}

// restRunTimeout bounds one run of a series' rest: a search of a season (or
// of an episode) takes up to a minute, a series has a few dozen of them.
const restRunTimeout = 2 * time.Hour

// maxRestSeasons is the most seasons one POST names.
const maxRestSeasons = 100

// restBody is the POST's body: the seasons («Всё недостающее»: "all";
// «Выбрать сезоны»: their numbers) and the quality to download in (one of
// 720p, 1080p, 2160p; none: the one GET tells).
type restBody struct {
	Seasons restSeasons `json:"seasons"`
	Quality string      `json:"quality"`
}

// restSeasons is the body's "seasons": "all" or a list of season numbers.
type restSeasons struct {
	all  bool
	list []int
}

func (s *restSeasons) UnmarshalJSON(b []byte) error {
	var word string
	if json.Unmarshal(b, &word) == nil {
		if word != "all" {
			return errors.New(`seasons: "all" or a list of numbers`)
		}
		s.all = true
		return nil
	}
	return json.Unmarshal(b, &s.list)
}

// ok: the seasons name something, and not too much.
func (s restSeasons) ok() bool { return s.all || (len(s.list) > 0 && len(s.list) <= maxRestSeasons) }

// restAnswer is what a POST tells: what it queued (the seasons whose releases
// the server is now searching for: they appear in the downloads as each is
// found), the seasons it left alone and why, and, when a run of the title is
// in flight already, what that run does (then nothing else was queued).
type restAnswer struct {
	acquire.RestPlan
	InFlight []acquire.RestStep `json:"inFlight"`
}

// restHandlers are the handlers of the series' rest that keep the runs in
// flight.
type restHandlers struct {
	*handlers
	runs *restRuns
}

// restRuns are the runs in flight, one per series: a download of the rest
// searches for each of its seasons and episodes in turn, which takes long,
// and what it has queued shows in the state (acquire.SeriesRest) only once
// found. Until it ends a POST of the series queues nothing.
type restRuns struct {
	mu sync.Mutex
	m  map[int]*restRun
}

// restRun is one run: ready is closed once its steps are known (it queued
// them) or it came to nothing (steps stay nil, the claim is gone).
type restRun struct {
	ready chan struct{}
	steps []acquire.RestStep
}

func newRestRuns() *restRuns { return &restRuns{m: map[int]*restRun{}} }

// claim is the series' run: a new one (mine) or the one in flight.
func (g *restRuns) claim(tmdbID int) (run *restRun, mine bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if r := g.m[tmdbID]; r != nil {
		return r, false
	}
	r := &restRun{ready: make(chan struct{})}
	g.m[tmdbID] = r
	return r, true
}

// settle tells the waiting what run does: steps, or (none) nothing, which
// frees the series.
func (g *restRuns) settle(tmdbID int, run *restRun, steps []acquire.RestStep) {
	if len(steps) == 0 {
		g.end(tmdbID, run)
	} else {
		run.steps = steps
	}
	close(run.ready)
}

// end frees the series.
func (g *restRuns) end(tmdbID int, run *restRun) {
	g.mu.Lock()
	if g.m[tmdbID] == run {
		delete(g.m, tmdbID)
	}
	g.mu.Unlock()
}

// POST /api/series/{tmdbId}/rest (the web's x/series/{tmdbId}/rest):
// «Докачать»: queues the rest of the series, {"seasons": "all" | [2, 3],
// "quality": "1080p"}. It reads the state GET tells and acquires what nothing
// holds or downloads (acquire.PlanRest): a season that lacks more than half
// of its episodes as one download, else each missing episode, in season order;
// what the library has and what runs is left alone. Each is the ordinary
// acquisition of the series (the best release by the household's
// preferences, the voice-over order, the quality asked), searched in the
// background after the answer, which comes at once:
//
//	{"queued":[{"season":2,"episodes":[8,9,10]},{"season":3}],
//	 "skipped":[{"season":1,"reason":"have"}],"inFlight":[]}
//
// skipped's reasons: have, downloading, unknown (no such season to
// download). A second POST of the series while a run is in flight queues
// nothing: {"queued":[],"skipped":[],"inFlight":[the run's queued]}; once
// it ends, the state tells what was queued is downloading, so a repeat
// queues nothing. Any adult profile, as the download itself; errors as the GET's
// (400 for a bad body or quality).
func (h *restHandlers) queue(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.IDParam(w, r, "tmdbId")
	if !ok {
		return
	}
	var in restBody
	if !httpx.Decode(w, r, &in) {
		return
	}
	if !in.Seasons.ok() {
		httpx.WriteErr(w, r, http.StatusBadRequest, "Неверный запрос")
		return
	}
	if !qualityOK(in.Quality) {
		httpx.WriteErr(w, r, http.StatusBadRequest, "Неизвестное качество")
		return
	}
	tmdbID := int(id)
	for {
		run, mine := h.runs.claim(tmdbID)
		if mine {
			h.start(w, r, tmdbID, run, in)
			return
		}
		// one run at a time: wait for its plan (a click right after another)
		select {
		case <-run.ready:
		case <-r.Context().Done():
			return
		}
		if run.steps != nil {
			addonkit.WriteJSON(w, http.StatusOK, restAnswer{
				RestPlan: acquire.RestPlan{Queue: []acquire.RestStep{}, Skipped: []acquire.RestSkip{}}, InFlight: run.steps})
			return
		}
		// that run came to nothing: look again
	}
}

// start plans the run the request claimed and hands it to the background.
func (h *restHandlers) start(w http.ResponseWriter, r *http.Request, tmdbID int, run *restRun, in restBody) {
	var steps []acquire.RestStep
	defer func() { h.runs.settle(tmdbID, run, steps) }() // nothing to run: the series is free again
	st, err := h.SeriesRest(r.Context(), tmdbID)
	if err != nil {
		h.restErr(w, r, int64(tmdbID), err)
		return
	}
	plan := acquire.PlanRest(st, in.Seasons.all, in.Seasons.list)
	ans := restAnswer{RestPlan: plan, InFlight: []acquire.RestStep{}}
	if len(plan.Queue) == 0 {
		addonkit.WriteJSON(w, http.StatusOK, ans)
		return
	}
	quality := in.Quality
	if quality == "" {
		quality = st.Quality
	}
	steps = plan.Queue
	u, mine := user(r), h.myLanguages(r)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), restRunTimeout)
	go func() {
		defer cancel()
		defer h.runs.end(tmdbID, run)
		h.run(ctx, u, mine, tmdbID, steps, quality)
	}()
	addonkit.WriteJSON(w, http.StatusOK, ans)
}

// run acquires the steps in turn; one that finds no release is logged and
// the rest go on (the next POST wants it again).
func (h *restHandlers) run(ctx context.Context, u addonkit.User, mine []string, tmdbID int, steps []acquire.RestStep, quality string) {
	for _, s := range steps {
		for _, req := range s.Requests(tmdbID, quality) {
			if ctx.Err() != nil {
				return
			}
			if _, err := h.acquireAs(ctx, u, mine, req); err != nil {
				slog.Warn("find: series rest", "tmdbId", tmdbID, "season", req.Season, "episode", req.Episode, "err", err)
			}
		}
	}
}
