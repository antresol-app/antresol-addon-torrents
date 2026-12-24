package acquire

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

// engineRow is the row the engine keeps of the torrent the fake adds (Pending
// reads it).
func engineRow(t *testing.T, e *env) {
	t.Helper()
	execAll(t, e, `INSERT INTO torrents (infohash, name, mode, save_dir) VALUES ('`+strings.Repeat("a", 40)+`','Show.S02.1080p','download','/t')`)
}

func showMagnet(ih string) indexer.ScoredRelease {
	return sizedMagnet("Show S02 1080p WEB-DL", ih, 20, 50)
}

// «Докачивать новые» and «Скачать всё недостающее» asked for one season at the
// same time, each finding another release: one download, not two.
func TestAutomaticPicksOfOneSeasonAtOnce(t *testing.T) {
	for name, second := range map[string]AcquireRequest{
		"two plans":        {Background: true, OnlyMissing: true},
		"a plan and a tap": {},
	} {
		t.Run(name, func(t *testing.T) {
			e, _ := restEnv(t, nil)
			engineRow(t, e)
			first := AcquireRequest{Background: true, OnlyMissing: true}
			var both sync.WaitGroup
			both.Add(2)
			var mu sync.Mutex
			n := 0
			e.idx.onSearch = func() indexer.SearchResponse {
				mu.Lock()
				n++
				ih := fmt.Sprintf("%040d", n)
				mu.Unlock()
				both.Done()
				both.Wait() // both have searched before either adds
				return indexer.SearchResponse{Releases: []indexer.ScoredRelease{showMagnet(ih)}}
			}
			var wg sync.WaitGroup
			res, errs := make([]AcquireResult, 2), make([]error, 2)
			for i, req := range []AcquireRequest{first, second} {
				req.TMDBID, req.Kind, req.Season, req.Mode = 42, KindSeries, 2, ModeDownload
				wg.Add(1)
				go func() {
					defer wg.Done()
					res[i], errs[i] = e.svc.Acquire(context.Background(), req)
				}()
			}
			wg.Wait()
			if errs[0] != nil || errs[1] != nil {
				t.Fatal(errs)
			}
			if len(e.eng.added) != 1 || res[0].Served == res[1].Served || res[0].InfoHash != res[1].InfoHash {
				t.Fatalf("added %d, results %+v", len(e.eng.added), res)
			}
		})
	}
}

// A plan made before the library got the season, or before a download of it
// was added, searches nothing; what a person picks goes ahead.
func TestAlreadyServed(t *testing.T) {
	ctx := context.Background()
	gap := func(season, episode int) AcquireRequest {
		return AcquireRequest{TMDBID: 42, Kind: KindSeries, Season: season, Episode: episode, Mode: ModeDownload, OnlyMissing: true}
	}
	hand, replace, tap := gap(2, 0), gap(2, 0), gap(2, 0)
	hand.ReleaseLink, replace.Replace, tap.OnlyMissing = "magnet:?xt=urn:btih:1", true, false
	for _, tc := range []struct {
		name string
		have map[[2]int]bool
		run  bool // season 2 downloads
		req  AcquireRequest
		want bool
	}{
		{"nothing", nil, false, gap(2, 0), false},
		{"downloads", nil, true, gap(2, 0), true},
		{"downloads, one episode asked", nil, true, gap(2, 3), true},
		{"another season downloads", nil, true, gap(1, 0), false},
		{"in the library", eps(2, rng(1, 8)...), false, gap(2, 0), true},
		{"an episode short", eps(2, rng(1, 7)...), false, gap(2, 0), true},
		{"mostly missing", eps(2, 1, 2), false, gap(2, 0), false},
		{"the episode is in the library", eps(2, 3), false, gap(2, 3), true},
		{"a tap downloads a held season again", eps(2, rng(1, 8)...), false, tap, false},
		{"a tap while it downloads", nil, true, tap, true},
		{"picked by hand", nil, true, hand, false},
		{"replacing", nil, true, replace, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := restEnv(t, tc.have)
			if tc.run {
				engineRow(t, e)
				e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{showMagnet(fmt.Sprintf("%040d", 1))}}
				if _, err := e.svc.Acquire(ctx, gap(2, 0)); err != nil {
					t.Fatal(err)
				}
			}
			got := false
			if automaticPick(tc.req) {
				var err error
				if _, got, err = e.svc.alreadyServed(ctx, tc.req); err != nil {
					t.Fatal(err)
				}
			}
			if got != tc.want {
				t.Fatalf("served %v, want %v", got, tc.want)
			}
		})
	}
}

// The library not answering is no reason to download a season again.
func TestAlreadyServedLibraryDown(t *testing.T) {
	e, lib := restEnv(t, nil)
	lib.haveErr = errors.New("down")
	req := AcquireRequest{TMDBID: 42, Kind: KindSeries, Season: 2, Mode: ModeDownload, OnlyMissing: true}
	if _, err := e.svc.Acquire(context.Background(), req); !errors.Is(err, ErrUnavailable) || len(e.eng.added) != 0 {
		t.Fatalf("err %v, added %d", err, len(e.eng.added))
	}
}

// A pack of several seasons whose files tell none is never added whole for
// one season.
func TestSeasonRequestUnreadPack(t *testing.T) {
	const title = "Show S01-S08 1080p"
	entries := func(paths ...string) (out []torrent.FileEntry) {
		for i, p := range paths {
			out = append(out, torrent.FileEntry{Index: i, Path: "Show/" + p, Size: 1})
		}
		return
	}
	if !unreadPack(entries("a.mkv", "b.mkv"), title) || unreadPack(entries("S02E01.mkv", "S02E02.mkv"), title) || unreadPack(entries("a.mkv"), "Show S02") {
		t.Fatal("unreadPack")
	}
	e, _ := restEnv(t, nil)
	mf := testMetafile(t, title, "a.mkv", "b.mkv", "c.mkv")
	ih := metafileIH(t, mf)
	e.eng.fetchInfo = func(context.Context, string) ([]byte, error) { return mf, nil }
	e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{sizedMagnet(title, ih, 190, 60), showMagnet(fmt.Sprintf("%040d", 7))}}
	res, err := e.svc.Acquire(context.Background(), AcquireRequest{TMDBID: 42, Kind: KindSeries, Season: 2, Mode: ModeDownload})
	if err != nil || len(e.eng.added) != 1 || !strings.Contains(string(e.eng.added[0].Release), "Show S02 1080p WEB-DL") {
		t.Fatalf("%+v %v, added %d", res, err, len(e.eng.added))
	}
}
