package find

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol/addonkit"
)

// GET /api/series/{tmdbId}/rest (the web's x/series/{tmdbId}/rest): the
// state of what is left of a series to download.

func restAPI(t *testing.T, fn func(ctx context.Context, tmdbID int) (acquire.SeriesRest, error)) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	Register(mux, Deps{Acquire: &fakeAcq{}, SeriesRest: fn})
	return mux
}

func TestSeriesRest_Route(t *testing.T) {
	var asked []int
	api := restAPI(t, func(_ context.Context, id int) (acquire.SeriesRest, error) {
		asked = append(asked, id)
		return acquire.SeriesRest{
			Seasons: []acquire.RestSeason{
				{Season: 1, Aired: 10, Have: 10, Status: acquire.RestHave, Missing: []int{}},
				{Season: 2, Aired: 10, Have: 6, Pending: 1, Status: acquire.RestPartial, Missing: []int{8, 9, 10}, Pack: true, Total: 10, Complete: true},
			},
			Quality: "720p", QualityFrom: acquire.QualityFromLibrary}, nil
	})
	w := do(api, "GET", "/api/series/126308/rest", adultU, "")
	want := `{"seasons":[{"season":1,"aired":10,"have":10,"pending":0,"status":"have","missing":[],"pack":false},` +
		`{"season":2,"aired":10,"have":6,"pending":1,"status":"partial","missing":[8,9,10],"pack":true}],"quality":"720p","qualityFrom":"library"}`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%d %s\nwant %s", w.Code, w.Body, want)
	}
	if len(asked) != 1 || asked[0] != 126308 {
		t.Fatalf("asked %v", asked)
	}
	// an admin as well; a kid and nobody are refused
	if w := do(api, "GET", "/api/series/5/rest", adminU, ""); w.Code != 200 {
		t.Fatalf("admin: %d", w.Code)
	}
	for _, u := range []string{kidU, ""} {
		if w := do(api, "GET", "/api/series/5/rest", u, ""); w.Code != 403 {
			t.Errorf("as %q: %d %s", u, w.Code, w.Body)
		}
	}
	if len(asked) != 2 {
		t.Fatalf("the refused reached the service: %v", asked)
	}
}

func TestSeriesRest_BadID(t *testing.T) {
	api := restAPI(t, func(context.Context, int) (acquire.SeriesRest, error) {
		t.Error("asked")
		return acquire.SeriesRest{}, nil
	})
	for _, id := range []string{"x", "0", "-3"} {
		if w := do(api, "GET", "/api/series/"+id+"/rest", adultU, ""); w.Code != 400 {
			t.Errorf("%q: %d %s", id, w.Code, w.Body)
		}
	}
}

// TMDB (or the library) not answering is a 503 with a code the web
// recognises (it falls back to choosing a season), the message in the
// profile's language; anything that is no message for people is a 500 that
// tells nothing (the other statuses are httpx's).
func TestSeriesRest_Errors(t *testing.T) {
	serve := func(err error, user string) *httptest.ResponseRecorder {
		api := restAPI(t, func(context.Context, int) (acquire.SeriesRest, error) { return acquire.SeriesRest{}, err })
		return do(api, "GET", "/api/series/42/rest", user, "")
	}
	unavailable := userErr() // TMDB is not set up: ErrUnavailable with a message for people
	if !errors.Is(unavailable, acquire.ErrUnavailable) {
		t.Fatalf("not the error this test needs: %v", unavailable)
	}
	w := serve(unavailable, adultU)
	if w.Code != 503 || strings.TrimSpace(w.Body.String()) != `{"code":"unavailable","error":"Поиск фильмов и сериалов недоступен: не задан ключ TMDB"}` {
		t.Fatalf("503: %d %s", w.Code, w.Body)
	}
	w = serve(unavailable, `{"id":5,"name":"Маша","lang":"en"}`)
	if w.Code != 503 || !strings.Contains(w.Body.String(), `"code":"unavailable"`) || strings.Contains(w.Body.String(), "ключ") {
		t.Fatalf("503 en: %d %s", w.Code, w.Body)
	}
	if w := serve(errors.New("db: secret path /x"), adultU); w.Code != 500 || strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "code") {
		t.Fatalf("500: %d %s", w.Code, w.Body)
	}
	// the client went away: nothing is written
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	api := restAPI(t, func(context.Context, int) (acquire.SeriesRest, error) { return acquire.SeriesRest{}, unavailable })
	r := httptest.NewRequest("GET", "/api/series/42/rest", nil).WithContext(ctx)
	r.Header.Set(addonkit.UserHeader, adultU)
	rec := httptest.NewRecorder()
	api.ServeHTTP(rec, r)
	if rec.Body.Len() != 0 {
		t.Fatalf("answered a gone client: %s", rec.Body)
	}
}

// Without a source of the state the route is not served.
func TestSeriesRest_NotServedWithoutSource(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Deps{Acquire: &fakeAcq{}})
	if w := do(mux, "GET", "/api/series/42/rest", adultU, ""); w.Code != 404 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
