package find

// The app search of one kind (GET /api/app/search?q=&kind=): an app asks
// for the kinds its scope shows. video is the movies and series of the plain
// search (titles); music, book and audiobook are the catalog of «Найти и
// добавить» (acquire.DiscoverMedia), each a card with «Добавить»: its step
// lists the server's pick and the releases (a card of books and audiobooks
// at once asks which of the two first), its run is the web's «На сервер».
// The last card of books is the query itself: what no catalog knows can
// still be looked for in the sources. It has no detail: the apps draw one on
// an empty cover as the author.
// The card's ref carries all the add needs, so every call stands alone.
//
// kind is one value or several separated by commas (video, music, book,
// audiobook, comic; the others are ignored). Without it, or with no known
// value, the answer is the plain search's. comic has nothing here yet.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/i18n"
	"github.com/antresol-app/antresol-addon-torrents/internal/httpx"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol/addonkit"
)

// The kinds of ?kind=.
const (
	appKindVideo = "video"
	appKindComic = "comic"
)

// searchKinds reads ?kind=: the known kinds, once each, in the order asked;
// nil when it names none (the plain search).
func searchKinds(v string) []string {
	var out []string
	for k := range strings.SplitSeq(v, ",") {
		k = strings.ToLower(strings.TrimSpace(k))
		switch k {
		case appKindVideo, acquire.KindMusic, acquire.KindBook, acquire.KindAudiobook, appKindComic:
			if !slices.Contains(out, k) {
				out = append(out, k)
			}
		}
	}
	return out
}

// appCard is a card of the search (the apps' SearchCard): one thing with
// one button.
type appCard struct {
	Ref    string `json:"ref"`
	Way    string `json:"way"`
	Label  string `json:"label"`
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Poster string `json:"poster,omitempty"`
	// LibraryItemID: the library has it (the app shows «Открыть»), and
	// LibraryKind is the page that opens it: album, book or audiobook.
	LibraryItemID int64  `json:"libraryItemId,omitempty"`
	LibraryKind   string `json:"libraryKind,omitempty"`
	// Art: the poster's shape, "portrait" (a book's cover) or "square" (an
	// album's); none: the apps' wide frame
	Art string `json:"art,omitempty"`
}

// searchByKind answers the kinds asked: titles of video, cards of the rest.
// A part that fails is left out (logged) while another answers; when all
// of them fail, the first error is the answer.
func (h *appHandlers) searchByKind(w http.ResponseWriter, r *http.Request, kinds []string) {
	titles, cards := []appTitle{}, []appCard{}
	var music, books []string
	for _, k := range kinds {
		switch k {
		case acquire.KindMusic:
			music = append(music, k)
		case acquire.KindBook, acquire.KindAudiobook:
			// books and audiobooks are one catalog: one search, one card a work
			books = append(books, k)
		}
	}
	parts := 0
	var errs []error
	if slices.Contains(kinds, appKindVideo) {
		parts++
		ts, err := h.videoTitles(r)
		if err != nil {
			errs = append(errs, err)
		} else {
			titles = ts
		}
	}
	for _, group := range [][]string{music, books} {
		if len(group) == 0 {
			continue
		}
		parts++
		cs, err := h.mediaCards(r, group)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		cards = append(cards, cs...)
	}
	if parts > 0 && len(errs) == parts {
		httpx.AcquireErr(w, r, "find", "app search", errs[0])
		return
	}
	for _, err := range errs {
		if !errors.Is(err, context.Canceled) {
			slog.Warn("find: app search part", "kinds", strings.Join(kinds, ","), "err", err)
		}
	}
	addonkit.WriteJSON(w, http.StatusOK, map[string]any{"titles": titles, "cards": cards})
}

// mediaCards are the catalog's finds of kinds (music alone, or books and
// audiobooks), searched as the first of them, each a card that may be
// added as any of them.
func (h *appHandlers) mediaCards(r *http.Request, kinds []string) ([]appCard, error) {
	cs, err := h.Acquire.DiscoverMedia(r.Context(), kinds[0], r.URL.Query().Get("q"))
	if err != nil {
		return nil, err
	}
	out := make([]appCard, 0, len(cs))
	for _, c := range cs {
		title := strings.TrimSpace(c.Title)
		if title == "" {
			continue
		}
		ref := mediaRef{K: refCard, Ks: kinds, X: c.ExtID, T: title, A: c.Subtitle, Y: c.Year, Al: c.Aliases, P: c.Poster}
		card := appCard{Ref: ref.trimmed().encode(), Way: wayKeep, Label: tr(r, "Добавить"), Title: title,
			Detail: byline(c.Subtitle, c.Year), Poster: c.Poster, Art: artOf(kinds[0])}
		if c.InLibrary && c.LibraryItemID != nil && *c.LibraryItemID > 0 {
			card.LibraryItemID, card.LibraryKind = *c.LibraryItemID, libraryKind(c.Kind)
		}
		out = append(out, card)
	}
	if q := strings.TrimSpace(r.URL.Query().Get("q")); q != "" && kinds[0] != acquire.KindMusic {
		ref := mediaRef{K: refCard, Ks: kinds, T: q}.trimmed()
		out = append(out, appCard{Ref: ref.encode(), Way: wayKeep, Label: tr(r, "Искать в источниках"), Title: ref.T, Art: artOf(kinds[0])})
	}
	return out, nil
}

// byline is «автор · год» (either alone, or nothing).
func byline(who string, year int) string {
	var parts []string
	if who = strings.TrimSpace(who); who != "" {
		parts = append(parts, who)
	}
	if year > 0 {
		parts = append(parts, strconv.Itoa(year))
	}
	return strings.Join(parts, " · ")
}

// artOf is the shape of a kind's cover.
func artOf(kind string) string {
	if kind == acquire.KindMusic {
		return "square"
	}
	return "portrait"
}

// libraryKind is the library page of a found kind (the web's cardHref).
func libraryKind(kind string) string {
	if kind == acquire.KindMusic {
		return "album"
	}
	return kind
}

// --- the card's ref ---

// The stages of a card's ref: the card itself, its kind chosen, the
// server's pick, a release.
const (
	refCard      = "m"
	refMediaKind = "mk"
	refMediaBest = "mb"
	refMediaRel  = "mr"
)

// Bounds of what a card's ref carries from the catalog.
const (
	maxRefAliases = 12
	maxRefText    = 300
)

// mediaRef is a card's ref, or a row's of its step: the work and what the
// choice so far came to.
type mediaRef struct {
	K string `json:"k"`
	// Ks: the kinds the card may be added as; D: the one chosen
	Ks []string `json:"ks"`
	D  string   `json:"d,omitempty"`
	// the work: catalog id, title, artist or author, year, other names, cover
	X  string   `json:"x,omitempty"`
	T  string   `json:"t"`
	A  string   `json:"a,omitempty"`
	Y  int      `json:"y,omitempty"`
	Al []string `json:"al,omitempty"`
	P  string   `json:"p,omitempty"`
	// a release: its link, source, name, and that it is a file as is
	L   string `json:"l,omitempty"`
	Src int64  `json:"src,omitempty"`
	N   string `json:"n,omitempty"`
	Dir bool   `json:"dir,omitempty"`
}

func (m mediaRef) encode() string {
	b, _ := json.Marshal(m)
	return base64.RawURLEncoding.EncodeToString(b)
}

// trimmed bounds the catalog's texts a ref carries.
func (m mediaRef) trimmed() mediaRef {
	cut := func(s string) string {
		if len(s) <= maxRefText {
			return s
		}
		s = s[:maxRefText]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
		return s
	}
	m.X, m.T, m.A, m.P = cut(m.X), cut(m.T), cut(m.A), cut(m.P)
	if len(m.Al) > maxRefAliases {
		m.Al = m.Al[:maxRefAliases]
	}
	for i := range m.Al {
		m.Al[i] = cut(m.Al[i])
	}
	return m
}

// kind is the kind the card is added as: the one chosen, or its only one
// ("" while there is a choice).
func (m mediaRef) kind() string {
	if m.D != "" {
		return m.D
	}
	if len(m.Ks) == 1 {
		return m.Ks[0]
	}
	return ""
}

// parseMediaRef reads a card's ref; false: it is not one.
func parseMediaRef(s string) (mediaRef, bool) {
	var m mediaRef
	if s == "" || len(s) > maxRef {
		return m, false
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &m) != nil {
		return m, false
	}
	switch m.K {
	case refCard, refMediaKind, refMediaBest, refMediaRel:
	default:
		return m, false
	}
	if strings.TrimSpace(m.T) == "" || len(m.Ks) == 0 || len(m.Ks) > 2 || m.Src < 0 || m.Y < 0 {
		return m, false
	}
	music := slices.Contains(m.Ks, acquire.KindMusic)
	for _, k := range m.Ks {
		if k != acquire.KindMusic && k != acquire.KindBook && k != acquire.KindAudiobook {
			return m, false
		}
	}
	if music && len(m.Ks) > 1 { // music is a card of its own
		return m, false
	}
	if m.D != "" && !slices.Contains(m.Ks, m.D) {
		return m, false
	}
	if (m.K == refMediaKind || m.K == refMediaBest || m.K == refMediaRel) && m.kind() == "" {
		return m, false
	}
	if (m.K == refMediaRel) != (m.L != "") {
		return m, false
	}
	return m, true
}

// readAny reads a step, run or cancel body. card is set for a card's call
// (a ref and no title); else the call is a title's, to be checked
// (checkCall). false: the answer is written.
func (h *appHandlers) readAny(w http.ResponseWriter, r *http.Request) (in appCall, card *mediaRef, ok bool) {
	if !httpx.Decode(w, r, &in) {
		return in, nil, false
	}
	if in.Kind != "" || in.TMDBID != 0 || in.Ref == "" {
		return in, nil, true
	}
	m, isCard := parseMediaRef(in.Ref)
	if !isCard {
		return in, nil, true // checkCall says what is wrong with it
	}
	if in.Way != wayKeep {
		httpx.WriteErr(w, r, http.StatusNotFound, "Не найдено") // the way is gone: the app asks again what there is
		return in, nil, false
	}
	return in, &m, true
}

// --- the card's step and run ---

// kindLabel is a kind as a row of «Что добавить».
func kindLabel(r *http.Request, kind string) string {
	switch kind {
	case acquire.KindBook:
		return tr(r, "Книга")
	case acquire.KindAudiobook:
		return tr(r, "Аудиокнига")
	}
	return tr(r, "Альбом")
}

// mediaStep: a card of two kinds asks which; then the server's pick and the
// releases of the kind.
func (h *appHandlers) mediaStep(w http.ResponseWriter, r *http.Request, m mediaRef) {
	if m.K == refMediaBest || m.K == refMediaRel {
		httpx.WriteErr(w, r, http.StatusBadRequest, "Неверный запрос") // a final row has no step
		return
	}
	kind := m.kind()
	if kind == "" {
		rows := make([]appRow, 0, len(m.Ks))
		for _, k := range m.Ks {
			next := m
			next.K, next.D = refMediaKind, k
			rows = append(rows, appRow{Ref: next.encode(), Label: kindLabel(r, k)})
		}
		addonkit.WriteJSON(w, http.StatusOK, appStep{Title: tr(r, "Что добавить"), Rows: rows})
		return
	}
	mine := h.myLanguages(r)
	// a list for a phone's step: the slow sources are not waited for
	resp, err := h.Acquire.Releases(indexer.WithSettle(r.Context(), indexer.SettleGrace, indexer.SettleCap),
		acquire.ReleaseRequest{Kind: kind, ExtID: m.X, Title: m.T, Artist: m.A, Year: m.Y, Aliases: m.Al, Langs: mine}, nil)
	if err != nil {
		httpx.AcquireErr(w, r, "find", "app media releases", err)
		return
	}
	best := m
	best.K, best.D = refMediaBest, kind
	rows := []appRow{{Ref: best.encode(), Label: tr(r, "Лучшая раздача"), Detail: tr(r, "Antresol выберет сам"), Final: true}}
	for _, rel := range resp.Releases {
		if len(rows) >= maxAppRows {
			break
		}
		link := rel.Link
		if link == "" {
			link = rel.Magnet
		}
		if link == "" {
			continue // nothing to start it by
		}
		pick := m
		pick.K, pick.D, pick.L, pick.Src, pick.Dir = refMediaRel, kind, link, rel.SourceID, rel.Direct
		if kind == acquire.KindMusic {
			pick.N = refTitle(rel.Title) // organize checks the album against it
		}
		rows = append(rows, mediaReleaseRow(r, rel, pick))
	}
	note := ""
	if n := failedNames(resp.Failed); n != "" {
		note = tr(r, "Не ответили: %s. Остальные источники проверены.", n)
	}
	addonkit.WriteJSON(w, http.StatusOK, appStep{Title: tr(r, "Раздачи"), Rows: rows, Note: note,
		Empty: tr(r, "Подходящих раздач не нашлось.")})
}

// mediaReleaseRow is a release of an album or a book as a row: its name,
// then its size, who has it and how many share it (a file has no
// sharers); the badges are the format and the language.
func mediaReleaseRow(r *http.Request, rel indexer.ScoredRelease, ref mediaRef) appRow {
	var detail []string
	if rel.Size > 0 {
		detail = append(detail, sizeText(r, rel.Size))
	}
	if rel.SourceName != "" {
		detail = append(detail, rel.SourceName)
	}
	if !rel.Direct {
		detail = append(detail, tr(r, "Раздают: %d", rel.Seeders))
	}
	var badges []string
	if rel.AudioFormat != "" {
		badges = append(badges, rel.AudioFormat)
	}
	if rel.Lang != "" {
		badges = append(badges, strings.ToUpper(rel.Lang))
	}
	return appRow{Ref: ref.encode(), Label: truncate(rel.Title, 80), Detail: strings.Join(detail, " · "), Badges: badges, Final: true}
}

// mediaRun adds the card's work as its kind: the server's pick or the
// release of the row (the web's «На сервер»).
func (h *appHandlers) mediaRun(w http.ResponseWriter, r *http.Request, m mediaRef) {
	if m.K != refMediaBest && m.K != refMediaRel {
		httpx.WriteErr(w, r, http.StatusBadRequest, "Неверный запрос") // a step's row is not a start
		return
	}
	req := acquire.AcquireRequest{Kind: m.kind(), Mode: acquire.ModeDownload, ExtID: m.X, Title: m.T, Artist: m.A, Year: m.Y,
		Aliases: m.Al, Poster: m.P, ReleaseLink: m.L, SourceID: m.Src, Direct: m.Dir, ReleaseTitle: m.N}
	res, err := h.acquireAs(r.Context(), user(r), h.myLanguages(r), req)
	if err != nil {
		httpx.AcquireErr(w, r, "find", "app media download", err)
		return
	}
	msg := tr(r, "Загрузка началась")
	if res.Status == "waiting_space" {
		msg = tr(r, "Ждёт места на диске: загрузка начнётся, когда освободится место.")
	}
	if note := i18n.Localize(r.Context(), res.Note); note != "" {
		msg += " " + note
	}
	addonkit.WriteJSON(w, http.StatusOK, map[string]string{"done": msg})
}
