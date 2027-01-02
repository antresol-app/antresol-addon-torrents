package indexer

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR picture")

// bookServer is an OPDS catalog whose search answers per query: its entries
// carry a cover; wait (by «query|page») holds an answer back until the
// request is given up or the channel closed.
type bookServer struct {
	mu      sync.Mutex
	asked   []string // «query» or «query|2»
	books   map[string][]string
	pages   map[string]bool // queries with a second page
	wait    map[string]chan struct{}
	active  int
	most    int
	covers  []string // requests of pictures, with their login
	foreign string   // when set, the host the cover links point to
	delay   time.Duration
}

func (b *bookServer) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/opds":
			fmt.Fprint(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>c</title>
<link rel="search" type="application/atom+xml" href="/opds/search?searchTerm={searchTerms}"/></feed>`)
			return
		case strings.HasPrefix(r.URL.Path, "/i/"):
			user, _, _ := r.BasicAuth()
			b.mu.Lock()
			b.covers = append(b.covers, r.URL.Path+" "+user)
			b.mu.Unlock()
			if strings.Contains(r.URL.Path, "html") {
				fmt.Fprint(w, "<html><script>alert(1)</script></html>")
				return
			}
			w.Write(pngBytes)
			return
		case r.URL.Path != "/opds/search":
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query().Get("searchTerm")
		key := q
		if p := r.URL.Query().Get("page"); p != "" {
			key += "|" + p
		}
		b.mu.Lock()
		b.asked = append(b.asked, key)
		b.active++
		b.most = max(b.most, b.active)
		hold := b.wait[key]
		books := b.books[key]
		more := b.pages[key]
		b.mu.Unlock()
		defer func() { b.mu.Lock(); b.active--; b.mu.Unlock() }()
		if hold != nil {
			select {
			case <-hold:
			case <-r.Context().Done():
				return
			}
		}
		time.Sleep(b.delay)
		fmt.Fprint(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>s</title>`)
		if more {
			fmt.Fprintf(w, `<link rel="next" href="/opds/search?searchTerm=%s&amp;searchType=books&amp;page=2"/>`, strings.ReplaceAll(q, " ", "+"))
		}
		for i, title := range books {
			title, author, _ := strings.Cut(title, "/")
			id := fmt.Sprintf("%s-%d", strings.ReplaceAll(key, " ", "_"), i)
			cover := "/i/" + id + ".jpg"
			if strings.HasPrefix(title, "Html") {
				cover = "/i/html.jpg"
			}
			if b.foreign != "" {
				cover = b.foreign + cover
			}
			fmt.Fprintf(w, `<entry><title>%s</title><id>%s</id><author><name>%s</name></author>
<link rel="http://opds-spec.org/image" href="%s" type="image/jpeg"/>
<link rel="http://opds-spec.org/acquisition" type="application/epub+zip" href="/b/%s"/></entry>`, title, id, author, cover, id)
		}
		fmt.Fprint(w, `</feed>`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (b *bookServer) queries() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.asked)
}

// bookReq is the release search of a book card: «author title» and the
// title, with another name of it.
var bookReq = SearchRequest{Kind: "book", Text: "Doe Saga", Artist: "Doe", Work: "Saga",
	AltTitles: []string{"Saga", "Sage"}}

func TestOPDSSearchAsksTitlesOnly(t *testing.T) {
	e := newEnv(t)
	b := &bookServer{books: map[string][]string{"Saga": {"Saga/Doe John"}}}
	e.addOPDS(b.serve(t).URL+"/opds", nil)
	resp, err := e.m.Search(context.Background(), bookReq)
	if err != nil || len(resp.Releases) != 1 {
		t.Fatalf("%v %+v", err, resp)
	}
	if got := b.queries(); !slices.Equal(got, []string{"Saga", "Sage"}) {
		t.Fatalf("asked %v", got)
	}
}

func TestOPDSSearchReadsFirstPagesFirst(t *testing.T) {
	e := newEnv(t)
	b := &bookServer{books: map[string][]string{"Saga": {"Saga/Doe John"}}, pages: map[string]bool{"Saga": true, "Sage": true}}
	e.addOPDS(b.serve(t).URL+"/opds", nil)
	if _, err := e.m.Search(context.Background(), bookReq); err != nil {
		t.Fatal(err)
	}
	if got := b.queries(); !slices.Equal(got, []string{"Saga", "Sage", "Saga|2", "Sage|2"}) {
		t.Fatalf("asked %v", got)
	}
}

// What was found before the source's limit is kept, and the source is fine.
func TestOPDSSearchKeepsWhatItFoundBeforeItsLimit(t *testing.T) {
	e := newEnv(t)
	b := &bookServer{books: map[string][]string{"Saga": {"Saga/Doe John"}}, wait: map[string]chan struct{}{"Sage": make(chan struct{})}}
	src := e.addOPDS(b.serve(t).URL+"/opds", nil)
	e.m.opdsTimeout = 500 * time.Millisecond
	resp, err := e.m.Search(context.Background(), bookReq)
	if err != nil || len(resp.Releases) != 1 || len(resp.Failed) != 0 {
		t.Fatalf("%v %+v", err, resp)
	}
	if s, _ := e.m.Get(context.Background(), src.ID); s.Status != StatusOK {
		t.Fatalf("%s %q", s.Status, s.LastError)
	}
}

// A person's search that is not streamed goes on after its patience with
// what the slow source has said so far; a streamed and a background one wait.
func TestSearchDoesNotWaitLongForOneSlowSource(t *testing.T) {
	e := newEnv(t)
	fast := &bookServer{books: map[string][]string{"Saga": {"Saga/Doe John"}}}
	hold := make(chan struct{})
	slow := &bookServer{books: map[string][]string{"Saga": {"Saga. Two/Doe John"}, "Sage": {"Saga. Three/Doe John"}},
		wait: map[string]chan struct{}{"Sage": hold}}
	e.addOPDS(fast.serve(t).URL+"/opds", nil)
	e.addOPDS(slow.serve(t).URL+"/opds", nil)
	e.m.patience = 300 * time.Millisecond
	began := time.Now()
	resp, err := e.m.Search(context.Background(), bookReq)
	if err != nil || len(resp.Releases) != 2 || len(resp.Failed) != 0 {
		t.Fatalf("%v %+v", err, resp)
	}
	if d := time.Since(began); d > 1500*time.Millisecond {
		t.Fatalf("waited %s", d)
	}

	for name, ctx := range map[string]context.Context{
		"streamed":   WithProgress(context.Background(), func(Progress) {}),
		"background": Background(context.Background()),
	} {
		hold := make(chan struct{})
		slow.mu.Lock()
		slow.wait = map[string]chan struct{}{"Sage": hold}
		slow.mu.Unlock()
		time.AfterFunc(700*time.Millisecond, func() { close(hold) })
		resp, err := e.m.Search(ctx, bookReq)
		if err != nil || len(resp.Releases) != 3 {
			t.Fatalf("%s: %v %+v", name, err, resp)
		}
	}
}

// With nothing answered yet the patience does not end the search.
func TestSearchWaitsForTheFirstAnswer(t *testing.T) {
	e := newEnv(t)
	hold := make(chan struct{})
	slow := &bookServer{books: map[string][]string{"Saga": {"Saga/Doe John"}}, wait: map[string]chan struct{}{"Saga": hold}}
	e.addOPDS(slow.serve(t).URL+"/opds", nil)
	e.m.patience = 100 * time.Millisecond
	time.AfterFunc(500*time.Millisecond, func() { close(hold) })
	resp, err := e.m.Search(context.Background(), bookReq)
	if err != nil || len(resp.Releases) != 1 {
		t.Fatalf("%v %+v", err, resp)
	}
}

func TestOPDSAsksACatalogOneThingAtATime(t *testing.T) {
	e := newEnv(t)
	b := &bookServer{books: map[string][]string{"Saga": {"Saga/Doe John"}}, delay: 20 * time.Millisecond}
	e.addOPDS(b.serve(t).URL+"/opds", nil)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if _, err := e.m.Search(context.Background(), bookReq); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Go(func() { e.m.CatalogBooks(context.Background(), "Saga") })
	wg.Wait()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.most != 1 {
		t.Fatalf("%d requests at once", b.most)
	}
}

func TestCatalogBooks(t *testing.T) {
	e := newEnv(t)
	b := &bookServer{books: map[string][]string{"saga": {"Saga/Doe John", "Saga. Two/Doe John"}}, pages: map[string]bool{"saga": true}}
	e.addOPDS(b.serve(t).URL+"/opds", nil)
	e.def("tr", "Трекер", serve(page()))
	e.add("tr")
	got := e.m.CatalogBooks(context.Background(), "saga")
	if len(got) != 2 || got[0].Title != "Saga" || !slices.Equal(got[0].Authors, []string{"Doe John"}) || got[0].Cover == "" || got[0].Cover == got[1].Cover {
		t.Fatalf("%+v", got)
	}
	again := e.m.CatalogBooks(context.Background(), " Saga ")
	if !slices.EqualFunc(got, again, func(a, b CatalogBook) bool { return a.Title == b.Title && a.Cover == b.Cover }) {
		t.Fatalf("%+v", again)
	}
	if q := b.queries(); !slices.Equal(q, []string{"saga"}) {
		t.Fatalf("one page, asked once: %v", q)
	}
}

// A slow catalog does not hold the search up: it goes on in the background,
// and the same question later has its answer.
func TestCatalogBooksSlowCatalogAnswersLater(t *testing.T) {
	e := newEnv(t)
	hold := make(chan struct{})
	b := &bookServer{books: map[string][]string{"saga": {"Saga/Doe John"}}, wait: map[string]chan struct{}{"saga": hold}}
	e.addOPDS(b.serve(t).URL+"/opds", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if got := e.m.CatalogBooks(ctx, "saga"); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	close(hold)
	if got := e.m.CatalogBooks(context.Background(), "saga"); len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	if q := b.queries(); len(q) != 1 {
		t.Fatalf("asked %v", q)
	}
}

// While a catalog is busy, a question nobody waits for any more is dropped
// for a newer one (a search typed letter by letter).
func TestCatalogBooksDropsAbandonedQuestions(t *testing.T) {
	e := newEnv(t)
	hold := make(chan struct{})
	b := &bookServer{wait: map[string]chan struct{}{"aa": hold}, books: map[string][]string{"cc": {"Cc/Doe John"}}}
	e.addOPDS(b.serve(t).URL+"/opds", nil)
	ask := func(q string) {
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		e.m.CatalogBooks(ctx, q)
	}
	ask("aa")
	ask("bb")
	done := make(chan []CatalogBook)
	go func() { done <- e.m.CatalogBooks(context.Background(), "cc") }()
	time.Sleep(100 * time.Millisecond)
	close(hold)
	if got := <-done; len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	time.Sleep(100 * time.Millisecond)
	if q := b.queries(); !slices.Equal(q, []string{"aa", "cc"}) {
		t.Fatalf("asked %v", q)
	}
}

func TestCatalogCover(t *testing.T) {
	e := newEnv(t)
	b := &bookServer{books: map[string][]string{"saga": {"Saga/Doe John", "Html/Doe John"}}}
	src := e.addOPDS(b.serve(t).URL+"/opds", map[string]string{"username": "reader", "password": "secret"})
	got := e.m.CatalogBooks(context.Background(), "saga")
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	data, ctype, err := e.m.CatalogCover(context.Background(), got[0].Cover)
	if err != nil || ctype != "image/png" || string(data) != string(pngBytes) {
		t.Fatalf("%v %q", err, ctype)
	}
	b.mu.Lock()
	seen := slices.Clone(b.covers)
	b.mu.Unlock()
	if len(seen) != 1 || !strings.HasSuffix(seen[0], " reader") {
		t.Fatalf("picture requests %v", seen)
	}
	if _, _, err := e.m.CatalogCover(context.Background(), got[1].Cover); err == nil {
		t.Fatal("a page passed as a picture")
	}
	if _, _, err := e.m.CatalogCover(context.Background(), "unknown"); err == nil {
		t.Fatal("unknown key")
	}
	off := false
	if _, err := e.m.Update(context.Background(), src.ID, SourcePatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.m.CatalogCover(context.Background(), got[0].Cover); err == nil {
		t.Fatal("cover of a disabled source")
	}
}

// A picture on another site is not offered: the server would fetch whatever
// a catalog names.
func TestCatalogCoverStaysOnTheCatalogsSite(t *testing.T) {
	e := newEnv(t)
	b := &bookServer{books: map[string][]string{"saga": {"Saga/Doe John"}}, foreign: "http://other.example.org"}
	e.addOPDS(b.serve(t).URL+"/opds", nil)
	got := e.m.CatalogBooks(context.Background(), "saga")
	if len(got) != 1 || got[0].Cover != "" {
		t.Fatalf("%+v", got)
	}
}

// A catalog reached by https whose feed names its pictures by http (behind a
// proxy, often): the login is not sent in the clear.
func TestCatalogCoverKeepsTheLoginOffPlainHTTP(t *testing.T) {
	e := newEnv(t)
	b := &bookServer{}
	plain := b.serve(t).URL
	src := e.addOPDS("https://127.0.0.1:1/opds", map[string]string{"username": "reader", "password": "secret"})
	// the catalog itself is not there: only the picture's request matters
	_, _, err := e.m.CatalogCover(context.Background(), e.m.keepCover(src.ID, plain+"/i/c.jpg"))
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.covers) != 0 {
		t.Fatalf("sent by plain http: %v (%v)", b.covers, err)
	}
}
