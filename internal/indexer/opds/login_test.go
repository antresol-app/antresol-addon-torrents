package opds

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// An https catalog behind a proxy often links its own pages by http: they are
// read from its https address, and the login is not sent in the clear.
func TestLoginStaysOffPlainHTTP(t *testing.T) {
	var plainHits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { plainHits.Add(1) }))
	defer plain.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "reader" || p != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/opds" {
			fmt.Fprintf(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>c</title>
<link rel="search" type="application/atom+xml" href="%s/find?searchTerm={searchTerms}"/></feed>`, plain.URL)
			return
		}
		fmt.Fprint(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>r</title><entry><title>Book</title><id>1</id>
<link rel="http://opds-spec.org/acquisition" type="application/epub+zip" href="/b/1"/></entry></feed>`)
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL + "/opds", Username: "reader", Password: "secret", HTTP: srv.Client()}
	got, err := c.Search(context.Background(), "x")
	if err != nil || len(got) != 1 || plainHits.Load() != 0 {
		t.Fatalf("%v %+v, %d by plain http", err, got, plainHits.Load())
	}
}

// A connection that breaks is tried once more; an answer, even a bad one, is
// not asked for again.
func TestBrokenConnectionIsTriedAgain(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			c, _, _ := w.(http.Hijacker).Hijack()
			c.Close()
			return
		}
		if r.URL.Path == "/bad" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, `<feed xmlns="http://www.w3.org/2005/Atom"><title>c</title></feed>`)
	}))
	defer srv.Close()
	c := &Client{URL: srv.URL + "/opds", HTTP: NewHTTPClient(true)}
	if err := c.Test(context.Background()); err != nil || hits.Load() != 2 {
		t.Fatalf("%v after %d requests", err, hits.Load())
	}
	c.URL = srv.URL + "/bad"
	if err := c.Test(context.Background()); err == nil || hits.Load() != 3 {
		t.Fatalf("%v after %d requests", err, hits.Load())
	}
}
