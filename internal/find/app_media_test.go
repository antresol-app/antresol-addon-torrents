package find

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
)

func (a *appAcq) DiscoverMedia(_ context.Context, kind, q string) ([]acquire.Candidate, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mediaAsked = append(a.mediaAsked, kind+":"+q)
	if a.mediaErr != nil {
		return nil, a.mediaErr
	}
	out := make([]acquire.Candidate, 0, len(a.media))
	for _, c := range a.media {
		c.Kind = kind // the catalog answers in the kind asked
		out = append(out, c)
	}
	return out, nil
}

// books is a catalog answer: a work the library has, one with only an
// author, one with only a year, one without a title.
func books() []acquire.Candidate {
	id := int64(41)
	return []acquire.Candidate{
		{ExtID: "OL1W", Title: "Преступление и наказание", Subtitle: "Фёдор Достоевский", Year: 1866,
			Poster: "https://covers.example/b/id/1-L.jpg", Aliases: []string{"Crime and Punishment"}, InLibrary: true, LibraryItemID: &id},
		{ExtID: "OL2W", Title: "Идиот", Subtitle: "Фёдор Достоевский"},
		{Title: "Бесы", Year: 1872},
		{Title: "  "},
	}
}

type searchAnswer struct {
	Titles []map[string]any `json:"titles"`
	Cards  []struct {
		Ref, Way, Label, Title, Detail, Poster string
		LibraryItemID                          int64  `json:"libraryItemId"`
		LibraryKind                            string `json:"libraryKind"`
		Art                                    string
	} `json:"cards"`
}

func (e *appEnv) search(t *testing.T, query, user string) (int, string, searchAnswer) {
	t.Helper()
	w := e.call("GET", "/api/app/search?"+query, user, "")
	var a searchAnswer
	if w.Code == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
			t.Fatalf("not JSON: %s", w.Body)
		}
	}
	return w.Code, strings.TrimSpace(w.Body.String()), a
}

// No kind, an empty one or one the addon does not know: the search of
// before, to the byte (an app that sends no kind sees no change).
func TestAppSearch_NoKindUnchanged(t *testing.T) {
	const want = `{"titles":[` +
		`{"kind":"movie","tmdbId":603,"title":"Матрица","year":1999,"poster":"https://img.example/w342/m.jpg","overview":"Хакер","inLibrary":true,"libraryItemId":77},` +
		`{"kind":"series","tmdbId":5,"title":"Без года","inLibrary":false}]}`
	for _, q := range []string{"q=matrix", "q=matrix&kind=", "q=matrix&kind=podcast", "q=matrix&kind=%20,%20"} {
		e := newAppEnv(t)
		e.acq.media = books()
		code, body, _ := e.search(t, q, adultU)
		if code != 200 || body != want {
			t.Errorf("%s: %d %s", q, code, body)
		}
		if len(e.acq.mediaAsked) != 0 {
			t.Errorf("%s: the catalog was asked: %v", q, e.acq.mediaAsked)
		}
	}
}

// kind=video: the same titles, and no cards.
func TestAppSearch_KindVideo(t *testing.T) {
	e := newAppEnv(t)
	e.acq.media = books()
	code, body, a := e.search(t, "q=matrix&kind=video", adultU)
	if code != 200 || len(a.Titles) != 2 || a.Titles[0]["tmdbId"] != float64(603) || !strings.HasPrefix(body, `{"cards":[],"titles":[`) {
		t.Fatalf("%d %s", code, body)
	}
	if len(e.acq.mediaAsked) != 0 {
		t.Fatalf("catalog asked: %v", e.acq.mediaAsked)
	}
}

// The books scope: one catalog search for both kinds, a card a work, no
// titles (TMDB is not asked).
func TestAppSearch_KindBooksCards(t *testing.T) {
	e := newAppEnv(t)
	e.acq.media = books()
	code, body, a := e.search(t, "q="+strings.ReplaceAll("преступление и наказание", " ", "+")+"&kind=book,audiobook", adultU)
	if code != 200 || len(a.Titles) != 0 || !strings.HasSuffix(body, `"titles":[]}`) {
		t.Fatalf("%d %s", code, body)
	}
	if strings.Join(e.acq.mediaAsked, "|") != "book:преступление и наказание" {
		t.Fatalf("catalog asked: %v", e.acq.mediaAsked)
	}
	if e.acq.tmdbLang != "" {
		t.Fatal("TMDB was asked")
	}
	if len(a.Cards) != 4 { // and the query itself, last
		t.Fatalf("cards: %+v", a.Cards)
	}
	c := a.Cards[0]
	if c.Way != "keep" || c.Label != "Добавить" || c.Title != "Преступление и наказание" || c.Detail != "Фёдор Достоевский · 1866" ||
		c.Poster != "https://covers.example/b/id/1-L.jpg" || c.LibraryItemID != 41 || c.LibraryKind != "book" || c.Art != "portrait" || c.Ref == "" {
		t.Fatalf("card 0: %+v", c)
	}
	// not in the library: no item, no kind; the byline is what there is
	if c := a.Cards[1]; c.Detail != "Фёдор Достоевский" || c.LibraryItemID != 0 || c.LibraryKind != "" || c.Poster != "" {
		t.Fatalf("card 1: %+v", c)
	}
	if c := a.Cards[2]; c.Detail != "1872" {
		t.Fatalf("card 2: %+v", c)
	}
	// the exact shape of a card not in the library: nothing an app does not read
	var raw struct{ Cards []map[string]any }
	_ = json.Unmarshal([]byte(body), &raw)
	keys := []string{}
	for k := range raw.Cards[1] {
		keys = append(keys, k)
	}
	if len(keys) != 6 {
		t.Fatalf("card 1 fields: %v", raw.Cards[1])
	}
	// the card's ref is a work of both kinds
	m, ok := parseMediaRef(c.Ref)
	if !ok || m.K != refCard || strings.Join(m.Ks, ",") != "book,audiobook" || m.T != "Преступление и наказание" ||
		m.A != "Фёдор Достоевский" || m.Y != 1866 || m.X != "OL1W" || strings.Join(m.Al, "|") != "Crime and Punishment" {
		t.Fatalf("ref: %+v %v", m, ok)
	}
	// in English
	_, _, en := e.search(t, "q=x&kind=book", `{"id":5,"lang":"en"}`)
	if len(en.Cards) == 0 || en.Cards[0].Label != "Add" {
		t.Fatalf("en: %+v", en.Cards)
	}
}

// Audiobooks alone are searched as audiobooks: the library item is one.
func TestAppSearch_KindAudiobookAndMusic(t *testing.T) {
	e := newAppEnv(t)
	e.acq.media = books()[:1]
	_, _, a := e.search(t, "q=x&kind=audiobook", adultU)
	if len(a.Cards) != 2 || a.Cards[0].LibraryKind != "audiobook" || e.acq.mediaAsked[0] != "audiobook:x" {
		t.Fatalf("audiobook: %+v %v", a.Cards, e.acq.mediaAsked)
	}
	e.acq.mediaAsked = nil
	_, _, a = e.search(t, "q=x&kind=music", adultU)
	if len(a.Cards) != 1 || a.Cards[0].LibraryKind != "album" || a.Cards[0].Art != "square" || e.acq.mediaAsked[0] != "music:x" {
		t.Fatalf("music: %+v %v", a.Cards, e.acq.mediaAsked)
	}
	if m, _ := parseMediaRef(a.Cards[0].Ref); strings.Join(m.Ks, ",") != "music" {
		t.Fatalf("music ref: %+v", m)
	}
	// every kind at once: the titles, then the music's cards, then the books'
	e.acq.mediaAsked = nil
	_, _, a = e.search(t, "q=x&kind=book,video,music,comic,book", adultU)
	if len(a.Titles) != 2 || len(a.Cards) != 3 || strings.Join(e.acq.mediaAsked, "|") != "music:x|book:x" {
		t.Fatalf("all: %+v %v", a, e.acq.mediaAsked)
	}
	// comics have nothing here
	code, body, _ := e.search(t, "q=x&kind=comic", adultU)
	if code != 200 || body != `{"cards":[],"titles":[]}` {
		t.Fatalf("comic: %d %s", code, body)
	}
}

// The last card of books is the query itself, so that what no catalog knows
// can still be looked for in the sources: no author, the same steps.
func TestAppSearch_QueryCard(t *testing.T) {
	e := newAppEnv(t)
	_, body, a := e.search(t, "q=%20nobody%20knows%20it%20&kind=book,audiobook", adultU)
	if len(a.Cards) != 1 {
		t.Fatalf("%s", body)
	}
	c := a.Cards[0]
	if c.Title != "nobody knows it" || c.Detail != "" || c.Label != "Искать в источниках" || c.Way != "keep" ||
		c.Art != "portrait" || c.Poster != "" || c.LibraryItemID != 0 {
		t.Fatalf("%+v", c)
	}
	s := e.step(t, cardBody("keep", c.Ref))
	if len(s.Rows) != 2 {
		t.Fatalf("%+v", s)
	}
	e.step(t, cardBody("keep", s.Rows[0].Ref))
	if rq := e.acq.relReqs[0]; rq.Kind != "book" || rq.Title != "nobody knows it" || rq.Artist != "" || rq.ExtID != "" {
		t.Fatalf("%+v", rq)
	}
	_, _, en := e.search(t, "q=x&kind=book", `{"id":5,"lang":"en"}`)
	if len(en.Cards) != 1 || en.Cards[0].Label != "Search the sources" {
		t.Fatalf("en: %+v", en.Cards)
	}
	// no query, no card; music has none
	if _, _, a := e.search(t, "q=%20&kind=book", adultU); len(a.Cards) != 0 {
		t.Fatalf("empty query: %+v", a.Cards)
	}
	if _, _, a := e.search(t, "q=x&kind=music", adultU); len(a.Cards) != 0 {
		t.Fatalf("music: %+v", a.Cards)
	}
}

// The covers of the household's catalogs are read through the addon.
func TestAppCover(t *testing.T) {
	e := newAppEnv(t)
	w := e.call("GET", "/api/app/cover?c=k1", adultU, "")
	if w.Code != 200 || w.Body.String() != "picture of k1" || w.Header().Get("Content-Type") != "image/png" ||
		w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(w.Header().Get("Cache-Control"), "private") {
		t.Fatalf("%d %v %q", w.Code, w.Header(), w.Body)
	}
	if w := e.call("GET", "/api/app/cover?c=gone", adultU, ""); w.Code != 404 {
		t.Fatalf("unknown: %d", w.Code)
	}
	if w := e.call("GET", "/api/app/cover?c=k1", kidU, ""); w.Code != 403 {
		t.Fatalf("kid: %d", w.Code)
	}
}

// A part that fails leaves the others; all failing is the error.
func TestAppSearch_KindPartFails(t *testing.T) {
	e := newAppEnv(t)
	e.acq.mediaErr = errors.Join(acquire.ErrUnavailable, errors.New("catalog down"))
	code, _, a := e.search(t, "q=x&kind=video,book", adultU)
	if code != 200 || len(a.Titles) != 2 || len(a.Cards) != 0 {
		t.Fatalf("partial: %d %+v", code, a)
	}
	if code, body, _ := e.search(t, "q=x&kind=book", adultU); code == 200 {
		t.Fatalf("all failed: %d %s", code, body)
	}
}

// --- the card's step and run ---

func cardBody(way, ref string) string {
	b, _ := json.Marshal(map[string]string{"way": way, "ref": ref})
	return string(b)
}

func (e *appEnv) firstCard(t *testing.T, query string) string {
	t.Helper()
	_, body, a := e.search(t, query, adultU)
	if len(a.Cards) == 0 {
		t.Fatalf("no cards: %s", body)
	}
	return a.Cards[0].Ref
}

// A card of books and audiobooks asks which; then the server's pick and the
// releases of that kind; each row runs the web's «На сервер».
func TestAppCard_StepAndRun(t *testing.T) {
	e := newAppEnv(t)
	e.acq.media = books()
	ref := e.firstCard(t, "q=x&kind=book,audiobook")

	s := e.step(t, cardBody("keep", ref))
	if s.Title != "Что добавить" || len(s.Rows) != 2 || s.Rows[0].Label != "Книга" || s.Rows[1].Label != "Аудиокнига" || s.Rows[0].Final {
		t.Fatalf("kind step: %+v", s)
	}
	if len(e.acq.relReqs) != 0 {
		t.Fatal("the kind step searched")
	}

	torrent := indexer.ScoredRelease{SourceID: 4, SourceName: "Трекер", Seeders: 9, Lang: "ru"}
	torrent.Result.Title = "Достоевский — Преступление и наказание (читает Актёр) MP3"
	torrent.Result.Size = 734003200 // 700 MiB
	torrent.Result.Magnet = "magnet:?xt=urn:btih:bbbb"
	file := indexer.ScoredRelease{SourceID: 7, SourceName: "Каталог", Direct: true}
	file.Result.Title = "Преступление и наказание.m4b"
	file.Result.Link = "http://opds.example/f/1.m4b"
	none := indexer.ScoredRelease{}
	none.Result.Title = "no link"
	e.acq.relResp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{torrent, file, none},
		Failed: []indexer.SourceError{{SourceID: 9, Name: "Мёртвый"}}}

	s = e.step(t, cardBody("keep", s.Rows[1].Ref)) // «Аудиокнига»
	if s.Title != "Раздачи" || len(s.Rows) != 3 || s.Empty != "Подходящих раздач не нашлось." || !strings.Contains(s.Note, "Мёртвый") {
		t.Fatalf("release step: %+v", s)
	}
	rq := e.acq.relReqs[0]
	if rq.Kind != "audiobook" || rq.TMDBID != 0 || rq.ExtID != "OL1W" || rq.Title != "Преступление и наказание" || rq.Artist != "Фёдор Достоевский" ||
		strings.Join(rq.Aliases, "|") != "Crime and Punishment" || strings.Join(rq.Langs, ",") != "ru,en" || !e.acq.relSettling[0] {
		t.Fatalf("release request: %+v", rq)
	}
	if b := s.Rows[0]; b.Label != "Лучшая раздача" || b.Detail != "Antresol выберет сам" || !b.Final {
		t.Fatalf("best: %+v", b)
	}
	if r := s.Rows[1]; r.Label != torrent.Result.Title || r.Detail != "734 МБ · Трекер · Раздают: 9" || strings.Join(r.Badges, "|") != "RU" || !r.Final {
		t.Fatalf("torrent row: %+v", r)
	}
	if r := s.Rows[2]; r.Detail != "Каталог" || len(r.Badges) != 0 {
		t.Fatalf("file row: %+v", r)
	}

	// the server's pick
	w := e.post("/api/app/run", cardBody("keep", s.Rows[0].Ref))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"done":"Загрузка началась"}` {
		t.Fatalf("run best: %d %s", w.Code, w.Body)
	}
	a := e.acq.acquired[0]
	if a.Kind != "audiobook" || a.Mode != "download" || a.TMDBID != 0 || a.ExtID != "OL1W" || a.Title != "Преступление и наказание" ||
		a.Artist != "Фёдор Достоевский" || a.Year != 1866 || a.Poster != "https://covers.example/b/id/1-L.jpg" ||
		strings.Join(a.Aliases, "|") != "Crime and Punishment" || a.ReleaseLink != "" || a.UserID != 5 || !a.CheckLink {
		t.Fatalf("best request: %+v", a)
	}
	// a release by hand, and a file of a catalog
	if w := e.post("/api/app/run", cardBody("keep", s.Rows[1].Ref)); w.Code != 200 {
		t.Fatalf("run torrent: %d %s", w.Code, w.Body)
	}
	if a := e.acq.acquired[1]; a.ReleaseLink != "magnet:?xt=urn:btih:bbbb" || a.SourceID != 4 || a.Direct || a.ReleaseTitle != "" {
		t.Fatalf("torrent request: %+v", a)
	}
	if w := e.post("/api/app/run", cardBody("keep", s.Rows[2].Ref)); w.Code != 200 {
		t.Fatalf("run file: %d %s", w.Code, w.Body)
	}
	if a := e.acq.acquired[2]; a.ReleaseLink != "http://opds.example/f/1.m4b" || a.SourceID != 7 || !a.Direct {
		t.Fatalf("file request: %+v", a)
	}
	// an admin's add approves the kids' requests of the work
	if w := e.call("POST", "/api/app/run", adminU, cardBody("keep", s.Rows[0].Ref)); w.Code != 200 || e.approved != 1 {
		t.Fatalf("admin: %d approved %d", w.Code, e.approved)
	}
}

// A card of one kind goes straight to the releases; music keeps the
// release's name for organize.
func TestAppCard_OneKind(t *testing.T) {
	e := newAppEnv(t)
	e.acq.media = []acquire.Candidate{{ExtID: "rg-1", Title: "Альбом", Subtitle: "Группа", Year: 1991}}
	ref := e.firstCard(t, "q=x&kind=music")
	album := indexer.ScoredRelease{SourceID: 3, SourceName: "Трекер", AudioFormat: "FLAC", Seeders: 2}
	album.Result.Title = "Группа - Альбом (1991) FLAC"
	album.Result.Link = "http://t/a.torrent"
	e.acq.relResp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{album}}
	s := e.step(t, cardBody("keep", ref))
	if s.Title != "Раздачи" || len(s.Rows) != 2 || strings.Join(s.Rows[1].Badges, "|") != "FLAC" {
		t.Fatalf("step: %+v", s)
	}
	if rq := e.acq.relReqs[0]; rq.Kind != "music" || rq.Artist != "Группа" || rq.Year != 1991 {
		t.Fatalf("release request: %+v", rq)
	}
	if w := e.post("/api/app/run", cardBody("keep", s.Rows[1].Ref)); w.Code != 200 {
		t.Fatalf("run: %d %s", w.Code, w.Body)
	}
	if a := e.acq.acquired[0]; a.Kind != "music" || a.ReleaseTitle != album.Result.Title || a.ReleaseLink != "http://t/a.torrent" {
		t.Fatalf("request: %+v", a)
	}
	// English rows
	en := e.call("POST", "/api/app/step", `{"id":5,"lang":"en"}`, cardBody("keep", ref))
	if !strings.Contains(en.Body.String(), `"label":"Best release","detail":"Antresol picks it"`) {
		t.Fatalf("en: %s", en.Body)
	}
}

func TestAppCard_Errors(t *testing.T) {
	e := newAppEnv(t)
	e.acq.media = books()
	card := e.firstCard(t, "q=x&kind=book,audiobook")
	kinds := e.step(t, cardBody("keep", card))
	best := e.step(t, cardBody("keep", kinds.Rows[0].Ref)).Rows[0].Ref

	tampered := mediaRef{K: refCard, Ks: []string{"movie"}, T: "x"}.encode()
	bothMusic := mediaRef{K: refCard, Ks: []string{"music", "book"}, T: "x"}.encode()
	noTitle := mediaRef{K: refCard, Ks: []string{"book"}}.encode()
	undecided := mediaRef{K: refMediaBest, Ks: []string{"book", "audiobook"}, T: "x"}.encode()
	for _, c := range []struct {
		path, body string
		code       int
	}{
		{"/api/app/step", cardBody("watch", card), 404}, // a card's way is the download
		{"/api/app/step", cardBody("keep", best), 400},  // a final row has no step
		{"/api/app/run", cardBody("keep", card), 400},   // nor is the card a start
		{"/api/app/run", cardBody("keep", kinds.Rows[0].Ref), 400},
		{"/api/app/run", cardBody("keep", undecided), 400}, // the kind is not chosen
		{"/api/app/step", cardBody("keep", tampered), 400},
		{"/api/app/step", cardBody("keep", bothMusic), 400},
		{"/api/app/step", cardBody("keep", noTitle), 400},
		{"/api/app/step", cardBody("keep", "!!"), 400},
	} {
		if w := e.post(c.path, c.body); w.Code != c.code {
			t.Errorf("%s %s: %d %s", c.path, c.body, w.Code, w.Body)
		}
	}
	if len(e.acq.acquired) != 0 {
		t.Fatalf("started: %+v", e.acq.acquired)
	}
	// a kid gets no cards, nor their steps
	if w := e.call("GET", "/api/app/search?q=x&kind=book", kidU, ""); w.Code != 403 {
		t.Fatalf("kid: %d", w.Code)
	}
}

// A card's state is idle (no ring), and its cancel stops nothing.
func TestAppCard_StateAndCancel(t *testing.T) {
	e := newAppEnv(t)
	e.acq.media = books()
	card := e.firstCard(t, "q=x&kind=book")
	w := e.call("GET", "/api/app/state?ref="+card, adultU, "")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"ways":{}}` {
		t.Fatalf("state: %d %s", w.Code, w.Body)
	}
	if w := e.call("GET", "/api/app/state?ref=nonsense", adultU, ""); w.Code != 400 {
		t.Fatalf("bad ref: %d", w.Code)
	}
	w = e.post("/api/app/cancel", cardBody("keep", card))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"done":"Нечего отменять"}` || len(e.acq.cancelled) != 0 {
		t.Fatalf("cancel: %d %s", w.Code, w.Body)
	}
	// a title's state is as before
	if w := e.call("GET", "/api/app/state?kind=movie&tmdbId=42", adultU, ""); !strings.Contains(w.Body.String(), `"keep":{"active":true`) {
		t.Fatalf("title state: %s", w.Body)
	}
}

// A long catalog text is cut in the ref, never mid-letter.
func TestMediaRef_Trimmed(t *testing.T) {
	m := mediaRef{K: refCard, Ks: []string{"book"}, T: strings.Repeat("я", 400), Al: make([]string, 30)}.trimmed()
	if len(m.T) > maxRefText || !strings.HasPrefix(strings.Repeat("я", 400), m.T) || len(m.Al) != maxRefAliases {
		t.Fatalf("%d %d", len(m.T), len(m.Al))
	}
	if _, ok := parseMediaRef(m.encode()); !ok {
		t.Fatal("trimmed ref does not parse")
	}
}
