package acquire

import "context"

// What the ways.offers hook reads of a title and of what the server has.
// Neither changes anything.

// TitleFacts are a film's or a series' running time in minutes (a series':
// of an episode; 0 unknown) and its original language ("" unknown).
func (s *Service) TitleFacts(ctx context.Context, kind string, tmdbID int) (runtime int, origLang string, err error) {
	d, err := s.title(ctx, kind, tmdbID)
	if err != nil {
		return 0, "", err
	}
	return d.Runtime, d.OriginalLanguage, nil
}

// Ready reports whether torrent ih has the file of {season, episode} (a
// film: neither) on the server in full, so it plays at once.
func (s *Service) Ready(ih string, season, episode int) bool {
	h, ok := s.o.Engine.Get(ih)
	if !ok {
		return false
	}
	files := h.Files()
	idx := PickFile(files, season, episode, nil)
	for _, f := range files {
		if f.Index == idx {
			return f.Progress >= 1
		}
	}
	return false
}
