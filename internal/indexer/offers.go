package indexer

import (
	"context"
	"errors"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/release"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer/cardigann"
)

// What the searches behind the ways.offers hook need: nobody asked for
// them, so they must cost the trackers as little as possible and never get
// in the way of a search a person runs.

// ForOffers marks ctx as the search of a title's offers: a background one
// (a source paused for FlareSolverr is left alone) that reuses the answers
// kept for reuseTTL, signs in nowhere, solves no bot check
// (cardigann.Gentle), leaves a source that failed lately alone and reads no
// release pages.
func ForOffers(ctx context.Context) context.Context {
	return cardigann.Gentle(Reuse(Background(ctx)))
}

type cacheOnlyKey struct{}

// CacheOnly marks ctx (made by ForOffers) as a search that asks no source
// at all: it scores what the sources already answered, and reports the
// others as not answering.
func CacheOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, cacheOnlyKey{}, true)
}

// IsCacheOnly reports whether ctx was made by CacheOnly.
func IsCacheOnly(ctx context.Context) bool {
	_, ok := ctx.Value(cacheOnlyKey{}).(bool)
	return ok
}

// errNotAsked: a source a search left alone (CacheOnly, or a source that
// failed lately and is not tried for offers).
var errNotAsked = errors.New("indexer: the source was not asked")

// userSearch counts a search a person waits for, until the returned
// function is called (see Idle).
func (m *Manager) userSearch() func() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.users == 0 {
		m.idle = make(chan struct{})
	}
	m.users++
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.users--; m.users == 0 {
			close(m.idle)
		}
	}
}

// Idle waits until no search a person waits for runs (a search nobody
// waits on goes after them); the error is ctx's.
func (m *Manager) Idle(ctx context.Context) error {
	for {
		m.mu.Lock()
		users, idle := m.users, m.idle
		m.mu.Unlock()
		if users == 0 {
			return ctx.Err()
		}
		select {
		case <-idle:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// StartSources is the fewest sources a release is taken to start with by
// itself (the favourite studio's threshold, and the offers').
const StartSources = 2

// Named is a release known by its name alone (a chosen or pinned one):
// what Search would have read in it.
func Named(title string) ScoredRelease {
	r := ScoredRelease{Info: release.Parse(title)}
	r.Title = title
	r.Tracks = parseTracks(title, r.Info)
	return r
}

// PictureRange is what a release named title says of its picture: hdr (a
// Dolby Vision one only with an HDR10 or HLG layer named too) and dv. dv
// without hdr is what DolbyVisionOnly tells: profile 5.
func PictureRange(title string, info release.Info) (hdr, dv bool) {
	if reDV.MatchString(title) {
		return reHDR.MatchString(title), true
	}
	return info.HDR || reHDR.MatchString(title), false
}
