package acquire

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

// An own .torrent file (a browser extension's upload) is added as it is:
// no search, no source, the release named by the file; a series needs no
// season; the file is refused for music and beside a link, and when it is
// not a torrent.
func TestAcquireOwnTorrentFile(t *testing.T) {
	e := newEnv(t)
	mf := testMetafile(t, "Dune.Part.Two.2024.1080p", "Dune.Part.Two.2024.1080p.mkv")
	res, err := e.svc.Acquire(context.Background(), AcquireRequest{TMDBID: 693134, Kind: KindMovie, Mode: ModeDownload, UserID: 1, TorrentFile: mf})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.idx.requests) != 0 || len(e.idx.downloads) != 0 {
		t.Fatalf("searched %v downloaded %v", e.idx.requests, e.idx.downloads)
	}
	if len(e.eng.addedData) != 1 || string(e.eng.addedData[0]) != string(mf) {
		t.Fatalf("added %d", len(e.eng.addedData))
	}
	opt := e.eng.added[0]
	var rel struct{ Title string }
	if err := json.Unmarshal(opt.Release, &rel); err != nil || rel.Title != "Dune.Part.Two.2024.1080p" {
		t.Fatalf("release %s", opt.Release)
	}
	if opt.Mode != torrent.ModeDownload || opt.AddedBy != 1 || res.InfoHash == "" {
		t.Fatalf("options %+v result %+v", opt, res)
	}

	// a series without a season: the file says what it holds
	e.eng.nextIH = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	sf := testMetafile(t, "Shogun.S01", "Shogun.S01/Shogun.S01E01.mkv", "Shogun.S01/Shogun.S01E02.mkv")
	if _, err := e.svc.Acquire(context.Background(), AcquireRequest{TMDBID: 126308, Kind: KindSeries, Mode: ModeDownload, TorrentFile: sf}); err != nil {
		t.Fatal(err)
	}

	// the service's indexer is not needed for it
	e.svc.o.Indexer = nil
	e.eng.nextIH = "cccccccccccccccccccccccccccccccccccccccc"
	if _, err := e.svc.Acquire(context.Background(), AcquireRequest{TMDBID: 693134, Kind: KindMovie, Mode: ModeDownload, TorrentFile: testMetafile(t, "x", "x.mkv")}); err != nil {
		t.Fatalf("no indexer: %v", err)
	}

	// with its own magnet (what an older addon would use instead): the file
	e.eng.nextIH = "dddddddddddddddddddddddddddddddddddddddd"
	own := testMetafile(t, "own", "own.mkv")
	if _, err := e.svc.Acquire(context.Background(), AcquireRequest{TMDBID: 693134, Kind: KindMovie, Mode: ModeDownload, SourceID: 3,
		ReleaseLink: "magnet:?xt=urn:btih:" + metafileIH(t, own) + "&dn=own", TorrentFile: own}); err != nil {
		t.Fatalf("own magnet: %v", err)
	}
	if n := len(e.eng.addedData); string(e.eng.addedData[n-1]) != string(own) {
		t.Fatalf("own magnet: added %q", e.eng.addedData[n-1])
	}

	for name, req := range map[string]AcquireRequest{
		"music":          {Kind: KindMusic, Title: "a", Artist: "b", Mode: ModeDownload, TorrentFile: mf},
		"another magnet": {TMDBID: 1, Kind: KindMovie, Mode: ModeDownload, ReleaseLink: "magnet:?xt=urn:btih:" + strings.Repeat("e", 40), TorrentFile: mf},
		"a page link":    {TMDBID: 1, Kind: KindMovie, Mode: ModeDownload, ReleaseLink: "https://t/x", SourceID: 1, TorrentFile: mf},
		"not torrent":    {TMDBID: 1, Kind: KindMovie, Mode: ModeDownload, TorrentFile: []byte("<html>sign in</html>")},
	} {
		if _, err := e.svc.Acquire(context.Background(), req); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A torrent the engine refuses for its file names is a refusal the asker
// reads, not «try another».
func TestAcquireBadNames(t *testing.T) {
	e := newEnv(t)
	e.eng.addErr = torrent.ErrBadNames
	_, err := e.svc.Acquire(context.Background(), AcquireRequest{TMDBID: 693134, Kind: KindMovie, Mode: ModeDownload, TorrentFile: testMetafile(t, "x", "x.mkv")})
	if msg, _ := UserMessage(err); !errors.Is(err, ErrInvalid) || msg != torrent.ErrBadNames.Error() {
		t.Fatalf("%v (%q)", err, msg)
	}
}
