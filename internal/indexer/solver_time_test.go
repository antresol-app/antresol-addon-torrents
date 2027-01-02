package indexer

import (
	"context"
	"testing"
	"time"
)

// streamed is a search a person watches.
func (c *cfEnv) streamed() SearchResponse {
	c.t.Helper()
	resp, err := c.m.Search(WithProgress(context.Background(), func(Progress) {}), SearchRequest{Text: "Дюна", Kind: "movie", Year: 2024})
	if err != nil {
		c.t.Fatal(err)
	}
	return resp
}

// In a streamed search a source that waits for FlareSolverr has its time
// counted from when its solve starts: the second one is not run out by the
// first one's solve.
func TestStreamedSearchCountsFromTheSolvesStart(t *testing.T) {
	c := newCFEnv(t, 2)
	c.add("cf1")
	c.add("cf2")
	c.expire()
	c.fsDelay.Store(int64(500 * time.Millisecond))
	c.m.searchTimeout, c.m.solverTimeout = 800*time.Millisecond, 5*time.Second
	if resp := c.streamed(); len(resp.Failed) != 0 || resp.Answered != 2 {
		t.Fatalf("%+v", resp.Failed)
	}
}

// The solve itself still has the search's time, and the source no more than
// its most in all.
func TestStreamedSearchStillBoundsASolver(t *testing.T) {
	c := newCFEnv(t, 2)
	c.add("cf1")
	c.add("cf2")
	c.expire()
	c.fsDelay.Store(int64(500 * time.Millisecond))
	c.m.searchTimeout, c.m.solverTimeout = 800*time.Millisecond, 900*time.Millisecond
	began := time.Now()
	resp := c.streamed()
	if len(resp.Failed) != 1 || resp.Answered != 1 {
		t.Fatalf("%+v", resp.Failed)
	}
	if d := time.Since(began); d > 2*time.Second {
		t.Fatalf("took %s", d)
	}

	time.Sleep(600 * time.Millisecond) // the solve left behind ends
	c.now = c.now.Add(time.Hour)       // the answer kept of the search is old
	c.expire()
	c.fsDelay.Store(int64(1500 * time.Millisecond))
	c.m.searchTimeout, c.m.solverTimeout = 200*time.Millisecond, 5*time.Second
	began = time.Now()
	if resp := c.streamed(); resp.Answered != 0 {
		t.Fatalf("%+v", resp)
	}
	// the first leaves 200ms into its solve, the second 200ms into its own,
	// which starts when the first one's ends: neither waits a solve out
	if d := time.Since(began); d > 2400*time.Millisecond {
		t.Fatalf("a solve longer than the search's time was waited for %s", d)
	}
}

// A solve that outlives its search ends in the background, and the next
// search of the site passes by its clearance.
func TestSolveOutlivingItsSearchClearsTheNext(t *testing.T) {
	c := newCFEnv(t, 1)
	c.add("cf1")
	c.expire()
	c.fsDelay.Store(int64(400 * time.Millisecond))
	c.m.searchTimeout = 100 * time.Millisecond
	calls := c.fsCalls.Load()
	if resp := c.search(); len(resp.Failed) != 1 {
		t.Fatalf("%+v", resp)
	}
	time.Sleep(600 * time.Millisecond)
	// a background search takes no kept answer
	if resp := c.bgSearch(); resp.Answered != 1 {
		t.Fatalf("%+v", resp)
	}
	if got := c.fsCalls.Load() - calls; got != 1 {
		t.Fatalf("solver calls = %d", got)
	}
}
