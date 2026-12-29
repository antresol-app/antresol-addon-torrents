package torrent

import (
	"bytes"
	"context"
	"crypto/rand"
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
	if err := os.WriteFile(filepath.Join(dir, victimName), fx.data, 0o644); err != nil {
		t.Fatal(err)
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
			seeder := hostileSeeder(t, bad)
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
			if _, err := e.AddMagnet(ctx, "magnet:?xt=urn:btih:"+bad.ih+"&dn=Film", AddOptions{Mode: ModeDownload, SaveDir: save}); err != nil {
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
			if err := e.Remove(ctx, bad.ih, true); err != nil {
				t.Fatal(err)
			}
			if _, ok := e.Get(bad.ih); ok {
				t.Fatal("the refused torrent cannot be removed")
			}
			v.check(t, "after the removal")
		})
	}
}

// A torrent an earlier version added under such a name is not started
// again.
func TestBadNamesOfEarlierVersion(t *testing.T) {
	dataDir, save := t.TempDir(), t.TempDir()
	v := newVictim(t, save)
	bad := hostileTorrent(t, metainfo.Info{Name: "./" + victimName}, len(v.data))
	seeder := hostileSeeder(t, bad)
	d, err := db.Open(filepath.Join(dataDir, "vault.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := os.MkdirAll(filepath.Join(dataDir, "torrents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "torrents", bad.ih+".torrent"), bad.metafile, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := (&store{d}).insert(context.Background(), record{InfoHash: bad.ih, Name: bad.name, Mode: ModeDownload, SaveDir: save, AddedAt: time.Now().UTC(), Status: StatusDownloading}); err != nil {
		t.Fatal(err)
	}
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
	// it is no owner of the path: the file's own torrent runs
	seedVictim(t, e, v, save)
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
