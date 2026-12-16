package find

import (
	"context"
	"log/slog"
	"strings"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/choice"
	"github.com/antresol-app/antresol/addonkit"
)

// The release a title is watched from (Deps.Choices): a stream of a film or
// a series' episode from a release chosen by hand (a link, an own .torrent
// file) is kept as the household's default release of the title and as the
// profile's own choice. A stream asked for without a release («Смотреть
// сейчас» at once, the apps' next episode) plays the profile's own choice,
// else the default, while that release holds the episode; else the server
// picks as before. Downloads and kids are not concerned: «Скачать» puts the
// files into the library, and the addon's routes are for adults only.

// chosenStream: req streams a film or a series' episode from a release
// chosen by hand.
func (h *handlers) chosenStream(req acquire.AcquireRequest) bool {
	return h.Choices != nil && watchKind(req) &&
		(strings.TrimSpace(req.ReleaseLink) != "" || req.TorrentFile != nil)
}

// watchKind: a stream of a film, or of a series' episode.
func watchKind(req acquire.AcquireRequest) bool {
	if req.Mode != acquire.ModeStream || req.TMDBID <= 0 {
		return false
	}
	return req.Kind == acquire.KindMovie || (req.Kind == acquire.KindSeries && req.Episode > 0)
}

// applyChoice gives a stream asked for without a release the one u watches
// the title from (choice.Store.For); applied false: there is none.
func (h *handlers) applyChoice(ctx context.Context, u addonkit.User, req acquire.AcquireRequest) (acquire.AcquireRequest, bool) {
	if h.Choices == nil || !watchKind(req) || strings.TrimSpace(req.ReleaseLink) != "" || req.TorrentFile != nil {
		return req, false
	}
	c, ok, err := h.Choices.For(ctx, req.Kind, req.TMDBID, u.UID, req.Season, req.Episode)
	if err != nil {
		slog.Warn("find: chosen release", "kind", req.Kind, "tmdbId", req.TMDBID, "err", err)
		return req, false
	}
	if !ok {
		return req, false
	}
	req.ReleaseLink, req.SourceID = c.Link, c.SourceID
	return req, true
}

// ownChoice: u chose a release of the title that holds the episode (it
// wins over the household's pinned release for u).
func (h *handlers) ownChoice(ctx context.Context, u addonkit.User, kind string, tmdbID, season, episode int) bool {
	if h.Choices == nil {
		return false
	}
	_, ok, err := h.Choices.Own(ctx, kind, tmdbID, u.UID, season, episode)
	if err != nil {
		slog.Warn("find: own chosen release", "kind", kind, "tmdbId", tmdbID, "err", err)
	}
	return ok
}

// recordChoice keeps the release of a stream chosen by hand (an own
// .torrent file by its magnet): the household's default and u's own. A
// series' release keeps the episodes it holds.
func (h *handlers) recordChoice(ctx context.Context, u addonkit.User, req acquire.AcquireRequest, res acquire.AcquireResult) {
	ih := strings.ToLower(res.InfoHash)
	link, src := strings.TrimSpace(req.ReleaseLink), req.SourceID
	if req.TorrentFile != nil || link == "" {
		if ih == "" {
			return
		}
		link, src = "magnet:?xt=urn:btih:"+ih, 0
	}
	c := choice.Choice{Link: link, SourceID: src, InfoHash: ih}
	if req.Kind == acquire.KindSeries {
		if h.ReleaseEpisodes == nil {
			return
		}
		c.Episodes = h.ReleaseEpisodes(ctx, req.TMDBID, req.Season, ih)
		if len(c.Episodes) == 0 {
			return // a release whose episodes are unknown is never used again
		}
	}
	if err := h.Choices.Record(ctx, req.Kind, req.TMDBID, u.UID, c); err != nil {
		slog.Warn("find: keep the chosen release", "kind", req.Kind, "tmdbId", req.TMDBID, "err", err)
	}
}
