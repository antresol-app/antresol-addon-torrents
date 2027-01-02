package opds

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// feedOf is a search feed of one book per title.
func feedOf(next string, titles ...string) string {
	var b strings.Builder
	b.WriteString(`<feed xmlns="http://www.w3.org/2005/Atom"><title>s</title>`)
	if next != "" {
		fmt.Fprintf(&b, `<link rel="next" href="%s"/>`, next)
	}
	for _, t := range titles {
		fmt.Fprintf(&b, `<entry><title>%s</title><id>%s</id><author><name>Doe John</name></author><author><name>Roe Jane</name></author>
<link rel="http://opds-spec.org/image/thumbnail" href="/t/%s.jpg" type="image/jpeg"/>
<link rel="http://opds-spec.org/image" href="/i/%s.jpg" type="image/jpeg"/>
<link rel="http://opds-spec.org/acquisition" type="application/epub+zip" href="/b/%s"/></entry>`, t, t, t, t, t)
	}
	b.WriteString(`</feed>`)
	return b.String()
}

// recorder is a catalog whose root offers the Atom template and an
// OpenSearch description; it notes the request URIs.
type recorder struct {
	mu     sync.Mutex
	seen   []string
	active int
	most   int
	search func(w http.ResponseWriter, r *http.Request)
}

func (f *recorder) serve(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.seen = append(f.seen, r.URL.RequestURI())
		f.active++
		f.most = max(f.most, f.active)
		f.mu.Unlock()
		defer func() { f.mu.Lock(); f.active--; f.mu.Unlock() }()
		switch r.URL.Path {
		case "/opds":
			fmt.Fprint(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>c</title>
<link rel="search" type="application/opensearchdescription+xml" href="/opds/opensearch.xml"/>
<link rel="search" type="application/atom+xml" href="/opds/search?searchTerm={searchTerms}"/></feed>`)
		case "/opds/opensearch.xml":
			fmt.Fprint(w, `<OpenSearchDescription><Url type="application/atom+xml" template="/opds/other?q={searchTerms}"/></OpenSearchDescription>`)
		default:
			f.search(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (f *recorder) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

func TestPageReadsCoverAuthorsAndNext(t *testing.T) {
	f := &recorder{search: func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("p") == "2" {
			fmt.Fprint(w, feedOf("", "b"))
			return
		}
		fmt.Fprint(w, feedOf("/opds/search?p=2", "a"))
	}}
	srv := f.serve(t)
	c := &Client{URL: srv.URL + "/opds", HTTP: NewHTTPClient(true)}
	tm, err := c.Template(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Page(context.Background(), tm, "x")
	if err != nil || len(p.Entries) != 1 || p.Next == nil {
		t.Fatalf("%v %+v", err, p)
	}
	e := p.Entries[0]
	if e.Cover != srv.URL+"/i/a.jpg" || len(e.Authors) != 2 || e.Authors[0] != "Doe John" || e.Author != "Doe John, Roe Jane" {
		t.Fatalf("%+v", e)
	}
	q, err := c.NextPage(context.Background(), tm, p.Next)
	if err != nil || len(q.Entries) != 1 || q.Next != nil || q.Entries[0].Title != "b" {
		t.Fatalf("%v %+v", err, q)
	}
}

// The plain Atom search of the root feed is preferred, asked for books; the
// OpenSearch description is not even read while it answers.
func TestTemplatePrefersAtomBooksSearch(t *testing.T) {
	f := &recorder{search: func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, feedOf("", "a")) }}
	c := &Client{URL: f.serve(t).URL + "/opds", HTTP: NewHTTPClient(true)}
	if got, err := c.Search(context.Background(), "x y"); err != nil || len(got) != 1 {
		t.Fatalf("%v %+v", err, got)
	}
	want := []string{"/opds", "/opds/search?searchTerm=x+y&searchType=books"}
	if got := f.requests(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%v", got)
	}
}

// When the Atom search fails, the description's search answers, and is the
// one asked from then on.
func TestTemplateFallsBackToDescription(t *testing.T) {
	f := &recorder{search: func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/opds/search" {
			w.WriteHeader(500)
			return
		}
		fmt.Fprint(w, feedOf("", "a"))
	}}
	c := &Client{URL: f.serve(t).URL + "/opds", HTTP: NewHTTPClient(true)}
	tm, err := c.Template(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if p, err := c.Page(context.Background(), tm, "x"); err != nil || len(p.Entries) != 1 {
			t.Fatalf("%v %+v", err, p)
		}
	}
	want := []string{"/opds", "/opds/search?searchTerm=x&searchType=books", "/opds/opensearch.xml", "/opds/other?q=x", "/opds/other?q=x"}
	if got := f.requests(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("%v", got)
	}
}

// A request that hangs is given up and tried once more.
func TestHungRequestIsTriedAgain(t *testing.T) {
	var mu sync.Mutex
	n := 0
	f := &recorder{search: func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n++
		first := n == 1
		mu.Unlock()
		if first {
			<-r.Context().Done()
			return
		}
		fmt.Fprint(w, feedOf("", "a"))
	}}
	c := &Client{URL: f.serve(t).URL + "/opds", HTTP: NewHTTPClient(true), Hang: 200 * time.Millisecond}
	if got, err := c.Search(context.Background(), "x"); err != nil || len(got) != 1 {
		t.Fatalf("%v %+v", err, got)
	}
}

// With a Gate, a catalog hears one request at a time.
func TestGateAllowsOneRequestAtATime(t *testing.T) {
	f := &recorder{search: func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		fmt.Fprint(w, feedOf("", "a"))
	}}
	srv := f.serve(t)
	gate := make(chan struct{}, 1)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			c := &Client{URL: srv.URL + "/opds", HTTP: NewHTTPClient(true), Gate: gate}
			if _, err := c.Search(context.Background(), "x"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.most != 1 {
		t.Fatalf("%d requests at once", f.most)
	}
}
