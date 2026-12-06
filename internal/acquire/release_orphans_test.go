package acquire

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

// orphanFx is a torrents folder with the library's folders beside it and
// the release setting on: files are put in it by hand, as a torrent that
// left the list leaves them.
type orphanFx struct {
	e    *env
	pol  *relPolicy
	t    *testing.T
	lib  string // the series folder of the library
	size int64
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
	return f
}

func (f *orphanFx) torrents(rel string) string {
	return filepath.Join(f.e.root, "torrents", filepath.FromSlash(rel))
}

// old makes the file as old as an orphan has to be.
func (f *orphanFx) old(p string) {
	f.t.Helper()
	when := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(p, when, when); err != nil {
		f.t.Fatal(err)
	}
}

// orphan writes torrents/<rel> (two days old) and a hard link of it at
// libRel under dir (the library's name); it returns both.
func (f *orphanFx) orphan(rel, dir, libRel string) (tp, lp string) {
	f.t.Helper()
	tp = writeFile(f.t, filepath.Join(f.e.root, "torrents"), rel, "episode "+rel)
	f.old(tp)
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
	f.e.svc.rel.previewAt = time.Time{}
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
	f.old(p)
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

// A file touched in the last 24 hours is a torrent being added: kept.
func TestOrphanFreshFileIsKept(t *testing.T) {
	f := newOrphanFx(t)
	tp, lp := f.orphan("New.2026/n.mkv", f.lib, "New/n.mkv")
	when := time.Now().Add(-23 * time.Hour)
	if err := os.Chtimes(tp, when, when); err != nil {
		t.Fatal(err)
	}
	f.e.svc.ReleaseSweep(context.Background())
	if !exists(tp) || !exists(lp) {
		t.Fatal("a fresh file was removed")
	}
	// a day later it is an orphan
	f.old(tp)
	f.again()
	f.e.svc.ReleaseSweep(context.Background())
	if exists(tp) {
		t.Fatal("the day-old file stays")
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
	p := writeFile(t, bare.root, "torrents/Bare/b.mkv", "x")
	when := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(p, when, when); err != nil {
		t.Fatal(err)
	}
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
	if err != nil || len(found) != 3 {
		t.Fatalf("found %d %v", len(found), err)
	}
	f.row("1111111111111111111111111111111111111111", "Added.2021", f.torrents("series"), "", "downloading", false)
	if err := os.WriteFile(touched, []byte("being written"), 0o644); err != nil {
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
		f.old(a)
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

// The count the setting's confirm shows says how many leftover names the
// release would take, without removing any, with the setting off too.
func TestReleasableCountsOrphans(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	f.pol.on = false
	tp, _ := f.orphan("Pre.2018/p.mkv", f.lib, "Pre/p.mkv")
	c, err := f.e.svc.Releasable(ctx)
	if err != nil || c.Orphans != 1 || c.OrphanBytes != int64(len("episode Pre.2018/p.mkv")) {
		t.Fatalf("releasable %+v %v", c, err)
	}
	if !exists(tp) {
		t.Fatal("the preview removed a file")
	}
}

// A sweep and a preview are one count: what is removed is not offered again.
func TestReleasableAfterSweep(t *testing.T) {
	ctx := context.Background()
	f := newOrphanFx(t)
	f.orphan("Gone.2018/g.mkv", f.lib, "Gone/g.mkv")
	f.e.svc.ReleaseSweep(ctx)
	f.again()
	c, err := f.e.svc.Releasable(ctx)
	if err != nil || c.Orphans != 0 || c.OrphanBytes != 0 {
		t.Fatalf("releasable %+v %v", c, err)
	}
}
