package find

import (
	"net/http"
	"strconv"

	"github.com/antresol-app/antresol-addon-torrents/internal/httpx"
)

// GET /api/app/cover?c=: the picture of a card found in the household's book
// catalogs. The app may be far from home and the catalog at home, so the
// addon reads it. c is a key the search gave, never an address.
func (h *appHandlers) cover(w http.ResponseWriter, r *http.Request) {
	if h.d.Cover == nil {
		http.NotFound(w, r)
		return
	}
	data, ctype, err := h.d.Cover(r.Context(), r.URL.Query().Get("c"))
	if err != nil {
		httpx.WriteErr(w, r, http.StatusNotFound, "Не найдено")
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", ctype)
	hd.Set("Content-Length", strconv.Itoa(len(data)))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Cache-Control", "private, max-age=604800")
	_, _ = w.Write(data)
}
