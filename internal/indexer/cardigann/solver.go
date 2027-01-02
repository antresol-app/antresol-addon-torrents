package cardigann

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// ErrSolverBusy comes with ErrCloudflare when a request gave up waiting for
// FlareSolverr's single slot (see SolverGate): nothing was sent, and nothing
// is known about the site or about FlareSolverr's health.
var ErrSolverBusy = errors.New("FlareSolverr занят другим запросом")

// FlareSolverr's time limits (variables for tests).
var (
	// solverMaxTimeout is the maxTimeout sent with every request:
	// FlareSolverr gives up on a challenge itself after this long.
	solverMaxTimeout = 60 * time.Second
	// solverCallTimeout bounds the HTTP call to it: the maxTimeout and the
	// time it needs to start and to stop its browser around the challenge.
	solverCallTimeout = solverMaxTimeout + 30*time.Second
)

// solverFailFresh is how long after a failed solve of a host a backup source
// of it is not sent there again (see AsBackup).
const solverFailFresh = 2 * time.Minute

// SolverClock hears how a request gets on with FlareSolverr: Waiting when
// it starts to wait for the one slot, Started when its solve begins. A
// search counts a source's time by it (WithSolverClock).
type SolverClock struct{ Waiting, Started func() }

type clockKey struct{}

// WithSolverClock makes the solves of ctx's requests report to c.
func WithSolverClock(ctx context.Context, c SolverClock) context.Context {
	return context.WithValue(ctx, clockKey{}, c)
}

type backupKey struct{}

// AsBackup marks a request as the backup way into a site asked after the
// first one failed: a challenge it meets is not sent to FlareSolverr
// (ErrSolverBusy at once) while a solve of the same host is running or has
// just failed, as it could only wait out its time behind it.
func AsBackup(ctx context.Context) context.Context { return context.WithValue(ctx, backupKey{}, true) }

func isBackup(ctx context.Context) bool { v, _ := ctx.Value(backupKey{}).(bool); return v }

// SolverGate lets one request at a time through to FlareSolverr. Every
// request starts a browser there and a request it is asked for is never
// cancelled when the asker leaves, so several at once only make it slower
// until the host runs out of memory. Share one gate between all the
// runners of a process (Runner.SolverGate); a runner given none uses a
// gate of its own.
//
// A host whose last solve failed (usually for a whole minute) goes behind
// the others: it takes the slot when no request for another one waits.
type SolverGate struct {
	// Yield is how long a request for a host whose last solve failed leaves
	// a free slot to the others that may be about to ask.
	Yield time.Duration

	mu      sync.Mutex
	held    bool
	host    string // of the request holding the slot
	waiting []*solverWaiter
	failed  map[string]time.Time // host -> its last solve, when it failed
}

type solverWaiter struct {
	host string
	turn chan struct{} // closed when the slot is its
}

// NewSolverGate makes a gate with its one slot free.
func NewSolverGate() *SolverGate { return &SolverGate{Yield: 2 * time.Second} }

// unsettled reports whether a solve of host is running or has just failed.
func (g *SolverGate) unsettled(host string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	at, failed := g.failed[host]
	return g.held && g.host == host || failed && time.Since(at) < solverFailFresh
}

// note records how a solve of host ended.
func (g *SolverGate) note(host string, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err == nil {
		delete(g.failed, host)
		return
	}
	if g.failed == nil {
		g.failed = map[string]time.Time{}
	}
	g.failed[host] = time.Now()
}

// acquire takes the slot for a request to host, waiting for it while ctx
// lasts (no more than ctx: a waiter never queues past its own deadline). A
// slot that came free just as ctx ended is let go again: nothing is sent for
// an asker that has gone.
func (g *SolverGate) acquire(ctx context.Context, host string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	g.mu.Lock()
	if _, failed := g.failed[host]; failed {
		g.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(g.Yield):
		}
		g.mu.Lock()
	}
	if !g.held {
		g.held, g.host = true, host
		g.mu.Unlock()
		return nil
	}
	w := &solverWaiter{host: host, turn: make(chan struct{})}
	g.waiting = append(g.waiting, w)
	g.mu.Unlock()
	select {
	case <-w.turn:
	case <-ctx.Done():
		g.mu.Lock()
		i := slices.Index(g.waiting, w)
		if i >= 0 {
			g.waiting = slices.Delete(g.waiting, i, i+1)
		}
		g.mu.Unlock()
		if i < 0 {
			g.release() // the turn came all the same
		}
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		g.release()
		return err
	}
	return nil
}

// release hands the slot to the longest waiting request for a host whose
// last solve did not fail, else to the longest waiting one.
func (g *SolverGate) release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.waiting) == 0 {
		g.held, g.host = false, ""
		return
	}
	i := max(0, slices.IndexFunc(g.waiting, func(w *solverWaiter) bool {
		_, failed := g.failed[w.host]
		return !failed
	}))
	w := g.waiting[i]
	g.waiting = slices.Delete(g.waiting, i, i+1)
	g.host = w.host
	close(w.turn)
}
