package acquire

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

// orphanFx is a torrents folder with the library's folders beside it and
// the release setting on: files are put in it by hand, as a torrent that
// left the list leaves them. The service's clock runs two days ahead, so
// what is written here is old enough (the grace period goes by the ctime,
// which a test cannot set back); at moves it.
type orphanFx struct {
	e     *env
	pol   *relPolicy
	t     *testing.T
	lib   string // the series folder of the library
	shift time.Duration
}

func newOrphanFx(t *testing.T) *orphanFx {
	t.Helper()
	e := newEnv(t)
	pol := &relPolicy{on: true, follows: map[string]bool{}, statuses: map[int64]string{}}
	e.svc.SetReleasePolicy(pol.policy())
	f := &orphanFx{e: e, pol: pol, t: t, lib: filepath.Join(e.root, "media/series")}
	if err := os.MkdirAll(f.lib, 0o755); err != nil {
		t.Fatal(err)
	}
	f.at(48 * time.Hour)
	return f
}

// at sets how far ahead of the real time the service's clock runs.
func (f *orphanFx) at(d time.Duration) {
	f.shift = d
	f.e.svc.rel.now = func() time.Time { return time.Now().Add(f.shift) }
}

// logs captures the service's log.
func (f *orphanFx) logs() *bytes.Buffer {
	var b bytes.Buffer
	f.e.svc.log = slog.New(slog.NewTextHandler(&b, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return &b
}

func (f *orphanFx) torrents(rel string) string {
	return filepath.Join(f.e.root, "torrents", filepath.FromSlash(rel))
}

// orphan writes torrents/<rel> and a hard link of it at libRel under dir
// (the library's name); it returns both.
func (f *orphanFx) orphan(rel, dir, libRel string) (tp, lp string) {
	f.t.Helper()
	tp = writeFile(f.t, filepath.Join(f.e.root, "torrents"), rel, "episode "+rel)
	lp = filepath.Join(dir, filepath.FromSlash(libRel))
	if err := os.MkdirAll(filepath.Dir(lp), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Link(tp, lp); err != nil {
		f.t.Fatal(err)
	}
	return tp, lp
}

// row lists a torrent in the database as the engine saves it.
func (f *orphanFx) row(ih, name, saveDir, targetDir, status string, keep bool) {
	f.t.Helper()
	var target any
	if targetDir != "" {
		target = targetDir
	}
	if _, err := f.e.svc.o.DB.Exec(`INSERT INTO torrents (infohash, name, mode, save_dir, target_dir, status, keep_listed) VALUES (?,?,?,?,?,?,?)`,
		ih, name, torrent.ModeDownload, saveDir, target, status, keep); err != nil {
		f.t.Fatal(err)
	}
}

func (f *orphanFx) unrow(ih string) {
	f.t.Helper()
	if _, err := f.e.svc.o.DB.Exec(`DELETE FROM torrents WHERE infohash=?`, ih); err != nil {
		f.t.Fatal(err)
	}
}

// again lets the next sweep run the orphan pass (it runs once an hour).
func (f *orphanFx) again() {
	f.e.svc.rel.orphansAt = time.Time{}
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// An orphaned second name of a library file goes; the library's name, its
// data and the torrents folder stay; the folders left empty go.
func TestOrphanCopyOfLibraryFileIsRemoved(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	tp, lp := f.orphan("Africa.2013.BDRip/BBC.Africa.E05.mkv", f.lib, "Africa (2013)/Season 1/BBC.Africa.E05.mkv")
	if n := nlink(t, lp); n != 2 {
		t.Fatalf("Nlink %d before, want 2", n)
	}
	f.e.svc.ReleaseSweep(ctx)
	if exists(tp) {
		t.Fatal("the orphaned name is still in the torrents folder")
	}
	if exists(filepath.Dir(tp)) {
		t.Fatal("the folder it left empty is still there")
	}
	if _, err := os.Stat(f.torrents("")); err != nil {
		t.Fatalf("the torrents folder itself: %v", err)
	}
	b, err := os.ReadFile(lp)
	if err != nil || string(b) != "episode Africa.2013.BDRip/BBC.Africa.E05.mkv" {
		t.Fatalf("the library file after: %q %v", b, err)
	}
	if n := nlink(t, lp); n != 1 {
		t.Fatalf("Nlink %d after, want 1", n)
	}
}

// The pass reports what it removed: names, their size and the folders.
func TestOrphanPassCounts(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	f.orphan("A/a.mkv", f.lib, "A (2001)/a.mkv")
	f.orphan("A/b.mkv", f.lib, "A (2001)/b.mkv")
	f.orphan("B/c.mkv", f.lib, "B (2002)/c.mkv")
	res, err := f.e.svc.sweepOrphans(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	want := int64(len("episode A/a.mkv") + len("episode A/b.mkv") + len("episode B/c.mkv"))
	if res.Files != 3 || res.Bytes != want || res.Dirs != 2 {
		t.Fatalf("result %+v, want 3 files, %d bytes, 2 folders", res, want)
	}
}

// A file with no other name is the only copy of its data: never touched.
func TestOrphanWithoutOtherNameIsKept(t *testing.T) {
	f := newOrphanFx(t)
	p := writeFile(t, f.torrents(""), "Lonely.2010/lonely.mkv", "only copy")
	f.e.svc.ReleaseSweep(context.Background())
	if b, err := os.ReadFile(p); err != nil || string(b) != "only copy" {
		t.Fatalf("the only copy: %q %v", b, err)
	}
}

// Files of a torrent that is listed, in any state, stay: by the database's
// row, under any spelling of the folder, and by the engine's list.
func TestOrphanPassSkipsListedTorrents(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		setup func(f *orphanFx, tp string)
	}{
		{"downloading", func(f *orphanFx, tp string) {
			f.row("1111111111111111111111111111111111111111", "Show.S01", f.torrents("series"), "", "downloading", false)
		}},
		{"seeding, keep listed", func(f *orphanFx, tp string) {
			f.row("1111111111111111111111111111111111111111", "Show.S01", f.torrents("series"), "", "seeding", true)
		}},
		{"paused", func(f *orphanFx, tp string) {
			f.row("1111111111111111111111111111111111111111", "Show.S01", f.torrents("series"), "", "paused", false)
		}},
		{"moving here", func(f *orphanFx, tp string) {
			f.row("1111111111111111111111111111111111111111", "Show.S01", filepath.Join(f.e.root, "tmp/stream"), f.torrents("series"), "downloading", false)
		}},
		{"saved in a symlinked spelling", func(f *orphanFx, tp string) {
			link := filepath.Join(f.e.root, "seriesLink")
			if err := os.Symlink(f.torrents("series"), link); err != nil {
				t.Fatal(err)
			}
			f.row("1111111111111111111111111111111111111111", "Show.S01", link, "", "seeding", false)
		}},
		{"in the engine's list only", func(f *orphanFx, tp string) {
			f.e.eng.put(torrent.Status{InfoHash: "2222222222222222222222222222222222222222", Name: "Show.S01", Mode: torrent.ModeDownload, Status: torrent.StatusDownloading, SaveDir: f.torrents("series")})
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newOrphanFx(t)
			tp, lp := f.orphan("series/Show.S01/e01.mkv", f.lib, "Show/e01.mkv")
			c.setup(f, tp)
			f.e.svc.ReleaseSweep(ctx)
			if !exists(tp) || !exists(lp) {
				t.Fatalf("a listed torrent's file was removed (torrent name %v, library %v)", exists(tp), exists(lp))
			}
		})
	}
}

// The name of a listed torrent that is one file protects that file, and
// only it; the same name in another spelling (Unicode forms) too.
func TestOrphanPassSkipsSingleFileTorrent(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	nfc := "\u0401лки.2010.mkv"       // as the folder has it
	nfd := "\u0415\u0308лки.2010.mkv" // as the database has it
	tp, _ := f.orphan("movies/"+nfc, f.lib, "Elki/e.mkv")
	other, _ := f.orphan("movies/Other.2011.mkv", f.lib, "Other/Other.mkv")
	f.row("1111111111111111111111111111111111111111", nfd, f.torrents("movies"), "", "seeding", false)
	f.e.svc.ReleaseSweep(ctx)
	if !exists(tp) {
		t.Fatal("a listed single-file torrent lost its file")
	}
	if exists(other) {
		t.Fatal("the unlisted neighbour was not removed")
	}
	// once it is not listed, it goes too
	f.unrow("1111111111111111111111111111111111111111")
	f.again()
	f.e.svc.ReleaseSweep(ctx)
	if exists(tp) {
		t.Fatal("the file stays after its torrent left the list")
	}
}

// A second name whose other names are all outside the library is not a
// library copy: kept.
func TestOrphanWithTwinOutsideLibraryIsKept(t *testing.T) {
	f := newOrphanFx(t)
	tp, other := f.orphan("Backup.2012/b.mkv", filepath.Join(f.e.root, "backup"), "b.mkv")
	f.e.svc.ReleaseSweep(context.Background())
	if !exists(tp) || !exists(other) {
		t.Fatal("a file linked outside the library was removed")
	}
}

// A twin in a library folder the core publishes (not the kinds' own) counts.
func TestOrphanTwinInPublishedLibraryFolder(t *testing.T) {
	f := newOrphanFx(t)
	extra := filepath.Join(f.e.root, "media2/tv")
	f.e.svc.o.LibraryFolders = []string{extra}
	tp, lp := f.orphan("X.2020/x.mkv", extra, "X/x.mkv")
	f.e.svc.ReleaseSweep(context.Background())
	if exists(tp) || !exists(lp) {
		t.Fatalf("torrent name %v, library name %v", exists(tp), exists(lp))
	}
}

// A file whose names or content changed in the last 24 hours is a torrent
// being added: kept; a day later it is an orphan.
func TestOrphanFreshFileIsKept(t *testing.T) {
	f := newOrphanFx(t)
	f.at(23 * time.Hour)
	tp, lp := f.orphan("New.2026/n.mkv", f.lib, "New/n.mkv")
	f.e.svc.ReleaseSweep(context.Background())
	if !exists(tp) || !exists(lp) {
		t.Fatal("a fresh file was removed")
	}
	f.at(25 * time.Hour)
	f.again()
	f.e.svc.ReleaseSweep(context.Background())
	if exists(tp) {
		t.Fatal("the day-old file stays")
	}
}

// The grace period goes by the change time, not the modification time: a
// file of old content that got a name now (a link, a rename) is kept.
func TestOrphanGraceFollowsChangeTime(t *testing.T) {
	f := newOrphanFx(t)
	f.at(0)
	tp, lp := f.orphan("Moved.2012/m.mkv", f.lib, "Moved/m.mkv") // linked just now
	when := time.Now().Add(-72 * time.Hour)                      // its data is old
	if err := os.Chtimes(tp, when, when); err != nil {
		t.Fatal(err)
	}
	f.e.svc.ReleaseSweep(context.Background())
	if !exists(tp) || !exists(lp) {
		t.Fatal("a name made just now was removed because the data is old")
	}
	f.at(25 * time.Hour)
	f.again()
	f.e.svc.ReleaseSweep(context.Background())
	if exists(tp) {
		t.Fatal("a day after the last change it stays")
	}
}

// With the setting off nothing is removed (and nothing is looked at).
func TestOrphanPassNeedsTheSetting(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	f.pol.on = false
	tp, lp := f.orphan("Off.2015/o.mkv", f.lib, "Off/o.mkv")
	f.e.svc.ReleaseSweep(ctx)
	if !exists(tp) || !exists(lp) {
		t.Fatal("removed with the setting off")
	}
	bare := newEnv(t) // no policy at all
	bare.svc.rel.now = func() time.Time { return time.Now().Add(48 * time.Hour) }
	p := writeFile(t, bare.root, "torrents/Bare/b.mkv", "x")
	bl := filepath.Join(bare.root, "media/series/b.mkv")
	if err := os.MkdirAll(filepath.Dir(bl), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(p, bl); err != nil {
		t.Fatal(err)
	}
	bare.svc.ReleaseSweep(ctx)
	if !exists(p) {
		t.Fatal("removed without a policy")
	}
	// the setting turned on: the next sweep does it
	f.pol.on = true
	f.e.svc.ReleaseSweep(ctx)
	if exists(tp) {
		t.Fatal("not removed with the setting on")
	}
}

// Folders a removal empties go, up to (never including) the torrents
// folder, a kind's download folder and a folder with anything else in it.
func TestOrphanEmptyFoldersAreCleaned(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	deep, _ := f.orphan("series/Show.2019/Season 1/e01.mkv", f.lib, "Show/e01.mkv")
	keepNfo := writeFile(t, f.torrents("series/Show.2019"), "Show.nfo", "text")
	tp2, _ := f.orphan("series/Gone.2018/Disc/e01.mkv", f.lib, "Gone/e01.mkv")
	f.e.svc.ReleaseSweep(ctx)
	if exists(deep) || exists(filepath.Dir(deep)) {
		t.Fatal("the emptied season folder is still there")
	}
	if !exists(keepNfo) {
		t.Fatal("a folder with another file was cleaned")
	}
	if exists(tp2) || exists(f.torrents("series/Gone.2018")) {
		t.Fatal("the emptied folders of the second release are still there")
	}
	if _, err := os.Stat(f.torrents("series")); err != nil {
		t.Fatalf("the kind's download folder was removed: %v", err)
	}
}

// The folders downloads go to stay when a removal empties them.
func TestOrphanKeepsDownloadFolders(t *testing.T) {
	f := newOrphanFx(t)
	tp, _ := f.orphan("series/Only.2020/o.mkv", f.lib, "Only/o.mkv")
	f.row("1111111111111111111111111111111111111111", "Elsewhere", f.torrents("custom/save"), "", "seeding", false)
	cp, _ := f.orphan("custom/save/Old.2019/c.mkv", f.lib, "Old/c.mkv")
	f.e.svc.ReleaseSweep(context.Background())
	if exists(tp) || exists(cp) {
		t.Fatal("the leftovers are still there")
	}
	for _, d := range []string{"series", "custom/save"} {
		if _, err := os.Stat(f.torrents(d)); err != nil {
			t.Fatalf("%s was removed with what it held: %v", d, err)
		}
	}
}

// A torrent added between the look and the removal owns its files: the
// removal reads the list again, and a file that changed is not removed.
func TestOrphanRemovalChecksAgain(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	added, _ := f.orphan("series/Added.2021/a.mkv", f.lib, "Added/a.mkv")
	touched, _ := f.orphan("series/Touched.2021/t.mkv", f.lib, "Touched/t.mkv")
	gone, glib := f.orphan("series/Gone.2021/g.mkv", f.lib, "Gone/g.mkv")
	sc, found, err := f.e.svc.findOrphans(ctx)
	defer sc.close()
	if err != nil || len(found) != 3 {
		t.Fatalf("found %d %v", len(found), err)
	}
	f.row("1111111111111111111111111111111111111111", "Added.2021", f.torrents("series"), "", "downloading", false)
	soon := time.Now().Add(47 * time.Hour) // as written an hour ago by the service's clock
	if err := os.Chtimes(touched, soon, soon); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(glib); err != nil { // the library's name went: this is the only one now
		t.Fatal(err)
	}
	res, err := sc.remove(ctx, found)
	if err != nil || res.Files != 0 {
		t.Fatalf("removed %+v %v", res, err)
	}
	for _, p := range []string{added, touched, gone} {
		if !exists(p) {
			t.Fatalf("%s was removed", filepath.Base(p))
		}
	}
}

// Symlinks are never followed: a link to a library file, and a folder link
// to somewhere else, stay as they are, and what they point at too.
func TestOrphanPassFollowsNoSymlinks(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	outside := filepath.Join(f.e.root, "elsewhere")
	hid, lp := f.orphan("elsewhere/h.mkv", f.lib, "Hidden/h.mkv") // lives in torrents/elsewhere
	// move the real one out of the torrents folder, leaving a folder link
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(outside, "h.mkv")
	if err := os.Rename(hid, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Dir(hid)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, f.torrents("elsewhere")); err != nil {
		t.Fatal(err)
	}
	// a file link to the library's file
	if err := os.Symlink(lp, f.torrents("link.mkv")); err != nil {
		t.Fatal(err)
	}
	f.e.svc.ReleaseSweep(ctx)
	if !exists(moved) || !exists(lp) {
		t.Fatalf("what the links point at: moved %v, library %v", exists(moved), exists(lp))
	}
	if !exists(f.torrents("elsewhere")) || !exists(f.torrents("link.mkv")) {
		t.Fatal("a symlink was removed")
	}
}

// A symlinked torrents folder is the addon's own folder all the same.
func TestOrphanPassInSymlinkedTorrentsFolder(t *testing.T) {
	f := newOrphanFx(t)
	tp, lp := f.orphan("Real.2014/r.mkv", f.lib, "Real/r.mkv")
	link := filepath.Join(f.e.root, "torrents-link")
	if err := os.Symlink(f.torrents(""), link); err != nil {
		t.Fatal(err)
	}
	f.e.svc.o.TorrentsDir = link
	f.e.svc.ReleaseSweep(context.Background())
	if exists(tp) || !exists(lp) {
		t.Fatalf("torrent name %v, library name %v", exists(tp), exists(lp))
	}
}

// What lies in a library folder is the library's, not a torrent's leftover,
// wherever it is: a library folder inside the torrents folder is not
// walked; a torrents folder inside a library folder is not touched at all.
func TestOrphanPassNeverTouchesLibraryFolders(t *testing.T) {
	ctx := context.Background()
	t.Run("library folder inside the torrents folder", func(t *testing.T) {
		f := newOrphanFx(t)
		inner := f.torrents("library")
		f.e.svc.o.LibraryFolders = []string{inner}
		// two names in the library, one of them in the folder in the torrents folder
		a := writeFile(t, inner, "Show/e01.mkv", "x")
		b := filepath.Join(f.lib, "Show/e01.mkv")
		if err := os.MkdirAll(filepath.Dir(b), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(a, b); err != nil {
			t.Fatal(err)
		}
		f.e.svc.ReleaseSweep(ctx)
		if !exists(a) || !exists(b) {
			t.Fatal("a library name was removed")
		}
	})
	t.Run("torrents folder inside a library folder", func(t *testing.T) {
		f := newOrphanFx(t)
		f.e.svc.o.SeriesDir = f.e.root // the root holds torrents/ and media/
		tp, lp := f.orphan("Inside.2016/i.mkv", f.lib, "Inside/i.mkv")
		f.e.svc.ReleaseSweep(ctx)
		if !exists(tp) || !exists(lp) {
			t.Fatal("removed in a torrents folder that is in the library")
		}
	})
}

// The library is walked only when there is a candidate, and once per pass.
func TestOrphanLibraryWalkedOnlyWhenNeeded(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	writeFile(t, f.torrents(""), "Alone/a.mkv", "a") // no other name: no candidate
	if _, err := f.e.svc.sweepOrphans(ctx, true); err != nil {
		t.Fatal(err)
	}
	if n := f.e.svc.rel.libWalks.Load(); n != 0 {
		t.Fatalf("the library was walked %d times without a candidate", n)
	}
	for i, rel := range []string{"One/1.mkv", "Two/2.mkv", "Three/3.mkv"} {
		f.orphan(rel, f.lib, "Lib/"+string(rune('a'+i))+".mkv")
	}
	res, err := f.e.svc.sweepOrphans(ctx, true)
	if err != nil || res.Files != 3 {
		t.Fatalf("result %+v %v", res, err)
	}
	if n := f.e.svc.rel.libWalks.Load(); n != 1 {
		t.Fatalf("the library was walked %d times for three candidates, want once", n)
	}
}

// The sweep runs the pass at most once an hour.
func TestOrphanPassOncePerHour(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	f.e.svc.ReleaseSweep(ctx) // nothing to find; the hour starts
	tp, lp := f.orphan("Late.2017/l.mkv", f.lib, "Late/l.mkv")
	f.e.svc.ReleaseSweep(ctx)
	if !exists(tp) {
		t.Fatal("the pass ran again within the hour")
	}
	f.e.svc.rel.orphansAt = time.Now().Add(-61 * time.Minute)
	f.e.svc.ReleaseSweep(ctx)
	if exists(tp) || !exists(lp) {
		t.Fatalf("after the hour: torrent name %v, library name %v", exists(tp), exists(lp))
	}
}

// A top-level hidden folder (the direct downloads' temporary files) is not
// scanned.
func TestOrphanPassSkipsHiddenFolders(t *testing.T) {
	f := newOrphanFx(t)
	tp, lp := f.orphan(".direct/dl-1", f.lib, "Direct/d.mkv")
	f.e.svc.ReleaseSweep(context.Background())
	if !exists(tp) || !exists(lp) {
		t.Fatal("a hidden folder's file was removed")
	}
}

// caseInsensitive: dir's file system does not tell names by their case.
func caseInsensitive(t *testing.T, dir string) bool {
	t.Helper()
	p := filepath.Join(dir, "CaseProbe")
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(p)
	_, err := os.Stat(filepath.Join(dir, "caseprobe"))
	return err == nil
}

// realDir is p with its symlinks resolved (the temporary folder of a test
// may lie behind one).
func realDir(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A torrent owns its files whatever the path of its row says: the data
// found through the row, by device and inode, is the torrent's wherever the
// walk meets it. A row whose name is a symlink to the real folder is such
// an alias (the path text of the files never matches it).
func TestOrphanListedByIdentityNotPath(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	tp, lp := f.orphan("series/Real.Dir/e01.mkv", f.lib, "Show/e01.mkv")
	other, _ := f.orphan("series/Other.Dir/e02.mkv", f.lib, "Show/e02.mkv")
	if err := os.Symlink("Real.Dir", f.torrents("series/Alias")); err != nil {
		t.Fatal(err)
	}
	f.row("1111111111111111111111111111111111111111", "Alias", f.torrents("series"), "", "seeding", false)
	f.e.svc.ReleaseSweep(ctx)
	if !exists(tp) || !exists(lp) {
		t.Fatalf("the listed torrent's file: torrent name %v, library name %v", exists(tp), exists(lp))
	}
	if exists(other) {
		t.Fatal("the neighbour's leftover stays")
	}
}

// A second name of a listed torrent's file elsewhere in the folder (a
// cross-seed link) is the torrent's data too.
func TestOrphanSecondNameOfListedFileIsKept(t *testing.T) {
	f := newOrphanFx(t)
	tp, lp := f.orphan("series/Show.S01/e01.mkv", f.lib, "Show/e01.mkv")
	twin := filepath.Join(f.torrents("series/Copy.S01"), "e01.mkv")
	if err := os.MkdirAll(filepath.Dir(twin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(tp, twin); err != nil {
		t.Fatal(err)
	}
	f.row("1111111111111111111111111111111111111111", "Show.S01", f.torrents("series"), "", "seeding", false)
	f.e.svc.ReleaseSweep(context.Background())
	if !exists(tp) || !exists(twin) || !exists(lp) {
		t.Fatalf("names of a listed torrent's file: %v %v %v", exists(tp), exists(twin), exists(lp))
	}
}

// The library folders are told from the torrents folder by device and
// inode: a spelling the path text does not match is the same folder all
// the same (a bind mount, another case on a case-insensitive disk).
func TestOrphanLibraryFoldersByIdentity(t *testing.T) {
	ctx := context.Background()
	t.Run("a library folder is the torrents folder under another spelling", func(t *testing.T) {
		f := newOrphanFx(t)
		if !caseInsensitive(t, f.e.root) {
			t.Skip("needs a case-insensitive file system")
		}
		// its only other name is outside the library: it must not be its own twin
		tp, other := f.orphan("Alias.2013/a.mkv", filepath.Join(f.e.root, "backup"), "a.mkv")
		f.e.svc.o.LibraryFolders = []string{strings.ToUpper(realDir(t, f.torrents("")))}
		f.e.svc.ReleaseSweep(ctx)
		if !exists(tp) || !exists(other) {
			t.Fatalf("torrent name %v, other name %v", exists(tp), exists(other))
		}
	})
	t.Run("the torrents folder inside a library folder under another spelling", func(t *testing.T) {
		f := newOrphanFx(t)
		if !caseInsensitive(t, f.e.root) {
			t.Skip("needs a case-insensitive file system")
		}
		// a library folder above the torrents folder, spelled in another case; the
		// leftover has a real library name elsewhere
		f.e.svc.o.MoviesDir = strings.ToUpper(realDir(t, f.e.root))
		tp, lp := f.orphan("Held.2013/h.mkv", f.lib, "Show/h.mkv")
		f.e.svc.ReleaseSweep(ctx)
		if !exists(tp) || !exists(lp) {
			t.Fatalf("torrent name %v, library name %v", exists(tp), exists(lp))
		}
	})
	t.Run("a library folder inside the torrents folder under another spelling", func(t *testing.T) {
		f := newOrphanFx(t)
		if !caseInsensitive(t, f.e.root) {
			t.Skip("needs a case-insensitive file system")
		}
		inner := f.torrents("library")
		f.e.svc.o.LibraryFolders = []string{strings.ToUpper(realDir(t, f.e.root)) + "/TORRENTS/LIBRARY"}
		a := writeFile(t, inner, "Show/e01.mkv", "x")
		b := filepath.Join(f.lib, "Show/e01.mkv")
		if err := os.MkdirAll(filepath.Dir(b), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(a, b); err != nil {
			t.Fatal(err)
		}
		f.e.svc.ReleaseSweep(ctx)
		if !exists(a) || !exists(b) {
			t.Fatal("a library name was removed")
		}
	})
	t.Run("a library folder that is a symlink into the torrents folder", func(t *testing.T) {
		f := newOrphanFx(t)
		inner := f.torrents("library")
		link := filepath.Join(f.e.root, "libraryLink")
		if err := os.MkdirAll(inner, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(inner, link); err != nil {
			t.Fatal(err)
		}
		f.e.svc.o.LibraryFolders = []string{link}
		a := writeFile(t, inner, "Show/e01.mkv", "x")
		b := filepath.Join(f.lib, "Show/e01.mkv")
		if err := os.MkdirAll(filepath.Dir(b), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(a, b); err != nil {
			t.Fatal(err)
		}
		f.e.svc.ReleaseSweep(ctx)
		if !exists(a) || !exists(b) {
			t.Fatal("a library name was removed")
		}
	})
}

// A library name that is in the torrents folder is no twin: its place is
// not "a library folder outside the torrents folder".
func TestOrphanTwinInsideTorrentsFolderIsNoTwin(t *testing.T) {
	f := newOrphanFx(t)
	// the only other name of the file is in a library folder that lies in the torrents folder
	inner := f.torrents("library")
	f.e.svc.o.LibraryFolders = []string{inner}
	tp, lp := f.orphan("Leftover.2011/l.mkv", inner, "Show/l.mkv")
	f.e.svc.ReleaseSweep(context.Background())
	if !exists(tp) || !exists(lp) {
		t.Fatalf("torrent name %v, library name %v", exists(tp), exists(lp))
	}
}

// The library name found by the walk is looked at again right before the
// removal: gone (the optimizer replaced it, the title was deleted), or no
// longer the same file, the other names do not make a library copy: kept.
func TestOrphanRemovalRechecksTwin(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name   string
		change func(t *testing.T, lp string)
	}{
		{"deleted", func(t *testing.T, lp string) {
			if err := os.Remove(lp); err != nil {
				t.Fatal(err)
			}
		}},
		{"replaced by another file", func(t *testing.T, lp string) {
			tmp := lp + ".new"
			if err := os.WriteFile(tmp, []byte("re-encoded"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(tmp, lp); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newOrphanFx(t)
			a, lp := f.orphan("A.2020/x.mkv", f.lib, "Show/x.mkv")
			b := filepath.Join(f.torrents("B.2020"), "x.mkv") // a second leftover name
			if err := os.MkdirAll(filepath.Dir(b), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(a, b); err != nil {
				t.Fatal(err)
			}
			backup := filepath.Join(f.e.root, "backup", "x.mkv") // and one that is no library's
			if err := os.MkdirAll(filepath.Dir(backup), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(a, backup); err != nil {
				t.Fatal(err)
			}
			sc, found, err := f.e.svc.findOrphans(ctx)
			defer sc.close()
			if err != nil || len(found) != 2 {
				t.Fatalf("found %d %v", len(found), err)
			}
			c.change(t, lp)
			res, err := sc.remove(ctx, found)
			if err != nil || res.Files != 0 {
				t.Fatalf("removed %+v %v", res, err)
			}
			if !exists(a) || !exists(b) || !exists(backup) {
				t.Fatalf("names after: %v %v %v", exists(a), exists(b), exists(backup))
			}
		})
	}
}

// Another client's files in a top-level entry: not proven to be the addon's
// torrent data, so the whole entry is left alone and logged; the others are
// handled as before.
func TestOrphanSkipsEntriesOfOtherClients(t *testing.T) {
	for _, c := range []struct{ name, marker string }{
		{"qBittorrent's incomplete file", "Show.S01E02.mkv.!qB"},
		{"a parts file", "Show.S01E03.mkv.parts"},
		{"a .torrent file", "Show.S01.torrent"},
		{"a .qbt-import folder", "sub/.qbt-import/link"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newOrphanFx(t)
			buf := f.logs()
			tp, lp := f.orphan("Entry/e01.mkv", f.lib, "Show/e01.mkv")
			writeFile(t, f.torrents("Entry"), c.marker, "x")
			clean, _ := f.orphan("Clean/c01.mkv", f.lib, "Show/c01.mkv")
			f.e.svc.ReleaseSweep(context.Background())
			if !exists(tp) || !exists(lp) {
				t.Fatalf("an entry with another client's files: torrent name %v, library name %v", exists(tp), exists(lp))
			}
			if exists(clean) {
				t.Fatal("the clean entry stays")
			}
			if log := buf.String(); !strings.Contains(log, "another client") || !strings.Contains(log, filepath.Join(realDir(t, f.torrents("")), "Entry")) {
				t.Fatalf("the skipped entry is not logged:\n%s", log)
			}
		})
	}
}

// Nothing is deleted without a library to tell the twins from: no library
// folder at all, one that is not there, one that is an empty mount point,
// one the core could not be asked about, an offline media disk.
func TestOrphanGuards(t *testing.T) {
	ctx := context.Background()
	extra := func(f *orphanFx) string { return filepath.Join(f.e.root, "media2") }
	cases := []struct {
		name  string
		setup func(f *orphanFx) (tp, lp string)
	}{
		{"no library folder at all", func(f *orphanFx) (string, string) {
			tp, lp := f.orphan("Guard.2019/g.mkv", f.lib, "Show/g.mkv")
			o := &f.e.svc.o
			o.MoviesDir, o.SeriesDir, o.MusicDir, o.EbooksDir, o.AudiobooksDir, o.ComicsDir = "", "", "", "", "", ""
			o.LibraryFolders = nil
			return tp, lp
		}},
		{"a library folder that is not there", func(f *orphanFx) (string, string) {
			tp, lp := f.orphan("Guard.2019/g.mkv", f.lib, "Show/g.mkv")
			f.e.svc.o.SeriesDir = filepath.Join(f.e.root, "gone/series")
			f.e.svc.o.MoviesDir = filepath.Join(f.e.root, "gone/movies")
			return tp, lp
		}},
		{"a library folder that is an empty mount point", func(f *orphanFx) (string, string) {
			// the library's names are on a disk that is not mounted: the folder is empty
			mp := filepath.Join(f.e.root, "mnt/series")
			if err := os.MkdirAll(mp, 0o755); err != nil {
				t.Fatal(err)
			}
			f.e.svc.o.SeriesDir = mp
			return f.orphan("Guard.2019/g.mkv", filepath.Join(f.e.root, "unmounted"), "Show/g.mkv")
		}},
		{"the core cannot say its folders", func(f *orphanFx) (string, string) {
			f.e.svc.o.SeriesDir = ""
			f.e.svc.o.MoviesDir = ""
			f.e.svc.o.LibraryFoldersNow = func(context.Context) ([]string, error) { return nil, errors.New("core is down") }
			return f.orphan("Guard.2019/g.mkv", extra(f), "Show/g.mkv")
		}},
		{"the media disk is offline", func(f *orphanFx) (string, string) {
			f.e.eng.offline = "the media disk is not there"
			return f.orphan("Guard.2019/g.mkv", f.lib, "Show/g.mkv")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newOrphanFx(t)
			tp, lp := c.setup(f)
			f.e.svc.ReleaseSweep(ctx)
			if !exists(tp) || !exists(lp) {
				t.Fatalf("torrent name %v, library name %v", exists(tp), exists(lp))
			}
		})
	}
	t.Run("the core's folders answered", func(t *testing.T) {
		f := newOrphanFx(t)
		f.e.svc.o.SeriesDir = ""
		f.e.svc.o.MoviesDir = ""
		f.e.svc.o.LibraryFoldersNow = func(context.Context) ([]string, error) { return []string{extra(f)}, nil }
		tp, lp := f.orphan("Guard.2019/g.mkv", extra(f), "Show/g.mkv")
		f.e.svc.ReleaseSweep(ctx)
		if exists(tp) || !exists(lp) {
			t.Fatalf("the control: torrent name %v, library name %v", exists(tp), exists(lp))
		}
	})
}

// The database failing when the names are removed removes nothing: what the
// torrents own is not known then.
func TestOrphanRemovalNeedsTheListing(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	tp, lp := f.orphan("Db.2014/d.mkv", f.lib, "Show/d.mkv")
	sc, found, err := f.e.svc.findOrphans(ctx)
	defer sc.close()
	if err != nil || len(found) != 1 {
		t.Fatalf("found %d %v", len(found), err)
	}
	if _, err := f.e.svc.o.DB.Exec(`ALTER TABLE torrents RENAME TO torrents_gone`); err != nil {
		t.Fatal(err)
	}
	res, err := sc.remove(ctx, found)
	if err == nil || res.Files != 0 {
		t.Fatalf("removed %+v, err %v", res, err)
	}
	if !exists(tp) || !exists(lp) {
		t.Fatal("a name was removed without the list")
	}
}

// A folder a torrent added while the pass ran owns is not removed with the
// names that emptied it.
func TestOrphanFolderOfTorrentAddedMeanwhileStays(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	tp, _ := f.orphan("series/Fresh.2022/x.mkv", f.lib, "Show/x.mkv")
	sc, found, err := f.e.svc.findOrphans(ctx)
	defer sc.close()
	if err != nil || len(found) != 1 {
		t.Fatalf("found %d %v", len(found), err)
	}
	sc.afterRemove = func() {
		f.row("1111111111111111111111111111111111111111", "Fresh.2022", f.torrents("series"), "", "downloading", false)
	}
	res, err := sc.remove(ctx, found)
	if err != nil || res.Files != 1 || res.Dirs != 0 {
		t.Fatalf("result %+v %v", res, err)
	}
	if exists(tp) || !exists(f.torrents("series/Fresh.2022")) {
		t.Fatalf("the name %v, the folder %v", exists(tp), exists(f.torrents("series/Fresh.2022")))
	}
}

// A folder on the way swapped for a symlink after the look: nothing is
// removed through it, whether it leads out of the torrents folder or to
// another folder in it.
func TestOrphanSwappedFolderIsNotFollowed(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name   string
		target func(f *orphanFx) (link, victim string) // what the swapped folder points to
	}{
		{"out of the folder", func(f *orphanFx) (string, string) {
			outside := filepath.Join(f.e.root, "outside")
			return outside, filepath.Join(outside, "s.mkv")
		}},
		{"to another folder in it", func(f *orphanFx) (string, string) {
			return "Decoy", filepath.Join(f.torrents("Decoy"), "s.mkv")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newOrphanFx(t)
			tp, lp := f.orphan("Swap.2015/s.mkv", f.lib, "Show/s.mkv")
			link, victim := c.target(f)
			if err := os.MkdirAll(filepath.Dir(victim), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(tp, victim); err != nil { // a name of the same file, there
				t.Fatal(err)
			}
			sc, found, err := f.e.svc.findOrphans(ctx)
			defer sc.close()
			if err != nil {
				t.Fatal(err)
			}
			var mine []orphanFile // the leftover of Swap.2015 (Decoy's is one too)
			for _, o := range found {
				if strings.Contains(o.path, "Swap.2015") {
					mine = append(mine, o)
				}
			}
			if len(mine) != 1 {
				t.Fatalf("found %d of the folder", len(mine))
			}
			moved := f.torrents("Swap.2015.moved")
			if err := os.Rename(f.torrents("Swap.2015"), moved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(link, f.torrents("Swap.2015")); err != nil {
				t.Fatal(err)
			}
			res, err := sc.remove(ctx, mine)
			if err != nil || res.Files != 0 {
				t.Fatalf("removed %+v %v", res, err)
			}
			if !exists(victim) || !exists(filepath.Join(moved, "s.mkv")) || !exists(lp) {
				t.Fatal("a name was removed through the swapped folder")
			}
		})
	}
}

// The library name is looked at again with every folder above it: one that
// became a symlink into the torrents folder (the name found there is the
// candidate itself) makes it no twin.
func TestOrphanTwinThroughSymlinkIntoTorrentsFolder(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	tp, lp := f.orphan("Self.2014/s.mkv", f.lib, "Show/s.mkv")
	sc, found, err := f.e.svc.findOrphans(ctx)
	defer sc.close()
	if err != nil || len(found) != 1 {
		t.Fatalf("found %d %v", len(found), err)
	}
	show := filepath.Dir(lp)
	if err := os.Rename(show, show+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(tp), show); err != nil { // Show/s.mkv is now the candidate itself
		t.Fatal(err)
	}
	res, err := sc.remove(ctx, found)
	if err != nil || res.Files != 0 || !exists(tp) {
		t.Fatalf("removed %+v %v, name there %v", res, err, exists(tp))
	}
}

// The walk of the library does not enter the torrents folder, reached
// another way (a bind mount inside a library folder): its names are no twins.
func TestOrphanTwinWalkSkipsTorrentsFolderAlias(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	f.orphan("Alias.2018/a.mkv", f.lib, "Show/a.mkv")
	sc, found, err := f.e.svc.findOrphans(ctx)
	defer sc.close()
	if err != nil || len(found) != 1 {
		t.Fatalf("found %d %v", len(found), err)
	}
	// pretend the library's Show folder is the torrents folder seen through a mount
	fi, err := os.Lstat(filepath.Join(realDir(t, f.lib), "Show"))
	if err != nil {
		t.Fatal(err)
	}
	if !sc.twinOK(found[0]) {
		t.Fatal("the library name is no twin before the folder is taken for the torrents folder")
	}
	sc.rootKey, _, _ = inodeOf(fi)
	twins, err := sc.libraryTwins(ctx, found)
	if err != nil || len(twins) != 0 {
		t.Fatalf("twins %v %v", twins, err)
	}
	if sc.twinOK(found[0]) {
		t.Fatal("a name in a folder that is the torrents folder is a twin")
	}
}

// The pass says which folder it looked through (the resolved one).
func TestOrphanPassLogsTheFolder(t *testing.T) {
	f := newOrphanFx(t)
	buf := f.logs()
	link := filepath.Join(f.e.root, "torrents-link")
	if err := os.Symlink(f.torrents(""), link); err != nil {
		t.Fatal(err)
	}
	f.e.svc.o.TorrentsDir = link
	f.orphan("Logged.2010/l.mkv", f.lib, "Show/l.mkv")
	f.e.svc.ReleaseSweep(context.Background())
	if want := realDir(t, f.torrents("")); !strings.Contains(buf.String(), want) {
		t.Fatalf("the log does not name %s:\n%s", want, buf.String())
	}
}

// A pass that finds nothing writes nothing: it runs every hour.
func TestOrphanPassFindingNothingIsSilent(t *testing.T) {
	f := newOrphanFx(t)
	buf := f.logs()
	writeFile(t, filepath.Join(f.e.root, "torrents"), "Only.2012/o.mkv", "the only name")
	res, err := f.e.svc.sweepOrphans(context.Background(), true)
	if err != nil || res.Left != 0 || res.Files != 0 {
		t.Fatalf("result %+v %v", res, err)
	}
	if strings.Contains(buf.String(), "leftover torrent copies") {
		t.Fatalf("a pass that found nothing logged:\n%s", buf.String())
	}
}

// The settings page walks nothing: it shows what the last hourly pass left,
// and nothing before the first one.
func TestReleasableShowsOnlyWhatThePassStored(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	tp, _ := f.orphan("Pre.2018/p.mkv", f.lib, "Show/p.mkv")
	c, err := f.e.svc.Releasable(ctx)
	if err != nil || c.Orphans != 0 || c.OrphanBytes != 0 {
		t.Fatalf("releasable before a pass: %+v %v", c, err)
	}
	if n := f.e.svc.rel.libWalks.Load(); n != 0 || !exists(tp) {
		t.Fatalf("the preview walked the library %d times or removed a file", n)
	}
	f.e.svc.ReleaseSweep(ctx) // removes it
	if c, err := f.e.svc.Releasable(ctx); err != nil || c.Orphans != 0 {
		t.Fatalf("releasable after the pass removed it: %+v %v", c, err)
	}
}

// What the pass found and could not remove is what the page shows.
func TestReleasableShowsWhatWasLeft(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("a folder cannot be made read-only for root")
	}
	ctx := context.Background()
	f := newOrphanFx(t)
	tp, _ := f.orphan("Ro.2019/r.mkv", f.lib, "Show/r.mkv")
	if err := os.Chmod(filepath.Dir(tp), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Dir(tp), 0o755) })
	f.e.svc.ReleaseSweep(ctx)
	c, err := f.e.svc.Releasable(ctx)
	if err != nil || c.Orphans != 1 || c.OrphanBytes != int64(len("episode Ro.2019/r.mkv")) {
		t.Fatalf("releasable %+v %v", c, err)
	}
	if !exists(tp) {
		t.Fatal("the name went from a read-only folder")
	}
}
