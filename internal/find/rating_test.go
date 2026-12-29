package find

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol-addon-torrents/internal/rating"
	"github.com/antresol-app/antresol/addonkit"
)

// limitedU is an adult limited to 12+.
const limitedU = `{"id":5,"uid":"u5","name":"Гость","lang":"ru","maxRating":"12+"}`

// testGate rates title 603 (the fakes' film) 18+, series 5 6+; the rest
// have no certification.
func testGate() *rating.Gate {
	return &rating.Gate{Cert: func(_ context.Context, _ string, id int) (string, error) {
		return map[int]string{603: "18+", 5: "6+"}[id], nil
	}}
}

// ratedAcq is a fakeAcq whose torrents are watched titles: "abc" the 18+
// film, "def" the 6+ series, others none.
type ratedAcq struct{ *appAcq }

func (ratedAcq) WatchTitle(_ context.Context, ih, _ string) (string, int, int, int, bool) {
	switch ih {
	case "abc":
		return "movie", 603, 0, 0, true
	case "def":
		return "series", 5, 1, 1, true
	}
	return "", 0, 0, 0, false
}

// A profile with a rating limit neither finds nor starts a title above it
// or without a rating, on any route; one under it, and a profile without a
// limit, pass.
func TestFindHonoursRating(t *testing.T) {
	acq := ratedAcq{&appAcq{fakeAcq: &fakeAcq{}}}
	d := Deps{Acquire: acq, Rating: testGate(), RestPause: -1,
		SeriesRest: func(context.Context, int) (acquire.SeriesRest, error) { return acquire.SeriesRest{}, nil }}
	mux := http.NewServeMux()
	Register(mux, d)
	RegisterApp(mux, AppDeps{Deps: d, Watch: func(context.Context, addonkit.User, string, int) (string, error) { return "in", nil }})

	best := appRef{K: refBest}.encode()
	series := func(id string) []struct{ method, path, body string } {
		return []struct{ method, path, body string }{
			{"GET", "/api/releases?kind=series&season=1&tmdbId=" + id, ""},
			{"POST", "/api/acquire", `{"kind":"series","season":1,"mode":"download","tmdbId":` + id + `}`},
			{"GET", "/api/series/" + id + "/rest", ""},
			{"POST", "/api/series/" + id + "/rest", `{"seasons":"all"}`},
			{"POST", "/api/app/step", `{"way":"watch","kind":"series","season":1,"episode":1,"tmdbId":` + id + `}`},
			{"POST", "/api/app/run", `{"way":"watch","kind":"series","season":1,"episode":1,"quick":true,"tmdbId":` + id + `}`},
		}
	}
	hidden := append(series("9"), []struct{ method, path, body string }{
		{"GET", "/api/releases?kind=movie&tmdbId=603", ""},
		{"GET", "/api/releases?kind=movie&tmdbId=603&stream=1", ""},
		{"POST", "/api/acquire", `{"kind":"movie","mode":"stream","tmdbId":603}`},
		{"POST", "/api/acquire", `{"kind":"movie","mode":"download","tmdbId":603,"file":"ZA=="}`},
		{"POST", "/api/app/step", `{"way":"keep","kind":"movie","tmdbId":603}`},
		{"POST", "/api/app/run", `{"way":"keep","kind":"movie","tmdbId":603,"ref":"` + best + `"}`},
		{"POST", "/api/torrents/abc/promote", ""},
		{"POST", "/api/torrents/none/promote", ""},
	}...)
	for _, c := range hidden {
		if w := do(mux, c.method, c.path, limitedU, c.body); w.Code != http.StatusNotFound {
			t.Errorf("limited %s %s %s: %d %s", c.method, c.path, c.body, w.Code, w.Body)
		}
		if w := do(mux, c.method, c.path, adultU, c.body); w.Code == http.StatusNotFound {
			t.Errorf("no limit: %s %s %s: %s", c.method, c.path, c.body, w.Body)
		}
	}
	acq.mu.Lock()
	for _, r := range acq.acquired {
		if r.UserUID == "u5" {
			t.Errorf("a hidden title was started: %+v", r)
		}
	}
	acq.mu.Unlock()
	allowed := append(series("5"), []struct{ method, path, body string }{
		{"POST", "/api/torrents/def/promote", ""},
		{"GET", "/api/releases?kind=music&extId=x", ""}, // music has no rating
	}...)
	for _, c := range allowed {
		if w := do(mux, c.method, c.path, limitedU, c.body); w.Code != http.StatusOK {
			t.Errorf("limited %s %s %s: %d %s", c.method, c.path, c.body, w.Code, w.Body)
		}
	}

	// the searches leave the hidden titles out
	for path, want := range map[string]string{"/api/discover?q=x": "Без года", "/api/app/search?q=x": "Без года"} {
		w := do(mux, "GET", path, limitedU, "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "Матрица") || !strings.Contains(w.Body.String(), want) {
			t.Errorf("limited %s: %d %s", path, w.Code, w.Body)
		}
		if w := do(mux, "GET", path, adultU, ""); !strings.Contains(w.Body.String(), "Матрица") {
			t.Errorf("no limit %s: %s", path, w.Body)
		}
	}
}

// ways.offers offers a limited profile nothing of a title above its limit,
// also when another profile's question has the answer kept.
func TestOffersHonourRating(t *testing.T) {
	e := newOffEnv(t)
	e.acq.found = []indexer.ScoredRelease{found(fhd, "http://t/fhd", 12, 30)}
	e.o.Rating = testGate()
	body := `{"kind":"movie","tmdbId":603,"langs":["ru"]}`
	if a := e.ask(t, adultU, body); len(a.Offers) == 0 {
		t.Fatalf("no offers without a limit: %+v", a)
	}
	if a := e.ask(t, limitedU, body); len(a.Offers) != 0 || a.More {
		t.Fatalf("offered above the limit: %+v", a)
	}
	e.o.Rating.Cert = func(context.Context, string, int) (string, error) { return "", http.ErrServerClosed }
	if a := e.ask(t, limitedU, `{"kind":"movie","tmdbId":604,"langs":["ru"]}`); len(a.Offers) != 0 || a.More {
		t.Fatalf("offered without a known rating: %+v", a)
	}
}
