package followapi

import (
	"context"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/tracking"
	"github.com/antresol-app/antresol-addon-torrents/internal/rating"
	"github.com/antresol-app/antresol/addonkit"
)

// titleVisible: u may see the tracked title t: rating.Title with the
// certification stored with it.
func titleVisible(ctx context.Context, lib Library, u addonkit.User, t tracking.Title) (bool, error) {
	return rating.Title(ctx, lib, u, t.Kind, t.TMDBID, func(context.Context) (string, error) { return t.Cert, nil })
}
