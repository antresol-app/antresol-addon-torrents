package acquire

import (
	"context"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/events"
	"github.com/antresol-app/antresol-addon-torrents/internal/organize"
	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

// placeReady puts the episodes a series' torrent has downloaded into the
// library while the rest still downloads: a pack of eight seasons takes
// days, and its first season is there on the first one. The download stays
// unfinished: its completion organizes the whole of it as always (what is
// placed already stays where it is) and tells the asker.
func (s *Service) placeReady(ctx context.Context) {
	acqs, err := s.acquisitions(ctx)
	if err != nil {
		s.log.Warn("load acquisitions", "err", err)
		return
	}
	live := map[string]bool{}
	for _, st := range s.o.Engine.List() {
		a, ok := acqs[st.InfoHash]
		if !ok || a.Kind != KindSeries || a.OrganizedAt.Valid || st.Mode != ModeDownload || st.CompletedAt != nil || st.DataMissing {
			continue
		}
		live[st.InfoHash] = true
		if len(s.newlyReady(a)) > 0 {
			s.startJob(st.InfoHash, func() { s.organizeReady(s.root, st.InfoHash) })
		}
	}
	s.mu.Lock()
	for ih := range s.readyPlaced {
		if !live[ih] {
			delete(s.readyPlaced, ih)
		}
	}
	s.mu.Unlock()
}

// placeable are the selected files of download a that are to be placed.
func (s *Service) placeable(a acquisition) []torrent.FileInfo {
	h, ok := s.o.Engine.Get(a.InfoHash)
	if !ok {
		return nil
	}
	var files []torrent.FileInfo
	for _, f := range h.Files() {
		if f.Selected {
			files = append(files, f)
		}
	}
	if len(a.Meta.Seasons) > 0 {
		files, _ = packToPlace(files, a.Meta)
	}
	return files
}

// newlyReady are the videos of download a that are downloaded and not
// placed yet.
func (s *Service) newlyReady(a acquisition) []torrent.FileInfo {
	files := s.placeable(a)
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []torrent.FileInfo
	for _, f := range files {
		if f.Progress >= 1 && organize.IsVideo(f.Path) && !s.readyPlaced[a.InfoHash][f.FullPath] {
			out = append(out, f)
		}
	}
	return out
}

func (s *Service) organizeReady(ctx context.Context, ih string) {
	a, err := s.acquisition(ctx, ih)
	if err != nil || a.OrganizedAt.Valid {
		return
	}
	videos := s.newlyReady(a)
	if len(videos) == 0 {
		return
	}
	files := s.placeable(a)
	job := s.organizeJob(ctx, a, files)
	job.Ready = make(map[string]bool, len(files))
	for _, f := range files {
		if f.Progress >= 1 && !organize.IsVideo(f.Path) {
			job.Ready[f.FullPath] = true // subtitles and audio of the new videos
		}
	}
	for _, f := range videos {
		job.Ready[f.FullPath] = true
	}
	paths, err := organize.Organize(ctx, job)
	if err == nil && len(paths) > 0 && s.o.Library != nil {
		err = s.importPlaced(ctx, ih, a.Kind, paths)
	}
	if ctx.Err() != nil {
		return
	}
	// a failure is not retried at once: the whole torrent's organize does
	// that, and shows the error
	s.mu.Lock()
	if s.readyPlaced == nil {
		s.readyPlaced = map[string]map[string]bool{}
	}
	if s.readyPlaced[ih] == nil {
		s.readyPlaced[ih] = map[string]bool{}
	}
	for _, f := range videos {
		s.readyPlaced[ih][f.FullPath] = true
	}
	s.mu.Unlock()
	if err != nil {
		s.log.Warn("place the ready episodes", "infohash", ih, "err", err)
		return
	}
	if len(paths) == 0 {
		return // the library has them from elsewhere
	}
	if a.AddedByUID != "" && s.o.Library != nil {
		if owner := s.ProfileID(ctx, a.AddedByUID); owner != 0 {
			if cerr := s.o.Library.ClaimRef(ctx, ih, owner); cerr != nil {
				s.log.Warn("record the title's owner", "infohash", ih, "err", cerr)
			}
		}
	}
	s.log.Info("placed the ready episodes of a running download", "infohash", ih, "files", len(paths))
	if s.o.Changed != nil {
		s.o.Changed()
	}
	s.publish(events.LibraryUpdated, map[string]any{"infoHash": ih, "kind": a.Kind, "tmdbId": a.TMDBID, "extId": a.ExtID, "title": a.Title})
}
