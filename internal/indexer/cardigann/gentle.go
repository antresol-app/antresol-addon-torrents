package cardigann

import (
	"context"
	"errors"
)

type gentleKey struct{}

// Gentle marks ctx as a search that costs a site as little as it can: it
// works only with what the runner already has. It signs in nowhere (neither
// a first sign-in nor one again after a dropped session) and asks no
// FlareSolverr; where one of the two would be needed it ends with
// ErrNotReady, and nothing is held against the source.
func Gentle(ctx context.Context) context.Context {
	return context.WithValue(ctx, gentleKey{}, true)
}

// IsGentle reports whether ctx was made by Gentle.
func IsGentle(ctx context.Context) bool {
	_, ok := ctx.Value(gentleKey{}).(bool)
	return ok
}

// ErrNotReady: a gentle search needed a sign-in or a bot check's solve.
var ErrNotReady = errors.New("cardigann: the site needs a sign-in or a bot check first")
