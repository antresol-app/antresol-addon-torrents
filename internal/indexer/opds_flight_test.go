package indexer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// bookTracker adds a tracker that answers a book search at once.
func (e *env) bookTracker() {
	e.def("fast", "Fast", serve(page(row{title: "Doe - Saga (2001) [EPUB]", hash: strings.Repeat("a", 40), size: "1 MB", seeders: 9})))
	e.add("fast")
}

func sourcesOf(r SearchResponse) []string {
	var out []string
	for _, x := range r.Releases {
		out = append(out, x.SourceName)
	}
	slices.Sort(out)
	return out
}

// A phone's step: the tracker has a usable release at once, and the catalog,
// slower than the grace, is still heard.
func TestSettlingSearchHearsTheCatalog(t *testing.T) {
	e := newEnv(t)
	e.bookTracker()
	b := &bookServer{books: map[string][]string{"Saga": {"Saga/Doe John"}}, delay: 300 * time.Millisecond}
	e.addOPDS(b.serve(t).URL+"/opds", nil)
	resp, err := e.m.Search(WithSettle(context.Background(), 20*time.Millisecond, 50*time.Millisecond), bookReq)
	if err != nil || len(resp.Releases) != 2 || len(resp.Failed) != 0 {
		t.Fatalf("%v %v %+v", err, sourcesOf(resp), resp.Failed)
	}
}

// A catalog slower than that is left, its search goes on, and the same step
// opened again has its books without asking twice.
func TestCatalogAnswersTheNextSearch(t *testing.T) {
	e := newEnv(t)
	e.bookTracker()
	hold := make(chan struct{})
	b := &bookServer{books: map[string][]string{"Saga": {"Saga/Doe John"}}, wait: map[string]chan struct{}{"Saga": hold}, pages: map[string]bool{"Saga": true}}
	e.addOPDS(b.serve(t).URL+"/opds", nil)
	e.m.catalogPatience = 200 * time.Millisecond
	step := func() SearchResponse {
		t.Helper()
		began := time.Now()
		resp, err := e.m.Search(WithSettle(context.Background(), 20*time.Millisecond, 50*time.Millisecond), bookReq)
		if err != nil {
			t.Fatal(err)
		}
		if d := time.Since(began); d > 1500*time.Millisecond {
			t.Fatalf("waited %s", d)
		}
		return resp
	}
	if r := step(); len(r.Releases) != 1 || len(r.Failed) != 1 {
		t.Fatalf("%v %+v", sourcesOf(r), r.Failed)
	}
	close(hold)
	asked := []string{"Saga", "Sage"} // nobody waits: the second page is left
	for deadline := time.Now().Add(3 * time.Second); len(b.queries()) < len(asked) && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	if r := step(); len(r.Releases) != 2 || len(r.Failed) != 0 {
		t.Fatalf("again: %v %+v", sourcesOf(r), r.Failed)
	}
	step()
	if got := b.queries(); len(got) > 3 || !slices.Equal(got[:2], asked) {
		t.Fatalf("asked %v", got)
	}
}

// The background scan sees the catalog as it is now, a failure is not kept.
func TestCatalogAnswerIsNotReusedInTheBackground(t *testing.T) {
	e := newEnv(t)
	b := &bookServer{books: map[string][]string{"Saga": {"Saga/Doe John"}}}
	srv := b.serve(t)
	e.addOPDS(srv.URL+"/opds", nil)
	for _, ctx := range []context.Context{context.Background(), context.Background(), Background(context.Background())} {
		if r, err := e.m.Search(ctx, bookReq); err != nil || len(r.Releases) != 1 {
			t.Fatalf("%v %+v", err, r)
		}
	}
	if got := b.queries(); len(got) != 4 { // the first search and the background one
		t.Fatalf("asked %v", got)
	}
	srv.Close()
	for range 2 {
		if r, err := e.m.Search(Background(context.Background()), bookReq); err != nil || len(r.Failed) != 1 {
			t.Fatalf("%v %+v", err, r)
		}
	}
}

// A book the app's search showed is not looked for again when its card is
// opened.
func TestStepUsesThePageTheSearchRead(t *testing.T) {
	e := newEnv(t)
	b := &bookServer{books: map[string][]string{"Saga": {"Saga/Doe John"}}}
	e.addOPDS(b.serve(t).URL+"/opds", nil)
	if got := e.m.CatalogBooks(context.Background(), "saga"); len(got) != 0 {
		t.Fatalf("%+v", got) // the fake knows the exact words only
	}
	if got := e.m.CatalogBooks(context.Background(), "Other"); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	req := SearchRequest{Kind: "book", Text: "Doe Other", Artist: "Doe", Work: "Other"}
	if _, err := e.m.Search(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if got := b.queries(); !slices.Equal(got, []string{"saga", "Other"}) {
		t.Fatalf("asked %v", got)
	}
}

// Cards opened one after another: what nobody waits for any more does not
// keep the catalog from the newest one, and its answer is not taken as whole.
func TestAbandonedQuestionsGiveWay(t *testing.T) {
	e := newEnv(t)
	hold := make(chan struct{})
	b := &bookServer{books: map[string][]string{"One": {"One/Doe John"}, "Three": {"Three/Doe John"}}, wait: map[string]chan struct{}{"One": hold}}
	e.addOPDS(b.serve(t).URL+"/opds", nil)
	ask := func(ctx context.Context, title string) SearchResponse {
		r, _ := e.m.Search(ctx, SearchRequest{Kind: "book", Text: "Doe " + title, Artist: "Doe", Work: title, AltTitles: []string{title, title + " more"}})
		return r
	}
	for _, title := range []string{"One", "Two"} {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		ask(ctx, title)
		cancel()
	}
	time.AfterFunc(100*time.Millisecond, func() { close(hold) })
	if r := ask(context.Background(), "Three"); len(r.Releases) != 1 {
		t.Fatalf("%+v", r)
	}
	if got := b.queries(); !slices.Equal(got, []string{"One", "Three", "Three more"}) {
		t.Fatalf("asked %v", got)
	}
	if r := ask(context.Background(), "One"); len(r.Releases) != 1 {
		t.Fatalf("%+v", r)
	}
	if got := b.queries(); !slices.Equal(got[3:], []string{"One more"}) {
		t.Fatalf("then asked %v", got)
	}
}

// A search that outlived a change of its source says nothing of the new one.
func TestLateSearchKeepsTheNewStatus(t *testing.T) {
	e := newEnv(t)
	b := &bookServer{}
	src := e.addOPDS(b.serve(t).URL+"/opds", map[string]string{"username": "reader", "password": "new"})
	e.m.setStatus(context.Background(), src.ID, StatusOK, "")
	old := src
	old.Settings = map[string]string{"url": src.Settings["url"], "allow_local": "true", "username": "reader", "password": "old"}
	e.m.setCatalogStatus(context.Background(), old, StatusError, "x")
	if s, err := e.m.Get(context.Background(), src.ID); err != nil || s.Status != StatusOK {
		t.Fatalf("%v %q", err, s.Status)
	}
	cur, _ := e.m.Get(context.Background(), src.ID)
	e.m.setCatalogStatus(context.Background(), cur, StatusError, "x")
	if s, _ := e.m.Get(context.Background(), src.ID); s.Status != StatusError {
		t.Fatalf("%q", s.Status)
	}
}

// A picture is read once, also when the catalog breaks the first connection.
func TestCatalogCoverIsReadOnce(t *testing.T) {
	e := newEnv(t)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
			return
		}
		w.Write(pngBytes)
	}))
	defer srv.Close()
	src := e.addOPDS(srv.URL+"/opds", nil)
	hits.Store(0)
	key := e.m.keepCover(src.ID, srv.URL+"/i/1.jpg")
	for range 3 {
		if data, ctype, err := e.m.CatalogCover(context.Background(), key); err != nil || ctype != "image/png" || len(data) != len(pngBytes) {
			t.Fatalf("%v %s", err, ctype)
		}
	}
	if hits.Load() != 2 {
		t.Fatalf("%d requests", hits.Load())
	}
}
