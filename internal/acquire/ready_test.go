package acquire

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

// A pack of two seasons: each episode is in the library once it is
// downloaded, the download goes on, and its completion places the rest.
func TestReadyEpisodesArePlacedWhileTheRestDownloads(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	const ih = "cccccccccccccccccccccccccccccccccccccccc"
	src := filepath.Join(e.root, "dl")
	h := e.eng.put(torrent.Status{InfoHash: ih, Name: "House", Mode: ModeDownload, Status: torrent.StatusDownloading, SaveDir: src})
	for i, name := range []string{"House/S1/1.01 House.mkv", "House/S1/1.02 House.mkv", "House/S2/2.01 House.mkv"} {
		p := filepath.Join(src, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		h.files = append(h.files, torrent.FileInfo{Index: i, Path: name, FullPath: p, Size: int64(len(name)), Progress: 0.5})
	}
	if _, err := e.svc.o.DB.ExecContext(ctx, `INSERT INTO acquisitions(infohash,kind,tmdb_id,title,year,season,episode,created_at) VALUES(?,?,1408,'Доктор Хаус',2004,0,0,'2026-12-24T10:19:06Z')`, ih, KindSeries); err != nil {
		t.Fatal(err)
	}
	placed := func() []string {
		var out []string
		filepath.WalkDir(filepath.Join(e.root, "media"), func(p string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() && filepath.Ext(p) == ".mkv" {
				out = append(out, filepath.Base(p))
			}
			return nil
		})
		slices.Sort(out)
		return out
	}
	step := func(want ...string) {
		t.Helper()
		e.svc.placeReady(ctx)
		e.svc.wait()
		if got := placed(); !slices.Equal(got, want) {
			t.Fatalf("placed %q, want %q", got, want)
		}
	}
	e1, e2, e3 := "Доктор Хаус - S01E01.mkv", "Доктор Хаус - S01E02.mkv", "Доктор Хаус - S02E01.mkv"
	downloading := func(want ...EpisodeProgress) {
		t.Helper()
		if got := e.svc.EpisodesProgress(ctx, 1408); !slices.Equal(got, want) {
			t.Fatalf("downloading %+v, want %+v", got, want)
		}
	}
	at := func(season, episode int, status string, done, size int64) EpisodeProgress {
		return EpisodeProgress{Season: season, Episode: episode, Status: status, Done: done, Size: size}
	}
	size := h.files[0].Size
	step()
	downloading(at(1, 1, "active", size/2, size), at(1, 2, "active", size/2, size), at(2, 1, "active", size/2, size))
	h.files[1].Progress = 1
	// downloaded, not in the library yet
	downloading(at(1, 1, "active", size/2, size), at(1, 2, "active", size, size), at(2, 1, "active", size/2, size))
	step(e2)
	downloading(at(1, 1, "active", size/2, size), at(2, 1, "active", size/2, size))
	h.files[0].Progress = 1
	step(e1, e2)
	step(e1, e2)
	if a, err := e.svc.acquisition(ctx, ih); err != nil || a.OrganizedAt.Valid || a.Attempts != 0 {
		t.Fatalf("the download counts as organized: %+v %v", a, err)
	}
	// a restart forgets what was placed: again, and no second copies
	e.svc.readyPlaced = nil
	step(e1, e2)
	h.files[2].Progress = 1
	e.eng.complete(ih)
	e.svc.wait()
	if got := placed(); !slices.Equal(got, []string{e1, e2, e3}) {
		t.Fatalf("placed %q", got)
	}
	downloading()
	if a, _ := e.svc.acquisition(ctx, ih); !a.OrganizedAt.Valid || a.Error != "" {
		t.Fatalf("not organized at the end: %+v", a)
	}
}
