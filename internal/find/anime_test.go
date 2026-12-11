package find

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
)

func TestAnimeSeasonsRoute(t *testing.T) {
	mux := http.NewServeMux()
	Register(mux, Deps{Acquire: &fakeAcq{}, AnimeSeasons: func(_ context.Context, id int) []acquire.AnimeSeason {
		if id != 220542 {
			return nil
		}
		return []acquire.AnimeSeason{{Season: 3, Name: "Season 3", From: [2]int{1, 49}, To: [2]int{1, 59}, Episodes: 11}}
	}})
	w := do(mux, "GET", "/api/series/220542/anime-seasons", adultU, "")
	want := `{"seasons":[{"season":3,"name":"Season 3","from":[1,49],"to":[1,59],"episodes":11}]}`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := do(mux, "GET", "/api/series/5/anime-seasons", adultU, ""); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"seasons":[]}` {
		t.Fatalf("other title: %d %s", w.Code, w.Body)
	}
	if w := do(mux, "GET", "/api/series/5/anime-seasons", kidU, ""); w.Code != 403 {
		t.Fatalf("kid: %d", w.Code)
	}
}

func TestReleasesPassAnimeSeason(t *testing.T) {
	f := &fakeAcq{}
	mux := http.NewServeMux()
	Register(mux, Deps{Acquire: f})
	do(mux, "GET", "/api/releases?tmdbId=220542&kind=series&animeSeason=3", adultU, "")
	if len(f.releaseReqs) != 1 || f.releaseReqs[0].AnimeSeason != 3 {
		t.Fatalf("requests %+v", f.releaseReqs)
	}
}
