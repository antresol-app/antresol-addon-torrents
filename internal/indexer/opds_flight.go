package indexer

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// One question of a release search to one OPDS catalog is asked once: it goes
// on when the search that asked it has gone on without the catalog (a slow
// one may take half a minute), those who ask the same meanwhile share it, and
// its answer is kept for booksTTL. So what a phone's step did not wait for is
// there when the step is opened again. What nobody waits for gives way to a
// newer question: the catalog hears one at a time.

// answersKept: how many such answers are kept.
const answersKept = 64

// catalogAnswer is one such question: being asked, or answered.
type catalogAnswer struct {
	mu      sync.Mutex
	results []Result
	tags    map[string]directTag
	err     error
	more    chan struct{} // closed and made anew at each page
	done    chan struct{}
	at      time.Time // when answered (opds.mu)
	waiters int       // opds.mu
}

// said is what has been found so far, and the channel that tells of more.
func (a *catalogAnswer) said() ([]Result, map[string]directTag, error, <-chan struct{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.results), maps.Clone(a.tags), a.err, a.more
}

// searchOPDS asks catalog s for the titles of q, or joins the search that
// does, or takes its late answer. partial hears what was found so far after
// each page, for a search that goes on without this source.
func (m *Manager) searchOPDS(ctx context.Context, s Source, q SearchRequest, queries []string, partial func([]Result, map[string]directTag)) ([]Result, map[string]directTag, error) {
	titles := opdsTitles(q, queries)
	a := m.askCatalog(ctx, s, q.Kind, titles)
	defer func() {
		m.opds.mu.Lock()
		a.waiters--
		m.opds.mu.Unlock()
	}()
	heard := 0
	for {
		results, tags, err, more := a.said()
		select {
		case <-a.done:
			results, tags, err, _ = a.said()
			return results, tags, err
		default:
		}
		if len(results) > heard {
			heard = len(results)
			partial(results, tags)
		}
		select {
		case <-a.done:
		case <-more:
		case <-ctx.Done():
			return results, tags, ctx.Err()
		}
	}
}

// askCatalog is the answer to the titles: the one being asked or given
// lately, else a new one. A background search (it must see the catalog's
// present state) takes no late answer unless it is of a run that reuses them.
// The caller waits for it (waiters).
func (m *Manager) askCatalog(ctx context.Context, s Source, kind string, titles []string) *catalogAnswer {
	key := templateKey(s) + "\x00" + kind + "\x00" + strings.Join(titles, "\x00")
	fresh := IsBackground(ctx) && !Reusing(ctx)
	m.opds.mu.Lock()
	defer m.opds.mu.Unlock()
	if m.opds.newest == nil {
		m.opds.newest = map[int64]*catalogAnswer{}
	}
	if a, ok := m.opds.answers[key]; ok && (a.at.IsZero() || !fresh && m.now().Sub(a.at) < booksTTL) {
		a.waiters++
		m.opds.newest[s.ID] = a
		return a
	}
	if m.opds.answers == nil {
		m.opds.answers = map[string]*catalogAnswer{}
	}
	for len(m.opds.answers) >= answersKept {
		oldest, at := "", time.Time{}
		for k, a := range m.opds.answers {
			if !a.at.IsZero() && (oldest == "" || a.at.Before(at)) {
				oldest, at = k, a.at
			}
		}
		if oldest == "" {
			break // all being asked
		}
		delete(m.opds.answers, oldest)
	}
	a := &catalogAnswer{more: make(chan struct{}), done: make(chan struct{}), waiters: 1}
	m.opds.answers[key] = a
	m.opds.newest[s.ID] = a
	forget := func() { // under opds.mu: the next asker starts anew
		if m.opds.answers[key] == a {
			delete(m.opds.answers, key)
		}
	}
	// leave: nobody waits, and only further pages are left or another
	// question waits for the catalog
	leave := func(page int) bool {
		m.opds.mu.Lock()
		defer m.opds.mu.Unlock()
		if a.waiters > 0 || page == 1 && m.opds.newest[s.ID] == a {
			return false
		}
		forget() // no one joins an answer that stops short
		return true
	}
	go func() {
		defer close(a.done)
		ctx := context.WithoutCancel(ctx)
		turn := m.channelOf(&m.opds.reading, s.ID, 1)
		select {
		case turn <- struct{}{}:
			defer func() { <-turn }()
		case <-time.After(m.opdsTimeout):
			m.opds.mu.Lock()
			forget()
			m.opds.mu.Unlock()
			a.mu.Lock()
			a.err = errSourceTimeout // busy with others: says nothing of the source
			a.mu.Unlock()
			return
		}
		results, tags, whole, err := m.readCatalog(ctx, s, kind, titles,
			func(results []Result, tags map[string]directTag) {
				a.mu.Lock()
				a.results, a.tags = results, tags
				close(a.more)
				a.more = make(chan struct{})
				a.mu.Unlock()
			}, leave)
		a.mu.Lock()
		a.results, a.tags, a.err = results, tags, err
		a.mu.Unlock()
		m.opds.mu.Lock()
		defer m.opds.mu.Unlock()
		a.at = m.now()
		if err != nil || !whole {
			forget() // its first pages are kept all the same (firstPage)
		}
	}()
	return a
}
