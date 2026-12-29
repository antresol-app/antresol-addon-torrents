// Package rating is the profile's rating limit (X-Antresol-User maxRating)
// on the addon's own routes: a title or an item above it, or video without
// a known rating, is hidden from the profile (404 «Не найдено», or left out
// of a list), as the core hides it. The rule is the core's
// library.RatingAllowed (corecopy).
package rating

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/library"
	"github.com/antresol-app/antresol/addonkit"
)

// Library is what the gate reads of the core's library
// (coreadapt.Library).
type Library interface {
	Item(ctx context.Context, id int64) (library.Item, error)
	ItemByTMDB(ctx context.Context, kind string, tmdbID int64) (library.Item, error)
}

// Item: u may see the library item it (library.Repo.Visible): an episode by
// its series' rating.
func Item(ctx context.Context, lib Library, u addonkit.User, it library.Item) (bool, error) {
	if u.MaxRating == "" {
		return true, nil
	}
	for i := 0; i < 4 && library.HasRatedParent(it.Kind) && it.ParentID != 0; i++ {
		p, err := lib.Item(ctx, it.ParentID)
		if err != nil {
			return false, err
		}
		it = p
	}
	return library.RatingAllowed(u.MaxRating, it), nil
}

// Title: u may see the movie or series (the core's trackGate): one in the
// library by its item's rating, else by its certification (cert); a title
// without one is hidden from a limited profile. nil lib: no library.
func Title(ctx context.Context, lib Library, u addonkit.User, kind string, tmdbID int64, cert func(context.Context) (string, error)) (bool, error) {
	if u.MaxRating == "" {
		return true, nil
	}
	if lib != nil {
		it, err := lib.ItemByTMDB(ctx, kind, tmdbID)
		switch {
		case err == nil:
			return Item(ctx, lib, u, it)
		case !errors.Is(err, library.ErrNotFound):
			return false, err
		}
	}
	if u.IsKid {
		return false, nil
	}
	c, err := cert(ctx)
	if err != nil || c == "" {
		return false, err
	}
	return library.RatingAllowed(u.MaxRating, library.Item{Kind: kind, Rating: c}), nil
}

const (
	// certKeep is how long a certification from TMDB is remembered.
	certKeep = 24 * time.Hour
	// maxCerts bounds the remembered ones.
	maxCerts = 4096
	// filterAtOnce is how many titles of a list are looked up at a time.
	filterAtOnce = 8
)

// Gate answers for titles known only by their TMDB id. A nil Gate hides
// everything from a limited profile.
type Gate struct {
	Library Library
	// Cert is a title's certification, "" = none
	// (acquire.Service.TitleRating).
	Cert func(ctx context.Context, kind string, tmdbID int) (string, error)

	mu    sync.Mutex
	certs map[certKey]certEntry
}

type certKey struct {
	kind string
	id   int
}

type certEntry struct {
	cert string
	at   time.Time
}

// Title: u may see the movie or series.
func (g *Gate) Title(ctx context.Context, u addonkit.User, kind string, tmdbID int) (bool, error) {
	if u.MaxRating == "" {
		return true, nil
	}
	if g == nil {
		return false, nil
	}
	return Title(ctx, g.Library, u, kind, int64(tmdbID), func(ctx context.Context) (string, error) { return g.cert(ctx, kind, tmdbID) })
}

func (g *Gate) cert(ctx context.Context, kind string, tmdbID int) (string, error) {
	if g.Cert == nil {
		return "", nil
	}
	k := certKey{kind, tmdbID}
	g.mu.Lock()
	e, ok := g.certs[k]
	g.mu.Unlock()
	if ok && time.Since(e.at) < certKeep {
		return e.cert, nil
	}
	c, err := g.Cert(ctx, kind, tmdbID)
	if err != nil {
		return "", err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.certs == nil || len(g.certs) >= maxCerts {
		g.certs = map[certKey]certEntry{}
	}
	g.certs[k] = certEntry{c, time.Now()}
	return c, nil
}

// Filter is list without the titles u may not see (title: an entry's kind
// and TMDB id). One whose rating cannot be told now is left out.
func Filter[T any](ctx context.Context, g *Gate, u addonkit.User, list []T, title func(T) (kind string, tmdbID int)) []T {
	if u.MaxRating == "" {
		return list
	}
	ok := make([]bool, len(list))
	slots := make(chan struct{}, filterAtOnce)
	var wg sync.WaitGroup
	for i, v := range list {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			kind, id := title(v)
			see, err := g.Title(ctx, u, kind, id)
			ok[i] = see && err == nil
		}()
	}
	wg.Wait()
	out := make([]T, 0, len(list))
	for i, v := range list {
		if ok[i] {
			out = append(out, v)
		}
	}
	return out
}
