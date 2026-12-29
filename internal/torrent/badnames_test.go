package torrent

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	atorrent "github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/anacrolix/torrent/storage"

	db "github.com/antresol-app/antresol-addon-torrents/internal/store"
)

// victimName is the finished file of another torrent; as many bytes as the
// hostile torrents write over it.
const victimName = "Film.mkv"

// hostileInfos are torrents whose files the client would put at
// SaveDir/Film.mkv, each under a name that is not "Film.mkv".
func hostileInfos() map[string]metainfo.Info {
	multi := func(name string, path ...string) metainfo.Info {
		return metainfo.Info{Name: name, Files: []metainfo.FileInfo{{Path: path}}}
	}
	return map[string]metainfo.Info{
		"dot-slash":      {Name: "./" + victimName},
		"parent":         {Name: "x/../" + victimName},
		"trailing slash": {Name: victimName + "/"},
		"dot folder":     multi(".", victimName),
		"slash folder":   multi("/", victimName),
		"no name":        multi(metainfo.NoName, victimName),
		"path parent":    multi("Pack", "..", victimName),
		"path slash":     multi("Pack", "../"+victimName),
	}
}

// hostileTorrent fills info (its name and paths) with size random bytes.
func hostileTorrent(t *testing.T, info metainfo.Info, size int) fixture {
	t.Helper()
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	info.PieceLength = 256 << 10
	if len(info.Files) > 0 {
		info.Files[0].Length = int64(size)
	} else {
		info.Length = int64(size)
	}
	pieces, err := metainfo.GeneratePieces(bytes.NewReader(data), info.PieceLength, nil)
	if err != nil {
		t.Fatal(err)
	}
	info.Pieces = pieces
	ib, err := bencode.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: ib}
	var buf bytes.Buffer
	if err := mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	return fixture{data: data, metafile: buf.Bytes(), ih: mi.HashInfoBytes().HexString(), name: info.Name}
}

// hostileSeeder serves fx from a plain client (the engine refuses it).
func hostileSeeder(t *testing.T, fx fixture) *atorrent.Client {
	t.Helper()
	dir := t.TempDir()
	for _, p := range []string{victimName, "Pack/S01E01.mkv"} { // where the client looks for the data
		p = filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, fx.data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg := atorrent.NewDefaultClientConfig()
	cfg.DataDir, cfg.ListenPort, cfg.Seed = dir, 0, true
	cfg.NoDHT, cfg.DisableTrackers, cfg.DisablePEX, cfg.NoDefaultPortForwarding, cfg.DisableIPv6, cfg.DisableUTP = true, true, true, true, true, true
	cfg.SetListenAddr("127.0.0.1:0")
	cl, err := atorrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cl.Close() })
	mi, err := metainfo.Load(bytes.NewReader(fx.metafile))
	if err != nil {
		t.Fatal(err)
	}
	spec, err := atorrent.TorrentSpecFromMetaInfoErr(mi)
	if err != nil {
		t.Fatal(err)
	}
	spec.Storage = storage.NewFileOpts(storage.NewFileClientOpts{ClientBaseDir: dir, PieceCompletion: storage.NewMapPieceCompletion()})
	at, _, err := cl.AddTorrentSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := at.VerifyDataContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	return cl
}

// victim is a finished torrent's file in save and its hard link in the
// library.
type victim struct {
	data     []byte
	ih       string
	metafile []byte
	links    []string
}

func newVictim(t *testing.T, save string) victim {
	t.Helper()
	fx := hostileTorrent(t, metainfo.Info{Name: victimName}, 1<<20)
	v := victim{data: fx.data, ih: fx.ih, metafile: fx.metafile, links: []string{filepath.Join(save, victimName), filepath.Join(t.TempDir(), victimName)}}
	if err := os.WriteFile(v.links[0], v.data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(v.links[0], v.links[1]); err != nil {
		t.Fatal(err)
	}
	return v
}

func (v victim) check(t *testing.T, when string) {
	t.Helper()
	for _, p := range v.links {
		if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, v.data) {
			t.Fatalf("%s: %s was changed or deleted (%v)", when, p, err)
		}
	}
}

func seedVictim(t *testing.T, e *Engine, v victim, save string) {
	t.Helper()
	if _, err := e.AddTorrentFile(context.Background(), v.metafile, AddOptions{Mode: ModeSeed, SaveDir: save}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, v.ih, 10*time.Second, func(s Status) bool { return s.Status == StatusSeeding })
}

// A torrent whose names lead to another torrent's finished file is refused:
// it would write its own bytes over it, and through the hard link over the
// library's file.
func TestBadNamesMetafile(t *testing.T) {
	for what, info := range hostileInfos() {
		t.Run(what, func(t *testing.T) {
			e := openEngine(t, t.TempDir(), engOpts{})
			save := t.TempDir()
			v := newVictim(t, save)
			seedVictim(t, e, v, save)
			bad := hostileTorrent(t, info, len(v.data))
			for _, mode := range []string{ModeDownload, ModeStream, ModeSeed} {
				if _, err := e.AddTorrentFile(context.Background(), bad.metafile, AddOptions{Mode: mode, SaveDir: save}); !errors.Is(err, ErrBadNames) {
					t.Fatalf("%s: err %v, want ErrBadNames", mode, err)
				}
			}
			if _, ok := e.Get(bad.ih); ok {
				t.Fatal("the refused torrent is in the engine")
			}
			if exists(e.metafilePath(bad.ih)) {
				t.Fatal("the refused torrent left its metafile")
			}
			v.check(t, "after the add")
		})
	}
}

// The same by magnet, whose names are known only once the metadata comes:
// nothing is written, the torrent stays with the error, a restart does not
// start it, and removing it with its data leaves the other's file alone.
func TestBadNamesMagnetAndRestart(t *testing.T) {
	for what, info := range hostileInfos() {
		t.Run(what, func(t *testing.T) {
			ctx := context.Background()
			dataDir, save := t.TempDir(), t.TempDir()
			v := newVictim(t, save)
			bad := hostileTorrent(t, info, len(v.data))
			d, err := db.Open(filepath.Join(dataDir, "vault.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			cfg := EngineConfig{DataDir: dataDir, StreamDir: filepath.Join(dataDir, "stream"), LocalOnly: true, StallTimeout: 2 * time.Second, tick: 100 * time.Millisecond}
			e, err := New(cfg, d)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { e.Close() }()
			seedVictim(t, e, v, save)
			// a folder of another download, no longer in the list
			pack := otherPack(t, save)
			refusedMagnet(t, e, bad, save)
			if root, ok := e.DataRoot(bad.ih); ok {
				t.Fatalf("the refused torrent has a data root: %s", root)
			}
			if err := e.Resume(ctx, bad.ih); err != nil {
				t.Fatal(err)
			}
			v.check(t, "after the metadata came")

			e.Close()
			if e, err = New(cfg, d); err != nil {
				t.Fatal(err)
			}
			if s, _ := status(e, bad.ih); s.Status != StatusError || s.Error != ErrBadNames.Error() {
				t.Fatalf("after a restart: %+v", s)
			}
			e.mu.Lock()
			en := e.entries[bad.ih]
			attached := en.t != nil
			e.mu.Unlock()
			if attached {
				t.Fatal("a restart started the refused torrent")
			}
			waitFor(t, e, v.ih, 10*time.Second, func(s Status) bool { return s.Status == StatusSeeding && s.Error == "" })
			if root, ok := e.DataRoot(bad.ih); ok {
				t.Fatalf("the refused torrent has a data root after a restart: %s", root)
			}
			if err := e.Remove(ctx, bad.ih, true); err != nil {
				t.Fatal(err)
			}
			if _, ok := e.Get(bad.ih); ok {
				t.Fatal("the refused torrent cannot be removed")
			}
			v.check(t, "after the removal")
			checkPack(t, pack, "after the removal")
		})
	}
}

// packData is what otherPack writes.
var packData = []byte("another download's episode")

// otherPack makes save/Pack/S01E01.mkv, a file of no torrent in the list.
func otherPack(t *testing.T, save string) string {
	t.Helper()
	p := filepath.Join(save, "Pack", "S01E01.mkv")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, packData, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func checkPack(t *testing.T, p, when string) {
	t.Helper()
	if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, packData) {
		t.Fatalf("%s: %s was changed or deleted (%v)", when, p, err)
	}
}

// refusedMagnet adds bad by magnet and waits until its metadata has come and
// it is refused.
func refusedMagnet(t *testing.T, e *Engine, bad fixture, save string) {
	t.Helper()
	seeder := hostileSeeder(t, bad)
	if _, err := e.AddMagnet(context.Background(), "magnet:?xt=urn:btih:"+bad.ih+"&dn=Film", AddOptions{Mode: ModeDownload, SaveDir: save}); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	at := e.entries[bad.ih].t
	e.mu.Unlock()
	if at.AddClientPeer(seeder) == 0 {
		t.Fatal("no peer")
	}
	waitFor(t, e, bad.ih, 15*time.Second, func(s Status) bool { return s.Status == StatusError || s.Status == StatusSeeding })
	if s, _ := status(e, bad.ih); s.Error != ErrBadNames.Error() {
		t.Fatalf("status %+v, want the error of ErrBadNames", s)
	}
}

// packInfo is a refused torrent that also lists the file of otherPack.
func packInfo() metainfo.Info {
	return metainfo.Info{Name: "Pack", Files: []metainfo.FileInfo{{Path: []string{"S01E01.mkv"}}, {Path: []string{"..", victimName}}}}
}

// Leaving a file out of a refused torrent, and removing it with its data
// without a restart, keep the files another download has under its name.
func TestRefusedMagnetOwnsNoFiles(t *testing.T) {
	ctx := context.Background()
	e := openEngine(t, t.TempDir(), engOpts{})
	save := t.TempDir()
	pack := otherPack(t, save)
	bad := hostileTorrent(t, packInfo(), 1<<20)
	refusedMagnet(t, e, bad, save)
	if err := e.RemoveFiles(ctx, bad.ih, []int{0}, func(string) bool { return true }); err != nil {
		t.Fatal(err)
	}
	checkPack(t, pack, "after a file was left out")
	if err := e.Remove(ctx, bad.ih, true); err != nil {
		t.Fatal(err)
	}
	checkPack(t, pack, "after the removal")
}

// The same for one removed while the media disk is away, before anything
// was attached.
func TestRemoveRefusedWhileOffline(t *testing.T) {
	ctx := context.Background()
	dataDir, save := t.TempDir(), t.TempDir()
	pack := otherPack(t, save)
	bad := hostileTorrent(t, packInfo(), 1<<20)
	d := storedTorrent(t, dataDir, save, bad)
	e, err := New(EngineConfig{DataDir: dataDir, StreamDir: filepath.Join(dataDir, "stream"), LocalOnly: true, StorageCheck: func() error { return errors.New("no disk") }}, d)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	if root, ok := e.DataRoot(bad.ih); ok {
		t.Fatalf("the refused torrent has a data root: %s", root)
	}
	if err := e.Remove(ctx, bad.ih, true); err != nil {
		t.Fatal(err)
	}
	checkPack(t, pack, "after the removal")
}

// A refused torrent in the list does not hold the file its name leads to:
// the file's own torrent can be replaced, and removed with its data.
func TestRefusedHoldsNoPath(t *testing.T) {
	ctx := context.Background()
	e := openEngine(t, t.TempDir(), engOpts{})
	save := t.TempDir()
	v := newVictim(t, save)
	seedVictim(t, e, v, save)
	refusedMagnet(t, e, hostileTorrent(t, metainfo.Info{Name: "./" + victimName}, len(v.data)), save)
	e.mu.Lock()
	err := e.replaceable(e.entries[v.ih], "0123456789012345678901234567890123456789")
	e.mu.Unlock()
	if err != nil {
		t.Fatalf("the file's own torrent cannot be replaced: %v", err)
	}
	if err := e.Remove(ctx, v.ih, true); err != nil {
		t.Fatal(err)
	}
	if exists(v.links[0]) {
		t.Fatal("the removed torrent left its file on the disk")
	}
	if !exists(v.links[1]) {
		t.Fatal("the library's file is gone")
	}
}

// storedTorrent is the database and the metafile an earlier version left in
// dataDir with fx downloading into save.
func storedTorrent(t *testing.T, dataDir, save string, fx fixture) *sql.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(dataDir, "vault.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := os.MkdirAll(filepath.Join(dataDir, "torrents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "torrents", fx.ih+".torrent"), fx.metafile, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (&store{d}).insert(context.Background(), record{InfoHash: fx.ih, Name: fx.name, Mode: ModeDownload, SaveDir: save, AddedAt: time.Now().UTC(), Status: StatusDownloading}); err != nil {
		t.Fatal(err)
	}
	return d
}

// A torrent an earlier version added under such a name is not started
// again.
func TestBadNamesOfEarlierVersion(t *testing.T) {
	dataDir, save := t.TempDir(), t.TempDir()
	v := newVictim(t, save)
	bad := hostileTorrent(t, metainfo.Info{Name: "./" + victimName}, len(v.data))
	seeder := hostileSeeder(t, bad)
	d := storedTorrent(t, dataDir, save, bad)
	e, err := New(EngineConfig{DataDir: dataDir, StreamDir: filepath.Join(dataDir, "stream"), LocalOnly: true, tick: 100 * time.Millisecond}, d)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	e.mu.Lock()
	at := e.entries[bad.ih].t
	e.mu.Unlock()
	if at != nil {
		at.AddClientPeer(seeder)
		waitFor(t, e, bad.ih, 15*time.Second, func(s Status) bool { return s.Status == StatusSeeding })
	}
	v.check(t, "after the restart")
	if s, _ := status(e, bad.ih); s.Error != ErrBadNames.Error() {
		t.Fatalf("status %+v, want the error of ErrBadNames", s)
	}
	// it is no owner of the path: the file's own torrent runs, and removed
	// with its data it takes the file along
	seedVictim(t, e, v, save)
	if err := e.Remove(context.Background(), v.ih, true); err != nil {
		t.Fatal(err)
	}
	if exists(v.links[0]) {
		t.Fatal("the removed torrent left its file on the disk")
	}
}

// Removing a magnet that never resolved deletes nothing: its name is what
// the link said, here another file's.
func TestRemoveUnresolvedMagnetKeepsNamedFile(t *testing.T) {
	ctx := context.Background()
	e := openEngine(t, t.TempDir(), engOpts{})
	save := t.TempDir()
	v := newVictim(t, save)
	ih := hostileTorrent(t, metainfo.Info{Name: victimName}, 1<<10).ih
	if _, err := e.AddMagnet(ctx, "magnet:?xt=urn:btih:"+ih+"&dn="+url.QueryEscape(victimName), AddOptions{Mode: ModeDownload, SaveDir: save}); err != nil {
		t.Fatal(err)
	}
	if root, ok := e.DataRoot(ih); ok {
		t.Fatalf("an unresolved magnet has a data root: %s", root)
	}
	if err := e.Remove(ctx, ih, true); err != nil {
		t.Fatal(err)
	}
	v.check(t, "after the removal")
}

// A torrent named as the folder a namesake got for itself does not write
// into it.
func TestNameOfNamesakeFolder(t *testing.T) {
	ctx := context.Background()
	e := openEngine(t, t.TempDir(), engOpts{})
	save := t.TempDir()
	v := newVictim(t, save)
	seedVictim(t, e, v, save)
	own := hostileTorrent(t, metainfo.Info{Name: victimName}, 1<<19)
	if _, err := e.AddTorrentFile(ctx, own.metafile, AddOptions{Mode: ModeDownload, SaveDir: save}); err != nil {
		t.Fatal(err)
	}
	bad := hostileTorrent(t, metainfo.Info{Name: own.ih, Files: []metainfo.FileInfo{{Path: []string{victimName}}}}, 1<<20)
	if _, err := e.AddTorrentFile(ctx, bad.metafile, AddOptions{Mode: ModeDownload, SaveDir: save}); err != nil {
		t.Fatal(err)
	}
	if s, _ := status(e, bad.ih); s.SaveDir != namesakeDir(save, bad.ih) {
		t.Fatalf("save dir %s: inside the namesake's folder", s.SaveDir)
	}
}
