package find

import (
	"strings"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/release"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
)

// «Все сезоны» of «Скачать» in the apps: the season step offers it (more than
// one season; not to watch), the quality and the release steps follow with
// the whole series' packs, and «Лучшая раздача каждого сезона» queues the
// seasons one by one in the background.

func TestApp_KeepAllSeasons_Steps(t *testing.T) {
	e := newAppEnv(t)
	s := e.step(t, `{"way":"keep","kind":"series","tmdbId":10}`)
	if len(s.Rows) != 3 || s.Rows[0].Label != "Все сезоны" || s.Rows[0].Detail != "2 сезона" || s.Rows[0].Final || s.Rows[0].Current {
		t.Fatalf("seasons: %+v", s.Rows)
	}
	if s.Rows[1].Label != "Сезон 1" || s.Rows[2].Label != "Сезон 2" {
		t.Fatalf("the seasons follow: %+v", s.Rows)
	}
	// to watch, a season and an episode are needed: no «Все сезоны»
	if w := e.step(t, `{"way":"watch","kind":"series","tmdbId":10}`); len(w.Rows) != 2 || w.Rows[0].Label != "Сезон 1" {
		t.Fatalf("watch: %+v", w.Rows)
	}
	// one season is not «все»
	if one := e.step(t, `{"way":"keep","kind":"series","tmdbId":98}`); len(one.Rows) != 1 || one.Rows[0].Label != "Сезон 1" {
		t.Fatalf("one season: %+v", one.Rows)
	}
	// English
	en := e.call("POST", "/api/app/step", `{"id":5,"lang":"en"}`, `{"way":"keep","kind":"series","tmdbId":10}`)
	if !strings.Contains(en.Body.String(), `"label":"All Seasons"`) || !strings.Contains(en.Body.String(), `"detail":"2 seasons"`) {
		t.Fatalf("en: %s", en.Body)
	}

	// the quality is asked for all of them, then the whole-series packs
	q := e.step(t, refBody("keep", "series", 10, s.Rows[0].Ref, ""))
	if q.Title != "Качество" || len(q.Rows) != 4 || len(e.acq.relReqs) != 0 {
		t.Fatalf("qualities: %+v", q)
	}
	pack := indexer.ScoredRelease{SourceID: 4, Info: release.Info{Resolution: 1080, IsSeasonPack: true}}
	pack.Result.Title = "Сериал. Все сезоны 1080p"
	pack.Result.Link = "http://t/all.torrent"
	multi := indexer.ScoredRelease{SourceID: 4, Info: release.Info{Resolution: 1080}}
	multi.Result.Title = "Show.S01-S02.1080p"
	multi.Result.Link = "http://t/s12.torrent"
	single := indexer.ScoredRelease{SourceID: 4, Info: release.Info{Resolution: 1080}}
	single.Result.Title = "Show.S01E01.1080p"
	single.Result.Link = "http://t/e1.torrent"
	e.acq.relResp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{single, pack, multi}}
	rels := e.step(t, refBody("keep", "series", 10, q.Rows[2].Ref, "")) // 1080p
	if got := e.acq.relReqs; len(got) != 1 || got[0].Season != 0 || got[0].Episode != 0 || got[0].Kind != "series" {
		t.Fatalf("the packs of the whole series are searched: %+v", got)
	}
	if len(rels.Rows) != 3 || rels.Rows[0].Label != "Лучшая раздача каждого сезона" || rels.Rows[0].Detail != "1080p" || !rels.Rows[0].Final {
		t.Fatalf("releases: %+v", rels.Rows)
	}
	if rels.Note == "" || !rels.Rows[1].Final || !rels.Rows[2].Final {
		t.Fatalf("packs: %+v %q", rels.Rows, rels.Note)
	}
}

func TestApp_KeepAllSeasons_RunQueuesEachSeason(t *testing.T) {
	e := newAppEnv(t)
	ref := appRef{K: refBest, A: true, Q: "1080p"}.encode()
	w := e.post("/api/app/run", refBody("keep", "series", 10, ref, ""))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"done":"Ищем раздачи для сезонов: 1, 2. Они появятся в «Загрузках» по мере готовности."}` {
		t.Fatalf("answer: %d %s", w.Code, w.Body)
	}
	if len(e.acq.acquired) != 0 || len(e.later) != 1 {
		t.Fatalf("the answer waits for no search: %d started, %d later", len(e.acq.acquired), len(e.later))
	}
	e.later[0]()
	if len(e.acq.acquired) != 2 {
		t.Fatalf("started: %+v", e.acq.acquired)
	}
	for i, a := range e.acq.acquired {
		if a.Mode != "download" || a.Kind != "series" || a.Season != i+1 || a.Quality != "1080p" || a.Resolution != "1080p" || a.ReleaseLink != "" ||
			!a.Background || !a.CheckLink || a.TMDBID != 10 || a.UserID != 5 {
			t.Fatalf("season %d: %+v", i+1, a)
		}
	}
	if e.added != 2 {
		t.Fatalf("holds told %d times", e.added)
	}
}

func TestApp_KeepAllSeasons_SkipsWhatIsThere(t *testing.T) {
	e := newAppEnv(t)
	ref := appRef{K: refBest, A: true}.encode()
	// the library has all three episodes of season 1 and one of two...
	e.have = map[[2]int]bool{{1, 1}: true, {1, 2}: true, {1, 3}: true}
	w := e.post("/api/app/run", refBody("keep", "series", 10, ref, ""))
	if !strings.Contains(w.Body.String(), "для сезонов: 2.") || !strings.Contains(w.Body.String(), "Уже есть или скачиваются: 1.") {
		t.Fatalf("answer: %s", w.Body)
	}
	e.later[0]()
	if len(e.acq.acquired) != 1 || e.acq.acquired[0].Season != 2 || e.acq.acquired[0].Quality != "" {
		t.Fatalf("only season 2: %+v", e.acq.acquired)
	}

	// a season that downloads (or waits paused) is left alone, a finished one that is not in the library is fetched
	e = newAppEnv(t)
	e.acq.progress = map[int]string{1: "active", 2: "done"}
	w = e.post("/api/app/run", refBody("keep", "series", 10, ref, ""))
	if !strings.Contains(w.Body.String(), "для сезонов: 2.") || !strings.Contains(w.Body.String(), "Уже есть или скачиваются: 1.") {
		t.Fatalf("answer: %s", w.Body)
	}
	e.later[0]()
	if len(e.acq.acquired) != 1 || e.acq.acquired[0].Season != 2 {
		t.Fatalf("only season 2: %+v", e.acq.acquired)
	}
	// a paused download counts, and one episode of a one-episode season is all of it
	e = newAppEnv(t)
	e.acq.progress = map[int]string{1: "paused"}
	e.have = map[[2]int]bool{{2, 1}: true}
	w = e.post("/api/app/run", refBody("keep", "series", 10, ref, ""))
	if !strings.Contains(w.Body.String(), "Все сезоны уже на сервере") || len(e.later) != 0 {
		t.Fatalf("nothing to add: %s", w.Body)
	}
}

// Nothing is left to add: the answer says so, no work is queued.
func TestApp_KeepAllSeasons_NothingToAdd(t *testing.T) {
	e := newAppEnv(t)
	e.have = map[[2]int]bool{{1, 1}: true, {1, 2}: true, {1, 3}: true}
	e.acq.progress = map[int]string{2: "active"}
	w := e.post("/api/app/run", refBody("keep", "series", 10, appRef{K: refBest, A: true}.encode(), ""))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"done":"Все сезоны уже на сервере или скачиваются."}` || len(e.later) != 0 {
		t.Fatalf("%d %s, %d later", w.Code, w.Body, len(e.later))
	}
	// the library does not answer: nothing is assumed there
	e = newAppEnv(t)
	e.haveErr = userErr()
	e.post("/api/app/run", refBody("keep", "series", 10, appRef{K: refBest, A: true}.encode(), ""))
	e.later[0]()
	if len(e.acq.acquired) != 2 {
		t.Fatalf("both seasons: %+v", e.acq.acquired)
	}
}

// A season that finds no release does not stop the ones after it.
func TestApp_KeepAllSeasons_FailureDoesNotStop(t *testing.T) {
	e := newAppEnv(t)
	e.acq.failSeasons = map[int]bool{1: true}
	e.post("/api/app/run", refBody("keep", "series", 10, appRef{K: refBest, A: true}.encode(), ""))
	e.later[0]()
	if len(e.acq.acquired) != 2 || e.acq.acquired[1].Season != 2 {
		t.Fatalf("started: %+v", e.acq.acquired)
	}
	if e.added != 1 {
		t.Fatalf("holds told %d times", e.added)
	}
}

// A second tap while the seasons are being searched does not search them twice.
func TestApp_KeepAllSeasons_NotTwice(t *testing.T) {
	e := newAppEnv(t)
	ref := appRef{K: refBest, A: true}.encode()
	e.post("/api/app/run", refBody("keep", "series", 10, ref, ""))
	w := e.post("/api/app/run", refBody("keep", "series", 10, ref, ""))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"done":"Поиск раздач для всех сезонов уже идёт."}` || len(e.later) != 1 {
		t.Fatalf("second: %d %s, %d later", w.Code, w.Body, len(e.later))
	}
	// another title is not held back
	e.post("/api/app/run", refBody("keep", "series", 11, ref, ""))
	if len(e.later) != 2 {
		t.Fatalf("other title: %d later", len(e.later))
	}
	e.later[0]()
	e.post("/api/app/run", refBody("keep", "series", 10, ref, ""))
	if len(e.later) != 3 {
		t.Fatalf("after it ended: %d later", len(e.later))
	}
}

// A pack of the whole series, chosen by hand, is one download of no season.
func TestApp_KeepAllSeasons_RunPack(t *testing.T) {
	e := newAppEnv(t)
	ref := appRef{K: refRelease, A: true, Q: "1080p", L: "http://t/all.torrent", Src: 4}.encode()
	w := e.post("/api/app/run", refBody("keep", "series", 10, ref, ""))
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"done":"Загрузка началась"}` || len(e.later) != 0 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	a := e.acq.acquired[0]
	if a.Season != 0 || a.Kind != "series" || a.ReleaseLink != "http://t/all.torrent" || a.SourceID != 4 || a.Mode != "download" || a.Background {
		t.Fatalf("pack: %+v", a)
	}
}

func TestApp_KeepAllSeasons_Errors(t *testing.T) {
	e := newAppEnv(t)
	all := appRef{K: refBest, A: true}.encode()
	// only «Скачать» has «Все сезоны»
	for name, path := range map[string]string{"step": "/api/app/step", "run": "/api/app/run"} {
		if w := e.post(path, refBody("watch", "series", 10, appRef{K: refSeason, A: true}.encode(), "")); w.Code != 400 {
			t.Errorf("watch %s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := e.post("/api/app/run", refBody("watch", "series", 10, all, "")); w.Code != 400 {
		t.Errorf("watch run: %d %s", w.Code, w.Body)
	}
	// a film has no seasons
	if w := e.post("/api/app/run", refBody("keep", "movie", 3, all, "")); w.Code != 400 {
		t.Errorf("movie: %d %s", w.Code, w.Body)
	}
	// no seasons known: nothing to queue
	if w := e.post("/api/app/run", refBody("keep", "series", 99, all, "")); w.Code != 404 || !strings.Contains(w.Body.String(), "Сезонов не нашлось") {
		t.Errorf("no seasons: %d %s", w.Code, w.Body)
	}
	// TMDB failing is the service's error
	e.seasonsErr = userErr()
	if w := e.post("/api/app/run", refBody("keep", "series", 10, all, "")); w.Code != 503 {
		t.Errorf("seasons error: %d %s", w.Code, w.Body)
	}
	if len(e.acq.acquired) != 0 || len(e.later) != 0 {
		t.Fatal("an invalid run started something")
	}
}

func TestSeasonList(t *testing.T) {
	for in, want := range map[string]string{
		"1":         "1",
		"1,2":       "1, 2",
		"1,2,3":     "1–3",
		"1,2,3,5":   "1–3, 5",
		"2,4,5,6,9": "2, 4–6, 9",
		"1,3,5":     "1, 3, 5",
	} {
		var ns []int
		for _, f := range strings.Split(in, ",") {
			n := 0
			for _, c := range f {
				n = n*10 + int(c-'0')
			}
			ns = append(ns, n)
		}
		if got := seasonList(ns); got != want {
			t.Errorf("%v: %q, want %q", ns, got, want)
		}
	}
}
