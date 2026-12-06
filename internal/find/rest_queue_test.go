package find

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol/addonkit"
)

// POST /api/series/{tmdbId}/rest (the web's x/series/{tmdbId}/rest): queues
// what of a series is left to download.

// restSim is Anna and Boris' show (TMDB 42) with the downloads queued so far:
// S1 of 10 episodes (1–6 in the library), S2 of 8 (none), S3 of 6 of which 4
// have aired (1 in the library), S4 of 5 (all in the library). It is the
// service's Acquire, and tells the state (acquire.SeriesRest) as the real one
// does: what was acquired is downloading.
type restSim struct {
	*fakeAcq
	mu      sync.Mutex
	started chan struct{} // closed by the first Acquire that is let in
	// block holds every Acquire until closed (nil: none is held)
	block chan struct{}
	// failSeason: an Acquire of this season fails
	failSeason int
	// state: SeriesRest is held until stateGate is closed (nil: it is not),
	// and fails with stateErr
	stateGate chan struct{}
	stateErr  error
	// failAll: every Acquire fails with it
	failAll error
	// pause: Deps.RestPause (newRestSim: none)
	pause time.Duration
	// seen
	asked    int
	reqs     []acquire.AcquireRequest
	ctxErrs  []error
	deadline []bool
	reusing  []bool
	times    []time.Time
	covered  map[[2]int]bool // [season, episode]; episode 0: the season
	startOne sync.Once
}

func newRestSim() *restSim {
	return &restSim{fakeAcq: &fakeAcq{}, started: make(chan struct{}), covered: map[[2]int]bool{}, pause: -1}
}

func (s *restSim) Acquire(ctx context.Context, req acquire.AcquireRequest) (acquire.AcquireResult, error) {
	s.startOne.Do(func() { close(s.started) })
	if s.block != nil {
		<-s.block
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, req)
	s.ctxErrs = append(s.ctxErrs, ctx.Err())
	_, d := ctx.Deadline()
	s.deadline = append(s.deadline, d)
	s.reusing = append(s.reusing, indexer.Reusing(ctx))
	s.times = append(s.times, time.Now())
	if s.failAll != nil {
		return acquire.AcquireResult{}, s.failAll
	}
	if req.Season == s.failSeason {
		return acquire.AcquireResult{}, errors.New("no release")
	}
	s.covered[[2]int{req.Season, req.Episode}] = true
	return acquire.AcquireResult{InfoHash: "abc"}, nil
}

func (s *restSim) acquired() []acquire.AcquireRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]acquire.AcquireRequest(nil), s.reqs...)
}

func (s *restSim) state(ctx context.Context, tmdbID int) (acquire.SeriesRest, error) {
	if s.stateGate != nil {
		<-s.stateGate
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked++
	if s.stateErr != nil {
		return acquire.SeriesRest{}, s.stateErr
	}
	show := []struct{ n, total, aired, held int }{{1, 10, 10, 6}, {2, 8, 8, 0}, {3, 6, 4, 1}, {4, 5, 5, 5}}
	st := acquire.SeriesRest{Seasons: []acquire.RestSeason{}, Quality: "1080p", QualityFrom: acquire.QualityFromLibrary}
	for _, x := range show {
		rs := acquire.RestSeason{Season: x.n, Aired: x.aired, Total: x.total, Complete: x.aired == x.total, Missing: []int{}}
		for e := 1; e <= x.aired; e++ {
			switch {
			case e <= x.held:
				rs.Have++
			case s.covered[[2]int{x.n, 0}] || s.covered[[2]int{x.n, e}]:
				rs.Pending++
			default:
				rs.Missing = append(rs.Missing, e)
			}
		}
		switch {
		case len(rs.Missing) == 0 && rs.Pending == 0:
			rs.Status = acquire.RestHave
		case len(rs.Missing) == 0:
			rs.Status = acquire.RestDownloading
		case rs.Have+rs.Pending == 0:
			rs.Status = acquire.RestNone
		default:
			rs.Status = acquire.RestPartial
		}
		st.Seasons = append(st.Seasons, rs)
	}
	return st, nil
}

func (s *restSim) api() http.Handler {
	mux := http.NewServeMux()
	Register(mux, Deps{Acquire: s, SeriesRest: s.state, RestPause: s.pause,
		Languages: func(_ context.Context, id int64) []string { return []string{"ru", "en"} }})
	return mux
}

// postRest is a POST of the show's rest as user u.
func postRest(api http.Handler, u, body string) *httptest.ResponseRecorder {
	return do(api, "POST", "/api/series/42/rest", u, body)
}

// firstRun is what a POST for «all» queues over the show restSim tells.
const (
	firstQueued = `[{"season":1,"episodes":[7,8,9,10]},{"season":2},{"season":3,"episodes":[2,3,4]}]`
	firstSkip   = `[{"season":4,"reason":"have"}]`
)

// await waits for cond (the background run) for up to five seconds.
func await(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out: %s", what)
}

// restIdle: no run of the title is in flight (a POST would not be answered
// with one). It asks for the season the library has, which queues nothing.
func restIdle(api http.Handler) bool {
	w := postRest(api, adultU, `{"seasons":[4],"quality":"1080p"}`)
	var a struct{ InFlight []acquire.RestStep }
	return w.Code == 200 && json.Unmarshal(w.Body.Bytes(), &a) == nil && len(a.InFlight) == 0
}

func keyOf(r acquire.AcquireRequest) string { return fmt.Sprintf("S%dE%d", r.Season, r.Episode) }

func TestSeriesRestQueue_QueuesTheRest(t *testing.T) {
	sim := newRestSim()
	api := sim.api()
	w := postRest(api, adultU, `{"seasons":"all","quality":"720p"}`)
	want := `{"queued":` + firstQueued + `,"skipped":` + firstSkip + `,"inFlight":[],"later":0}`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%d %s\nwant %s", w.Code, w.Body, want)
	}
	await(t, "the run", func() bool { return len(sim.acquired()) == 8 })
	// season order; a season as one download, the others by episode; the
	// profile's own acquisitions in the quality asked
	var got []string
	for _, r := range sim.acquired() {
		got = append(got, keyOf(r))
		if r.TMDBID != 42 || r.Kind != acquire.KindSeries || r.Mode != acquire.ModeDownload || !r.Background ||
			r.Quality != "720p" || r.Resolution != "720p" || r.UserID != 5 || strings.Join(r.Langs, ",") != "ru,en" || r.ReleaseLink != "" {
			t.Errorf("request: %+v", r)
		}
	}
	if g, w := strings.Join(got, " "), "S1E7 S1E8 S1E9 S1E10 S2E0 S3E2 S3E3 S3E4"; g != w {
		t.Fatalf("acquired %s want %s", g, w)
	}
	// an admin the same; a kid and nobody are refused and queue nothing
	for _, u := range []string{kidU, ""} {
		if w := postRest(api, u, `{"seasons":"all"}`); w.Code != 403 {
			t.Errorf("as %q: %d %s", u, w.Code, w.Body)
		}
	}
	if len(sim.acquired()) != 8 {
		t.Fatalf("a refused POST queued: %d", len(sim.acquired()))
	}
}

// «Всё недостающее» is "all"; «Выбрать сезоны» is the list.
func TestSeriesRestQueue_AllOrChosenSeasons(t *testing.T) {
	sim := newRestSim()
	api := sim.api()
	w := postRest(api, adultU, `{"seasons":[3,2,2,4,9],"quality":"1080p"}`)
	want := `{"queued":[{"season":2},{"season":3,"episodes":[2,3,4]}],"skipped":[{"season":4,"reason":"have"},{"season":9,"reason":"unknown"}],"inFlight":[],"later":0}`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%d %s\nwant %s", w.Code, w.Body, want)
	}
	await(t, "the run", func() bool { return len(sim.acquired()) == 4 })
	for _, r := range sim.acquired() {
		if r.Season == 1 || r.Season == 4 {
			t.Errorf("a season that was not chosen: %+v", r)
		}
	}
	await(t, "the end of the run", func() bool { return restIdle(api) })
	// the one season of the rest that was not chosen is still there
	w = postRest(api, adultU, `{"seasons":[1],"quality":"1080p"}`)
	if !strings.Contains(w.Body.String(), `"queued":[{"season":1,"episodes":[7,8,9,10]}]`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// The quality of the body goes through as the acquisition's quality and
// resolution; none: the quality the state tells (the one of the library).
func TestSeriesRestQueue_Quality(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`{"seasons":[2],"quality":"2160p"}`, "2160p"},
		{`{"seasons":[2],"quality":"720p"}`, "720p"},
		{`{"seasons":[2]}`, "1080p"},
		{`{"seasons":[2],"quality":""}`, "1080p"},
	} {
		sim := newRestSim()
		if w := postRest(sim.api(), adultU, c.body); w.Code != 200 {
			t.Fatalf("%s: %d %s", c.body, w.Code, w.Body)
		}
		await(t, "the run", func() bool { return len(sim.acquired()) == 1 })
		if r := sim.acquired()[0]; r.Quality != c.want || r.Resolution != c.want {
			t.Errorf("%s: quality %q resolution %q, want %q", c.body, r.Quality, r.Resolution, c.want)
		}
	}
}

func TestSeriesRestQueue_BadRequests(t *testing.T) {
	sim := newRestSim()
	api := sim.api()
	for _, body := range []string{
		``, `{`, `[]`, `{}`, `{"seasons":null}`, `{"seasons":[]}`, `{"seasons":"some"}`, `{"seasons":1}`, `{"seasons":["1"]}`, `{"seasons":[1.5]}`,
		`{"seasons":"all","quality":"4k"}`, `{"seasons":"all","quality":1080}`,
		`{"seasons":[` + strings.TrimSuffix(strings.Repeat("1,", 101), ",") + `]}`,
	} {
		if w := postRest(api, adultU, body); w.Code != 400 {
			t.Errorf("%q: %d %s", body, w.Code, w.Body)
		}
	}
	for _, id := range []string{"0", "-3", "x"} {
		if w := do(api, "POST", "/api/series/"+id+"/rest", adultU, `{"seasons":"all"}`); w.Code != 400 {
			t.Errorf("id %s: %d", id, w.Code)
		}
	}
	if sim.asked != 0 || len(sim.acquired()) != 0 {
		t.Fatalf("a bad request reached the service: %d, %d", sim.asked, len(sim.acquired()))
	}
}

// A second identical POST queues nothing: what the first queued is
// downloading, and told as such.
func TestSeriesRestQueue_SecondPostQueuesNothing(t *testing.T) {
	sim := newRestSim()
	api := sim.api()
	postRest(api, adultU, `{"seasons":"all","quality":"1080p"}`)
	await(t, "the run", func() bool { return len(sim.acquired()) == 8 })
	await(t, "the end of the run", func() bool { return restIdle(api) })
	w := postRest(api, adultU, `{"seasons":"all","quality":"1080p"}`)
	want := `{"queued":[],"skipped":[{"season":1,"reason":"downloading"},{"season":2,"reason":"downloading"},` +
		`{"season":3,"reason":"downloading"},{"season":4,"reason":"have"}],"inFlight":[],"later":0}`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%d %s\nwant %s", w.Code, w.Body, want)
	}
	if n := len(sim.acquired()); n != 8 {
		t.Fatalf("%d acquisitions", n)
	}
}

// A POST while the first is still searching queues nothing new and answers
// with what is in flight, whichever seasons it asks for; once the run is
// over a POST is judged by the state again.
func TestSeriesRestQueue_DuringARunQueuesNothing(t *testing.T) {
	sim := newRestSim()
	sim.block = make(chan struct{})
	api := sim.api()
	if w := postRest(api, adultU, `{"seasons":"all","quality":"1080p"}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	<-sim.started // the first search is on its way
	inflight := `{"queued":[],"skipped":[],"inFlight":` + firstQueued + `,"later":0}`
	for _, body := range []string{`{"seasons":"all","quality":"1080p"}`, `{"seasons":[2],"quality":"2160p"}`, `{"seasons":[1,3]}`} {
		if w := postRest(api, adminU, body); w.Code != 200 || strings.TrimSpace(w.Body.String()) != inflight {
			t.Fatalf("%s: %d %s\nwant %s", body, w.Code, w.Body, inflight)
		}
	}
	close(sim.block)
	await(t, "the run", func() bool { return len(sim.acquired()) == 8 })
	await(t, "the end of the run", func() bool { return restIdle(api) })
	seen := map[string]bool{}
	for _, r := range sim.acquired() {
		if seen[keyOf(r)] {
			t.Errorf("%s acquired twice", keyOf(r))
		}
		seen[keyOf(r)] = true
	}
	if len(seen) != 8 {
		t.Fatalf("acquired %v", seen)
	}
}

// Two quick clicks (the second arrives while the first still reads the
// state): one run, and both are answered; none queues an episode twice.
func TestSeriesRestQueue_QuickClicks(t *testing.T) {
	sim := newRestSim()
	sim.stateGate = make(chan struct{})
	sim.block = make(chan struct{})
	api := sim.api()
	const n = 6
	var wg sync.WaitGroup
	answers := make([]string, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := postRest(api, adultU, `{"seasons":"all","quality":"1080p"}`)
			answers[i] = fmt.Sprintf("%d %s", w.Code, strings.TrimSpace(w.Body.String()))
		}()
	}
	time.Sleep(40 * time.Millisecond) // the others are waiting for the first's plan
	close(sim.stateGate)
	wg.Wait()
	first := `200 {"queued":` + firstQueued + `,"skipped":` + firstSkip + `,"inFlight":[],"later":0}`
	inflight := `200 {"queued":[],"skipped":[],"inFlight":` + firstQueued + `,"later":0}`
	var firsts, others int
	for _, a := range answers {
		switch a {
		case first:
			firsts++
		case inflight:
			others++
		default:
			t.Errorf("answer %s", a)
		}
	}
	if firsts != 1 || others != n-1 {
		t.Fatalf("%d first, %d in flight: %q", firsts, others, answers)
	}
	sim.mu.Lock()
	asked := sim.asked
	sim.mu.Unlock()
	if asked != 1 {
		t.Errorf("the state was read %d times: only the run's POST reads it", asked)
	}
	close(sim.block)
	await(t, "the run", func() bool { return len(sim.acquired()) == 8 })
	await(t, "the end of the run", func() bool { return restIdle(api) })
	seen := map[string]bool{}
	for _, r := range sim.acquired() {
		if seen[keyOf(r)] {
			t.Errorf("%s acquired twice", keyOf(r))
		}
		seen[keyOf(r)] = true
	}
	if len(seen) != 8 {
		t.Fatalf("acquired %v", seen)
	}
}

// A run goes on past a season that finds nothing, and frees the title's
// slot when it ends; the season is wanted again by the next POST.
func TestSeriesRestQueue_FailureDoesNotStopTheRun(t *testing.T) {
	sim := newRestSim()
	sim.failSeason = 2
	api := sim.api()
	postRest(api, adultU, `{"seasons":"all","quality":"1080p"}`)
	await(t, "the run", func() bool { return len(sim.acquired()) == 8 })
	await(t, "the end of the run", func() bool { return restIdle(api) })
	sim.mu.Lock()
	sim.failSeason = 0
	sim.mu.Unlock()
	w := postRest(api, adultU, `{"seasons":"all","quality":"1080p"}`)
	want := `{"queued":[{"season":2}],"skipped":[{"season":1,"reason":"downloading"},{"season":3,"reason":"downloading"},{"season":4,"reason":"have"}],"inFlight":[],"later":0}`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%d %s\nwant %s", w.Code, w.Body, want)
	}
}

// The run is not the request's: a gone client does not stop it, and it is
// bounded in time.
func TestSeriesRestQueue_RunOutlivesTheRequest(t *testing.T) {
	sim := newRestSim()
	sim.block = make(chan struct{})
	api := sim.api()
	ctx, cancel := context.WithCancel(context.Background())
	r := httptest.NewRequest("POST", "/api/series/42/rest", strings.NewReader(`{"seasons":[2]}`)).WithContext(ctx)
	r.Header.Set(addonkit.UserHeader, adultU)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, r)
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	cancel()
	close(sim.block)
	await(t, "the run", func() bool { return len(sim.acquired()) == 1 })
	sim.mu.Lock()
	defer sim.mu.Unlock()
	if sim.ctxErrs[0] != nil || !sim.deadline[0] {
		t.Fatalf("ctx err %v, has a deadline %v", sim.ctxErrs[0], sim.deadline[0])
	}
}

// The state cannot be read (TMDB or the library is down): as the GET, 503
// with the code the web knows; nothing is queued and the title is free for
// the next try.
func TestSeriesRestQueue_StateUnavailable(t *testing.T) {
	sim := newRestSim()
	sim.stateErr = userErr() // TMDB is not set up: ErrUnavailable with a message for people
	api := sim.api()
	w := postRest(api, adultU, `{"seasons":"all","quality":"1080p"}`)
	if w.Code != 503 || !strings.Contains(w.Body.String(), `"code":"unavailable"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	sim.mu.Lock()
	sim.stateErr = errors.New("db: secret path /x")
	sim.mu.Unlock()
	if w := postRest(api, adultU, `{"seasons":"all"}`); w.Code != 500 || strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	sim.mu.Lock()
	sim.stateErr = nil
	sim.mu.Unlock()
	w = postRest(api, adultU, `{"seasons":[2]}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"queued":[{"season":2}]`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(sim.acquired()) > 1 {
		t.Fatalf("acquired %d", len(sim.acquired()))
	}
}

// The slot of a title is its own: another series' run does not hold it.
func TestSeriesRestQueue_PerTitle(t *testing.T) {
	sim := newRestSim()
	sim.block = make(chan struct{})
	api := sim.api()
	postRest(api, adultU, `{"seasons":[2]}`)
	<-sim.started
	w := do(api, "POST", "/api/series/43/rest", adultU, `{"seasons":[2]}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"queued":[{"season":2}]`) || !strings.Contains(w.Body.String(), `"inFlight":[]`) {
		t.Fatalf("another title: %d %s", w.Code, w.Body)
	}
	close(sim.block)
	await(t, "the runs", func() bool { return len(sim.acquired()) == 2 })
	var ids []int
	for _, r := range sim.acquired() {
		ids = append(ids, r.TMDBID)
	}
	sort.Ints(ids)
	if fmt.Sprint(ids) != "[42 43]" {
		t.Fatalf("%v", ids)
	}
}

// Without a source of the state the route is not served.
func TestSeriesRestQueue_NotServedWithoutSource(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Deps{Acquire: &fakeAcq{}})
	if w := do(mux, "POST", "/api/series/42/rest", adultU, `{"seasons":"all"}`); w.Code != 404 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// The run is paced: no two acquisitions start closer than the pause (every
// one asks a tracker for its release), also across titles, and the pause
// is 2 s unless set.
func TestSeriesRestQueue_RunIsPaced(t *testing.T) {
	if got := (Deps{}).restGap(); got != 2*time.Second {
		t.Fatalf("default pause %v", got)
	}
	if got := (Deps{RestPause: 5 * time.Second}).restGap(); got != 5*time.Second {
		t.Fatalf("set pause %v", got)
	}
	if got := (Deps{RestPause: -1}).restGap(); got != 0 {
		t.Fatalf("no pause %v", got)
	}
	const gap = 60 * time.Millisecond
	sim := newRestSim()
	sim.pause = gap
	api := sim.api()
	postRest(api, adultU, `{"seasons":"all","quality":"1080p"}`)
	do(api, "POST", "/api/series/43/rest", adultU, `{"seasons":[2]}`)
	await(t, "the runs", func() bool { return len(sim.acquired()) == 9 })
	sim.mu.Lock()
	defer sim.mu.Unlock()
	times := append([]time.Time(nil), sim.times...)
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	// (measured where the fake is called: the work before it jitters by a
	// fraction of a millisecond; without a pause the starts are ~0 apart)
	for i := 1; i < len(times); i++ {
		if d := times[i].Sub(times[i-1]); d < gap*3/4 {
			t.Errorf("acquisition %d started %v after the one before, less than the pause %v", i, d, gap)
		}
	}
}

// The searches of a run reuse what the trackers said of a season (the
// episodes of a season differ in nothing the trackers are asked).
func TestSeriesRestQueue_RunReusesTheSeasonsSearch(t *testing.T) {
	sim := newRestSim()
	postRest(sim.api(), adultU, `{"seasons":"all","quality":"1080p"}`)
	await(t, "the run", func() bool { return len(sim.acquired()) == 8 })
	sim.mu.Lock()
	defer sim.mu.Unlock()
	for i, r := range sim.reusing {
		if !r {
			t.Errorf("request %d (S%dE%d) does not reuse the season's search", i, sim.reqs[i].Season, sim.reqs[i].Episode)
		}
	}
}

// A run is bounded: what is over the limit is not queued, said in "later"
// (the next POST, once the run is over, takes it; the state tells what is
// left).
func TestSeriesRestQueue_RunIsBounded(t *testing.T) {
	old := restMaxRequests
	restMaxRequests = 5
	t.Cleanup(func() { restMaxRequests = old })
	sim := newRestSim()
	api := sim.api()
	w := postRest(api, adultU, `{"seasons":"all","quality":"1080p"}`)
	want := `{"queued":[{"season":1,"episodes":[7,8,9,10]},{"season":2}],"skipped":` + firstSkip + `,"inFlight":[],"later":3}`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%d %s\nwant %s", w.Code, w.Body, want)
	}
	await(t, "the run", func() bool { return len(sim.acquired()) == 5 })
	await(t, "the end of the run", func() bool { return restIdle(api) })
	if n := len(sim.acquired()); n != 5 {
		t.Fatalf("%d acquisitions", n)
	}
	// the rest comes with the next POST
	w = postRest(api, adultU, `{"seasons":"all","quality":"1080p"}`)
	if !strings.Contains(w.Body.String(), `"queued":[{"season":3,"episodes":[2,3,4]}]`) || !strings.Contains(w.Body.String(), `"later":0`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// The sources do not answer: the run stops there (every further search
// would ask them again), and the next POST tries again.
func TestSeriesRestQueue_RunStopsWhenTheSourcesAreDown(t *testing.T) {
	sim := newRestSim()
	sim.failAll = acquire.ErrSourcesFailed
	api := sim.api()
	postRest(api, adultU, `{"seasons":"all","quality":"1080p"}`)
	await(t, "the end of the run", func() bool { return restIdle(api) })
	if n := len(sim.acquired()); n != 1 {
		t.Fatalf("%d acquisitions after the sources failed, want the one that found out", n)
	}
	sim.mu.Lock()
	sim.failAll = nil
	sim.mu.Unlock()
	if w := postRest(api, adultU, `{"seasons":"all","quality":"1080p"}`); !strings.Contains(w.Body.String(), `"queued":[{"season":1,"episodes":[7,8,9,10]}`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	await(t, "the run", func() bool { return len(sim.acquired()) == 9 })
}
