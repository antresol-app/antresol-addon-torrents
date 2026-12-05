package acquire

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

type finishedLog struct {
	mu  sync.Mutex
	got []Finished
}

func (f *finishedLog) add(x Finished) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, x)
}

func (f *finishedLog) all() []Finished {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Finished(nil), f.got...)
}

// Options.Finished hears of an organized download (notification letters).
func TestFinishedOnOrganize(t *testing.T) {
	e := newEnv(t)
	log := &finishedLog{}
	e.svc.SetFinished(log.add)
	dir := filepath.Join(e.root, "torrents", "movies")
	src := writeFile(t, dir, "Dune.2024/Dune.2024.mkv", "movie")
	e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relx("Дюна 2024", "https://t/1", 1, 5)}}
	e.eng.nextFiles = []torrent.FileInfo{{Index: 0, Path: "Dune.2024/Dune.2024.mkv", FullPath: src, Size: 5, Progress: 1}}
	res, err := e.svc.Acquire(context.Background(), AcquireRequest{TMDBID: 693134, Kind: KindMovie, Mode: ModeDownload})
	if err != nil {
		t.Fatal(err)
	}
	e.eng.complete(res.InfoHash)
	e.svc.wait()
	got := log.all()
	if len(got) != 1 || got[0].Key != res.InfoHash || got[0].Failed || got[0].Kind != KindMovie || got[0].Title == "" {
		t.Fatalf("finished %+v", got)
	}
}

// …and of one that could not be put into the library.
func TestFinishedOnOrganizeFailure(t *testing.T) {
	e := newEnv(t)
	log := &finishedLog{}
	e.svc.SetFinished(log.add)
	e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relx("Дюна 2024", "https://t/1", 1, 5)}}
	e.eng.nextFiles = []torrent.FileInfo{{Index: 0, Path: "readme.txt", FullPath: filepath.Join(e.root, "nope.txt"), Size: 5, Progress: 1}}
	res, err := e.svc.Acquire(context.Background(), AcquireRequest{TMDBID: 693134, Kind: KindMovie, Mode: ModeDownload})
	if err != nil {
		t.Fatal(err)
	}
	e.eng.complete(res.InfoHash)
	e.svc.wait()
	got := log.all()
	if len(got) == 0 || !got[0].Failed || got[0].Error == "" || got[0].Key != res.InfoHash {
		t.Fatalf("finished %+v", got)
	}
}

// waitN waits for the log to hold n downloads (a direct download
// reports after its listing says done).
func (f *finishedLog) waitN(t *testing.T, n int) []Finished {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if got := f.all(); len(got) >= n {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%d finished downloads, want %d: %+v", len(f.all()), n, f.all())
	return nil
}

// Each of the five places that report a finished download names the profile
// that asked for it by uid (the letter «Мои загрузки» goes to that profile),
// and none when nobody did.
func TestFinishedNamesTheAsker(t *testing.T) {
	t.Run("organized", func(t *testing.T) {
		for _, tc := range []struct {
			userID int64
			uid    string
		}{{2, "uid-2"}, {0, ""}} {
			e := newEnv(t)
			log := &finishedLog{}
			e.svc.SetFinished(log.add)
			dir := filepath.Join(e.root, "torrents", "movies")
			src := writeFile(t, dir, "Dune.2024/Dune.2024.mkv", "movie")
			e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relx("Дюна 2024", "https://t/1", 1, 5)}}
			e.eng.nextFiles = []torrent.FileInfo{{Index: 0, Path: "Dune.2024/Dune.2024.mkv", FullPath: src, Size: 5, Progress: 1}}
			res, err := e.svc.Acquire(context.Background(), AcquireRequest{TMDBID: 693134, Kind: KindMovie, Mode: ModeDownload, UserID: tc.userID})
			if err != nil {
				t.Fatal(err)
			}
			e.eng.complete(res.InfoHash)
			e.svc.wait()
			got := log.all()
			if len(got) != 1 || got[0].Failed || got[0].AddedByUID != tc.uid {
				t.Fatalf("asked by %d: finished %+v", tc.userID, got)
			}
		}
	})
	t.Run("organize failed", func(t *testing.T) {
		e := newEnv(t)
		log := &finishedLog{}
		e.svc.SetFinished(log.add)
		e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relx("Дюна 2024", "https://t/1", 1, 5)}}
		e.eng.nextFiles = []torrent.FileInfo{{Index: 0, Path: "readme.txt", FullPath: filepath.Join(e.root, "nope.txt"), Size: 5, Progress: 1}}
		res, err := e.svc.Acquire(context.Background(), AcquireRequest{TMDBID: 693134, Kind: KindMovie, Mode: ModeDownload, UserID: 2})
		if err != nil {
			t.Fatal(err)
		}
		e.eng.complete(res.InfoHash)
		e.svc.wait()
		got := log.all()
		if len(got) == 0 || !got[0].Failed || got[0].AddedByUID != "uid-2" {
			t.Fatalf("finished %+v", got)
		}
	})
	t.Run("voice-over", func(t *testing.T) {
		e := newEnv(t)
		log := &finishedLog{}
		e.svc.SetFinished(log.add)
		show, _ := voSeries(t, e, filepath.Join(e.root, "media/series/Billions/Season 3"), 1, 2)
		e.svc.SetVoiceOverFit(func(context.Context, PlacedVoiceOver) error { return nil }, nil)
		ih := voPackBy(t, e, show, "https://t/a", "audio", 2)
		got := log.all()
		if len(got) != 1 || got[0].Key != ih || got[0].Failed || got[0].AddedByUID != "uid-2" {
			t.Fatalf("finished %+v", got)
		}
	})
	t.Run("direct", func(t *testing.T) {
		e := newDirectEnv(t, 50)
		log := &finishedLog{}
		e.svc.SetFinished(log.add)
		res, err := e.svc.Acquire(context.Background(), AcquireRequest{Kind: KindBook, Title: "Мастер и Маргарита", Artist: "Михаил Булгаков", Mode: ModeDownload, UserID: 1})
		if err != nil {
			t.Fatal(err)
		}
		got := log.waitN(t, 1)
		if len(got) != 1 || got[0].Key != res.InfoHash || got[0].Failed || got[0].AddedByUID != "uid-1" {
			t.Fatalf("finished %+v", got)
		}
	})
	t.Run("direct failed", func(t *testing.T) {
		e := newDirectEnv(t, 50)
		log := &finishedLog{}
		e.svc.SetFinished(log.add)
		res, err := e.svc.Acquire(context.Background(), AcquireRequest{Kind: KindBook, Title: "Мастер и Маргарита", Artist: "Михаил Булгаков", Mode: ModeDownload,
			ReleaseLink: e.srv.URL + "/b/expired.epub", SourceID: e.src.ID, Direct: true, UserID: 1})
		if err != nil {
			t.Fatal(err)
		}
		got := log.waitN(t, 1)
		if len(got) != 1 || got[0].Key != res.InfoHash || !got[0].Failed || !strings.Contains(got[0].Error, "не EPUB") || got[0].AddedByUID != "uid-1" {
			t.Fatalf("finished %+v", got)
		}
	})
}
