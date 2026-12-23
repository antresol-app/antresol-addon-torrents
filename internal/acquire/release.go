package acquire

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/comics"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/library"
	"github.com/antresol-app/antresol-addon-torrents/internal/organize"
	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

// «Отпускать торренты после загрузки».
//
// A finished download's torrent keeps its files in the torrents folder as
// a second name of each library file (a hard link), which stops the core's
// optimizer from re-encoding the library's copy. Releasing a torrent takes
// it out of the list and removes the torrent's own names (Remove with its
// data: the library's files are never touched, libraryKeep), then unbinds
// the ref from the library's files so the core no longer ties them to a
// download. What cannot be undone — new episodes cannot be added to such a
// torrent, nor can it be re-verified — is why the setting is off by
// default and says so before it is turned on.
//
// A torrent is released only when everything it holds is already the
// library's: each selected video and audio file is a library file bound to
// the torrent's ref (a hard link, or the copy organize made where it could
// not link), and what else was selected is small (the .nfo, covers,
// subtitles). By hand an album goes with its booklet too (large scans, a
// PDF), and the booklet stays on the disk. Nothing here touches the
// engine's no-seeding setting.
//
// The sweep also takes the leftovers of torrents that are no longer in the
// list: names in the torrents folder that are a second name of a library
// file (release_orphans.go), at most once an hour.

// releaseEvery spaces the sweeps of Run: a finished download is released
// within about this long of being put into the library.
const releaseEvery = time.Minute

// releaseExtraMax is the largest selected file that is not the library's
// that a release may delete along with the torrent.
const releaseExtraMax = 10 << 20

// unbindTimeout is how long the core may take to unbind a ref.
const unbindTimeout = 15 * time.Second

// The reasons a torrent is not released (releaseReason); "" = it is
// releasable.
const (
	reasonNotComplete   = "not_complete"
	reasonStream        = "stream"
	reasonKeepListed    = "keep_listed"
	reasonNotOrganized  = "not_organized"
	reasonPinned        = "pinned"
	reasonFollowed      = "followed"
	reasonNotInLibrary  = "not_in_library"
	reasonExtraFiles    = "extra_files"
	reasonSeriesOngoing = "series_ongoing"
	reasonDirect        = "direct"
)

// releaseMessages are what the admin is told when «Отпустить сейчас» is
// refused, by reason.
var releaseMessages = map[string]string{
	reasonNotComplete:   "Торрент ещё не загружен",
	reasonStream:        "Это просмотр, а не загрузка",
	reasonKeepListed:    "У торрента стоит отметка «Не отпускать»",
	reasonNotOrganized:  "Торрент ещё не добавлен в медиатеку",
	reasonPinned:        "Эта раздача закреплена за сериалом",
	reasonFollowed:      "За этим фильмом или сериалом идёт слежение",
	reasonNotInLibrary:  "Не все видео и аудио из торрента есть в медиатеке",
	reasonExtraFiles:    "В торренте есть крупные файлы, которых нет в медиатеке",
	reasonSeriesOngoing: "Сериал ещё выходит",
	reasonDirect:        "Прямую загрузку нельзя отпустить",
}

// ReleasePolicy is what the release rules ask of the rest of the addon;
// SetReleasePolicy gives it to the service. A service without one never
// releases by itself.
type ReleasePolicy struct {
	// Enabled is the saved «Отпускать торренты после загрузки» setting.
	Enabled func(ctx context.Context) (bool, error)
	// Following: the title has an active follow («Следить», «Хочу
	// посмотреть»), which downloads more of it into new torrents.
	Following func(ctx context.Context, kind string, tmdbID int64) (bool, error)
	// SeriesStatus is the core's status of the tracked series (airing,
	// ended, upcoming, unknown), "" when the core does not track it.
	SeriesStatus func(ctx context.Context, tmdbID int64) (string, error)
}

// SetReleasePolicy sets the release policy of a running service.
func (s *Service) SetReleasePolicy(p ReleasePolicy) { s.releasePolicy.Store(&p) }

// releaseState is the service's release bookkeeping.
type releaseState struct {
	sweep sync.Mutex // one sweep or manual release at a time

	// orphansAt: when the sweep last ran the orphan pass (sweep held)
	orphansAt time.Time
	// libWalks counts the library walks of the orphan passes
	libWalks atomic.Int32
	// now is the clock of the orphan pass (nil: time.Now); tests move it
	now func() time.Time
	// left: what the last pass found and did not remove (leftSet: there
	// was a pass), the count Releasable shows
	leftMu  sync.Mutex
	left    OrphanResult
	leftSet bool
}

// keepLister is implemented by *torrent.Engine.
type keepLister interface {
	SetKeepListed(ctx context.Context, infohash string, on bool) error
}

// SetKeepListed sets «Не отпускать» of a torrent: it stays in the list
// when it finishes, whatever the release setting says.
func (s *Service) SetKeepListed(ctx context.Context, ih string, on bool) error {
	if IsDirect(ih) {
		return uerr(ErrInvalid, releaseMessages[reasonDirect])
	}
	kl, ok := s.o.Engine.(keepLister)
	if !ok {
		return uerr(ErrUnavailable, "Отметка «Не отпускать» недоступна")
	}
	return notFound(kl.SetKeepListed(ctx, strings.ToLower(ih), on))
}

// Releasable is how many torrents the release would take now and their
// size, by the automatic rules (the count the setting's confirm shows).
type Releasable struct {
	Count int   `json:"count"`
	Bytes int64 `json:"bytes"`
	// Unchecked: torrents whose check failed (the library or the core did
	// not answer); they are not counted and the release leaves them.
	Unchecked int `json:"unchecked,omitempty"`
	// Orphans and OrphanBytes: the leftover names of torrents that are
	// no longer listed that the last hourly pass found in the torrents
	// folder and did not remove (hard links of library files; the
	// library's own names and data stay, so the bytes are not freed).
	// None before the first pass: nothing is walked to answer.
	Orphans     int   `json:"orphans,omitempty"`
	OrphanBytes int64 `json:"orphanBytes,omitempty"`
}

// Releasable counts the torrents the automatic release would take, the
// setting aside. A torrent whose check fails is not releasable (logged and
// counted in Unchecked): the answer, and the setting's toggle that shows
// it, never depend on one torrent being readable.
func (s *Service) Releasable(ctx context.Context) (Releasable, error) {
	var out Releasable
	for _, st := range s.o.Engine.List() {
		reason, err := s.releaseReason(ctx, st.InfoHash, false)
		if err != nil {
			s.log.Warn("release rules", "infohash", st.InfoHash, "err", err)
			out.Unchecked++
			continue
		}
		if reason == "" {
			out.Count++
			out.Bytes += st.Size
		}
	}
	// what the last hourly pass left: nothing is walked to answer
	if o, ok := s.orphanLeft(); ok && o.Files > 0 {
		out.Orphans, out.OrphanBytes = o.Files, o.Bytes
	}
	return out, nil
}

// ReleaseSweep releases every torrent the rules allow, when the setting is
// on (the monitor's tick); it answers how many it released. It also asks
// the core again to unbind the refs an earlier release could not. After
// the torrents it runs the orphan pass (leftover names of torrents that
// left the list; at most once an hour), which it logs but does not count.
func (s *Service) ReleaseSweep(ctx context.Context) int {
	s.rel.sweep.Lock()
	defer s.rel.sweep.Unlock()
	s.retryUnbinds(ctx)
	p := s.releasePolicy.Load()
	if p == nil || p.Enabled == nil {
		return 0
	}
	on, err := p.Enabled(ctx)
	if err != nil {
		// an unreadable setting never releases
		s.log.Warn("release setting", "err", err)
		return 0
	}
	if !on {
		return 0
	}
	n := 0
	for _, st := range s.o.Engine.List() {
		if ctx.Err() != nil {
			break
		}
		reason, err := s.releaseReason(ctx, st.InfoHash, false)
		if err != nil {
			s.log.Warn("release rules", "infohash", st.InfoHash, "err", err)
			continue
		}
		if reason != "" {
			continue
		}
		if err := s.releaseOne(ctx, st.InfoHash); err != nil {
			s.log.Warn("release torrent", "infohash", st.InfoHash, "err", err)
			if _, listed := s.o.Engine.Get(st.InfoHash); listed {
				continue // it stays, tried again next time
			}
		}
		n++
		s.log.Info("finished torrent released: its files stay in the library", "infohash", st.InfoHash)
	}
	if ctx.Err() == nil && time.Since(s.rel.orphansAt) >= orphanEvery {
		s.rel.orphansAt = time.Now()
		res, err := s.sweepOrphans(ctx, true)
		if err != nil {
			s.log.Warn("leftover torrent copies", "err", err)
		} else {
			s.setOrphanLeft(res)
		}
		if res.Files > 0 || res.Dirs > 0 {
			s.log.Info("leftover copies of unlisted torrents removed: the library keeps its files",
				"files", res.Files, "bytes", res.Bytes, "folders", res.Dirs)
		}
	}
	return n
}

// ReleaseNow is the admin's «Отпустить сейчас»: the rules of the sweep
// but for the setting, and but for what the admin overrides: a series that
// is still coming out, a follow and an album's booklet (which stays on the
// disk).
func (s *Service) ReleaseNow(ctx context.Context, ih string) error {
	s.rel.sweep.Lock()
	defer s.rel.sweep.Unlock()
	return s.releaseNow(ctx, strings.ToLower(ih))
}

// releaseNow is ReleaseNow with the sweep lock held.
func (s *Service) releaseNow(ctx context.Context, ih string) error {
	reason, err := s.releaseReason(ctx, ih, true)
	if err != nil {
		return notFound(err)
	}
	if reason != "" {
		return uerr(ErrInvalid, releaseMessages[reason])
	}
	return s.releaseOne(ctx, ih)
}

// ReleaseRef is ReleaseNow for a ref that keeps library files
// (files.release): a ref whose torrent left the list earlier has no torrent
// to release, so it is only unbound.
func (s *Service) ReleaseRef(ctx context.Context, ih string) error {
	ih = strings.ToLower(ih)
	s.rel.sweep.Lock()
	defer s.rel.sweep.Unlock()
	if s.leftList(ih) {
		// a torrent the engine could not load is still a row of its own
		var rows int
		if err := s.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM torrents WHERE lower(infohash)=?`, ih).Scan(&rows); err != nil {
			return err
		}
		if rows == 0 {
			return s.unbind(ctx, ih)
		}
	}
	return s.releaseNow(ctx, ih)
}

// unbind asks the core to take the ref of a torrent that left the list off
// the library's files, whatever became of the request that removed it. A
// failed one is kept in the database for the next sweep.
func (s *Service) unbind(ctx context.Context, ih string) error {
	if s.o.Library == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), unbindTimeout)
	defer cancel()
	err := s.o.Library.UnbindRef(ctx, ih)
	if err == nil {
		return nil
	}
	if _, derr := s.o.DB.ExecContext(context.WithoutCancel(ctx), `INSERT OR IGNORE INTO pending_unbinds (infohash) VALUES (?)`, ih); derr != nil {
		s.log.Error("remember a pending unbind", "infohash", ih, "err", derr)
	}
	return wrapErr(ErrUnavailable, "Торрент убран из списка, но медиатека не ответила: файлы отвяжутся позже", err)
}

// releaseOne removes the torrent from the list and asks the core to unbind
// its ref. What goes from the disk: the torrent's own files, but never a
// library file (libraryKeep) nor an album's booklet (bookletKeep), and never
// anything inside a library folder: a
// torrent whose data lies in a library root (seeded in place) is only
// dropped from the list, its folder left as it is, since the library plays
// files there that it has no row for (subtitles, .nfo, covers). The
// torrent is gone from the list once Remove returned, whatever the
// unbinding does: a failed one is kept in the database for the next sweep.
func (s *Service) releaseOne(ctx context.Context, ih string) error {
	ih = strings.ToLower(ih)
	var rmErr error
	if s.dataInLibrary(ctx, ih) {
		rmErr = s.removeWith(ctx, ih, HistoryReleased, func() error { return s.o.Engine.Remove(ctx, ih, false) })
		if rmErr == nil || s.leftList(ih) {
			s.removed(ih)
		}
	} else {
		also, err := s.bookletKeep(ctx, ih)
		if err != nil {
			return notFound(err)
		}
		rmErr = s.removeAs(ctx, ih, true, HistoryReleased, also)
	}
	if rmErr != nil && !s.leftList(ih) {
		return rmErr
	}
	// gone from the list, even when deleting its own files failed
	// afterwards (rmErr): its ref is unbound all the same
	if err := s.unbind(ctx, ih); err != nil {
		return err
	}
	return rmErr
}

// libraryRoots are the folders the library lives in: every folder the core
// published at start, the ones it publishes now (when it can be asked) and
// the kinds' own folders.
func (s *Service) libraryRoots(ctx context.Context) []string {
	var out []string
	add := func(rs ...string) {
		for _, r := range rs {
			if r != "" {
				out = append(out, r)
			}
		}
	}
	add(s.o.MoviesDir, s.o.SeriesDir, s.o.MusicDir, s.o.EbooksDir, s.o.AudiobooksDir, s.o.ComicsDir)
	add(s.o.LibraryFolders...)
	if s.o.LibraryFoldersNow != nil {
		if now, err := s.o.LibraryFoldersNow(ctx); err != nil {
			s.log.Warn("library folders", "err", err)
		} else {
			add(now...)
		}
	}
	return out
}

// dataInLibrary: the torrent's data is inside a library root (or holds one),
// by any spelling of the paths (symlinked folders, Unicode forms); when in
// doubt, yes.
func (s *Service) dataInLibrary(ctx context.Context, ih string) bool {
	roots := s.libraryRoots(ctx)
	if len(roots) == 0 {
		return false
	}
	c := newKeepCheck("")
	var paths []string
	if dk, ok := s.o.Engine.(dataKeeper); ok {
		if root, ok := dk.DataRoot(ih); ok {
			paths = append(paths, root)
		}
	}
	if h, ok := s.o.Engine.Get(ih); ok {
		for _, f := range h.Files() {
			if f.Selected {
				paths = append(paths, f.FullPath)
			}
		}
	}
	for _, p := range paths {
		for _, ps := range c.spellings(p) {
			for _, r := range roots {
				for _, rs := range c.spellings(r) {
					if ps == rs || strings.HasPrefix(ps, rs+string(filepath.Separator)) || strings.HasPrefix(rs, ps+string(filepath.Separator)) {
						return true
					}
				}
			}
		}
	}
	return false
}

// retryUnbinds finishes the unbinds an earlier release could not. A torrent
// with that infohash in the list again (the admin added it back) has its
// own files bound to the ref: the entry is dropped, never run.
func (s *Service) retryUnbinds(ctx context.Context) {
	rows, err := s.o.DB.QueryContext(ctx, `SELECT infohash FROM pending_unbinds`)
	if err != nil {
		s.log.Warn("pending unbinds", "err", err)
		return
	}
	var pending []string
	for rows.Next() {
		var ih string
		if rows.Scan(&ih) == nil {
			pending = append(pending, ih)
		}
	}
	rows.Close()
	for _, ih := range pending {
		if _, listed := s.o.Engine.Get(ih); !listed {
			if err := s.o.Library.UnbindRef(ctx, ih); err != nil {
				s.log.Warn("unbind a released torrent", "infohash", ih, "err", err)
				continue
			}
		}
		if _, err := s.o.DB.ExecContext(ctx, `DELETE FROM pending_unbinds WHERE infohash=?`, ih); err != nil {
			s.log.Warn("forget a pending unbind", "infohash", ih, "err", err)
		}
	}
}

// releaseReason says why torrent ih is not released ("" = it is). manual
// leaves out the rules the admin overrides: that a series is still coming
// out and that a follow downloads the title. An error is a check that
// could not be made (the torrent is kept); ErrNotFound-kind for a torrent
// the engine lacks.
func (s *Service) releaseReason(ctx context.Context, ih string, manual bool) (string, error) {
	ih = strings.ToLower(ih)
	if IsDirect(ih) {
		return reasonDirect, nil
	}
	h, ok := s.o.Engine.Get(ih)
	if !ok {
		return "", torrent.ErrNotFound
	}
	st := h.Status()
	switch {
	case st.Mode == torrent.ModeStream:
		return reasonStream, nil
	case st.KeepListed:
		return reasonKeepListed, nil
	case st.CompletedAt == nil || st.Error != "" || st.Status != torrent.StatusSeeding || st.DataMissing:
		return reasonNotComplete, nil
	}
	if dk, ok := s.o.Engine.(dataKeeper); ok {
		// a torrent without a data root is moving: Remove would not
		// spare the library's files then
		if _, ok := dk.DataRoot(ih); !ok {
			return reasonNotComplete, nil
		}
	}
	a, err := s.acquisition(ctx, ih)
	hasAcq := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if hasAcq && (!a.OrganizedAt.Valid || a.Error != "") {
		return reasonNotOrganized, nil
	}
	var pinned int
	if err := s.o.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM pinned_releases WHERE lower(infohash)=?`, ih).Scan(&pinned); err != nil {
		return "", err
	}
	if pinned > 0 {
		return reasonPinned, nil
	}
	p := s.releasePolicy.Load()
	if !manual && hasAcq && a.TMDBID > 0 && (a.Kind == KindMovie || a.Kind == KindSeries) && p != nil && p.Following != nil {
		on, err := p.Following(ctx, a.Kind, int64(a.TMDBID))
		if err != nil {
			return "", err
		}
		if on {
			return reasonFollowed, nil
		}
	}
	lib, err := s.releaseLibrary(ctx, ih)
	if err != nil {
		return "", err
	}
	if reason, booklet := releaseFiles(h.Files(), lib); reason != "" && !(manual && booklet) {
		return reason, nil
	}
	if manual {
		return "", nil
	}
	series, tmdbID := hasAcq && a.Kind == KindSeries, int64(a.TMDBID)
	if !hasAcq {
		// added by hand: a series is known by the library's episode its
		// files became (no TMDB id then)
		series, tmdbID = s.releaseIsSeries(ctx, ih), 0
	}
	if !series {
		return "", nil
	}
	if tmdbID <= 0 || p == nil || p.SeriesStatus == nil {
		return reasonSeriesOngoing, nil
	}
	status, err := p.SeriesStatus(ctx, tmdbID)
	if err != nil {
		s.log.Warn("series status", "tmdb", tmdbID, "err", err)
		return reasonSeriesOngoing, nil
	}
	if status != "ended" {
		return reasonSeriesOngoing, nil // airing, upcoming, unknown, not tracked
	}
	return "", nil
}

// releaseIsSeries: one of the library's files bound to ih is an episode.
func (s *Service) releaseIsSeries(ctx context.Context, ih string) bool {
	if s.o.Library == nil {
		return false
	}
	files, err := s.o.Library.RefFiles(ctx, ih)
	if err != nil || len(files) == 0 {
		return false
	}
	it, ok, err := s.o.Library.ItemOfFile(ctx, files[0].FileID)
	return err == nil && ok && it.Kind == library.KindEpisode
}

// libFiles are the library's files bound to a torrent's ref.
type libFiles struct {
	paths map[string]bool // cleaned, in NFC
	files []string        // the ones on the disk
	infos []os.FileInfo   // theirs, in step
}

// releaseLibrary is the library's files bound to ih (none: an empty set).
func (s *Service) releaseLibrary(ctx context.Context, ih string) (libFiles, error) {
	lib := libFiles{paths: map[string]bool{}}
	if s.o.Library == nil {
		return lib, nil
	}
	files, err := s.o.Library.RefFiles(ctx, ih)
	if err != nil {
		return lib, err
	}
	for _, f := range files {
		lib.paths[nfc(filepath.Clean(f.Path))] = true
		fi, err := os.Stat(f.Path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // the library lost it: it matches nothing
			}
			return lib, err
		}
		lib.files, lib.infos = append(lib.files, f.Path), append(lib.infos, fi)
	}
	return lib, nil
}

// match tells which of the torrent's files are the library's: the same path,
// the same file under another name (the hard link organize made), or
// organize's copy of it (sameCopy); one library file is the copy of one
// file only.
func (l libFiles) match(files []torrent.FileInfo) []bool {
	out := make([]bool, len(files))
	stats := make([]os.FileInfo, len(files))
	taken := make([]bool, len(l.infos))
	for i, f := range files {
		if !f.Selected {
			continue
		}
		stats[i], _ = os.Stat(f.FullPath) // nil: only its path can match
		out[i] = l.paths[nfc(filepath.Clean(f.FullPath))]
		for j, x := range l.infos {
			if stats[i] != nil && os.SameFile(stats[i], x) {
				out[i], taken[j] = true, true
			}
		}
	}
	for i, f := range files {
		if out[i] || stats[i] == nil {
			continue
		}
		for j, x := range l.infos {
			if !taken[j] && sameCopy(f.FullPath, stats[i], l.files[j], x) {
				out[i], taken[j] = true, true
				break
			}
		}
	}
	return out
}

// sameCopy: library file b is organize's copy of the torrent's file a — the
// size, the extension and the time of the source, which copyFile sets — and
// both begin and end the same.
func sameCopy(a string, ai os.FileInfo, b string, bi os.FileInfo) bool {
	d := ai.ModTime().Sub(bi.ModTime()).Abs()
	if ai.Size() == 0 || ai.Size() != bi.Size() || d >= 2*time.Second || !strings.EqualFold(filepath.Ext(a), filepath.Ext(b)) {
		return false
	}
	ea, err := fileEnds(a, ai.Size())
	if err != nil {
		return false
	}
	eb, err := fileEnds(b, bi.Size())
	return err == nil && bytes.Equal(ea, eb)
}

// fileEnds reads the first and the last 64 KiB of a file.
func fileEnds(p string, size int64) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	n := min(size, 64<<10)
	buf := make([]byte, 2*n)
	if _, err := io.ReadFull(io.NewSectionReader(f, 0, n), buf[:n]); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(io.NewSectionReader(f, size-n, n), buf[n:]); err != nil {
		return nil, err
	}
	return buf, nil
}

// releaseFiles checks the torrent's selected files against the library's:
// reasonNotInLibrary when a video or audio file is not the library's (or
// the library has none of them), reasonExtraFiles when another file that
// is not the library's is large; "" otherwise. booklet: only an album's
// booklet (bookletFile) is in the way.
func releaseFiles(files []torrent.FileInfo, lib libFiles) (reason string, booklet bool) {
	mine := lib.match(files)
	inLibrary, music := false, false
	for i, f := range files {
		if mine[i] {
			inLibrary = true
			music = music || library.IsMusicFile(f.FullPath)
		}
	}
	if !inLibrary {
		return reasonNotInLibrary, false
	}
	missing, extra, only := false, false, true
	for i, f := range files {
		if !f.Selected || mine[i] {
			continue
		}
		switch {
		case releaseMedia(f.FullPath):
			missing = true
		case f.Size > releaseExtraMax:
			extra = true
		default:
			continue
		}
		only = only && music && bookletFile(f.FullPath)
	}
	switch {
	case missing:
		return reasonNotInLibrary, only
	case extra:
		return reasonExtraFiles, only
	}
	return "", false
}

// bookletFile: a file an album's booklet is made of, a scan or a PDF.
func bookletFile(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".tif", ".tiff", ".bmp", ".gif", ".pdf":
		return true
	}
	return false
}

// bookletKeep is what the release of an album leaves on the disk: its
// booklet, whole, when it is more than small covers; nil for none.
func (s *Service) bookletKeep(ctx context.Context, ih string) (func(string) bool, error) {
	h, ok := s.o.Engine.Get(ih)
	if !ok {
		return nil, torrent.ErrNotFound
	}
	lib, err := s.releaseLibrary(ctx, ih)
	if err != nil {
		return nil, err
	}
	if _, booklet := releaseFiles(h.Files(), lib); !booklet {
		return nil, nil
	}
	return bookletFile, nil
}

// releaseOther are extensions of a release's media that none of the
// library scanners' lists has: external audio tracks of a film, and DjVu
// books (downloaded, but not indexed).
var releaseOther = map[string]bool{".mka": true, ".ac3": true, ".eac3": true, ".dts": true, ".thd": true, ".djvu": true}

// releaseMedia: the file is what the library holds as content (video,
// music, audiobook, book or comic) and must be the library's before the
// torrent goes: the scanners' own lists, plus releaseOther.
func releaseMedia(p string) bool {
	return organize.IsVideo(p) || library.IsMusicFile(p) || library.IsAudiobookFile(p) || library.IsBookFile(p) ||
		comics.IsArchive(p) || releaseOther[strings.ToLower(filepath.Ext(p))]
}
