package indexer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A topic's address and its .torrent link are the same release: the file,
// or the magnet of the topic when a bot check keeps the file back.
func TestRutrackerTopicLink(t *testing.T) {
	const magnet = "magnet:?xt=urn:btih:7C676071870E9923F7273767714EE138C60BBA61&tr=http%3A%2F%2Fbt4.t-ru.org%2Fann%3Fmagnet"
	blocked, hasMagnet, solved := false, true, []string{}
	challenge := func(w http.ResponseWriter) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte("<title>Just a moment...</title>"))
	}
	topic := func() string {
		if !hasMagnet {
			return "<html><body>no release here</body></html>"
		}
		return `<html><body><a class="magnet-link" href="` + strings.ReplaceAll(magnet, "&", "&amp;") + `">magnet</a></body></html>`
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/forum/index.php", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<a id="logged-in-username">alex</a>`))
	})
	mux.HandleFunc("/forum/dl.php", func(w http.ResponseWriter, r *http.Request) {
		if blocked {
			challenge(w)
			return
		}
		if c, err := r.Cookie("bb_session"); err != nil || c.Value != "0-1-abc" || r.URL.Query().Get("t") != "6957815" {
			t.Errorf("the file asked for as %s, cookie %v", r.URL, c)
		}
		w.Write([]byte("d4:infod4:name1:xee"))
	})
	mux.HandleFunc("/forum/viewtopic.php", func(w http.ResponseWriter, r *http.Request) { challenge(w) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	solver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct{ URL string }
		json.NewDecoder(r.Body).Decode(&q)
		solved = append(solved, strings.TrimPrefix(q.URL, srv.URL))
		json.NewEncoder(w).Encode(map[string]any{"status": "ok", "solution": map[string]any{"url": q.URL, "status": 200, "response": topic()}})
	}))
	t.Cleanup(solver.Close)
	e := newEnv(t)
	e.reload()
	ctx := context.Background()
	s, err := e.m.Add(ctx, "rutracker-org-cookie", map[string]string{"cookie": "bb_session=0-1-abc", "sitelink": srv.URL + "/"})
	if err != nil {
		t.Fatal(err)
	}
	e.m.SetFlareSolverr(solver.URL)
	// the site's other address: asked on the source's own one
	links := []string{"https://rutracker.org/forum/viewtopic.php?t=6957815", srv.URL + "/forum/dl.php?t=6957815"}
	for _, link := range links {
		if res, err := e.m.Download(ctx, s.ID, link); err != nil || !strings.HasPrefix(string(res.Torrent), "d4:info") {
			t.Fatalf("%s: %+v, %v", link, res, err)
		}
	}
	blocked = true
	for _, link := range links {
		if res, err := e.m.Download(ctx, s.ID, link); err != nil || res.Magnet != magnet {
			t.Fatalf("%s behind a bot check: %+v, %v", link, res, err)
		}
	}
	for _, p := range solved {
		if p != "/forum/viewtopic.php?t=6957815" {
			t.Fatalf("FlareSolverr asked for %s", p)
		}
	}
	hasMagnet = false
	if res, err := e.m.Download(ctx, s.ID, links[0]); err == nil {
		t.Fatalf("a topic without a release: %+v", res)
	}
}
