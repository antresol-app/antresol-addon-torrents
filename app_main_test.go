package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/find"
	"github.com/antresol-app/antresol-addon-torrents/internal/followapi"
	"github.com/antresol-app/antresol-addon-torrents/internal/watch"
	"github.com/antresol-app/antresol/addonkit"
)

// TestAppRoutes_OnProfilesMux: the app protocol's routes join the
// profiles' mux (main adds them to profileRoutes' answer) without a pattern
// of the watch, find, follow or pin routes clashing with them (the mux
// panics on a clash), and they are not under the admins' /api/admin/.
func TestAppRoutes_OnProfilesMux(t *testing.T) {
	mux := profileRoutes(watch.Deps{}, find.Deps{}, followapi.Deps{})
	find.RegisterApp(mux, find.AppDeps{
		HasSources:  func(context.Context) (bool, error) { return true, nil },
		HasMetadata: func() bool { return true },
	})
	for _, c := range []struct {
		path string
		code int
	}{{"/api/app", http.StatusOK}, {"/api/admin/app", http.StatusNotFound}} {
		r := httptest.NewRequest(http.MethodGet, c.path, nil)
		r.Header.Set(addonkit.UserHeader, `{"id":2,"name":"b","isAdmin":false,"isKid":false,"lang":"ru"}`)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != c.code || (c.code == http.StatusOK && !strings.Contains(w.Body.String(), `"id":"watch"`)) {
			t.Fatalf("GET %s: %d %s", c.path, w.Code, w.Body)
		}
	}
}

// TestSeriesRestRoute_OnProfilesMux: a series' rest (x/series/{tmdbId}/rest)
// joins the profiles' mux without clashing with the other families' routes,
// and is not under the admins' /api/admin/.
func TestSeriesRestRoute_OnProfilesMux(t *testing.T) {
	mux := profileRoutes(watch.Deps{}, find.Deps{SeriesRest: func(_ context.Context, id int) (acquire.SeriesRest, error) {
		return acquire.SeriesRest{Seasons: []acquire.RestSeason{}, Quality: "1080p", QualityFrom: acquire.QualityFromDefault}, nil
	}}, followapi.Deps{})
	for _, c := range []struct {
		path string
		code int
	}{{"/api/series/42/rest", http.StatusOK}, {"/api/admin/series/42/rest", http.StatusNotFound}} {
		r := httptest.NewRequest(http.MethodGet, c.path, nil)
		r.Header.Set(addonkit.UserHeader, `{"id":2,"name":"b","isAdmin":false,"isKid":false,"lang":"ru"}`)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != c.code || (c.code == http.StatusOK && strings.TrimSpace(w.Body.String()) != `{"seasons":[],"quality":"1080p","qualityFrom":"default"}`) {
			t.Fatalf("GET %s: %d %s", c.path, w.Code, w.Body)
		}
	}
}

// TestSeriesRestQueue_OnProfilesMux: the POST of a series' rest joins the
// profiles' mux beside the GET (the mux panics on a clash); not under the
// admins' /api/admin/.
func TestSeriesRestQueue_OnProfilesMux(t *testing.T) {
	mux := profileRoutes(watch.Deps{}, find.Deps{SeriesRest: func(_ context.Context, id int) (acquire.SeriesRest, error) {
		return acquire.SeriesRest{Seasons: []acquire.RestSeason{}, Quality: "1080p", QualityFrom: acquire.QualityFromDefault}, nil
	}}, followapi.Deps{})
	for _, c := range []struct {
		path string
		code int
	}{{"/api/series/42/rest", http.StatusOK}, {"/api/admin/series/42/rest", http.StatusNotFound}} {
		r := httptest.NewRequest(http.MethodPost, c.path, strings.NewReader(`{"seasons":"all"}`))
		r.Header.Set(addonkit.UserHeader, `{"id":2,"name":"b","isAdmin":false,"isKid":false,"lang":"ru"}`)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != c.code || (c.code == http.StatusOK && strings.TrimSpace(w.Body.String()) != `{"queued":[],"skipped":[],"inFlight":[],"later":0}`) {
			t.Fatalf("POST %s: %d %s", c.path, w.Code, w.Body)
		}
	}
}
