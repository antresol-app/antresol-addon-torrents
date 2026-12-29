package find

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/i18n"
	"github.com/antresol-app/antresol-addon-torrents/internal/httpx"
	"github.com/antresol-app/antresol/addonkit"
)

// approveTimeout bounds approving the kids' requests after an admin's add.
const approveTimeout = 10 * time.Second

// POST /api/acquire: the add. Any adult picks a release; the file lists
// of the track step and a download onto a full disk stay admin-only. The
// owner is the profile (organize's import owner). After an admin's
// download, the kids' requests of it are approved.
//
// A film or a series may come with its own .torrent file in place of a
// release link: "file", the file as base64 (a browser extension fetched
// it with the tracker page's sign-in), at most maxTorrentFile decoded.
func (h *handlers) acquire(w http.ResponseWriter, r *http.Request) {
	var in struct {
		acquire.AcquireRequest
		File string `json:"file"`
	}
	if !decodeAcquire(w, r, &in) {
		return
	}
	req := in.AcquireRequest
	if !h.titleVisible(w, r, req.Kind, req.TMDBID) {
		return
	}
	if in.File != "" {
		file, ok := torrentFile(w, r, in.File)
		if !ok {
			return
		}
		req.TorrentFile = file
	}
	switch req.Quality {
	case "", "720p", "1080p", "2160p":
		req.Resolution = req.Quality
	default:
		httpx.WriteErr(w, r, http.StatusBadRequest, "Неизвестное качество")
		return
	}
	res, err := h.acquireAs(r.Context(), user(r), h.myLanguages(r), req)
	if err != nil {
		httpx.AcquireErr(w, r, "find", "acquire", err)
		return
	}
	res.Note = i18n.Localize(r.Context(), res.Note)
	addonkit.WriteJSON(w, http.StatusOK, res)
}

// acquireAs is the add for profile u (whose «Языки» are mine): the
// request gets its owner and languages, a non-admin's link is checked, and
// what follows a start runs: the holds go out, «Выбрать другую раздачу»
// replaces the title's unfinished download, an admin's download approves
// the kids' requests of the title. The note is left in Russian.
func (h *handlers) acquireAs(ctx context.Context, u addonkit.User, mine []string, req acquire.AcquireRequest) (acquire.AcquireResult, error) {
	return h.acquireFor(ctx, u, mine, req, false)
}

// acquireFor is acquireAs; offered: the release was not chosen by hand (an
// app started the best offer by itself), so no choice is kept for it.
func (h *handlers) acquireFor(ctx context.Context, u addonkit.User, mine []string, req acquire.AcquireRequest, offered bool) (acquire.AcquireResult, error) {
	req.UserID, req.UserUID = u.ID, u.UID
	req.Langs = mine
	req.Force = req.Force && u.IsAdmin // only an admin may download onto a full disk
	if !u.IsAdmin {
		req.Files = nil
		req.CheckLink = true
	}
	chosen := h.chosenStream(req)
	applied := false
	if !chosen {
		req, applied = h.applyChoice(ctx, u, req)
	}
	res, err := h.Acquire.Acquire(ctx, req)
	if err != nil && applied && ctx.Err() == nil {
		// the release chosen before is gone or has nobody to share it: the
		// server picks, as it did before anyone chose
		slog.Info("find: the chosen release did not start, the server picks", "kind", req.Kind, "tmdbId", req.TMDBID, "err", err)
		req.ReleaseLink, req.SourceID = "", 0
		res, err = h.Acquire.Acquire(ctx, req)
	}
	if err != nil {
		return res, err
	}
	if chosen && !offered {
		h.recordChoice(ctx, u, req, res)
	}
	if h.Added != nil {
		h.Added()
	}
	if req.Replace && req.Mode == acquire.ModeDownload && (req.Kind == acquire.KindMovie || req.Kind == acquire.KindSeries) {
		// «Выбрать другую раздачу»: the old unfinished download goes once the new one is in
		if _, err := h.Acquire.CancelTitle(ctx, req.Kind, req.TMDBID, req.Season, res.InfoHash); err != nil {
			slog.Warn("find: replace download", "kind", req.Kind, "tmdbId", req.TMDBID, "err", err)
		}
	}
	if u.IsAdmin && req.Mode == acquire.ModeDownload && h.Approve != nil {
		// «Одобрить» of «Запросы» is this download (from there or from anywhere)
		// (the download runs whatever the tab does next: so does the approve)
		a := addonkit.ApproveRequest{AdminID: u.ID, Kind: req.Kind, TMDBID: req.TMDBID, ExtID: req.ExtID, Title: req.Title, Artist: req.Artist}
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), approveTimeout)
		_, err := h.Approve(actx, a)
		cancel()
		if err != nil {
			slog.Warn("find: approve requests", "kind", req.Kind, "tmdbId", req.TMDBID, "extId", req.ExtID, "err", err)
		}
	}
	return res, nil
}

// titleProgress is a title's progress as the route answers it: the hint
// line in the profile's language beside the service's fields; the
// tracker's own words (trackerError) go to admins only.
type titleProgress struct {
	acquire.TitleProgress
	Hint string `json:"hint,omitempty"`
}

// GET /api/acquire/progress?kind=movie|series&tmdbId=N[&season=S] → the
// title's download progress (200), or 204 when nothing is downloading.
func (h *handlers) titleProgress(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tmdbID, err1 := strconv.Atoi(q.Get("tmdbId"))
	season := 0
	var err2 error
	if v := q.Get("season"); v != "" {
		season, err2 = strconv.Atoi(v)
	}
	kind := q.Get("kind")
	if err1 != nil || err2 != nil || tmdbID <= 0 || season < 0 || (kind != acquire.KindMovie && kind != acquire.KindSeries) {
		httpx.WriteErr(w, r, http.StatusBadRequest, "Неизвестный фильм или сериал")
		return
	}
	p, ok := h.Acquire.TitleProgress(r.Context(), kind, tmdbID, season)
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	addonkit.WriteJSON(w, http.StatusOK, progressFor(r, p))
}

// progressFor is p as the profile of r sees it: the hint in its language,
// the source's own words for an admin only.
func progressFor(r *http.Request, p acquire.TitleProgress) titleProgress {
	out := titleProgress{TitleProgress: p}
	if p.Status == "active" {
		if hint := acquire.StallHint(p.Stalled, p.Liveness, p.TrackerErrorKind); hint != nil {
			out.Hint = hint.RU
			if i18n.FromContext(r.Context()) == i18n.EN {
				out.Hint = hint.EN
			}
		}
	}
	if !user(r).IsAdmin {
		out.TrackerError = ""
	}
	return out
}

// maxBatch is the most titles one batch asks about (a search's cards).
const maxBatch = 100

// GET /api/acquire/progress/batch?t=kind:tmdbId[:season]&t=… → {"<t>":
// progress} of the titles with something downloading (a search's cards
// in one request, each as /api/acquire/progress answers it).
func (h *handlers) titlesProgress(w http.ResponseWriter, r *http.Request) {
	ts := r.URL.Query()["t"]
	if len(ts) == 0 || len(ts) > maxBatch {
		httpx.WriteErr(w, r, http.StatusBadRequest, "Неизвестный фильм или сериал")
		return
	}
	byKey := map[acquire.TitleKey]string{}
	keys := make([]acquire.TitleKey, 0, len(ts))
	for _, t := range ts {
		k, ok := parseTitleKey(t)
		if !ok {
			httpx.WriteErr(w, r, http.StatusBadRequest, "Неизвестный фильм или сериал")
			return
		}
		if _, seen := byKey[k]; !seen {
			byKey[k] = t
			keys = append(keys, k)
		}
	}
	out := map[string]titleProgress{}
	for k, p := range h.Acquire.TitlesProgress(r.Context(), keys) {
		if t, ok := byKey[k]; ok {
			out[t] = progressFor(r, p)
		}
	}
	addonkit.WriteJSON(w, http.StatusOK, out)
}

// GET /api/series/{tmdbId}/downloading → {"episodes":[{season, episode,
// status, done, size}]}: the episodes that download now (the guide's rows).
func (h *handlers) episodesProgress(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("tmdbId"))
	if err != nil || id <= 0 {
		httpx.WriteErr(w, r, http.StatusBadRequest, "Неизвестный фильм или сериал")
		return
	}
	addonkit.WriteJSON(w, http.StatusOK, map[string]any{"episodes": h.Acquire.EpisodesProgress(r.Context(), id)})
}

// parseTitleKey reads "kind:tmdbId" or "kind:tmdbId:season" (a movie or a series).
func parseTitleKey(t string) (acquire.TitleKey, bool) {
	parts := strings.Split(t, ":")
	if len(parts) < 2 || len(parts) > 3 || (parts[0] != acquire.KindMovie && parts[0] != acquire.KindSeries) {
		return acquire.TitleKey{}, false
	}
	id, err := strconv.Atoi(parts[1])
	if err != nil || id <= 0 {
		return acquire.TitleKey{}, false
	}
	season := 0
	if len(parts) == 3 {
		if season, err = strconv.Atoi(parts[2]); err != nil || season < 0 {
			return acquire.TitleKey{}, false
		}
	}
	return acquire.TitleKey{Kind: parts[0], TMDBID: id, Season: season}, true
}

// POST /api/acquire/cancel {kind, tmdbId, season} → {cancelled}: stops and
// deletes a title's unfinished downloads (whoever may start one may stop
// it; finished downloads stay).
func (h *handlers) cancelTitle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Kind   string `json:"kind"`
		TMDBID int    `json:"tmdbId"`
		Season int    `json:"season"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if in.TMDBID <= 0 || in.Season < 0 || (in.Kind != acquire.KindMovie && in.Kind != acquire.KindSeries) {
		httpx.WriteErr(w, r, http.StatusBadRequest, "Неизвестный фильм или сериал")
		return
	}
	n, err := h.Acquire.CancelTitle(r.Context(), in.Kind, in.TMDBID, in.Season, "")
	if err != nil {
		httpx.AcquireErr(w, r, "find", "cancel download", err)
		return
	}
	addonkit.WriteJSON(w, http.StatusOK, map[string]int{"cancelled": n})
}

// POST /api/torrents/{ih}/promote [{force}] → {status}; status is
// waiting_space when the disk is full (force: admin only).
func (h *handlers) promote(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Force bool `json:"force"`
	}
	if r.ContentLength != 0 && !httpx.Decode(w, r, &in) {
		return
	}
	if user(r).MaxRating != "" {
		// a watched torrent of a title the profile may not see, or of none
		kind, tmdbID, _, _, ok := h.Acquire.WatchTitle(r.Context(), r.PathValue("ih"), "")
		if !ok {
			httpx.WriteErr(w, r, http.StatusNotFound, "Не найдено")
			return
		}
		if !h.titleVisible(w, r, kind, tmdbID) {
			return
		}
	}
	st, err := h.Acquire.Promote(r.Context(), r.PathValue("ih"), in.Force && user(r).IsAdmin)
	if err != nil {
		httpx.AcquireErr(w, r, "find", "promote", err)
		return
	}
	if h.Added != nil {
		h.Added() // a stream became a download: its hold
	}
	addonkit.WriteJSON(w, http.StatusOK, map[string]string{"status": st})
}

// maxTorrentFile bounds an own .torrent file (as the pinned route's own
// file); maxAcquireBody bounds the JSON that carries it as base64.
const (
	maxTorrentFile = 8 << 20
	maxAcquireBody = 12 << 20
)

// decodeAcquire reads the add's JSON, at most maxAcquireBody bytes (room
// for a file's base64); false: a 400 is written.
func decodeAcquire(w http.ResponseWriter, r *http.Request, v any) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxAcquireBody+1))
	if err == nil && len(body) > maxAcquireBody {
		httpx.WriteErr(w, r, http.StatusBadRequest, "Торрент-файл слишком большой")
		return false
	}
	if err != nil || json.Unmarshal(body, v) != nil {
		httpx.WriteErr(w, r, http.StatusBadRequest, "Неверный запрос")
		return false
	}
	return true
}

// torrentFile decodes the add's "file" (base64, padded or not), at most
// maxTorrentFile bytes; false: a 400 is written. Whether it is a torrent
// is the service's to say.
func torrentFile(w http.ResponseWriter, r *http.Request, b64 string) ([]byte, bool) {
	b64 = strings.TrimSpace(b64)
	if base64.RawStdEncoding.DecodedLen(len(strings.TrimRight(b64, "="))) > maxTorrentFile {
		httpx.WriteErr(w, r, http.StatusBadRequest, "Торрент-файл слишком большой")
		return nil, false
	}
	file, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		file, err = base64.RawStdEncoding.DecodeString(b64)
	}
	if err != nil || len(file) == 0 {
		httpx.WriteErr(w, r, http.StatusBadRequest, "Неверный запрос")
		return nil, false
	}
	return file, true
}
