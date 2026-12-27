package acquire

import (
	"context"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

// The next episode is taken from a torrent only by a file that names it.
func TestEpisodeFile(t *testing.T) {
	e := newEnv(t)
	const ih = "cccccccccccccccccccccccccccccccccccccccc"
	h := e.eng.put(torrent.Status{InfoHash: ih, Mode: ModeStream})
	for i, path := range []string{"House/House.S01E01.mkv", "House/House.S01E02.mkv", "House/House.S01E03.mkv", "House/House.S02E01.mkv"} {
		h.files = append(h.files, torrent.FileInfo{Index: i, Path: path, Size: 10})
	}
	h.selection = []int{0, 1, 3} // E03 is left out of the download
	for _, c := range []struct {
		season, episode, idx int
		ok                   bool
	}{{1, 2, 1, true}, {2, 1, 3, true}, {1, 3, 0, false}, {1, 4, 0, false}} {
		if idx, ok := e.svc.EpisodeFile(context.Background(), ih, 1408, 1, c.season, c.episode); idx != c.idx || ok != c.ok {
			t.Errorf("S%dE%d: %d %v", c.season, c.episode, idx, ok)
		}
	}
	// a torrent of one episode is not the next one
	one := e.eng.put(torrent.Status{InfoHash: "one", Mode: ModeStream})
	one.files = []torrent.FileInfo{{Path: "House.S01E01.mkv", Size: 10}}
	if _, ok := e.svc.EpisodeFile(context.Background(), "one", 1408, 1, 1, 2); ok {
		t.Error("its only video taken for the next episode")
	}
}
