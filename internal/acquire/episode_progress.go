package acquire

import (
	"cmp"
	"context"
	"slices"

	"github.com/antresol-app/antresol-addon-torrents/internal/organize"
	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

// EpisodeProgress is how far the download of one episode is, what its row
// of the episode guide says: numbers only, as TitleProgress.
type EpisodeProgress struct {
	Season  int    `json:"season"`
	Episode int    `json:"episode"`
	Status  string `json:"status"` // "active" | "paused"
	Done    int64  `json:"done"`
	Size    int64  `json:"size"`
}

// EpisodesProgress are the episodes of series tmdbID that download now, in
// order: the videos of its unfinished downloads that are not in the library
// yet (one that is downloaded stays, whole, until it is placed). An episode
// of several downloads shows the one that is furthest, a running one before
// a paused one.
func (s *Service) EpisodesProgress(ctx context.Context, tmdbID int) []EpisodeProgress {
	out := []EpisodeProgress{}
	acqs, err := s.acquisitions(ctx)
	if err != nil {
		s.log.Warn("load acquisitions", "err", err)
		return out
	}
	best := map[[2]int]EpisodeProgress{}
	for _, st := range s.o.Engine.List() {
		a, ok := acqs[st.InfoHash]
		if !ok || a.Kind != KindSeries || a.TMDBID != tmdbID || a.OrganizedAt.Valid || st.Mode != ModeDownload {
			continue
		}
		status := "active"
		switch st.Status {
		case torrent.StatusQueued, torrent.StatusDownloading, torrent.StatusWaitingSpace:
		case torrent.StatusPaused:
			status = "paused"
		default:
			continue
		}
		for k, p := range s.episodesOf(ctx, a) {
			p.Status = status
			if b, ok := best[k]; !ok || further(p, b) {
				best[k] = p
			}
		}
	}
	for _, p := range best {
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b EpisodeProgress) int {
		return cmp.Or(cmp.Compare(a.Season, b.Season), cmp.Compare(a.Episode, b.Episode))
	})
	return out
}

func further(a, b EpisodeProgress) bool {
	if a.Status != b.Status {
		return a.Status == "active"
	}
	return float64(a.Done)*float64(b.Size) > float64(b.Done)*float64(a.Size)
}

// episodesOf are the episodes of download a's videos that are not placed
// yet, numbered as organize places them.
func (s *Service) episodesOf(ctx context.Context, a acquisition) map[[2]int]EpisodeProgress {
	files := s.placeable(a)
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	episodes := organize.FileEpisodes(paths, a.Season, a.Episode, s.animeMap(ctx, a.Kind, a.TMDBID))
	out := map[[2]int]EpisodeProgress{}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range files {
		if s.readyPlaced[a.InfoHash][f.FullPath] {
			continue
		}
		for _, k := range episodes[f.Path] {
			p := out[k]
			p.Season, p.Episode = k[0], k[1]
			p.Size += f.Size
			p.Done += int64(f.Progress * float64(f.Size))
			out[k] = p
		}
	}
	return out
}
