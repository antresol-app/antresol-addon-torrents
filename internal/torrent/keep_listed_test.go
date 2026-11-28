package torrent

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	db "github.com/antresol-app/antresol-addon-torrents/internal/store"
)

// «Не отпускать»: the flag is off for a new torrent, shows in the status,
// is saved in the row (it survives a restart) and is refused for a torrent
// the engine does not have.
func TestKeepListed(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	src := t.TempDir()
	fx := newFixture(t, src)
	cfg := func() EngineConfig {
		return EngineConfig{DataDir: dataDir, StreamDir: filepath.Join(dataDir, "stream"), LocalOnly: true, tick: 100 * time.Millisecond}
	}
	d, err := db.Open(filepath.Join(dataDir, "vault.db"))
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(cfg(), d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.AddTorrentFile(ctx, fx.metafile, AddOptions{Mode: ModeSeed, SaveDir: src}); err != nil {
		t.Fatal(err)
	}
	if s, _ := status(e, fx.ih); s.KeepListed {
		t.Fatal("a new torrent is already marked «Не отпускать»")
	}
	if err := e.SetKeepListed(ctx, fx.ih, true); err != nil {
		t.Fatal(err)
	}
	if s, _ := status(e, fx.ih); !s.KeepListed {
		t.Fatal("the flag is not in the status")
	}
	if err := e.SetKeepListed(ctx, "0000000000000000000000000000000000000000", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an unknown torrent: %v", err)
	}
	e.Close()
	d.Close()

	d2, err := db.Open(filepath.Join(dataDir, "vault.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	e2, err := New(cfg(), d2)
	if err != nil {
		t.Fatal(err)
	}
	defer e2.Close()
	if s, ok := status(e2, fx.ih); !ok || !s.KeepListed {
		t.Fatalf("after a restart: %+v, %v", s, ok)
	}
	if err := e2.SetKeepListed(ctx, fx.ih, false); err != nil {
		t.Fatal(err)
	}
	if s, _ := status(e2, fx.ih); s.KeepListed {
		t.Fatal("the flag did not go off")
	}
}
