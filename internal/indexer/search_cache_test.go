package indexer

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countingTracker serves one release and counts the searches it gets;
// while gate is set an answer waits for it to close.
func countingTracker(hits *atomic.Int32, gate func() chan struct{}) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" {
			return
		}
		hits.Add(1)
		if g := gate(); g != nil {
			<-g
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(page(row{title: "Дюна (2024) BDRip 1080p", hash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", link: "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", size: "2 GB", seeders: 9})))
	})
}

// The same title asked of a source twice within seconds is searched once;
// a background search, another title or an old answer is a new search.
func TestSearchAnswersAreReusedBriefly(t *testing.T) {
	var hits atomic.Int32
	e := newEnv(t)
	e.def("fake", "Fake", countingTracker(&hits, func() chan struct{} { return nil }))
	e.add("fake")
	now := time.Now()
	e.m.now = func() time.Time { return now }
	ctx := context.Background()
	ask := func(ctx context.Context, text string) SearchResponse {
		t.Helper()
		resp, err := e.m.Search(ctx, SearchRequest{Text: text, Kind: "movie", Year: 2024})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	base := hits.Load()
	first := ask(ctx, "Дюна")
	again := ask(ctx, "Дюна")
	if got := hits.Load() - base; got != 1 {
		t.Fatalf("two searches made %d requests", got)
	}
	if len(first.Releases) == 0 || len(again.Releases) != len(first.Releases) {
		t.Fatalf("releases %d then %d", len(first.Releases), len(again.Releases))
	}
	ask(Background(ctx), "Дюна")
	if got := hits.Load() - base; got != 2 {
		t.Fatalf("a background search must ask the tracker: %d requests", got)
	}
	ask(ctx, "Дюна 2")
	if got := hits.Load() - base; got != 3 {
		t.Fatalf("another title must ask the tracker: %d requests", got)
	}
	now = now.Add(searchTTL + time.Second)
	ask(ctx, "Дюна")
	if got := hits.Load() - base; got != 4 {
		t.Fatalf("an old answer must not be reused: %d requests", got)
	}
}

// Searches that run at the same time share one request to the source.
func TestIdenticalSearchesShareOneRequest(t *testing.T) {
	var hits atomic.Int32
	var mu sync.Mutex
	var gate chan struct{}
	e := newEnv(t)
	e.def("fake", "Fake", countingTracker(&hits, func() chan struct{} { mu.Lock(); defer mu.Unlock(); return gate }))
	e.add("fake")
	base := hits.Load()
	mu.Lock()
	gate = make(chan struct{})
	mu.Unlock()

	const n = 4
	var wg sync.WaitGroup
	counts := make([]int, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := e.m.Search(context.Background(), SearchRequest{Text: "Дюна", Kind: "movie", Year: 2024})
			if err != nil {
				t.Error(err)
			}
			counts[i] = len(resp.Releases)
		}()
	}
	// wait until the one request is in and the others have joined it
	deadline := time.Now().Add(5 * time.Second)
	for hits.Load()-base < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	close(gate)
	gate = nil
	mu.Unlock()
	wg.Wait()
	if got := hits.Load() - base; got != 1 {
		t.Fatalf("%d concurrent searches made %d requests", n, got)
	}
	for i, c := range counts {
		if c == 0 {
			t.Fatalf("search %d found nothing", i)
		}
	}
}

// A failed answer is not kept: the next search asks again.
func TestFailedAnswerIsNotReused(t *testing.T) {
	var hits atomic.Int32
	var broken atomic.Bool
	broken.Store(true)
	ok := countingTracker(&hits, func() chan struct{} { return nil })
	e := newEnv(t)
	e.def("fake", "Fake", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() && r.URL.Path == "/search" {
			hits.Add(1)
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		ok.ServeHTTP(w, r)
	}))
	e.add("fake")
	base := hits.Load()
	req := SearchRequest{Text: "Дюна", Kind: "movie", Year: 2024}
	if resp, err := e.m.Search(context.Background(), req); err != nil || len(resp.Failed) == 0 {
		t.Fatalf("a broken tracker: %+v, %v", resp.Failed, err)
	}
	broken.Store(false)
	resp, err := e.m.Search(context.Background(), req)
	if err != nil || len(resp.Releases) == 0 {
		t.Fatalf("the recovered tracker: %d releases, %v", len(resp.Releases), err)
	}
	if got := hits.Load() - base; got != 2 {
		t.Fatalf("%d requests: the failure was kept", got)
	}
}

// seasonTracker serves a show's packs of three seasons and the release of
// the episode 7 of the first, whatever is asked (the query names the
// season at most, never the episode), and counts the requests it gets.
func seasonTracker(hits *atomic.Int32) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" {
			return
		}
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(page(
			row{title: "Дюна S01 1080p WEB-DL", hash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", link: "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", size: "20 GB", seeders: 9},
			row{title: "Дюна S01E07 1080p WEB-DL", hash: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", link: "magnet:?xt=urn:btih:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", size: "2 GB", seeders: 9},
			row{title: "Дюна S02 1080p WEB-DL", hash: "cccccccccccccccccccccccccccccccccccccccc", link: "magnet:?xt=urn:btih:cccccccccccccccccccccccccccccccccccccccc", size: "20 GB", seeders: 9},
			row{title: "Дюна S03 1080p WEB-DL", hash: "dddddddddddddddddddddddddddddddddddddddd", link: "magnet:?xt=urn:btih:dddddddddddddddddddddddddddddddddddddddd", size: "20 GB", seeders: 9})))
	})
}

// A run of a series' rest asks for each of its episodes in turn (a search
// per episode), and the tracker is asked once per season: what it said of
// a title and season is reused by the background searches that say so
// (Reuse), though the episode differs, and each is still judged for its own
// episode. A background search that does not say so asks the tracker.
func TestReusedBackgroundSearchesAskTheTrackerOncePerSeason(t *testing.T) {
	var hits atomic.Int32
	e := newEnv(t)
	e.def("fake", "Fake", seasonTracker(&hits))
	e.add("fake")
	run := Reuse(Background(context.Background()))
	ask := func(ctx context.Context, season, episode int) SearchResponse {
		t.Helper()
		resp, err := e.m.Search(ctx, SearchRequest{Text: "Дюна", Kind: "series", Season: season, Episode: episode})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	titles := func(rs []ScoredRelease) []string {
		var out []string
		for _, r := range rs {
			out = append(out, r.Title)
		}
		return out
	}
	// three seasons, some of their episodes
	base := hits.Load()
	for _, s := range []struct {
		season   int
		episodes []int
	}{{1, []int{7, 8, 9, 10}}, {2, []int{2, 3}}, {3, []int{1, 2, 3, 4}}} {
		for _, ep := range s.episodes {
			resp := ask(run, s.season, ep)
			if len(resp.Releases) == 0 {
				t.Fatalf("S%dE%d: nothing found", s.season, ep)
			}
			// the season's pack, and the episode's own release when it has one
			want := []string{fmt.Sprintf("Дюна S%02d 1080p WEB-DL", s.season)}
			if s.season == 1 && ep == 7 {
				want = append(want, "Дюна S01E07 1080p WEB-DL")
			}
			if got := titles(resp.Releases); !sameSet(got, want) {
				t.Fatalf("S%dE%d: releases %v, want %v", s.season, ep, got, want)
			}
		}
	}
	if got := hits.Load() - base; got != 3 {
		t.Fatalf("12 searches of 3 seasons made %d requests, want one per season", got)
	}
	// a background search of a person's start, or a plain background one, asks again
	ask(Background(context.Background()), 1, 8)
	ask(Background(context.Background()), 1, 9)
	if got := hits.Load() - base; got != 5 {
		t.Fatalf("background searches without Reuse made %d requests, want 5 in all", got)
	}
}

func sameSet(a, b []string) bool {
	m := map[string]int{}
	for _, s := range a {
		m[s]++
	}
	for _, s := range b {
		m[s]--
	}
	for _, n := range m {
		if n != 0 {
			return false
		}
	}
	return true
}

// What a reusing search keeps is for the run, not for good: after the longest
// a run is trusted (reuseTTL) the tracker is asked again, and a failed answer
// is never kept.
func TestReusedSearchAnswersExpireAndFailuresAreNotKept(t *testing.T) {
	var hits atomic.Int32
	var broken atomic.Bool
	ok := seasonTracker(&hits)
	e := newEnv(t)
	e.def("fake", "Fake", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if broken.Load() && r.URL.Path == "/search" {
			hits.Add(1)
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		ok.ServeHTTP(w, r)
	}))
	e.add("fake")
	now := time.Now()
	e.m.now = func() time.Time { return now }
	run := Reuse(Background(context.Background()))
	ask := func(ep int) SearchResponse {
		t.Helper()
		resp, err := e.m.Search(run, SearchRequest{Text: "Дюна", Kind: "series", Season: 1, Episode: ep})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	broken.Store(true)
	if resp := ask(7); len(resp.Failed) == 0 {
		t.Fatalf("a broken tracker: %+v", resp.Failed)
	}
	failed := hits.Load()
	broken.Store(false)
	if resp := ask(8); len(resp.Releases) == 0 {
		t.Fatal("the recovered tracker found nothing")
	}
	if got := hits.Load() - failed; got != 1 {
		t.Fatalf("%d requests after the failure: it was kept", got)
	}
	ask(9)
	now = now.Add(reuseTTL - time.Second)
	ask(10)
	if got := hits.Load() - failed; got != 1 {
		t.Fatalf("%d requests after the failure: the answer was not reused inside the run's time", got)
	}
	now = now.Add(2 * time.Second)
	ask(10)
	if got := hits.Load() - failed; got != 2 {
		t.Fatalf("%d requests after the failure: an answer older than reuseTTL was reused", got)
	}
}
