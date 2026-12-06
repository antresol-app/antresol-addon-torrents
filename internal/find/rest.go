package find

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/httpx"
	"github.com/antresol-app/antresol/addonkit"
)

// CodeUnavailable is the "code" of the 503 of a series' rest the server
// cannot tell now (TMDB or the library does not answer, or TMDB has no key):
// the web recognises it and goes on with choosing one season.
const CodeUnavailable = "unavailable"

// GET /api/series/{tmdbId}/rest (the web's x/series/{tmdbId}/rest): what of a
// series is left to download: its aired seasons with what the library has,
// what downloads and what is missing, and the quality of the rest
// (acquire.SeriesRest). Any adult profile, as the download itself.
//
//	{"seasons":[{"season":1,"aired":10,"have":6,"pending":1,"status":"partial","missing":[8,9,10]}],
//	 "quality":"1080p","qualityFrom":"library"}
//
// Errors are the usual {"error"}: 400 for a bad id, 404 for a series TMDB
// does not have, 503 with {"code": CodeUnavailable} when it cannot be told.
func (h *handlers) seriesRest(w http.ResponseWriter, r *http.Request) {
	id, ok := httpx.IDParam(w, r, "tmdbId")
	if !ok {
		return
	}
	st, err := h.SeriesRest(r.Context(), int(id))
	if err != nil {
		if msg, ok := acquire.UserMessage(err); ok && errors.Is(err, acquire.ErrUnavailable) {
			if r.Context().Err() == nil {
				slog.Warn("find: series rest", "tmdbId", id, "err", err)
				addonkit.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": httpx.Message(r, msg, err), "code": CodeUnavailable})
			}
			return
		}
		httpx.AcquireErr(w, r, "find", "series rest", err)
		return
	}
	addonkit.WriteJSON(w, http.StatusOK, st)
}
