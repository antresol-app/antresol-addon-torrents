package acquire

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
)

// A download of a series' rest asks for each missing episode of a season by
// itself, and a whole-season pack is a fine answer to each of them (the
// scorer takes a pack for an episode request without a penalty). Those
// requests must end in one torrent, not a download of the pack per episode.

func acquisitionRows(t *testing.T, e *env) int {
	t.Helper()
	var n int
	if err := e.svc.o.DB.QueryRow(`SELECT COUNT(*) FROM acquisitions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// stored is the engine's own record of the torrent (the fake keeps none):
// what the state reads a running download by.
func stored(t *testing.T, e *env, ih, name string) {
	t.Helper()
	execAll(t, e, fmt.Sprintf(`INSERT INTO torrents (infohash, name, mode, save_dir) VALUES ('%s','%s','download','/t')`, ih, name))
}

// acquireStep acquires every request of a plan's step; their infohashes.
func acquireStep(t *testing.T, e *env, s RestStep) []string {
	t.Helper()
	var out []string
	for _, req := range s.Requests(42, "1080p") {
		res, err := e.svc.Acquire(context.Background(), req)
		if err != nil {
			t.Fatalf("S%dE%d: %v", req.Season, req.Episode, err)
		}
		out = append(out, res.InfoHash)
	}
	return out
}

// The episodes of one season, all answered by the season's pack (a release
// of one episode is there as well, and ranks lower): one torrent of the whole
// pack, one acquisition, whichever episode asked first; the next requests
// find it downloading. The state then counts the season as downloading.
func TestRestEpisodesOfOnePackAreOneTorrent(t *testing.T) {
	e, _ := restEnv(t, eps(1, rng(1, 6)...))
	const name = "Show S01 1080p"
	var rels, paths []string
	for i := 1; i <= 10; i++ {
		rels = append(rels, fmt.Sprintf("Show.S01E%02d.mkv", i))
		paths = append(paths, name+"/"+rels[i-1])
	}
	mf := planRelease(t, e, "https://t/s1", name, rels...)
	ih := metafileIH(t, mf)
	e.eng.nextIH = ih
	e.eng.nextFiles = torrentFiles(t, filepath.Join(e.root, "torrents/series"), paths...)
	e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{
		relx(name, "https://t/s1", 1, 60), relx("Show S01E07 1080p", "https://t/e7", 1, 40)}}

	plan := planOf(t, e, false, 1)
	if got, want := steps(plan), "[{1 [7 8 9 10]}]"; got != want {
		t.Fatalf("plan %s want %s", got, want)
	}
	for _, got := range acquireStep(t, e, plan.Queue[0]) {
		if got != ih {
			t.Fatalf("an episode started another torrent: %s, want %s", got, ih)
		}
	}
	if len(e.eng.added) != 1 || len(e.eng.grown) != 0 || acquisitionRows(t, e) != 1 {
		t.Fatalf("torrents %d, grown %v, acquisitions %d: want one of each", len(e.eng.added), e.eng.grown, acquisitionRows(t, e))
	}
	if e.eng.added[0].Files != nil {
		t.Fatalf("a single season's pack is added whole: %v", e.eng.added[0].Files)
	}
	stored(t, e, ih, name)
	wantSeasons(t, e.rest(t, RestExtras{}), map[int]string{
		1: "10/6/4 downloading []",
		2: "8/0/0 none [1 2 3 4 5 6 7 8]",
		3: "4/0/0 none [1 2 3 4]",
	})
	if next := planOf(t, e, false, 1); len(next.Queue) != 0 {
		t.Fatalf("the repeat queues %v", next.Queue)
	}
}

// The episodes of two seasons, all answered by one pack of several seasons:
// one torrent whose selection holds exactly the files of the two seasons, one
// acquisition that names both seasons; each season's files are added once,
// not once per episode.
func TestRestEpisodesOfSeveralSeasonsOfOnePackAreOneTorrent(t *testing.T) {
	e, _ := restEnv(t, merge(eps(1, rng(1, 6)...), eps(2, rng(1, 5)...)))
	const name = "Show S1-S3 1080p"
	var rels, paths []string
	var s1, s2 []int
	for _, c := range []struct{ season, n int }{{1, 10}, {2, 8}, {3, 4}} {
		for i := 1; i <= c.n; i++ {
			rel := fmt.Sprintf("Season %d/Show.S%02dE%02d.mkv", c.season, c.season, i)
			switch c.season {
			case 1:
				s1 = append(s1, len(rels))
			case 2:
				s2 = append(s2, len(rels))
			}
			rels = append(rels, rel)
			paths = append(paths, name+"/"+rel)
		}
	}
	mf := planRelease(t, e, "https://t/pack", name, rels...)
	ih := metafileIH(t, mf)
	e.eng.nextIH = ih
	e.eng.nextFiles = torrentFiles(t, filepath.Join(e.root, "torrents/series"), paths...)
	e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relx(name, "https://t/pack", 1, 60)}}

	plan := planOf(t, e, false, 1, 2)
	if got, want := steps(plan), "[{1 [7 8 9 10]} {2 [6 7 8]}]"; got != want {
		t.Fatalf("plan %s want %s", got, want)
	}
	for _, s := range plan.Queue {
		for _, got := range acquireStep(t, e, s) {
			if got != ih {
				t.Fatalf("an episode started another torrent: %s, want %s", got, ih)
			}
		}
	}
	if len(e.eng.added) != 1 || fmt.Sprint(e.eng.added[0].Files) != fmt.Sprint(s1) {
		t.Fatalf("torrents %d, first selection %v, want season 1's %v", len(e.eng.added), e.eng.added[0].Files, s1)
	}
	if fmt.Sprint(e.eng.grown) != fmt.Sprint([][]int{s2}) {
		t.Fatalf("grown %v, want season 2's files once: %v", e.eng.grown, s2)
	}
	if acquisitionRows(t, e) != 1 {
		t.Fatalf("%d acquisitions", acquisitionRows(t, e))
	}
	a, err := e.svc.acquisition(context.Background(), ih)
	if err != nil || fmt.Sprint(a.Meta.Seasons) != "[1 2]" {
		t.Fatalf("acquisition %+v %v", a.Meta, err)
	}
	stored(t, e, ih, name)
	wantSeasons(t, e.rest(t, RestExtras{}), map[int]string{
		1: "10/6/4 downloading []",
		2: "8/5/3 downloading []",
		3: "4/0/0 none [1 2 3 4]",
	})
}

// The run's marks reach the sources: an acquisition of a run that reuses the
// answers of its season (indexer.Reuse) searches with that mark, background
// and all, and one that does not, without.
func TestAcquireKeepsTheRunsSearchMarks(t *testing.T) {
	e := newEnv(t)
	e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relx("Дюна 2024 1080p", "https://t/best", 2, 50)}}
	for _, run := range []bool{true, false} {
		ctx := context.Background()
		if run {
			ctx = indexer.Reuse(ctx)
		}
		if _, err := e.svc.Acquire(ctx, AcquireRequest{TMDBID: 693134, Kind: KindMovie, Mode: ModeDownload, UserID: 1, Background: true}); err != nil {
			t.Fatal(err)
		}
	}
	if fmt.Sprint(e.idx.bg) != "[true true]" || fmt.Sprint(e.idx.reuse) != "[true false]" {
		t.Fatalf("background %v, reuse %v", e.idx.bg, e.idx.reuse)
	}
}
