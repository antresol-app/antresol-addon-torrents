package followapi

import (
	"context"
	"fmt"
	"strings"

	"github.com/antresol-app/antresol-addon-torrents/internal/choice"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/tracking"
	"github.com/antresol-app/antresol-addon-torrents/internal/pinned"
	"github.com/antresol-app/antresol/addonkit"
)

// PlayPinned is «Смотреть» of {season, episode} (a film: neither) from the
// title's pinned release as u, what POST pinned/{kind}/{tmdbId}/play does
// without its HTTP: the stream's file becomes u's input, and its id comes
// back. found false: the title has no pin u may see, and nothing was
// started (the caller falls back to the server's own pick). The errors are
// those of the acquire and watch services, for their writers.
func (d Deps) PlayPinned(ctx context.Context, u addonkit.User, kind string, tmdbID int64, season, episode int) (id string, found bool, err error) {
	if d.Acquire == nil || d.Watch == nil {
		return "", false, nil
	}
	p := &pinnedAPI{d}
	t, pin, has, err := d.visiblePin(ctx, u, kind, tmdbID)
	if err != nil || !has {
		return "", false, err
	}
	req, err := streamRequest(u, kind, t, pin, season, episode)
	if err != nil {
		return "", true, fmt.Errorf("pinned play source: %w", err)
	}
	out, err := p.Acquire.Acquire(ctx, req)
	if err != nil {
		return "", true, err
	}
	p.added()
	id, err = p.Watch(ctx, u, strings.ToLower(out.InfoHash), out.FileIndex)
	return id, true, err
}

// PinnedLink is the link the title's pinned release streams from (as
// PlayPinned starts it) when u may see the title; found false: no pin.
func (d Deps) PinnedLink(ctx context.Context, u addonkit.User, kind string, tmdbID int64) (link string, found bool, err error) {
	_, pin, has, err := d.visiblePin(ctx, u, kind, tmdbID)
	if err != nil || !has {
		return "", false, err
	}
	link, _, err = pinLink(pin)
	if err != nil {
		return "", false, fmt.Errorf("pinned link: %w", err)
	}
	return link, true, nil
}

// PinnedRelease is the release the title's pin plays when u may see the
// title and it holds {season, episode} (a film, or the series as a whole:
// neither); found false: no such pin. A pin whose files name no episode is
// taken to hold it, as PlayPinned takes it.
func (d Deps) PinnedRelease(ctx context.Context, u addonkit.User, kind string, tmdbID int64, season, episode int) (c choice.Choice, found bool, err error) {
	t, pin, has, err := d.visiblePin(ctx, u, kind, tmdbID)
	if err != nil || !has {
		return choice.Choice{}, false, err
	}
	if kind != "movie" && episode > 0 {
		if held := d.Pins.Episodes(ctx, t, pin.Files, nil); len(held) > 0 {
			if _, ok := held[[2]int{season, episode}]; !ok {
				return choice.Choice{}, false, nil
			}
		}
	}
	link, src, err := pinLink(pin)
	if err != nil {
		return choice.Choice{}, false, fmt.Errorf("pinned release: %w", err)
	}
	return choice.Choice{Link: link, SourceID: src, InfoHash: pin.InfoHash, ReleaseTitle: pin.ReleaseTitle}, true, nil
}

// visiblePin is the tracked title's pin when u may see the title; has
// false: the title is untracked, hidden from u, or has no pin.
func (d Deps) visiblePin(ctx context.Context, u addonkit.User, kind string, tmdbID int64) (tracking.Title, pinned.Pin, bool, error) {
	if d.Pins == nil || d.Pins.Tracking == nil || d.Library == nil {
		return tracking.Title{}, pinned.Pin{}, false, nil
	}
	t, tracked, err := d.Pins.Tracking.TitleByTMDB(ctx, kind, tmdbID)
	if err != nil {
		return tracking.Title{}, pinned.Pin{}, false, fmt.Errorf("pinned title: %w", err)
	}
	if !tracked {
		return tracking.Title{}, pinned.Pin{}, false, nil // nobody pins an untracked title
	}
	ok, err := titleVisible(ctx, d.Library, u, t)
	if err != nil {
		return tracking.Title{}, pinned.Pin{}, false, fmt.Errorf("pinned gate: %w", err)
	}
	if !ok {
		return tracking.Title{}, pinned.Pin{}, false, nil // a hidden title is not told apart
	}
	pin, has, err := d.Pins.ByTitle(ctx, t.ID)
	if err != nil {
		return tracking.Title{}, pinned.Pin{}, false, fmt.Errorf("pinned get: %w", err)
	}
	return t, pin, has, nil
}
