package acquire

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer/cardigann"
	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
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

// selectedOf is the indexes of the files the engine downloads of torrent ih
// (a whole torrent: all of them).
func selectedOf(t *testing.T, e *env, ih string) []int {
	t.Helper()
	h, ok := e.eng.Get(ih)
	if !ok {
		t.Fatalf("the engine lacks %s", ih)
	}
	var out []int
	for _, f := range h.Files() {
		if f.Selected {
			out = append(out, f.Index)
		}
	}
	return out
}

// The episodes of one season the library lacks (7-10 of 10), all answered by
// the season's pack (a release of one episode is there as well, and ranks
// lower): one torrent, one acquisition, whichever episode asked first, and
// its selection holds exactly the files of those four episodes, never the
// six the library has; the next requests find it downloading. The state
// then counts the season as downloading, four episodes pending.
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
	if len(e.eng.added) != 1 || acquisitionRows(t, e) != 1 {
		t.Fatalf("torrents %d, acquisitions %d: want one of each", len(e.eng.added), acquisitionRows(t, e))
	}
	// the first episode's files at the add, each next episode's joined: the
	// episodes the library has are never selected
	if fmt.Sprint(e.eng.added[0].Files) != "[6]" || fmt.Sprint(e.eng.grown) != "[[7] [8] [9]]" {
		t.Fatalf("added with %v, grown %v: want episode 7's file, then 8, 9, 10's", e.eng.added[0].Files, e.eng.grown)
	}
	if got := selectedOf(t, e, ih); fmt.Sprint(got) != "[6 7 8 9]" {
		t.Fatalf("selected files %v, want episodes 7-10 exactly: [6 7 8 9]", got)
	}
	if a, err := e.svc.acquisition(context.Background(), ih); err != nil || len(a.Meta.Seasons) != 0 {
		t.Fatalf("acquisition %+v %v: episodes asked one by one record no whole season", a.Meta, err)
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
	// asked again: it joins the same torrent and adds nothing
	acquireStep(t, e, plan.Queue[0])
	if len(e.eng.added) != 1 || len(e.eng.grown) != 3 {
		t.Fatalf("the repeat added %d torrents, grown %v", len(e.eng.added), e.eng.grown)
	}
}

// The episodes of two seasons, all answered by one pack of several seasons:
// one torrent whose selection holds exactly the files of the episodes asked
// for (7-10 of season 1, 6-8 of season 2), one acquisition; the files of
// the episodes the library has, and of the others, stay out.
func TestRestEpisodesOfSeveralSeasonsOfOnePackAreOneTorrent(t *testing.T) {
	e, _ := restEnv(t, merge(eps(1, rng(1, 6)...), eps(2, rng(1, 5)...)))
	const name = "Show S1-S3 1080p"
	var rels, paths []string
	var want []int
	for _, c := range []struct{ season, n, from int }{{1, 10, 7}, {2, 8, 6}, {3, 4, 99}} {
		for i := 1; i <= c.n; i++ {
			rel := fmt.Sprintf("Season %d/Show.S%02dE%02d.mkv", c.season, c.season, i)
			if i >= c.from {
				want = append(want, len(rels))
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
	if len(e.eng.added) != 1 || acquisitionRows(t, e) != 1 {
		t.Fatalf("torrents %d, acquisitions %d: want one of each", len(e.eng.added), acquisitionRows(t, e))
	}
	if got := selectedOf(t, e, ih); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("selected files %v, want exactly the episodes asked for: %v", got, want)
	}
	stored(t, e, ih, name)
	wantSeasons(t, e.rest(t, RestExtras{}), map[int]string{
		1: "10/6/4 downloading []",
		2: "8/5/3 downloading []",
		3: "4/0/0 none [1 2 3 4]",
	})
}

// A new episode of a followed series («Следить», a request of its own,
// searched in the background) that a pack answers downloads that
// episode's files (its video and subtitles, not the .nfo nor the other
// episodes'); the next episode joins the same download, and a repeat adds
// nothing.
func TestNewEpisodeRequestsTakeOnlyTheirFilesOfAPack(t *testing.T) {
	e, _ := restEnv(t, eps(1, rng(1, 7)...))
	const name = "Show S01 1080p"
	rels := []string{"Show.nfo"}
	byEp := map[int][]int{}
	for i := 1; i <= 10; i++ {
		byEp[i] = []int{len(rels), len(rels) + 1}
		rels = append(rels, fmt.Sprintf("Show.S01E%02d.mkv", i), fmt.Sprintf("Show.S01E%02d.ru.srt", i))
	}
	var paths []string
	for _, r := range rels {
		paths = append(paths, name+"/"+r)
	}
	mf := planRelease(t, e, "https://t/s1", name, rels...)
	ih := metafileIH(t, mf)
	e.eng.nextIH = ih
	e.eng.nextFiles = torrentFiles(t, filepath.Join(e.root, "torrents/series"), paths...)
	e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relx(name, "https://t/s1", 1, 60)}}

	ask := func(episode int) string {
		t.Helper()
		res, err := e.svc.Acquire(context.Background(), AcquireRequest{TMDBID: 42, Kind: KindSeries, Season: 1, Episode: episode,
			Mode: ModeDownload, UserID: 1, Background: true})
		if err != nil {
			t.Fatalf("episode %d: %v", episode, err)
		}
		return res.InfoHash
	}
	if got := ask(8); got != ih {
		t.Fatalf("started %s", got)
	}
	if got := selectedOf(t, e, ih); fmt.Sprint(got) != fmt.Sprint(byEp[8]) {
		t.Fatalf("selected %v, want episode 8's video and subtitles %v", got, byEp[8])
	}
	if got := ask(9); got != ih {
		t.Fatalf("episode 9 started %s", got)
	}
	if got, want := selectedOf(t, e, ih), append(slices.Clone(byEp[8]), byEp[9]...); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("selected %v, want episodes 8 and 9: %v", got, want)
	}
	ask(9)
	if len(e.eng.added) != 1 || fmt.Sprint(e.eng.grown) != fmt.Sprint([][]int{byEp[9]}) || acquisitionRows(t, e) != 1 {
		t.Fatalf("torrents %d, grown %v, acquisitions %d", len(e.eng.added), e.eng.grown, acquisitionRows(t, e))
	}
}

// An episode the pack does not have is no reason to download the pack: the
// next release answers.
func TestEpisodeRequestSkipsAPackWithoutTheEpisode(t *testing.T) {
	e, _ := restEnv(t, eps(1, rng(1, 6)...))
	const name = "Show S01 1080p"
	var rels, paths []string
	for i := 1; i <= 6; i++ {
		rels = append(rels, fmt.Sprintf("Show.S01E%02d.mkv", i))
		paths = append(paths, name+"/"+rels[i-1])
	}
	planRelease(t, e, "https://t/s1", name, rels...)
	one := planRelease(t, e, "https://t/e8", "Show S01E08 1080p", "Show.S01E08.mkv")
	e.eng.nextIH = metafileIH(t, one)
	e.eng.nextFiles = torrentFiles(t, filepath.Join(e.root, "torrents/series"), "Show S01E08 1080p/Show.S01E08.mkv")
	e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{
		relx(name, "https://t/s1", 1, 60), relx("Show S01E08 1080p", "https://t/e8", 1, 40)}}
	res, err := e.svc.Acquire(context.Background(), AcquireRequest{TMDBID: 42, Kind: KindSeries, Season: 1, Episode: 8,
		Mode: ModeDownload, UserID: 1, Background: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(e.eng.added) != 1 || !bytes.Equal(e.eng.addedData[0], one) || e.eng.added[0].Files != nil {
		t.Fatalf("started %s, torrents %d: want the release of episode 8, whole", res.InfoHash, len(e.eng.added))
	}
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

// An episode asked for that a single season's pack (a magnet) answers: the
// pack's file list is read first and only the episode's files are selected;
// a magnet of one episode is added as before, without a read.
func TestEpisodeRequestReadsAPackMagnet(t *testing.T) {
	ctx := context.Background()
	e, _ := restEnv(t, eps(1, rng(1, 6)...))
	const name = "Show S01 1080p"
	var rels []string
	for i := 1; i <= 10; i++ {
		rels = append(rels, fmt.Sprintf("Show.S01E%02d.mkv", i))
	}
	mf := testMetafile(t, name, rels...)
	ih := metafileIH(t, mf)
	e.eng.nextIH = ih
	e.eng.nextFiles = torrentFiles(t, filepath.Join(e.root, "torrents/series"), prefixed(name, rels)...)
	e.eng.fetchInfo = func(context.Context, string) ([]byte, error) { return mf, nil }
	e.idx.dl = &cardigann.DownloadResult{Magnet: "magnet:?xt=urn:btih:" + ih}
	e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relx(name, "https://t/s1", 1, 50)}}
	req := AcquireRequest{TMDBID: 42, Kind: KindSeries, Season: 1, Episode: 8, Mode: ModeDownload, UserID: 1, Background: true}
	if _, err := e.svc.Acquire(ctx, req); err != nil {
		t.Fatal(err)
	}
	if e.eng.fetches != 1 || len(e.eng.added) != 1 || fmt.Sprint(e.eng.added[0].Files) != "[7]" || string(e.eng.addedData[0]) != string(mf) {
		t.Fatalf("fetches %d, added %+v: want the file list read and episode 8's file", e.eng.fetches, e.eng.added)
	}

	e2, _ := restEnv(t, eps(1, rng(1, 6)...))
	e2.idx.dl = &cardigann.DownloadResult{Magnet: "magnet:?xt=urn:btih:" + ih}
	e2.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relx("Show S01E08 1080p", "https://t/e8", 1, 50)}}
	if _, err := e2.svc.Acquire(ctx, req); err != nil {
		t.Fatal(err)
	}
	if e2.eng.fetches != 0 || len(e2.eng.added) != 1 || e2.eng.added[0].Files != nil {
		t.Fatalf("one episode: fetches %d added %+v", e2.eng.fetches, e2.eng.added)
	}
}

// prefixed is paths under a torrent's folder.
func prefixed(dir string, rels []string) []string {
	out := make([]string, len(rels))
	for i, r := range rels {
		out[i] = dir + "/" + r
	}
	return out
}

// A pack downloading a whole season that an episode of another season joins
// gets that episode's file only; the season is recorded as asked for (as
// the pinned releases' new episodes do), so that organize places it.
func TestEpisodeJoinsAPackDownloadingAWholeSeason(t *testing.T) {
	ctx := context.Background()
	e, _ := restEnv(t, eps(2, rng(1, 2)...))
	const name = "Show S1-S2 1080p"
	var rels []string
	for _, c := range []struct{ season, n int }{{1, 4}, {2, 4}} {
		for i := 1; i <= c.n; i++ {
			rels = append(rels, fmt.Sprintf("Season %d/Show.S%02dE%02d.mkv", c.season, c.season, i))
		}
	}
	mf := planRelease(t, e, "https://t/pack", name, rels...)
	ih := metafileIH(t, mf)
	e.eng.nextIH = ih
	e.eng.nextFiles = torrentFiles(t, filepath.Join(e.root, "torrents/series"), prefixed(name, rels)...)
	e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relx(name, "https://t/pack", 1, 60)}}
	for _, episode := range []int{0, 3, 4} {
		season := 1
		if episode > 0 {
			season = 2
		}
		if _, err := e.svc.Acquire(ctx, AcquireRequest{TMDBID: 42, Kind: KindSeries, Season: season, Episode: episode,
			Mode: ModeDownload, UserID: 1, Background: true}); err != nil {
			t.Fatalf("S%dE%d: %v", season, episode, err)
		}
	}
	if got := selectedOf(t, e, ih); fmt.Sprint(got) != "[0 1 2 3 6 7]" {
		t.Fatalf("selected %v, want season 1 and episodes 3, 4 of season 2: [0 1 2 3 6 7]", got)
	}
	a, err := e.svc.acquisition(ctx, ih)
	if err != nil || fmt.Sprint(a.Meta.Seasons) != "[1 2]" || len(e.eng.added) != 1 {
		t.Fatalf("acquisition %+v %v, torrents %d", a.Meta, err, len(e.eng.added))
	}
}

// severalSeasonsPack is one pack of seasons 1-3 (10, 8 and 4 episodes) and
// the library holding 1-6 of season 1 and 1-5 of season 2; it answers
// every request. ih: its infohash; name: the torrent's.
func severalSeasonsPack(t *testing.T) (e *env, ih string, name string) {
	t.Helper()
	e, _ = restEnv(t, merge(eps(1, rng(1, 6)...), eps(2, rng(1, 5)...)))
	name = "Show S1-S3 1080p"
	var rels []string
	for _, c := range []struct{ season, n int }{{1, 10}, {2, 8}, {3, 4}} {
		for i := 1; i <= c.n; i++ {
			rels = append(rels, fmt.Sprintf("Season %d/Show.S%02dE%02d.mkv", c.season, c.season, i))
		}
	}
	mf := planRelease(t, e, "https://t/pack", name, rels...)
	ih = metafileIH(t, mf)
	e.eng.nextIH = ih
	e.eng.nextFiles = torrentFiles(t, filepath.Join(e.root, "torrents/series"), prefixed(name, rels)...)
	e.idx.resp = indexer.SearchResponse{Releases: []indexer.ScoredRelease{relx(name, "https://t/pack", 1, 60)}}
	return e, ih, name
}

// placeNames is the base names of the files organize would place of ih now.
func placeNames(t *testing.T, e *env, ih string) (names []string, seasons []int) {
	t.Helper()
	a, err := e.svc.acquisition(context.Background(), ih)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := e.eng.Get(ih)
	var sel []torrent.FileInfo
	for _, f := range h.Files() {
		if f.Selected {
			sel = append(sel, f)
		}
	}
	if len(a.Meta.Seasons) > 0 {
		sel, seasons = packToPlace(sel, a.Meta)
	}
	for _, f := range sel {
		names = append(names, path.Base(f.Path))
	}
	return names, seasons
}

// The rest of seasons 1 and 2 one episode at a time, then season 3 whole, all answered by one pack of seasons 1-3.
// Season 2's episodes, joined before any season was recorded, are a season
// of the pack all the same: organize places them, the state counts them
// downloading, and season 1's cancel leaves seasons 2 and 3.
func TestRestEpisodesOfTwoSeasonsThenASeasonOfOnePack(t *testing.T) {
	ctx := context.Background()
	e, ih, name := severalSeasonsPack(t)
	plan := planOf(t, e, false, 1, 2)
	if got, want := steps(plan), "[{1 [7 8 9 10]} {2 [6 7 8]}]"; got != want {
		t.Fatalf("plan %s want %s", got, want)
	}
	// season 3 whole (a pack step, or a release picked for it)
	plan.Queue = append(plan.Queue, RestStep{Season: 3})
	for _, s := range plan.Queue {
		for _, got := range acquireStep(t, e, s) {
			if got != ih {
				t.Fatalf("a request started another torrent: %s, want %s", got, ih)
			}
		}
	}
	a, err := e.svc.acquisition(ctx, ih)
	if err != nil || fmt.Sprint(a.Meta.Seasons) != "[1 2 3]" {
		t.Fatalf("acquisition %+v %v: want seasons [1 2 3]", a.Meta, err)
	}
	names, seasons := placeNames(t, e, ih)
	if fmt.Sprint(seasons) != "[1 2 3]" || !slices.Contains(names, "Show.S02E06.mkv") || !slices.Contains(names, "Show.S02E08.mkv") || len(names) != 11 {
		t.Fatalf("organize places seasons %v: %v", seasons, names)
	}
	stored(t, e, ih, name)
	wantSeasons(t, e.rest(t, RestExtras{}), map[int]string{
		1: "10/6/4 downloading []",
		2: "8/5/3 downloading []",
		3: "4/0/4 downloading []",
	})
	if n, err := e.svc.CancelTitle(ctx, KindSeries, 42, 1, ""); err != nil || n != 1 || e.eng.removed[ih] {
		t.Fatalf("cancel of season 1: %d %v, removed %v", n, err, e.eng.removed)
	}
	if a, _ := e.svc.acquisition(ctx, ih); fmt.Sprint(a.Meta.Seasons) != "[2 3]" {
		t.Fatalf("after season 1's cancel: %+v", a.Meta)
	}
	names, _ = placeNames(t, e, ih)
	if len(names) != 7 || !slices.Contains(names, "Show.S02E06.mkv") || slices.Contains(names, "Show.S01E07.mkv") {
		t.Fatalf("after season 1's cancel organize places %v", names)
	}
}

// Before any season joins, a download of episodes of two seasons of one
// pack covers both: each season's progress is its own files', and the
// cancel of one season keeps the other's episodes.
func TestEpisodesOfTwoSeasonsOfOnePackAreTwoSeasons(t *testing.T) {
	ctx := context.Background()
	e, ih, name := severalSeasonsPack(t)
	plan := planOf(t, e, false, 1, 2)
	for _, s := range plan.Queue {
		acquireStep(t, e, s)
	}
	a, err := e.svc.acquisition(ctx, ih)
	if err != nil || len(a.Meta.Seasons) != 0 || !a.coversSeason(1) || !a.coversSeason(2) || a.coversSeason(3) {
		t.Fatalf("acquisition %+v %v: want episodes of seasons 1 and 2, no whole season", a.Meta, err)
	}
	stored(t, e, ih, name)
	// each file is "data:Show S1-S3 1080p/Season N/Show.SxxEyy.mkv": 46 bytes
	for season, files := range map[int]int64{1: 4, 2: 3} {
		p, ok := e.svc.TitleProgress(ctx, KindSeries, 42, season)
		if !ok || p.Size != files*46 {
			t.Fatalf("season %d: progress %+v %v, want the size of its %d files", season, p, ok, files)
		}
	}
	if n, err := e.svc.CancelTitle(ctx, KindSeries, 42, 1, ""); err != nil || n != 1 || e.eng.removed[ih] {
		t.Fatalf("cancel of season 1: %d %v, removed %v", n, err, e.eng.removed)
	}
	names, _ := placeNames(t, e, ih)
	if fmt.Sprint(names) != "[Show.S02E06.mkv Show.S02E07.mkv Show.S02E08.mkv]" {
		t.Fatalf("after season 1's cancel the download holds %v", names)
	}
	if a, _ := e.svc.acquisition(ctx, ih); a.Season != 2 || a.Episode != 0 || a.coversSeason(1) {
		t.Fatalf("after season 1's cancel: season %d %+v", a.Season, a.Meta)
	}
	wantSeasons(t, e.rest(t, RestExtras{}), map[int]string{
		1: "10/6/0 partial [7 8 9 10]",
		2: "8/5/3 downloading []",
		3: "4/0/0 none [1 2 3 4]",
	})
}

// A row written before EpisodeSeasons (episodes of two seasons, none
// recorded): a season joining reads the seasons of the selected files.
func TestSeasonJoinsEpisodesOfTwoSeasonsOfAnOlderRow(t *testing.T) {
	ctx := context.Background()
	e, ih, _ := severalSeasonsPack(t)
	for _, s := range planOf(t, e, false, 1, 2).Queue {
		acquireStep(t, e, s)
	}
	execAll(t, e, `UPDATE acquisitions SET meta_json=json_remove(meta_json, '$.episodeSeasons')`)
	acquireStep(t, e, RestStep{Season: 3})
	if a, err := e.svc.acquisition(ctx, ih); err != nil || fmt.Sprint(a.Meta.Seasons) != "[1 2 3]" || a.Meta.EpisodeSeasons != nil {
		t.Fatalf("acquisition %+v %v: want seasons [1 2 3]", a.Meta, err)
	}
}
