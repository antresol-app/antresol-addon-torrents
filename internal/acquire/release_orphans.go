package acquire

import (
	"context"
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
//   - that no torrent of the list owns (the database's torrents table, and
//     the engine's list, any state: downloading, paused, kept listed),
//   - that has another name (Nlink > 1) and one of them is a library file
//     (the same device and inode found inside a library folder), so the
//     removal never frees or loses data,
//   - that has not been touched for a day (a torrent being added now).
//
// Nothing else is looked at: symlinks are never followed, the folder is
// never left, library folders (inside the torrents folder, or holding it)
// are never entered, and the top-level hidden folders (.direct: the direct
// downloads' temporary files) are skipped. The folders a removal leaves
// empty go too, but never the torrents folder, a folder downloads go to
// or one a listed torrent owns.

const (
	// orphanEvery spaces the passes: the sweep itself runs every minute.
	orphanEvery = time.Hour
	// orphanMinAge: a younger file may belong to a torrent being added.
	orphanMinAge = 24 * time.Hour
	// orphanPreviewTTL: Releasable's count of the leftovers is reused this
	// long (the settings page asks it at every visit).
	orphanPreviewTTL = 5 * time.Minute
)

// OrphanResult is what an orphan pass found or removed: names (files), their
// size and the folders removed with them.
type OrphanResult struct {
	Files int
	Bytes int64
	Dirs  int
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

// orphanFile is a leftover name and the library name that makes removing
// it safe.
type orphanFile struct {
	path string
	size int64
	key  inode
	twin string
}

// orphanScan is one pass over the torrents folder.
type orphanScan struct {
	s     *Service
	c     *keepCheck
	root  string          // the torrents folder, symlinks resolved (as the disk spells it)
	libs  map[string]bool // every spelling of every library folder
	trees map[string]bool // every spelling of the data of the listed torrents
	saves map[string]bool // folders removal never takes: downloads' own, listed torrents' save dirs
}

// sweepOrphans finds the leftover names and, with apply, removes them (and
// the folders they empty). Without it nothing is touched: the answer is
// what a pass would remove now.
func (s *Service) sweepOrphans(ctx context.Context, apply bool) (OrphanResult, error) {
	sc, found, err := s.findOrphans(ctx)
	if err != nil || len(found) == 0 {
		return OrphanResult{}, err
	}
	if !apply {
		var res OrphanResult
		for _, f := range found {
			res.Files++
			res.Bytes += f.size
		}
		return res, nil
	}
	res, err := sc.remove(ctx, found)
	if res.Files > 0 {
		s.rel.prevMu.Lock()
		s.rel.previewAt = time.Time{} // the next preview counts again
		s.rel.prevMu.Unlock()
	}
	return res, err
}

// orphanPreview is the count of leftovers Releasable shows: what a pass
// would remove, kept for orphanPreviewTTL. A failure counts none.
func (s *Service) orphanPreview(ctx context.Context) OrphanResult {
	s.rel.prevMu.Lock()
	defer s.rel.prevMu.Unlock()
	if !s.rel.previewAt.IsZero() && time.Since(s.rel.previewAt) < orphanPreviewTTL {
		return s.rel.preview
	}
	res, err := s.sweepOrphans(ctx, false)
	if err != nil {
		s.log.Warn("leftover torrent copies", "err", err)
		return OrphanResult{}
	}
	s.rel.previewAt, s.rel.preview = time.Now(), res
	return res
}

// findOrphans walks the torrents folder for the leftover names that have a
// library twin. The library is walked only when there is a candidate (a
// name that has another one), once.
func (s *Service) findOrphans(ctx context.Context) (*orphanScan, []orphanFile, error) {
	if s.o.TorrentsDir == "" || s.mediaOffline() != "" {
		return nil, nil, nil
	}
	roots := s.libraryRoots(ctx)
	if len(roots) == 0 {
		return nil, nil, nil
	}
	c := newKeepCheck("")
	real, err := filepath.EvalSymlinks(s.o.TorrentsDir)
	if err != nil {
		return nil, nil, nil // no torrents folder yet
	}
	sc := &orphanScan{s: s, c: c, root: filepath.Clean(real), libs: map[string]bool{}}
	for _, r := range roots {
		for _, sp := range sc.spellings(r) {
			sc.libs[sp] = true
		}
	}
	if sc.underLibrary(sc.root) {
		// the library's own folder: whatever lies in it is the library's
		s.log.Debug("leftover torrent copies: the torrents folder is inside a library folder", "dir", s.o.TorrentsDir)
		return nil, nil, nil
	}
	if sc.trees, sc.saves, err = s.listedTrees(ctx, c); err != nil {
		return nil, nil, err
	}
	var cands []orphanFile
	walk := func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil // unreadable: left as it is
		}
		top := filepath.Dir(p) == sc.root
		if d.IsDir() {
			switch {
			case p == sc.root:
			case top && strings.HasPrefix(d.Name(), "."), sc.underLibrary(p), sc.listed(p):
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || (top && strings.HasPrefix(d.Name(), ".")) || sc.listed(p) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		k, nlink, ok := inodeOf(fi)
		if !ok || nlink <= 1 || !fi.Mode().IsRegular() || time.Since(fi.ModTime()) < orphanMinAge {
			return nil
		}
		cands = append(cands, orphanFile{path: p, size: fi.Size(), key: k})
		return nil
	}
	if err := filepath.WalkDir(sc.root, walk); err != nil {
		return nil, nil, err
	}
	if len(cands) == 0 {
		return sc, nil, nil
	}
	twins, err := sc.libraryTwins(ctx, roots, cands)
	if err != nil {
		return nil, nil, err
	}
	var found []orphanFile
	for _, f := range cands {
		if t, ok := twins[f.key]; ok {
			f.twin = t
			found = append(found, f)
		}
	}
	return sc, found, nil
}

// libraryTwins finds, for the candidates' inodes, a name inside the library
// folders (never a symlink's target: the walk follows none). One walk of
// the library.
func (sc *orphanScan) libraryTwins(ctx context.Context, roots []string, cands []orphanFile) (map[inode]string, error) {
	sc.s.rel.libWalks.Add(1)
	wanted := map[inode]bool{}
	for _, f := range cands {
		wanted[f.key] = true
	}
	// the folders by real path, one walk of each: a folder inside another
	// is walked as a part of it
	var real []string
	for _, r := range roots {
		if e, err := filepath.EvalSymlinks(r); err == nil {
			real = append(real, filepath.Clean(e))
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
			if d.IsDir() {
				if p == sc.root {
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return nil
			}
			if k, _, ok := inodeOf(fi); ok && wanted[k] {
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

// remove deletes the found names, each after checking it again (a torrent
// added meanwhile owns its files; a file touched, replaced or left with
// one name stays), and then the folders that are empty.
func (sc *orphanScan) remove(ctx context.Context, found []orphanFile) (OrphanResult, error) {
	var res OrphanResult
	s := sc.s
	var err error
	if sc.trees, sc.saves, err = s.listedTrees(ctx, sc.c); err != nil {
		return res, err
	}
	dirs := map[string]bool{}
	for _, f := range found {
		if ctx.Err() != nil {
			break
		}
		if sc.listed(f.path) {
			continue
		}
		fi, err := os.Lstat(f.path)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if k, nlink, ok := inodeOf(fi); !ok || k != f.key || nlink <= 1 || time.Since(fi.ModTime()) < orphanMinAge {
			continue
		}
		if err := os.Remove(f.path); err != nil {
			s.log.Warn("remove a leftover torrent copy", "path", f.path, "err", err)
			continue
		}
		res.Files++
		res.Bytes += fi.Size()
		dirs[filepath.Dir(f.path)] = true
		s.log.Info("leftover torrent copy removed: the library keeps its name", "path", f.path, "library", f.twin, "bytes", fi.Size())
	}
	res.Dirs = sc.prune(dirs)
	return res, ctx.Err()
}

// prune removes the folders in start that are empty, and the empty folders
// above them, up to but not including the torrents folder, a folder
// downloads go to or one a listed torrent owns.
func (sc *orphanScan) prune(start map[string]bool) int {
	n := 0
	for d := range start {
		for d != sc.root && strings.HasPrefix(d, sc.root+string(filepath.Separator)) {
			if sc.isSave(d) || sc.listed(d) {
				break
			}
			if fi, err := os.Lstat(d); err != nil || !fi.IsDir() {
				break
			}
			if err := os.Remove(d); err != nil {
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

// underLibrary: p is a library folder or inside one.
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

// listed: p is the data of a listed torrent or inside it (by any spelling).
func (sc *orphanScan) listed(p string) bool {
	for _, sp := range sc.c.spellings(p) {
		for x := sp; ; x = filepath.Dir(x) {
			if sc.trees[x] {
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
		if sc.saves[sp] {
			return true
		}
	}
	return false
}

// listedTrees reads what the torrents of the list own: the database's rows
// (any state, the move's target too) and the engine's list. trees are the
// paths of their data (the torrent's own top-level file or folder in its
// save folder), saves the folders removal leaves in place: the folders
// downloads go to and the torrents' save folders.
func (s *Service) listedTrees(ctx context.Context, c *keepCheck) (trees, saves map[string]bool, err error) {
	trees, saves = map[string]bool{}, map[string]bool{}
	addTree := func(dir, name string) {
		if dir == "" || name == "" {
			return
		}
		for _, sp := range c.spellings(filepath.Join(dir, name)) {
			trees[sp] = true
		}
	}
	addSave := func(dir string) {
		if dir == "" {
			return
		}
		for _, sp := range allSpellings(c, dir) {
			saves[sp] = true
		}
	}
	rows, err := s.o.DB.QueryContext(ctx, `SELECT save_dir, name, COALESCE(target_dir, '') FROM torrents`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var save, name, target string
		if err := rows.Scan(&save, &name, &target); err != nil {
			rows.Close()
			return nil, nil, err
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
		return nil, nil, err
	}
	rows.Close()
	dk, _ := s.o.Engine.(dataKeeper)
	for _, st := range s.o.Engine.List() {
		addTree(st.SaveDir, st.Name)
		addSave(st.SaveDir)
		if dk != nil {
			if root, ok := dk.DataRoot(st.InfoHash); ok {
				for _, sp := range c.spellings(root) {
					trees[sp] = true
				}
			}
		}
	}
	addSave(s.o.TorrentsDir)
	for _, k := range []string{KindMovie, KindSeries, KindMusic, KindBook, KindAudiobook, KindComic} {
		addSave(s.downloadDir(k))
	}
	return trees, saves, nil
}
