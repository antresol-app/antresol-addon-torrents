package indexer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

var offerSearch = SearchRequest{Text: "Дюна", Kind: "movie", Year: 2024}

// The search of a title's offers reads what another search heard, also a
// quick one a person ran; cache only, it asks no source.
func TestOffersSearchReusesAnswers(t *testing.T) {
	var hits atomic.Int32
	e := newEnv(t)
	e.def("fake", "Fake", countingTracker(&hits, func() chan struct{} { return nil }))
	e.add("fake")
	base := hits.Load()
	ask := func(ctx context.Context) SearchResponse {
		t.Helper()
		resp, err := e.m.Search(ctx, offerSearch)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if resp := ask(CacheOnly(ForOffers(context.Background()))); len(resp.Releases) != 0 || len(resp.Failed) != 1 || hits.Load() != base {
		t.Fatalf("cache only with nothing kept: %+v, %d requests", resp, hits.Load()-base)
	}
	ask(WithSettle(context.Background(), SettleGrace, SettleCap))
	for _, ctx := range []context.Context{ForOffers(context.Background()), CacheOnly(ForOffers(context.Background()))} {
		if resp := ask(ctx); len(resp.Releases) != 1 || !resp.Releases[0].Russian {
			t.Fatalf("offers: %+v", resp)
		}
	}
	if got := hits.Load() - base; got != 1 {
		t.Fatalf("%d requests", got)
	}
	s, err := e.m.Sources(context.Background())
	if err != nil || s[0].Status != StatusOK {
		t.Fatalf("status %+v %v", s, err)
	}
}

// An offers search solves no bot check, and holds nothing against the
// source; one that failed lately it leaves alone.
func TestOffersSearchIsGentle(t *testing.T) {
	var solves, hits atomic.Int32
	var challenge atomic.Bool
	solver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		solves.Add(1)
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	t.Cleanup(solver.Close)
	e := newEnv(t)
	ok := countingTracker(&hits, func() chan struct{} { return nil })
	e.def("fake", "Fake", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if challenge.Load() {
			hits.Add(1)
			w.Header().Set("Server", "cloudflare")
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte("<html><title>Just a moment...</title></html>"))
			return
		}
		ok.ServeHTTP(w, r)
	}))
	e.m.SetFlareSolverr(solver.URL)
	e.add("fake")
	base := hits.Load()
	challenge.Store(true)
	resp, err := e.m.Search(ForOffers(context.Background()), offerSearch)
	if err != nil || len(resp.Failed) != 1 {
		t.Fatalf("%+v %v", resp, err)
	}
	if solves.Load() != 0 || hits.Load()-base != 1 {
		t.Fatalf("%d solves, %d requests", solves.Load(), hits.Load()-base)
	}
	s, _ := e.m.Sources(context.Background())
	if s[0].Status != StatusOK || e.m.isFlaky(s[0].ID) || e.m.isResting(s[0].ID) {
		t.Fatalf("held against the source: %+v", s[0])
	}
	// a person's search does try the solver
	if _, err := e.m.Search(context.Background(), offerSearch); err != nil || solves.Load() == 0 {
		t.Fatalf("a person's search: %v, %d solves", err, solves.Load())
	}
	before := hits.Load()
	e.m.markFailed(s[0].ID)
	if _, err := e.m.Search(ForOffers(context.Background()), offerSearch); err != nil {
		t.Fatal(err)
	}
	if hits.Load() != before {
		t.Fatal("a failing source was asked")
	}
}

func TestIdle(t *testing.T) {
	var hits atomic.Int32
	gate := make(chan struct{})
	var held atomic.Bool
	e := newEnv(t)
	e.def("fake", "Fake", countingTracker(&hits, func() chan struct{} {
		if held.Load() {
			return gate
		}
		return nil
	}))
	e.add("fake")
	if err := e.m.Idle(context.Background()); err != nil {
		t.Fatal(err)
	}
	held.Store(true)
	before := hits.Load()
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.m.Search(context.Background(), offerSearch)
	}()
	for deadline := time.Now().Add(3 * time.Second); hits.Load() == before && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := e.m.Idle(ctx); err == nil {
		t.Fatal("idle while a person searches")
	}
	idle := make(chan error, 1)
	go func() { idle <- e.m.Idle(context.Background()) }()
	close(gate)
	<-done
	select {
	case err := <-idle:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("never idle")
	}
}

func TestPictureRange(t *testing.T) {
	for title, want := range map[string][2]bool{
		"A 2160p HEVC HDR10": {true, false}, "A 2160p WEB-DL DV": {false, true},
		"A 2160p DV HDR10": {true, true}, "A 2160p Dolby Vision": {false, true}, "A 1080p": {false, false},
	} {
		hdr, dv := PictureRange(title, Named(title).Info)
		if hdr != want[0] || dv != want[1] {
			t.Errorf("%s: hdr %v dv %v", title, hdr, dv)
		}
	}
}
