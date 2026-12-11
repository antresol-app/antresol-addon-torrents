package acquire

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Leftover names in the torrents folder.
//
// Releasing a torrent takes its own names out of the torrents folder, but
// a torrent that left the list some other way (removed without its data,
// imported from elsewhere, a crash in between) can leave files there that
// are still a second name (a hard link) of a library file. They stop the
// core's optimizer from re-encoding the library's copy (it skips files
// with more than one name) and no torrent owns them any more. With the
// release setting on the sweep also removes such names, and only such
// names: a regular file under the torrents folder
//
//   - that no torrent of the list owns: not a file (by device and inode, so
//     under any spelling of the path) of the data of a row of the torrents
//     table, in any state, nor of the engine's list,
//   - that has another name (Nlink > 1) and one of them is a library file
//     (the same device and inode found inside a library folder that is not
//     inside the torrents folder), so the removal never frees or loses
//     data,
//   - whose names and content have not changed for a day (the later of the
//     mtime and the ctime: a link, an unlink and a rename move the ctime),
//     as a torrent being added now would show.
//
// The addon keeps no record of the folders its removed torrents had, so
// ownership of the torrents folder is not proven: a top-level entry that
// holds another client's files (.!qB, .parts, .torrent, a .qbt-import
// folder) is left alone, and logged. Symlinks are never followed, the
// torrents folder is never left (os.Root), library folders (inside the
// torrents folder, or holding it) are never entered, and the top-level
// hidden folders (.direct: the direct downloads' temporary files) are
// skipped. The folders a removal leaves empty go too, but never the
// torrents folder, a folder downloads go to or one a listed torrent owns.

const (
	// orphanEvery spaces the passes: the sweep itself runs every minute.
	orphanEvery = time.Hour
	// orphanMinAge: a file whose names or content changed more recently
	// may belong to a torrent being added.
	orphanMinAge = 24 * time.Hour
)

// OrphanResult is what an orphan pass removed: names (Files), their size
// and the folders removed with them; Left and LeftBytes are the names it
// found and did not remove.
type OrphanResult struct {
	Files int
	Bytes int64
	Dirs  int

	Left      int
	LeftBytes int64
}

// inode identifies a file across its hard links.
type inode struct{ dev, ino uint64 }

// inodeOf is fi's inode and number of names; ok false when the platform
// does not say.
func inodeOf(fi os.FileInfo) (k inode, nlink uint64, ok bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return inode{}, 0, false
	}
	return inode{uint64(st.Dev), uint64(st.Ino)}, uint64(st.Nlink), true
}

// quiet reports whether neither the names nor the content of fi changed in
// the last orphanMinAge: ctime moves with a link, an unlink and a rename,
// which the mtime of the data does not. false when it cannot be told.
func quiet(fi os.FileInfo, now time.Time) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	t := statCtime(st)
	if t.IsZero() {
		return false
	}
	if m := fi.ModTime(); m.After(t) {
		t = m
	}
	return now.Sub(t) >= orphanMinAge
}

// clock is the service's time (tests move it).
func (r *releaseState) clock() time.Time {
	if r.now != nil {
		return r.now()
	}
	return time.Now()
}

// setOrphanLeft keeps what the last pass left: the count Releasable shows.
func (s *Service) setOrphanLeft(r OrphanResult) {
	s.rel.leftMu.Lock()
	defer s.rel.leftMu.Unlock()
	s.rel.left, s.rel.leftSet = OrphanResult{Files: r.Left, Bytes: r.LeftBytes}, true
}

// orphanLeft is what the last pass found and did not remove; ok false
// before the first pass (nothing is walked to answer).
func (s *Service) orphanLeft() (OrphanResult, bool) {
	s.rel.leftMu.Lock()
	defer s.rel.leftMu.Unlock()
	return s.rel.left, s.rel.leftSet
}

// orphanFile is a leftover name and the library name that makes removing
// it safe.
type orphanFile struct {
	path string
	top  string // its top-level entry of the torrents folder
	size int64
	key  inode
	twin string
}

// orphanListing is what the torrents of the list own, read from the
// database's rows and the engine's list.
type orphanListing struct {
	trees    map[string]bool // every spelling of the data paths (an extra to keys)
	saves    map[string]bool // every spelling of folders removal never takes
	keys     map[inode]bool  // every file and folder found in the data of the listed torrents
	saveKeys map[inode]bool  // the folders removal never takes
}

// libRoot is a library folder as the disk has it.
type libRoot struct {
	real   string
	key    inode
	inside bool // it lies in the torrents folder: never a twin's place
}

// orphanScan is one pass over the torrents folder.
type orphanScan struct {
	s       *Service
	c       *keepCheck
	root    string   // the torrents folder, symlinks resolved
	rootKey inode    // its device and inode
	fsRoot  *os.Root // what removal goes through: it never leaves the folder
	libs    map[string]bool
	libKeys map[inode]bool
	libDirs []libRoot
	list    *orphanListing
	dirs    map[string]inode // the folders the walk went through

	// afterRemove is a test hook: it runs after the names are removed,
	// before the folders are.
	afterRemove func()
}

func (sc *orphanScan) close() {
	if sc != nil && sc.fsRoot != nil {
		sc.fsRoot.Close()
	}
}

func (sc *orphanScan) now() time.Time { return sc.s.rel.clock() }

// sweepOrphans finds the leftover names and, with apply, removes them (and
// the folders they empty). Without it nothing is touched: the result's
// Left is what a pass would remove now.
func (s *Service) sweepOrphans(ctx context.Context, apply bool) (OrphanResult, error) {
	sc, found, err := s.findOrphans(ctx)
	defer sc.close()
	if err != nil || sc == nil {
		return OrphanResult{}, err
	}
	var res OrphanResult
	for _, f := range found {
		res.Left++
		res.LeftBytes += f.size
	}
	// The hourly pass that finds nothing says nothing: what it removes or
	// cannot remove is logged by name below.
	if res.Left > 0 {
		s.log.Info("leftover torrent copies: the torrents folder looked through", "dir", sc.root, "found", res.Left, "apply", apply)
	}
	if !apply || len(found) == 0 {
		return res, nil
	}
	rem, err := sc.remove(ctx, found)
	rem.Left, rem.LeftBytes = res.Left-rem.Files, res.LeftBytes-rem.Bytes
	return rem, err
}

// ancestors are the keys of p and every folder above it, by lstat; ok
// false when one cannot be told or is not a folder (a symlink).
func ancestors(p string) (keys []inode, ok bool) {
	for d := p; ; d = filepath.Dir(d) {
		fi, err := os.Lstat(d)
		if err != nil || !fi.IsDir() {
			return nil, false
		}
		k, _, kok := inodeOf(fi)
		if !kok {
			return nil, false
		}
		keys = append(keys, k)
		if filepath.Dir(d) == d {
			return keys, true
		}
	}
}

// findOrphans walks the torrents folder for the leftover names that have a
// library twin. The library is walked only when there is a candidate, once.
// The scan is nil when there is nothing to look at; close it otherwise.
func (s *Service) findOrphans(ctx context.Context) (*orphanScan, []orphanFile, error) {
	if s.o.TorrentsDir == "" || s.mediaOffline() != "" {
		return nil, nil, nil
	}
	roots := s.libraryRoots(ctx)
	if len(roots) == 0 {
		return nil, nil, nil
	}
	real, err := filepath.EvalSymlinks(s.o.TorrentsDir)
	if err != nil {
		return nil, nil, nil // no torrents folder yet
	}
	real = filepath.Clean(real)
	chain, ok := ancestors(real)
	if !ok {
		return nil, nil, errors.New("the torrents folder cannot be looked at: " + real)
	}
	sc := &orphanScan{s: s, c: newKeepCheck(""), root: real, rootKey: chain[0], libs: map[string]bool{}, libKeys: map[inode]bool{}, dirs: map[string]inode{}}
	for _, r := range roots {
		for _, sp := range sc.spellings(r) {
			sc.libs[sp] = true
		}
		// by what the disk says: a folder that is not there (an unmounted
		// disk's mount point may be, empty) holds no twin
		e, err := filepath.EvalSymlinks(r)
		if err != nil {
			continue
		}
		e = filepath.Clean(e)
		up, ok := ancestors(e)
		if !ok {
			continue
		}
		lr := libRoot{real: e, key: up[0]}
		sc.libKeys[lr.key] = true
		for _, k := range up {
			if k == sc.rootKey {
				lr.inside = true
			}
		}
		for _, k := range chain {
			if k == lr.key {
				// the torrents folder is in a library folder, or is one
				s.log.Debug("leftover torrent copies: the torrents folder is inside a library folder", "dir", real, "library", e)
				return nil, nil, nil
			}
		}
		sc.libDirs = append(sc.libDirs, lr)
	}
	if sc.underLibrary(real) {
		return nil, nil, nil
	}
	if sc.fsRoot, err = os.OpenRoot(real); err != nil {
		return nil, nil, err
	}
	if sc.list, err = s.readListing(ctx, sc.c); err != nil {
		sc.close()
		return nil, nil, err
	}
	var cands []orphanFile
	foreign := map[string]string{} // top-level entry → the other client's file in it
	walk := func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || p == sc.root {
			return nil // unreadable: left as it is
		}
		rel, _ := filepath.Rel(sc.root, p)
		top, _, _ := strings.Cut(rel, string(filepath.Separator))
		if m := foreignMarker(d.Name()); m != "" {
			if _, ok := foreign[top]; !ok {
				foreign[top] = m
			}
		}
		hidden := top == rel && strings.HasPrefix(d.Name(), ".")
		if d.IsDir() {
			if hidden || foreignMarker(d.Name()) != "" {
				return fs.SkipDir
			}
			fi, err := d.Info()
			if err != nil {
				return fs.SkipDir
			}
			k, _, ok := inodeOf(fi)
			if !ok || sc.libKeys[k] || sc.list.keys[k] || sc.underLibrary(p) || sc.listedPath(p) {
				return fs.SkipDir
			}
			sc.dirs[p] = k
			return nil
		}
		if !d.Type().IsRegular() || hidden {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		k, nlink, ok := inodeOf(fi)
		if !ok || nlink <= 1 || !fi.Mode().IsRegular() || sc.list.keys[k] || sc.listedPath(p) || !quiet(fi, sc.now()) {
			return nil
		}
		cands = append(cands, orphanFile{path: p, top: top, size: fi.Size(), key: k})
		return nil
	}
	if err := filepath.WalkDir(sc.root, walk); err != nil {
		sc.close()
		return nil, nil, err
	}
	// what has another client's files in it is not proven to be ours
	var kept []orphanFile
	skipped := map[string]int{}
	for _, f := range cands {
		if foreign[f.top] != "" {
			skipped[f.top]++
			continue
		}
		kept = append(kept, f)
	}
	tops := make([]string, 0, len(skipped))
	for top := range skipped {
		tops = append(tops, top)
	}
	sort.Strings(tops)
	for _, top := range tops {
		s.log.Info("leftover torrent copies skipped: the entry holds another client's files",
			"entry", filepath.Join(sc.root, top), "file", foreign[top], "names", skipped[top])
	}
	if len(kept) == 0 {
		return sc, nil, nil
	}
	twins, err := sc.libraryTwins(ctx, kept)
	if err != nil {
		sc.close()
		return nil, nil, err
	}
	var found []orphanFile
	for _, f := range kept {
		if t, ok := twins[f.key]; ok {
			f.twin = t
			found = append(found, f)
		}
	}
	return sc, found, nil
}

// foreignSuffixes and foreignDirs name what another torrent client leaves
// beside its downloads.
var (
	foreignSuffixes = []string{".!qb", ".parts", ".part", ".torrent", ".aria2", ".fastresume"}
	foreignDirs     = map[string]bool{".qbt-import": true, ".unwanted": true}
)

// foreignMarker is name when it is another client's file or folder.
func foreignMarker(name string) string {
	low := strings.ToLower(name)
	if foreignDirs[low] {
		return name
	}
	for _, suf := range foreignSuffixes {
		if strings.HasSuffix(low, suf) {
			return name
		}
	}
	return ""
}

// libraryTwins finds, for the candidates' inodes, a name inside the library
// folders: not inside the torrents folder (by the identity of every folder
// on the way) and never through a symlink. One walk of the library.
func (sc *orphanScan) libraryTwins(ctx context.Context, cands []orphanFile) (map[inode]string, error) {
	sc.s.rel.libWalks.Add(1)
	wanted := map[inode]bool{}
	for _, f := range cands {
		wanted[f.key] = true
	}
	// one walk of each folder: one inside another is walked as a part of it
	var real []string
	for _, lr := range sc.libDirs {
		if !lr.inside {
			real = append(real, lr.real)
		}
	}
	sort.Strings(real)
	var walked []string
	for _, r := range real {
		if n := len(walked); n > 0 && (r == walked[n-1] || strings.HasPrefix(r, walked[n-1]+string(filepath.Separator))) {
			continue
		}
		walked = append(walked, r)
	}
	twins := map[inode]string{}
	for _, r := range walked {
		err := filepath.WalkDir(r, func(p string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			k, _, ok := inodeOf(fi)
			if !ok {
				return nil
			}
			if d.IsDir() {
				if k == sc.rootKey {
					return fs.SkipDir // the torrents folder, reached another way
				}
				return nil
			}
			if d.Type().IsRegular() && wanted[k] {
				if _, have := twins[k]; !have {
					twins[k] = p
					if len(twins) == len(wanted) {
						return fs.SkipAll
					}
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if len(twins) == len(wanted) {
			break
		}
	}
	return twins, nil
}

// rel is p relative to the torrents folder; ok false outside it.
func (sc *orphanScan) rel(p string) (string, bool) {
	r, err := filepath.Rel(sc.root, p)
	if err != nil || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", false
	}
	return r, true
}

// chainIntact: every folder between the torrents folder and p is still the
// folder (device and inode) the walk went through, and no symlink.
func (sc *orphanScan) chainIntact(p string) bool {
	for d := filepath.Dir(p); d != sc.root; d = filepath.Dir(d) {
		want, ok := sc.dirs[d]
		rel, rok := sc.rel(d)
		if !ok || !rok {
			return false
		}
		fi, err := sc.fsRoot.Lstat(rel)
		if err != nil || !fi.IsDir() {
			return false
		}
		if k, _, ok := inodeOf(fi); !ok || k != want {
			return false
		}
	}
	return true
}

// twinOK: the library name f was found with is still there, still the same
// file as the candidate, and outside the torrents folder, by the identity
// of every folder above it.
func (sc *orphanScan) twinOK(f orphanFile) bool {
	if f.twin == "" || f.twin == f.path {
		return false
	}
	fi, err := os.Lstat(f.twin)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	if k, _, ok := inodeOf(fi); !ok || k != f.key {
		return false
	}
	up, ok := ancestors(filepath.Dir(f.twin))
	if !ok {
		return false
	}
	return !slices.Contains(up, sc.rootKey)
}

// remove deletes the found names, each after checking it again (a torrent
// added meanwhile owns its files; a file touched, replaced or left with
// one name stays; so does one whose library name is gone or not the same
// file any more), and then the folders that are empty.
func (sc *orphanScan) remove(ctx context.Context, found []orphanFile) (OrphanResult, error) {
	var res OrphanResult
	s := sc.s
	var err error
	if sc.list, err = s.readListing(ctx, sc.c); err != nil {
		return res, err
	}
	dirs := map[string]bool{}
	for _, f := range found {
		if ctx.Err() != nil {
			break
		}
		rel, ok := sc.rel(f.path)
		if !ok || sc.list.keys[f.key] || sc.listedPath(f.path) || !sc.chainIntact(f.path) {
			continue
		}
		fi, err := sc.fsRoot.Lstat(rel)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if k, nlink, ok := inodeOf(fi); !ok || k != f.key || nlink <= 1 || !quiet(fi, sc.now()) {
			continue
		}
		if !sc.twinOK(f) {
			continue
		}
		if err := sc.fsRoot.Remove(rel); err != nil {
			s.log.Warn("remove a leftover torrent copy", "path", f.path, "err", err)
			continue
		}
		res.Files++
		res.Bytes += fi.Size()
		dirs[filepath.Dir(f.path)] = true
		s.log.Info("leftover torrent copy removed: the library keeps its name", "path", f.path, "library", f.twin, "bytes", fi.Size())
	}
	if sc.afterRemove != nil {
		sc.afterRemove()
	}
	if len(dirs) > 0 && ctx.Err() == nil {
		// the list again: a torrent added while this ran owns its folders
		if sc.list, err = s.readListing(ctx, sc.c); err != nil {
			return res, err
		}
		res.Dirs = sc.prune(dirs)
	}
	return res, ctx.Err()
}

// prune removes the folders in start that are empty, and the empty folders
// above them, up to but not including the torrents folder, a folder
// downloads go to or one a listed torrent owns.
func (sc *orphanScan) prune(start map[string]bool) int {
	n := 0
	for d := range start {
		for {
			rel, ok := sc.rel(d)
			if !ok {
				break
			}
			fi, err := sc.fsRoot.Lstat(rel)
			if err != nil || !fi.IsDir() {
				break
			}
			if k, _, ok := inodeOf(fi); !ok || sc.list.saveKeys[k] || sc.list.keys[k] || sc.isSave(d) || sc.listedPath(d) {
				break
			}
			if err := sc.fsRoot.Remove(rel); err != nil {
				break // not empty
			}
			sc.s.log.Info("empty folder of a leftover torrent copy removed", "path", d)
			n++
			d = filepath.Dir(d)
		}
	}
	return n
}

// spellings of p: cleaned in NFC, with its folder's symlinks resolved and
// with p itself resolved.
func (sc *orphanScan) spellings(p string) []string { return allSpellings(sc.c, p) }

func allSpellings(c *keepCheck, p string) []string {
	out := c.spellings(p)
	if r := c.resolved(p); r != "" && !slices.Contains(out, r) {
		out = append(out, r)
	}
	return out
}

// underLibrary: p is a library folder or inside one, by the path (an extra
// to the identity checks).
func (sc *orphanScan) underLibrary(p string) bool {
	for _, sp := range sc.spellings(p) {
		for x := sp; ; x = filepath.Dir(x) {
			if sc.libs[x] {
				return true
			}
			if filepath.Dir(x) == x {
				break
			}
		}
	}
	return false
}

// listedPath: p is the data of a listed torrent or inside it, by the path
// (an extra to the identity checks of the listing's keys).
func (sc *orphanScan) listedPath(p string) bool {
	for _, sp := range sc.c.spellings(p) {
		for x := sp; ; x = filepath.Dir(x) {
			if sc.list.trees[x] {
				return true
			}
			if filepath.Dir(x) == x {
				break
			}
		}
	}
	return false
}

func (sc *orphanScan) isSave(p string) bool {
	for _, sp := range sc.spellings(p) {
		if sc.list.saves[sp] {
			return true
		}
	}
	return false
}

// readListing reads what the torrents of the list own: the database's rows
// (any state, the move's target too) and the engine's list. keys are the
// device and inode of every file and folder found in the data of those
// torrents, found on the disk (under whatever path they are reached);
// saves are the folders removal leaves in place: the folders downloads go
// to and the torrents' save folders. An unreadable listing fails the call:
// then nothing is known.
func (s *Service) readListing(ctx context.Context, c *keepCheck) (*orphanListing, error) {
	l := &orphanListing{trees: map[string]bool{}, saves: map[string]bool{}, keys: map[inode]bool{}, saveKeys: map[inode]bool{}}
	var data []string
	addData := func(p string) {
		for _, sp := range c.spellings(p) {
			l.trees[sp] = true
		}
		data = append(data, p)
	}
	addTree := func(dir, name string) {
		if dir != "" && name != "" {
			addData(filepath.Join(dir, name))
		}
	}
	addSave := func(dir string) {
		if dir == "" {
			return
		}
		for _, sp := range allSpellings(c, dir) {
			l.saves[sp] = true
		}
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			if fi, err := os.Lstat(r); err == nil {
				if k, _, ok := inodeOf(fi); ok {
					l.saveKeys[k] = true
				}
			}
		}
	}
	rows, err := s.o.DB.QueryContext(ctx, `SELECT save_dir, name, COALESCE(target_dir, '') FROM torrents`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var save, name, target string
		if err := rows.Scan(&save, &name, &target); err != nil {
			rows.Close()
			return nil, err
		}
		addTree(save, name)
		addSave(save)
		if target != "" {
			addTree(target, name)
			addSave(target)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	dk, _ := s.o.Engine.(dataKeeper)
	for _, st := range s.o.Engine.List() {
		addTree(st.SaveDir, st.Name)
		addSave(st.SaveDir)
		if dk != nil {
			if root, ok := dk.DataRoot(st.InfoHash); ok {
				addData(root)
			}
		}
	}
	addSave(s.o.TorrentsDir)
	for _, k := range []string{KindMovie, KindSeries, KindMusic, KindBook, KindAudiobook, KindComic} {
		addSave(s.downloadDir(k))
	}
	seen := map[string]bool{}
	for _, p := range data {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
				continue // nothing of it on the disk
			}
			return nil, err
		}
		if seen[real] {
			continue
		}
		seen[real] = true
		err = filepath.WalkDir(real, func(q string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err == nil {
				var fi os.FileInfo
				if fi, err = d.Info(); err == nil {
					if k, _, ok := inodeOf(fi); ok {
						l.keys[k] = true
					}
					return nil
				}
			}
			if errors.Is(err, fs.ErrNotExist) {
				return nil // gone while it was read
			}
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return l, nil
}
