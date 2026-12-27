package cardigann

import (
	"context"
	"errors"
	"testing"
)

// A gentle search signs in nowhere: not at first, and not again when the
// site drops the session.
func TestGentleSignsInNowhere(t *testing.T) {
	srv, good, checks := cookieSite(t)
	good.Store(true)
	r := &Runner{Def: mustParse(t, cookieLoginDef), Settings: map[string]string{"sitelink": srv.URL + "/", "cookie": "bb_session=x"}, HTTP: newClient(t)}
	ctx := context.Background()
	if _, err := r.Search(Gentle(ctx), Query{Keywords: "x"}); !errors.Is(err, ErrNotReady) || checks.Load() != 0 {
		t.Fatalf("without a session: %v, %d sign-ins", err, checks.Load())
	}
	if _, err := r.Search(ctx, Query{Keywords: "x"}); err != nil || checks.Load() != 1 {
		t.Fatalf("signing in: %v, %d", err, checks.Load())
	}
	if res, err := r.Search(Gentle(ctx), Query{Keywords: "x"}); err != nil || len(res) != 1 || checks.Load() != 1 {
		t.Fatalf("with a good session: %v %v, %d", res, err, checks.Load())
	}
}
