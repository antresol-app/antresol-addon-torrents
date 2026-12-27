package coreadapt_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/coreadapt"
	"github.com/antresol-app/antresol/addonkit"
)

// The voice memory's calls; a server without it is no habit and no failure.
func TestVoices(t *testing.T) {
	var bodies []map[string]any
	old := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if old {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Error("no token")
		}
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		json.Unmarshal(b, &m)
		m["path"] = r.URL.Path
		bodies = append(bodies, m)
		if r.URL.Path == "/api/addon-core/v1/voices/match" {
			io.WriteString(w, `{"habit":{"voice":"LostFilm"},"index":1}`)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	v := coreadapt.NewVoices(addonkit.Env{CoreURL: srv.URL, Token: "tok"})
	names := []coreadapt.VoiceName{{Voice: "a"}, {Voice: "LostFilm", Lang: "ru", Dub: "multi"}}
	if i, err := v.Match(ctx, 2, 7, names); err != nil || i != 1 {
		t.Fatal(i, err)
	}
	if err := v.Watched(ctx, coreadapt.VoiceWatched{UserID: 2, Kind: "series", TMDBID: 7, Season: 1, Episode: 2, VoiceName: names[1], PlayedMs: 5}); err != nil {
		t.Fatal(err)
	}
	if w := bodies[1]; w["path"] != "/api/addon-core/v1/voices/watched" || w["voice"] != "LostFilm" || w["lang"] != "ru" || w["dub"] != "multi" || w["playedMs"] != float64(5) || w["userId"] != float64(2) {
		t.Fatalf("watched: %v", w)
	}
	old = true
	if i, err := v.Match(ctx, 2, 7, names); err != nil || i != -1 {
		t.Fatal(i, err)
	}
	if err := v.Watched(ctx, coreadapt.VoiceWatched{}); err != nil {
		t.Fatal(err)
	}
}

// The calls against the core's recorded answers.
func TestVoices_Replayed(t *testing.T) {
	v := coreadapt.NewVoices(addonkit.Env{CoreURL: replayURL(t), Token: "tok"})
	if i, err := v.Match(ctx, 2, 1399, []coreadapt.VoiceName{{Voice: "NewStudio"}, {Voice: "LostFilm"}}); err != nil || i != 1 {
		t.Fatal(i, err)
	}
	if err := v.Watched(ctx, coreadapt.VoiceWatched{UserID: 2, Kind: "series", TMDBID: 1399}); err != nil {
		t.Fatal(err)
	}
}
