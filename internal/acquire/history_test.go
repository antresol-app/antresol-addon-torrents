package acquire

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/library"
	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

// histFx is the release fixture with what history keeps of a download:
// its name, when it was added and finished, who added it, its poster and
// the library file it became.
func histFx(t *testing.T) *relFx {
	t.Helper()
	f := newRelFx(t)
	added := time.Date(2026, 12, 7, 15, 22, 12, 0, time.UTC)
	done := time.Date(2026, 12, 7, 16, 34, 38, 0, time.UTC)
	uid := int64(2)
	f.status(t, func(s *torrent.Status) {
		s.Name, s.AddedAt, s.CompletedAt, s.AddedBy, s.AddedByUID = "Matrix.1999.1080p", added, &done, &uid, "uid-2"
	})
	if _, err := f.e.svc.o.DB.Exec(`UPDATE acquisitions SET poster='p.jpg', added_by=2, added_by_uid='uid-2', paths_json=? WHERE infohash=?`,
		`["`+f.lib+`"]`, f.ih); err != nil {
		t.Fatal(err)
	}
	return f
}

func history(t *testing.T, s *Service) []HistoryEntry {
	t.Helper()
	h, err := s.History(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func acqRows(t *testing.T, s *Service, ih string) int {
	t.Helper()
	var n int
	if err := s.o.DB.QueryRow(`SELECT COUNT(*) FROM acquisitions WHERE infohash=?`, ih).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestHistoryKeepsReleased: a torrent released after download leaves the
// list and its acquisition, and «История» has what it was.
func TestHistoryKeepsReleased(t *testing.T) {
	ctx := context.Background()
	f := histFx(t)
	if n := f.e.svc.ReleaseSweep(ctx); n != 1 {
		t.Fatalf("released %d", n)
	}
	if acqRows(t, f.e.svc, f.ih) != 0 {
		t.Fatal("the acquisition stays")
	}
	h := history(t, f.e.svc)
	if len(h) != 1 {
		t.Fatalf("history %+v", h)
	}
	e := h[0]
	if e.InfoHash != f.ih || e.Kind != KindMovie || e.Title != "Матрица" || e.Year != 1999 || e.TmdbID != 603 || e.Name != "Matrix.1999.1080p" ||
		e.Poster != "p.jpg" || e.Size != 21 || e.Files != 1 || !slices.Equal(e.Paths, []string{f.lib}) || e.Reason != HistoryReleased ||
		e.AddedByName == "" || e.AddedAt != "2026-12-07T15:22:12Z" || e.CompletedAt != "2026-12-07T16:34:38Z" ||
		e.OrganizedAt != "2026-11-01T10:00:00Z" || e.EndedAt == "" {
		t.Fatalf("entry %+v", e)
	}
	if _, err := time.Parse(time.RFC3339, e.EndedAt); err != nil {
		t.Fatalf("ended at %q", e.EndedAt)
	}
}

// TestHistoryKeepsRemoved: «Удалить из списка» of a download in the
// library (with the torrent's data or without) keeps it in history.
func TestHistoryKeepsRemoved(t *testing.T) {
	for _, data := range []bool{false, true} {
		t.Run(fmt.Sprint("data=", data), func(t *testing.T) {
			f := histFx(t)
			if err := f.e.svc.Remove(context.Background(), f.ih, data); err != nil {
				t.Fatal(err)
			}
			h := history(t, f.e.svc)
			if len(h) != 1 || h[0].Reason != HistoryRemoved || h[0].Title != "Матрица" || acqRows(t, f.e.svc, f.ih) != 0 {
				t.Fatalf("history %+v", h)
			}
		})
	}
}

// TestHistorySkipsWhatIsNotInTheLibrary: a download that was never put
// into the library, a stream and a torrent added by hand (no acquisition)
// leave nothing in history.
func TestHistorySkipsWhatIsNotInTheLibrary(t *testing.T) {
	cases := map[string]func(t *testing.T, f *relFx){
		"not organized": func(t *testing.T, f *relFx) { f.acq(t, KindMovie, 603, false) },
		"stream":        func(t *testing.T, f *relFx) { f.status(t, func(s *torrent.Status) { s.Mode = torrent.ModeStream }) },
		"organize error": func(t *testing.T, f *relFx) {
			f.e.svc.o.DB.Exec(`UPDATE acquisitions SET organize_error='нет места' WHERE infohash=?`, f.ih)
		},
		"no acquisition": func(t *testing.T, f *relFx) {
			f.e.svc.o.DB.Exec(`DELETE FROM acquisitions WHERE infohash=?`, f.ih)
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			f := histFx(t)
			mutate(t, f)
			if err := f.e.svc.Remove(context.Background(), f.ih, false); err != nil {
				t.Fatal(err)
			}
			if h := history(t, f.e.svc); len(h) != 0 {
				t.Fatalf("history %+v", h)
			}
		})
	}
}

// TestHistoryOutlivesReconcile: the start's reconcile drops acquisitions
// of unlisted torrents, never history.
func TestHistoryOutlivesReconcile(t *testing.T) {
	ctx := context.Background()
	f := histFx(t)
	if err := f.e.svc.Remove(ctx, f.ih, false); err != nil {
		t.Fatal(err)
	}
	f.e.svc.reconcile(ctx)
	if h := history(t, f.e.svc); len(h) != 1 {
		t.Fatalf("history %+v", h)
	}
}

// TestHistoryHidesListed: a download added again is in the list, not in
// history; history shows it again once it leaves.
func TestHistoryHidesListed(t *testing.T) {
	ctx := context.Background()
	f := histFx(t)
	if err := f.e.svc.Remove(ctx, f.ih, false); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	f.e.eng.put(torrent.Status{InfoHash: f.ih, Mode: torrent.ModeDownload, Status: torrent.StatusDownloading, AddedAt: now})
	if h := history(t, f.e.svc); len(h) != 0 {
		t.Fatalf("history of a listed download %+v", h)
	}
}

// TestHistoryNewestFirstAndCapped: newest first by when they left; past
// historyCap rows the oldest go.
func TestHistoryNewestFirstAndCapped(t *testing.T) {
	ctx := context.Background()
	f := histFx(t)
	db := f.e.svc.o.DB
	for i := range historyCap + 5 {
		at := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		if _, err := db.Exec(`INSERT INTO download_history (infohash, kind, title, ended_at, end_reason) VALUES (?, 'movie', ?, ?, 'removed')`,
			fmt.Sprintf("old%04d", i), fmt.Sprint("Фильм ", i), at); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.e.svc.Remove(ctx, f.ih, false); err != nil {
		t.Fatal(err)
	}
	h := history(t, f.e.svc)
	if len(h) != historyCap || h[0].InfoHash != f.ih || h[1].InfoHash != fmt.Sprintf("old%04d", historyCap+4) {
		t.Fatalf("%d rows, first %+v", len(h), h[0])
	}
	var oldest int
	db.QueryRow(`SELECT COUNT(*) FROM download_history WHERE infohash IN ('old0000', 'old0005')`).Scan(&oldest)
	if oldest != 0 {
		t.Fatal("the oldest rows stay past the cap")
	}
}

// TestHistoryForgetAndClear: «Убрать из истории» forgets one row,
// «Очистить историю» every row; the library's files stay (nothing is
// asked of the library or the disk).
func TestHistoryForgetAndClear(t *testing.T) {
	ctx := context.Background()
	f := histFx(t)
	if err := f.e.svc.Remove(ctx, f.ih, false); err != nil {
		t.Fatal(err)
	}
	f.e.svc.o.DB.Exec(`INSERT INTO download_history (infohash, kind, title, ended_at, end_reason) VALUES ('other', 'movie', 'Дюна', '2025-01-01T00:00:00Z', 'released')`)
	unbound := len(f.e.lib.Library.Unbound)
	if err := f.e.svc.ForgetHistory(ctx, f.ih); err != nil {
		t.Fatal(err)
	}
	if h := history(t, f.e.svc); len(h) != 1 || h[0].InfoHash != "other" {
		t.Fatalf("history %+v", h)
	}
	if err := f.e.svc.ForgetHistory(ctx, f.ih); !isNotFound(err) {
		t.Fatalf("forget a missing row: %v", err)
	} else if _, ok := UserMessage(err); !ok {
		t.Fatalf("forget a missing row says nothing in words (a 500, not a 404): %v", err)
	}
	if err := f.e.svc.ClearHistory(ctx); err != nil {
		t.Fatal(err)
	}
	if h := history(t, f.e.svc); len(h) != 0 {
		t.Fatalf("history %+v", h)
	}
	if fileExists(f.lib) == false || len(f.e.lib.Library.Unbound) != unbound {
		t.Fatal("history touched the library")
	}
}

// TestHistoryItemOfAlbum: a download without a TMDB title opens its
// library item: the album its files became (not a track, not the
// artist).
func TestHistoryItemOfAlbum(t *testing.T) {
	f := histFx(t)
	f.acq(t, KindMusic, 0, true)
	f.e.lib.Library.Items = []library.Item{
		{ID: 9, Kind: library.KindArtist, Title: "Кино"},
		{ID: 10, Kind: library.KindAlbum, Title: "Группа крови", ParentID: 9},
		{ID: 11, Kind: library.KindTrack, Title: "Кукушка", ParentID: 10},
	}
	f.e.lib.Library.Files = nil
	f.e.lib.addFile(library.File{ItemID: 11, Path: f.lib})
	if err := f.e.svc.Remove(context.Background(), f.ih, false); err != nil {
		t.Fatal(err)
	}
	h := history(t, f.e.svc)
	if len(h) != 1 || h[0].ItemID == nil || *h[0].ItemID != 10 {
		t.Fatalf("history %+v", h)
	}
}

func isNotFound(err error) bool { return err != nil && errors.Is(err, ErrNotFound) }

func fileExists(p string) bool {
	_, err := os.Stat(filepath.Clean(p))
	return err == nil
}

// TestHistoryDirect: a direct download put into the library is in the
// list while it is listed and in history once it is not.
func TestHistoryDirect(t *testing.T) {
	ctx := context.Background()
	e := newDirectEnv(t, 50)
	res, err := e.svc.Acquire(ctx, AcquireRequest{Kind: KindBook, Title: "Мастер и Маргарита", Artist: "Михаил Булгаков", Mode: ModeDownload, UserID: 1})
	if err != nil {
		t.Fatal(err)
	}
	waitDirect(t, e.svc, res.InfoHash)
	if h := history(t, e.svc); len(h) != 0 {
		t.Fatalf("history of a listed direct download %+v", h)
	}
	if err := e.svc.Remove(ctx, res.InfoHash, false); err != nil {
		t.Fatal(err)
	}
	h := history(t, e.svc)
	path := filepath.Join(e.ebooks, "Михаил Булгаков", "Мастер и Маргарита.epub")
	if len(h) != 1 || h[0].InfoHash != res.InfoHash || h[0].Reason != HistoryDirect || h[0].Kind != KindBook || h[0].Title != "Мастер и Маргарита" ||
		h[0].Size != 8 || h[0].Files != 1 || !slices.Equal(h[0].Paths, []string{path}) || h[0].CompletedAt == "" {
		t.Fatalf("history %+v", h)
	}
}
