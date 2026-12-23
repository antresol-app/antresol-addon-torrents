package acquire

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/library"
	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
	"github.com/antresol-app/antresol/addonkit"
)

const relIH = "cccccccccccccccccccccccccccccccccccccccc"

// relPolicy is a release policy over plain maps: the setting, the active
// follows ("kind:tmdb") and the tracked statuses of series by TMDB id.
type relPolicy struct {
	on        bool
	follows   map[string]bool
	statuses  map[int64]string // absent: the core does not track the title
	statusErr error
	asked     atomic.Int32 // SeriesStatus calls
}

func (p *relPolicy) policy() ReleasePolicy {
	return ReleasePolicy{
		Enabled: func(context.Context) (bool, error) { return p.on, nil },
		Following: func(_ context.Context, kind string, id int64) (bool, error) {
			return p.follows[kind+":"+strconv.FormatInt(id, 10)], nil
		},
		SeriesStatus: func(_ context.Context, id int64) (string, error) {
			p.asked.Add(1)
			return p.statuses[id], p.statusErr
		},
	}
}

// relFx is a finished download for the release rules: a torrent of the
// fake engine with a video and an .nfo, the library's hard link of the
// video, the ref bound to it and an organized acquisition.
type relFx struct {
	e      *env
	pol    *relPolicy
	ih     string
	video  string // the torrent's file
	lib    string // the library's link of it
	nfo    string
	h      *fakeHandle
	fileID int64
}

// relCase changes the fixture before the rules look at it.
type relCase struct {
	name   string
	reason string // "" = releasable
	mutate func(t *testing.T, f *relFx)
}

func newRelFx(t *testing.T) *relFx {
	t.Helper()
	e := newEnv(t)
	f := &relFx{e: e, pol: &relPolicy{on: true, follows: map[string]bool{}, statuses: map[int64]string{}}, ih: relIH}
	dir := filepath.Join(e.root, "torrents", "movies", "Матрица.1999")
	f.video = writeFile(t, dir, "Матрица.1999.mkv", "video bytes")
	f.nfo = writeFile(t, dir, "Матрица.1999.nfo", "small text")
	f.lib = filepath.Join(e.root, "media/movies", "Матрица (1999)", "Матрица (1999).mkv")
	if err := os.MkdirAll(filepath.Dir(f.lib), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(f.video, f.lib); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	f.h = e.eng.put(torrent.Status{InfoHash: f.ih, Mode: torrent.ModeDownload, Status: torrent.StatusSeeding, CompletedAt: &now, Size: 21, SaveDir: filepath.Dir(dir)})
	f.h.files = []torrent.FileInfo{
		{Index: 0, Path: "Матрица.1999/Матрица.1999.mkv", FullPath: f.video, Size: 11, Progress: 1, Selected: true},
		{Index: 1, Path: "Матрица.1999/Матрица.1999.nfo", FullPath: f.nfo, Size: 10, Progress: 1, Selected: true},
	}
	e.lib.Library.Items = []library.Item{{ID: 1, Kind: library.KindMovie, Title: "Матрица", TmdbID: 603}}
	f.fileID = e.lib.addFile(library.File{ItemID: 1, Path: f.lib})
	e.lib.Library.Refs = map[string][]string{f.ih: {f.lib}}
	f.acq(t, KindMovie, 603, true)
	e.svc.SetReleasePolicy(f.pol.policy())
	return f
}

// acq (re)writes the acquisition row of the torrent.
func (f *relFx) acq(t *testing.T, kind string, tmdb int, organized bool) {
	t.Helper()
	f.e.svc.o.DB.Exec(`DELETE FROM acquisitions WHERE infohash=?`, f.ih)
	org := "NULL"
	if organized {
		org = "'2026-11-01T10:00:00Z'"
	}
	if _, err := f.e.svc.o.DB.Exec(`INSERT INTO acquisitions (infohash, kind, tmdb_id, title, year, organized_at) VALUES (?, ?, ?, 'Матрица', 1999, `+org+`)`,
		f.ih, kind, tmdb); err != nil {
		t.Fatal(err)
	}
}

// pendingUnbinds counts the unbinds waiting in the database.
func (f *relFx) pendingUnbinds(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.e.svc.o.DB.QueryRow(`SELECT COUNT(*) FROM pending_unbinds`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *relFx) status(t *testing.T, fn func(s *torrent.Status)) {
	t.Helper()
	f.e.eng.mu.Lock()
	defer f.e.eng.mu.Unlock()
	s := f.e.eng.st[f.ih]
	fn(&s)
	f.e.eng.st[f.ih] = s
}

// otherFile adds a small selected file of the torrent that the library does
// not have.
func (f *relFx) otherFile(t *testing.T, name string) {
	t.Helper()
	p := writeFile(t, filepath.Dir(f.video), name, "another download")
	f.h.files = append(f.h.files, torrent.FileInfo{Index: len(f.h.files), Path: "x/" + name, FullPath: p, Size: 16, Progress: 1, Selected: true})
}

// bigFile adds a selected file of size bytes (a sparse file) to the torrent.
func (f *relFx) bigFile(t *testing.T, name string, size int64, selected bool) string {
	t.Helper()
	p := filepath.Join(filepath.Dir(f.video), name)
	fh, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := fh.Truncate(size); err != nil {
		t.Fatal(err)
	}
	fh.Close()
	i := len(f.h.files)
	f.h.files = append(f.h.files, torrent.FileInfo{Index: i, Path: "Матрица.1999/" + name, FullPath: p, Size: size, Progress: 1})
	if !selected { // the fake handle reports the selection it holds
		for j := range i {
			f.h.selection = append(f.h.selection, j)
		}
	}
	return p
}

// copied makes the library's file a copy of the torrent's, not a link, with
// the source's time or a later one.
func (f *relFx) copied(t *testing.T, text string, sameAge bool) {
	t.Helper()
	if err := os.Remove(f.lib); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Dir(f.lib), filepath.Base(f.lib), text)
	sameTime(t, f.video, f.lib)
	if !sameAge {
		late := time.Now().Add(time.Hour)
		if err := os.Chtimes(f.lib, late, late); err != nil {
			t.Fatal(err)
		}
	}
}

// sameTime gives file to the modification time of file from.
func sameTime(t *testing.T, from, to string) {
	t.Helper()
	fi, err := os.Stat(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(to, fi.ModTime(), fi.ModTime()); err != nil {
		t.Fatal(err)
	}
}

// album makes the torrent's video a track of the library, with a booklet
// beside it: a large scan, a small one and a PDF.
func (f *relFx) album(t *testing.T) (scan, cover, pdf string) {
	t.Helper()
	dir := filepath.Dir(f.video)
	track := filepath.Join(dir, "01 Track.flac")
	lib := filepath.Join(f.e.root, "media/music", "01 Track.flac")
	if err := os.MkdirAll(filepath.Dir(lib), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(os.Rename(f.video, track), os.Link(track, lib)); err != nil {
		t.Fatal(err)
	}
	f.h.files[0].Path, f.h.files[0].FullPath = "Матрица.1999/01 Track.flac", track
	f.e.lib.Library.Files[0].Path = lib
	f.e.lib.Library.Refs = map[string][]string{f.ih: {lib}}
	f.video, f.lib = track, lib
	f.acq(t, KindMusic, 0, true)
	return f.bigFile(t, "Scan 1.png", releaseExtraMax+1, true), f.bigFile(t, "cover.jpg", 1000, true), f.bigFile(t, "Booklet.pdf", 1000, true)
}

var errBoom = errors.New("boom")

// TestReleaseRules: a finished, organized movie is releasable; each
// exclusion keeps the torrent, with its reason. The sweep releases only
// the first; the second column is the manual «Отпустить сейчас», which
// overrides the series and follow rules only.
func TestReleaseRules(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		relCase
		manualOK bool // the manual release goes through anyway
	}{
		{relCase{"movie", "", nil}, true},
		{relCase{"not finished", "not_complete", func(t *testing.T, f *relFx) {
			f.status(t, func(s *torrent.Status) { s.CompletedAt, s.Status = nil, torrent.StatusDownloading })
		}}, false},
		{relCase{"error", "not_complete", func(t *testing.T, f *relFx) {
			f.status(t, func(s *torrent.Status) { s.Error = "disk gone" })
		}}, false},
		{relCase{"paused", "not_complete", func(t *testing.T, f *relFx) {
			f.status(t, func(s *torrent.Status) { s.Status = torrent.StatusPaused })
		}}, false},
		{relCase{"stream cache", "stream", func(t *testing.T, f *relFx) {
			f.status(t, func(s *torrent.Status) { s.Mode = torrent.ModeStream })
		}}, false},
		{relCase{"keep listed", "keep_listed", func(t *testing.T, f *relFx) {
			f.status(t, func(s *torrent.Status) { s.KeepListed = true })
		}}, false},
		{relCase{"not organized yet", "not_organized", func(t *testing.T, f *relFx) { f.acq(t, KindMovie, 603, false) }}, false},
		{relCase{"organize failed", "not_organized", func(t *testing.T, f *relFx) {
			f.e.svc.o.DB.Exec(`UPDATE acquisitions SET organize_error='no space' WHERE infohash=?`, f.ih)
		}}, false},
		{relCase{"no library files", "not_in_library", func(t *testing.T, f *relFx) { f.e.lib.Library.Refs = nil }}, false},
		{relCase{"video not in the library", "not_in_library", func(t *testing.T, f *relFx) {
			// a second video the library never took
			p := writeFile(t, filepath.Dir(f.video), "Матрица.1999.extended.mkv", "another cut")
			f.h.files = append(f.h.files, torrent.FileInfo{Index: 2, Path: "x/Матрица.1999.extended.mkv", FullPath: p, Size: 11, Progress: 1, Selected: true})
		}}, false},
		{relCase{"audio not in the library", "not_in_library", func(t *testing.T, f *relFx) {
			p := writeFile(t, filepath.Dir(f.video), "Матрица.rus.mka", "voice")
			f.h.files = append(f.h.files, torrent.FileInfo{Index: 2, Path: "x/Матрица.rus.mka", FullPath: p, Size: 5, Progress: 1, Selected: true})
		}}, false},
		{relCase{"book not in the library", "not_in_library", func(t *testing.T, f *relFx) { f.otherFile(t, "Книга.epub") }}, false},
		{relCase{"zipped fb2 not in the library", "not_in_library", func(t *testing.T, f *relFx) { f.otherFile(t, "Книга.fb2.zip") }}, false},
		{relCase{"pdf not in the library", "not_in_library", func(t *testing.T, f *relFx) { f.otherFile(t, "Книга.pdf") }}, false},
		{relCase{"djvu not in the library", "not_in_library", func(t *testing.T, f *relFx) { f.otherFile(t, "Книга.djvu") }}, false},
		{relCase{"comic not in the library", "not_in_library", func(t *testing.T, f *relFx) { f.otherFile(t, "Том 2.cbz") }}, false},
		{relCase{"comic rar not in the library", "not_in_library", func(t *testing.T, f *relFx) { f.otherFile(t, "Том 3.cbr") }}, false},
		{relCase{"library file is another file of the same name", "not_in_library", func(t *testing.T, f *relFx) {
			// neither a link nor a copy, only as big and as old
			other := filepath.Join(f.e.root, "media/movies", "Другое (2000)", "Другое (2000).mkv")
			writeFile(t, filepath.Dir(other), filepath.Base(other), "other bytes")
			sameTime(t, f.video, other)
			f.e.lib.Library.Files[0].Path = other
			f.e.lib.Library.Refs = map[string][]string{f.ih: {other}}
		}}, false},
		{relCase{"library file is a copy", "", func(t *testing.T, f *relFx) { f.copied(t, "video bytes", true) }}, true},
		{relCase{"library copy changed since", "not_in_library", func(t *testing.T, f *relFx) { f.copied(t, "video bytes", false) }}, false},
		{relCase{"one library copy, two files alike", "not_in_library", func(t *testing.T, f *relFx) {
			f.copied(t, "video bytes", true)
			p := writeFile(t, filepath.Dir(f.video), "twin.mkv", "video bytes")
			sameTime(t, f.video, p)
			f.h.files = append(f.h.files, torrent.FileInfo{Index: 2, Path: "x/twin.mkv", FullPath: p, Size: 11, Progress: 1, Selected: true})
		}}, false},
		{relCase{"film with a big picture", "extra_files", func(t *testing.T, f *relFx) { f.bigFile(t, "poster.png", releaseExtraMax+1, true) }}, false},
		{relCase{"big extra file", "extra_files", func(t *testing.T, f *relFx) { f.bigFile(t, "bonus.iso", releaseExtraMax+1, true) }}, false},
		{relCase{"small extra file", "", func(t *testing.T, f *relFx) { f.bigFile(t, "cover.jpg", releaseExtraMax, true) }}, true},
		{relCase{"big file not selected", "", func(t *testing.T, f *relFx) { f.bigFile(t, "bonus.iso", releaseExtraMax*5, false) }}, true},
		{relCase{"followed movie", "followed", func(t *testing.T, f *relFx) { f.pol.follows["movie:603"] = true }}, true},
		{relCase{"pinned release", "pinned", func(t *testing.T, f *relFx) {
			if _, err := f.e.svc.o.DB.Exec(`INSERT INTO pinned_releases (title_id, infohash, pinned_at) VALUES (5, ?, 'x')`, strings.ToUpper(f.ih)); err != nil {
				t.Fatal(err)
			}
		}}, false},
		{relCase{"series, no TMDB id", "series_ongoing", func(t *testing.T, f *relFx) { f.acq(t, KindSeries, 0, true) }}, true},
		{relCase{"series, not tracked", "series_ongoing", func(t *testing.T, f *relFx) { f.acq(t, KindSeries, 1399, true) }}, true},
		{relCase{"series, airing", "series_ongoing", func(t *testing.T, f *relFx) {
			f.acq(t, KindSeries, 1399, true)
			f.pol.statuses[1399] = "airing"
		}}, true},
		{relCase{"series, upcoming", "series_ongoing", func(t *testing.T, f *relFx) {
			f.acq(t, KindSeries, 1399, true)
			f.pol.statuses[1399] = "upcoming"
		}}, true},
		{relCase{"series, unknown status", "series_ongoing", func(t *testing.T, f *relFx) {
			f.acq(t, KindSeries, 1399, true)
			f.pol.statuses[1399] = "unknown"
		}}, true},
		{relCase{"series, status unreadable", "series_ongoing", func(t *testing.T, f *relFx) {
			f.acq(t, KindSeries, 1399, true)
			f.pol.statuses[1399] = "ended"
			f.pol.statusErr = errBoom
		}}, true},
		{relCase{"series, ended", "", func(t *testing.T, f *relFx) {
			f.acq(t, KindSeries, 1399, true)
			f.pol.statuses[1399] = "ended"
		}}, true},
		{relCase{"series, ended but followed", "followed", func(t *testing.T, f *relFx) {
			f.acq(t, KindSeries, 1399, true)
			f.pol.statuses[1399] = "ended"
			f.pol.follows["series:1399"] = true
		}}, true},
		{relCase{"series without an acquisition", "series_ongoing", func(t *testing.T, f *relFx) {
			f.e.svc.o.DB.Exec(`DELETE FROM acquisitions WHERE infohash=?`, f.ih)
			f.e.lib.Library.Items = append(f.e.lib.Library.Items, library.Item{ID: 2, Kind: library.KindEpisode, Title: "S01E01", ParentID: 1})
			f.e.lib.Library.Files[0].ItemID = 2
		}}, true},
		{relCase{"no acquisition, a movie", "", func(t *testing.T, f *relFx) {
			f.e.svc.o.DB.Exec(`DELETE FROM acquisitions WHERE infohash=?`, f.ih)
		}}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newRelFx(t)
			if c.mutate != nil {
				c.mutate(t, f)
			}
			got, err := f.e.svc.releaseReason(ctx, f.ih, false)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.reason {
				t.Fatalf("reason %q, want %q", got, c.reason)
			}
			if n := f.e.svc.ReleaseSweep(ctx); (n == 1) != (c.reason == "") {
				t.Fatalf("sweep released %d with reason %q", n, c.reason)
			}
			_, gone := f.e.eng.removed[f.ih]
			if gone != (c.reason == "") {
				t.Fatalf("removed=%v with reason %q", gone, c.reason)
			}
		})
		t.Run(c.name+"/manual", func(t *testing.T) {
			f := newRelFx(t)
			if c.mutate != nil {
				c.mutate(t, f)
			}
			err := f.e.svc.ReleaseNow(ctx, f.ih)
			if (err == nil) != c.manualOK {
				t.Fatalf("manual release: %v, want ok=%v", err, c.manualOK)
			}
			if err != nil {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("not an invalid request: %v", err)
				}
				if msg, _ := UserMessage(err); msg == "" {
					t.Fatal("no message")
				}
				if f.e.eng.removed[f.ih] {
					t.Fatal("refused, but the torrent was removed")
				}
			}
		})
	}
}

// TestReleaseOffByDefault: with the setting off (its default) the sweep
// takes nothing, however finished the torrents are; turned on, it does.
func TestReleaseOffByDefault(t *testing.T) {
	ctx := context.Background()
	f := newRelFx(t)
	f.pol.on = false
	if n := f.e.svc.ReleaseSweep(ctx); n != 0 || f.e.eng.removed[f.ih] {
		t.Fatalf("released %d with the setting off", n)
	}
	// a service never given a policy has the setting off too
	bare := newEnv(t)
	if n := bare.svc.ReleaseSweep(ctx); n != 0 {
		t.Fatalf("released %d without a policy", n)
	}
	// the count the confirm shows is there without the setting
	c, err := f.e.svc.Releasable(ctx)
	if err != nil || c.Count != 1 || c.Bytes != 21 {
		t.Fatalf("releasable %+v %v", c, err)
	}
	f.pol.on = true
	if n := f.e.svc.ReleaseSweep(ctx); n != 1 || !f.e.eng.removed[f.ih] {
		t.Fatalf("released %d with the setting on", n)
	}
	if got := f.e.lib.Library.Unbound; len(got) != 1 || got[0] != f.ih {
		t.Fatalf("unbound %v", got)
	}
	if c, _ := f.e.svc.Releasable(ctx); c.Count != 0 {
		t.Fatalf("still releasable after it went: %+v", c)
	}
}

// TestManualReleaseOverridesSeries: «Отпустить сейчас» takes a series the
// core says is still airing and one a follow downloads; it keeps a torrent
// marked «Не отпускать» and one that is not finished.
func TestManualReleaseOverridesSeries(t *testing.T) {
	ctx := context.Background()
	f := newRelFx(t)
	f.acq(t, KindSeries, 1399, true)
	f.pol.statuses[1399] = "airing"
	f.pol.follows["series:1399"] = true
	if r, _ := f.e.svc.releaseReason(ctx, f.ih, false); r != "followed" {
		t.Fatalf("the sweep's reason %q", r)
	}
	if n := f.e.svc.ReleaseSweep(ctx); n != 0 {
		t.Fatalf("the sweep released an airing, followed series")
	}
	f.status(t, func(s *torrent.Status) { s.KeepListed = true })
	if err := f.e.svc.ReleaseNow(ctx, f.ih); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a «Не отпускать» torrent released by hand: %v", err)
	}
	f.status(t, func(s *torrent.Status) { s.KeepListed = false })
	if err := f.e.svc.ReleaseNow(ctx, f.ih); err != nil {
		t.Fatal(err)
	}
	if !f.e.eng.removed[f.ih] || !f.e.eng.removedData[f.ih] {
		t.Fatalf("removed %v with data %v", f.e.eng.removed[f.ih], f.e.eng.removedData[f.ih])
	}
	if got := f.e.lib.Library.Unbound; len(got) != 1 || got[0] != f.ih {
		t.Fatalf("unbound %v", got)
	}
	if err := f.e.svc.ReleaseNow(ctx, f.ih); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a torrent that is gone: %v", err)
	}
}

// A release whose unbinding fails (the core unreachable) is kept in the
// database and retried by the next sweep; the torrent is gone from the
// list meanwhile.
func TestReleaseRetriesUnbind(t *testing.T) {
	ctx := context.Background()
	f := newRelFx(t)
	f.e.lib.Library.UnbindErr = errBoom
	if err := f.e.svc.ReleaseNow(ctx, f.ih); err == nil {
		t.Fatal("the failed unbind was not reported")
	}
	if !f.e.eng.removed[f.ih] {
		t.Fatal("the torrent is still listed")
	}
	if n := f.pendingUnbinds(t); n != 1 {
		t.Fatalf("%d pending unbinds in the database, want 1", n)
	}
	f.e.svc.ReleaseSweep(ctx)
	if len(f.e.lib.Library.Unbound) != 0 || f.pendingUnbinds(t) != 1 {
		t.Fatal("unbound, or forgotten, while the core fails")
	}
	f.e.lib.Library.UnbindErr = nil
	f.e.svc.ReleaseSweep(ctx) // the setting is on
	if got := f.e.lib.Library.Unbound; len(got) != 1 || got[0] != f.ih {
		t.Fatalf("unbound %v", got)
	}
	if f.pendingUnbinds(t) != 0 {
		t.Fatal("the unbind is still pending")
	}
	f.e.svc.ReleaseSweep(ctx)
	if len(f.e.lib.Library.Unbound) != 1 {
		t.Fatalf("unbound again: %v", f.e.lib.Library.Unbound)
	}
}

// A pending unbind survives a restart (it is a row, not memory): a new
// service over the same database finishes it, setting off or not.
func TestReleasePendingUnbindSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	f := newRelFx(t)
	f.e.lib.Library.UnbindErr = errBoom
	f.e.svc.ReleaseNow(ctx, f.ih)
	f.e.lib.Library.UnbindErr = nil
	again := New(Options{DB: f.e.svc.o.DB, Engine: f.e.eng, Library: f.e.lib, Disk: f.e.disk})
	defer again.Close()
	again.ReleaseSweep(ctx) // no policy: nothing is released, the pending unbind is finished
	if got := f.e.lib.Library.Unbound; len(got) != 1 || got[0] != f.ih {
		t.Fatalf("unbound %v", got)
	}
}

// The admin re-adds a torrent whose unbind failed: the new torrent's files
// carry the ref, so the pending unbind is dropped, never run.
func TestReleaseReaddedTorrentKeepsItsRef(t *testing.T) {
	ctx := context.Background()
	f := newRelFx(t)
	f.e.lib.Library.UnbindErr = errBoom
	f.e.svc.ReleaseNow(ctx, f.ih)
	f.e.lib.Library.UnbindErr = nil
	// the same torrent comes back, finished, its files bound again
	now := time.Now()
	f.e.eng.put(torrent.Status{InfoHash: f.ih, Mode: torrent.ModeDownload, Status: torrent.StatusDownloading, CompletedAt: &now, SaveDir: "/t"})
	f.e.lib.Library.Refs = map[string][]string{f.ih: {f.lib}}
	f.pol.on = false
	f.e.svc.ReleaseSweep(ctx)
	if len(f.e.lib.Library.Unbound) != 0 || len(f.e.lib.Library.Refs[f.ih]) != 1 {
		t.Fatalf("the re-added torrent lost its ref: unbound %v", f.e.lib.Library.Unbound)
	}
	if f.pendingUnbinds(t) != 0 {
		t.Fatal("the stale pending unbind is still there")
	}
}

// errRefs is a library whose RefFiles fails for one ref.
type errRefs struct {
	*fakeLib
	bad string
}

func (l errRefs) RefFiles(ctx context.Context, ref string) ([]addonkit.RefFile, error) {
	if ref == l.bad {
		return nil, errBoom
	}
	return l.fakeLib.RefFiles(ctx, ref)
}

// A torrent whose check fails is not releasable and counted apart; it never
// fails the count of the others (so the settings answer, and the toggle,
// always work), and the sweep goes on past it.
func TestReleaseCheckErrorNeverFailsTheCount(t *testing.T) {
	ctx := context.Background()
	f := newRelFx(t)
	// a second finished movie torrent, whose library check fails
	const bad = "dddddddddddddddddddddddddddddddddddddddd"
	now := time.Now()
	f.e.eng.put(torrent.Status{InfoHash: bad, Mode: torrent.ModeDownload, Status: torrent.StatusSeeding, CompletedAt: &now, Size: 9})
	f.e.svc.o.Library = errRefs{f.e.lib, bad}
	c, err := f.e.svc.Releasable(ctx)
	if err != nil || c.Count != 1 || c.Bytes != 21 || c.Unchecked != 1 {
		t.Fatalf("releasable %+v %v", c, err)
	}
	if n := f.e.svc.ReleaseSweep(ctx); n != 1 || !f.e.eng.removed[f.ih] || f.e.eng.removed[bad] {
		t.Fatalf("sweep released %d", n)
	}
}

// SetKeepListed goes to the engine; one that cannot (no engine support,
// an unknown torrent) says so.
func TestSetKeepListed(t *testing.T) {
	ctx := context.Background()
	f := newRelFx(t)
	if err := f.e.svc.SetKeepListed(ctx, f.ih, true); err != nil {
		t.Fatal(err)
	}
	if !f.e.eng.keepListed[f.ih] {
		t.Fatal("the engine was not told")
	}
	if err := f.e.svc.SetKeepListed(ctx, "dddddddddddddddddddddddddddddddddddddddd", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown torrent: %v", err)
	}
}

// realRelease is a finished torrent of the real engine seeded where it
// lies, with the library's hard link of its video.
type realRelease struct {
	*realMusic
	ih    string
	video string
	lib   string
	nfo   string
}

func newRealRelease(t *testing.T) *realRelease {
	t.Helper()
	m := newRealMusic(t)
	dir := filepath.Join(m.root, "torrents", "movies", "Матрица.1999")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r := &realRelease{realMusic: m, video: filepath.Join(dir, "Матрица.1999.mkv"), nfo: filepath.Join(dir, "Матрица.1999.nfo")}
	for _, p := range []string{r.video, r.nfo} {
		b := make([]byte, 32<<10) // whole pieces: no piece spans two files
		rand.Read(b)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	info := metainfo.Info{PieceLength: 16 << 10}
	if err := info.BuildFromFilePath(dir); err != nil {
		t.Fatal(err)
	}
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: ib}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	r.ih = mi.HashInfoBytes().HexString()
	if _, err := m.eng.AddTorrentFile(context.Background(), buf.Bytes(), torrent.AddOptions{Mode: torrent.ModeSeed, SaveDir: filepath.Dir(dir)}); err != nil {
		t.Fatal(err)
	}
	// the library's name of the video, as organize links it
	r.lib = filepath.Join(m.root, "media/movies", "Матрица (1999)", "Матрица (1999).mkv")
	if err := os.MkdirAll(filepath.Dir(r.lib), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(r.video, r.lib); err != nil {
		t.Fatal(err)
	}
	m.repo.Files = []library.File{{ID: 1, Path: r.lib}}
	m.repo.Refs = map[string][]string{r.ih: {r.lib}}
	return r
}

func (r *realRelease) waitFinished(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if h, ok := r.eng.Get(r.ih); ok {
			if st := h.Status(); st.Status == torrent.StatusSeeding && st.CompletedAt != nil {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the torrent never finished")
}

func nlink(t *testing.T, p string) uint64 {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return uint64(fi.Sys().(*syscall.Stat_t).Nlink)
}

// TestReleaseKeepsLibraryFile: after the release the torrent is gone from
// the list and from the disk, the library's file is still there (its own
// name now, Nlink 1), and the core was told to unbind the ref.
func TestReleaseKeepsLibraryFile(t *testing.T) {
	ctx := context.Background()
	r := newRealRelease(t)
	r.waitFinished(t)
	r.svc.SetReleasePolicy((&relPolicy{on: true}).policy())
	if n := nlink(t, r.lib); n != 2 {
		t.Fatalf("Nlink %d before the release, want the torrent's and the library's name", n)
	}
	want, err := os.ReadFile(r.lib)
	if err != nil {
		t.Fatal(err)
	}
	if n := r.svc.ReleaseSweep(ctx); n != 1 {
		t.Fatalf("released %d", n)
	}
	if _, ok := r.eng.Get(r.ih); ok {
		t.Fatal("the torrent is still in the engine")
	}
	for _, st := range r.eng.List() {
		if st.InfoHash == r.ih {
			t.Fatal("the torrent is still in the list")
		}
	}
	got, err := os.ReadFile(r.lib)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("the library's file after the release: %v", err)
	}
	if n := nlink(t, r.lib); n != 1 {
		t.Fatalf("Nlink %d after the release, want 1", n)
	}
	for _, p := range []string{r.video, r.nfo} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s is still on the disk: %v", filepath.Base(p), err)
		}
	}
	if got := r.repo.Unbound; len(got) != 1 || got[0] != r.ih {
		t.Fatalf("UnbindRef calls %v, want [%s]", got, r.ih)
	}
}

// A torrent seeded in place inside a library folder is released from the
// list and nothing is deleted: not the video, and not what lies beside it
// (subtitles, .nfo, cover) that the library plays but has no row for.
func TestReleaseInPlaceDeletesNothing(t *testing.T) {
	// the kind's default folder, an extra folder of the same kind the core
	// published at start (Options.LibraryFolders), and one it published only
	// since (Options.LibraryFoldersNow)
	for _, where := range []string{"default folder", "extra folder", "folder found at release"} {
		for _, manual := range []bool{false, true} {
			t.Run(where+"/"+map[bool]string{false: "sweep", true: "manual"}[manual], func(t *testing.T) {
				testReleaseInPlace(t, where, manual)
			})
		}
	}
}

func testReleaseInPlace(t *testing.T, where string, manual bool) {
	{
		{
			ctx := context.Background()
			m := newRealMusic(t)
			movies := filepath.Join(m.root, "media/movies")
			switch where {
			case "default folder":
				m.svc.o.MoviesDir = movies
			case "extra folder":
				m.svc.o.MoviesDir = filepath.Join(m.root, "media/movies-main")
				m.svc.o.LibraryFolders = []string{filepath.Join(m.root, "media/movies-main"), movies}
			default:
				m.svc.o.MoviesDir = filepath.Join(m.root, "media/movies-main")
				m.svc.o.LibraryFoldersNow = func(context.Context) ([]string, error) { return []string{movies}, nil }
			}
			dir := filepath.Join(movies, "Матрица (1999)")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			names := []string{"Матрица (1999).mkv", "Матрица (1999).ru.srt", "Матрица (1999).nfo", "poster.jpg"}
			for _, n := range names {
				b := make([]byte, 32<<10)
				rand.Read(b)
				if err := os.WriteFile(filepath.Join(dir, n), b, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			info := metainfo.Info{PieceLength: 16 << 10}
			if err := info.BuildFromFilePath(dir); err != nil {
				t.Fatal(err)
			}
			ib, _ := bencode.Marshal(info)
			mi := metainfo.MetaInfo{InfoBytes: ib}
			var buf bytes.Buffer
			mi.Write(&buf)
			ih := mi.HashInfoBytes().HexString()
			if _, err := m.eng.AddTorrentFile(ctx, buf.Bytes(), torrent.AddOptions{Mode: torrent.ModeSeed, SaveDir: movies}); err != nil {
				t.Fatal(err)
			}
			video := filepath.Join(dir, names[0])
			m.repo.Files = []library.File{{ID: 1, Path: video}}
			m.repo.Refs = map[string][]string{ih: {video}}
			deadline := time.Now().Add(20 * time.Second)
			for {
				if h, ok := m.eng.Get(ih); ok {
					if st := h.Status(); st.Status == torrent.StatusSeeding && st.CompletedAt != nil {
						break
					}
				}
				if time.Now().After(deadline) {
					t.Fatal("the torrent never finished")
				}
				time.Sleep(50 * time.Millisecond)
			}
			m.svc.SetReleasePolicy((&relPolicy{on: true}).policy())
			if manual {
				if err := m.svc.ReleaseNow(ctx, ih); err != nil {
					t.Fatal(err)
				}
			} else if n := m.svc.ReleaseSweep(ctx); n != 1 {
				t.Fatalf("released %d", n)
			}
			if _, ok := m.eng.Get(ih); ok {
				t.Fatal("the torrent is still in the engine")
			}
			for _, n := range names {
				if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
					t.Fatalf("%s was deleted by the release: %v", n, err)
				}
			}
			if got := m.repo.Unbound; len(got) != 1 || got[0] != ih {
				t.Fatalf("unbound %v", got)
			}
		}
	}
}

// An album's booklet keeps the sweep off, but not the admin: the torrent
// goes, its scans stay on the disk.
func TestManualReleaseKeepsBooklet(t *testing.T) {
	ctx := context.Background()
	f := newRelFx(t)
	scan, cover, pdf := f.album(t)
	if r, err := f.e.svc.releaseReason(ctx, f.ih, false); err != nil || r != reasonNotInLibrary {
		t.Fatalf("the sweep's reason %q %v", r, err)
	}
	keep, err := f.e.svc.bookletKeep(ctx, f.ih)
	if err != nil || keep == nil {
		t.Fatalf("no booklet to keep: %v", err)
	}
	if !keep(scan) || !keep(cover) || !keep(pdf) || keep(f.nfo) || keep(f.video) {
		t.Fatal("the booklet is kept whole, and nothing else")
	}
	if err := f.e.svc.ReleaseNow(ctx, f.ih); err != nil {
		t.Fatal(err)
	}
	if !f.e.eng.removed[f.ih] || f.e.eng.removedData[f.ih] {
		t.Fatal("an engine that cannot spare files must delete none")
	}
	if got := f.e.lib.Library.Unbound; len(got) != 1 || got[0] != f.ih {
		t.Fatalf("unbound %v", got)
	}
}

// A track the library lacks still keeps an album with a booklet.
func TestManualReleaseAlbumTrackMissing(t *testing.T) {
	f := newRelFx(t)
	f.album(t)
	f.otherFile(t, "02 Track.flac")
	if err := f.e.svc.ReleaseNow(context.Background(), f.ih); !errors.Is(err, ErrInvalid) {
		t.Fatalf("released without a track in the library: %v", err)
	}
}

// Removing a download from the list unbinds its ref, at once or (the core
// unreachable) with the next sweep; the removal itself succeeds.
func TestRemoveUnbinds(t *testing.T) {
	ctx := context.Background()
	f := newRelFx(t)
	f.e.lib.Library.UnbindErr = errBoom
	if err := f.e.svc.Remove(ctx, f.ih, false); err != nil {
		t.Fatal(err)
	}
	if n := f.pendingUnbinds(t); n != 1 {
		t.Fatalf("%d pending unbinds, want 1", n)
	}
	f.e.lib.Library.UnbindErr = nil
	f.e.svc.ReleaseSweep(ctx)
	if got := f.e.lib.Library.Unbound; len(got) != 1 || got[0] != f.ih || f.pendingUnbinds(t) != 0 {
		t.Fatalf("unbound %v, %d pending", got, f.pendingUnbinds(t))
	}

	g := newRelFx(t)
	if err := g.e.svc.Remove(ctx, "ffff", false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a torrent that is not listed: %v", err)
	}
	if got := g.e.lib.Library.Unbound; len(got) != 0 {
		t.Fatalf("unbound %v, which was not listed", got)
	}
}

// files.release of a ref whose torrent is gone unbinds it; one that is only
// not loaded (its row is there) keeps it.
func TestReleaseRefOfGoneTorrent(t *testing.T) {
	ctx := context.Background()
	f := newRelFx(t)
	const gone, row = "00000000000000000000000000000000000000aa", "00000000000000000000000000000000000000bb"
	if _, err := f.e.svc.o.DB.Exec(`INSERT INTO torrents (infohash, name, mode, save_dir, added_at) VALUES (?, 'x', 'download', '/t', 'x')`, row); err != nil {
		t.Fatal(err)
	}
	if err := f.e.svc.ReleaseRef(ctx, row); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a torrent with a row: %v", err)
	}
	if err := f.e.svc.ReleaseRef(ctx, strings.ToUpper(gone)); err != nil {
		t.Fatal(err)
	}
	if got := f.e.lib.Library.Unbound; len(got) != 1 || got[0] != gone {
		t.Fatalf("unbound %v", got)
	}
	if err := f.e.svc.ReleaseRef(ctx, f.ih); err != nil {
		t.Fatal(err)
	}
	if !f.e.eng.removed[f.ih] {
		t.Fatal("a listed torrent is released as by hand")
	}
}
