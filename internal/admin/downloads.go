package admin

import (
	"context"
	"log"
	"net/http"
	"strconv"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/httpx"
	"github.com/antresol-app/antresol/addonkit"
)

// downloads: «Загрузки» (the torrents list and its actions) and the
// engine's connectivity («Входящие подключения»).
type downloads struct{ Deps }

// GET /api/admin/torrents
func (d *downloads) list(w http.ResponseWriter, r *http.Request) {
	vs := acquire.LocalizeTorrents(r.Context(), d.Acquire.Torrents())
	if vs == nil {
		vs = []acquire.TorrentView{}
	}
	d.markWatched(r.Context(), userID(r), vs)
	addonkit.WriteJSON(w, http.StatusOK, vs)
}

// markWatched sets Watched of the movie and series torrents for the
// profile; without Deps.Watched, without a profile (uid <= 0: the request
// carried no X-Antresol-User, and the core refuses a lookup for no
// profile), or on a failed lookup, it stays unset (only a filter hint).
func (d *downloads) markWatched(ctx context.Context, uid int64, vs []acquire.TorrentView) {
	if d.Watched == nil || uid <= 0 {
		return
	}
	ids := d.Acquire.VideoItems(ctx)
	var items, series []int64
	for i := range vs {
		if id, ok := ids[vs[i].InfoHash]; ok {
			if vs[i].Kind == acquire.KindSeries {
				series = append(series, id)
			} else {
				items = append(items, id)
			}
		}
	}
	if len(items)+len(series) == 0 {
		return
	}
	watched, err := d.Watched(ctx, uid, items, series)
	if err != nil {
		log.Printf("admin: torrents watched: %v", err)
		return
	}
	for i := range vs {
		if id, ok := ids[vs[i].InfoHash]; ok {
			w := watched[id]
			vs[i].Watched = &w
		}
	}
}

// POST /api/admin/torrents/{ih}/{pause|resume|organize|organize-force|dismiss-note|promote|release}
func (d *downloads) action(w http.ResponseWriter, r *http.Request) {
	ih := r.PathValue("ih")
	var f func(context.Context, string) error
	switch r.PathValue("action") {
	case "pause":
		f = d.Acquire.Pause
	case "resume":
		f = d.Acquire.Resume
	case "organize":
		f = d.Acquire.RetryOrganize
	case "organize-force":
		f = d.Acquire.ForceOrganize
	case "dismiss-note":
		f = d.Acquire.DismissAutoNote
	case "release": // «Отпустить сейчас»
		f = d.Acquire.ReleaseNow
	case "promote":
		d.promote(w, r, ih)
		return
	default:
		http.NotFound(w, r)
		return
	}
	if err := f(r.Context(), ih); err != nil {
		httpx.AcquireErr(w, r, "admin", "torrent action", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// promote: {"force": bool} (optional body) → {"status": …}.
func (d *downloads) promote(w http.ResponseWriter, r *http.Request, ih string) {
	var in struct {
		Force bool `json:"force"`
	}
	if r.ContentLength != 0 && !httpx.Decode(w, r, &in) {
		return
	}
	st, err := d.Acquire.Promote(r.Context(), ih, in.Force)
	if err != nil {
		httpx.AcquireErr(w, r, "admin", "promote", err)
		return
	}
	addonkit.WriteJSON(w, http.StatusOK, map[string]string{"status": st})
}

// PUT /api/admin/torrents/{ih}/keep-listed {"on": bool} → 204: «Не
// отпускать» of the torrent.
func (d *downloads) keepListed(w http.ResponseWriter, r *http.Request) {
	var in struct {
		On *bool `json:"on"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if in.On == nil {
		httpx.WriteErr(w, r, http.StatusBadRequest, "Неверный запрос")
		return
	}
	if err := d.Acquire.SetKeepListed(r.Context(), r.PathValue("ih"), *in.On); err != nil {
		httpx.AcquireErr(w, r, "admin", "keep listed", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /api/admin/torrents/{ih}?data=1 deletes the data too (the old
// build's deleteData=true is still read); otherwise the data stays.
func (d *downloads) remove(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	del := q.Get("data") == "1" || q.Get("deleteData") == "true"
	if err := d.Acquire.Remove(r.Context(), r.PathValue("ih"), del); err != nil {
		httpx.AcquireErr(w, r, "admin", "remove torrent", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// GET /api/admin/torrents/{ih}/status?file=N
func (d *downloads) status(w http.ResponseWriter, r *http.Request) {
	file := -1
	if v := r.URL.Query().Get("file"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			file = n
		}
	}
	st, err := d.Acquire.TorrentStatus(r.PathValue("ih"), file)
	if err != nil {
		httpx.AcquireErr(w, r, "admin", "torrent status", err)
		return
	}
	addonkit.WriteJSON(w, http.StatusOK, st)
}

// GET /api/admin/engine → torrent.Connectivity; 204 when the engine cannot
// tell.
func (d *downloads) engine(w http.ResponseWriter, r *http.Request) {
	c, ok := d.Acquire.Connectivity()
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	addonkit.WriteJSON(w, http.StatusOK, c)
}

// GET /api/admin/history: «История», newest first (acquire.History).
func (d *downloads) history(w http.ResponseWriter, r *http.Request) {
	h, err := d.Acquire.History(r.Context())
	if err != nil {
		httpx.InternalErr(w, r, "admin", "history", err)
		return
	}
	if h == nil {
		h = []acquire.HistoryEntry{}
	}
	addonkit.WriteJSON(w, http.StatusOK, h)
}

// DELETE /api/admin/history/{ih}: «Убрать из истории»; the library's
// files stay.
func (d *downloads) forgetHistory(w http.ResponseWriter, r *http.Request) {
	if err := d.Acquire.ForgetHistory(r.Context(), r.PathValue("ih")); err != nil {
		httpx.AcquireErr(w, r, "admin", "forget history", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /api/admin/history: «Очистить историю»; the files stay.
func (d *downloads) clearHistory(w http.ResponseWriter, r *http.Request) {
	if err := d.Acquire.ClearHistory(r.Context()); err != nil {
		httpx.InternalErr(w, r, "admin", "clear history", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
