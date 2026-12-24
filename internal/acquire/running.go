package acquire

import (
	"context"
	"fmt"
	"maps"
	"strings"
)

// One title, one automatic download. «Докачивать новые» and «Скачать всё
// недостающее» each plan what a series lacks and then work through that plan
// for minutes; started together, each plan was made before the other's
// downloads existed. So a plan is only a wish: an automatic pick looks again
// before it searches, and once more under the title's lock before it adds.

// automaticPick: a video download whose release the server chooses. A release
// chosen by hand, a replacement and the switch away from a dead release go
// ahead whatever runs.
func automaticPick(req AcquireRequest) bool {
	return req.Mode == ModeDownload && isVideoKind(req.Kind) && strings.TrimSpace(req.ReleaseLink) == "" &&
		req.TorrentFile == nil && req.Files == nil && !req.Replace && req.replaces == ""
}

// alreadyServed reports whether what an automatic pick asks for is being
// downloaded (the answer is that download), or, for a request that only fills
// gaps (OnlyMissing), is in the library by now.
func (s *Service) alreadyServed(ctx context.Context, req AcquireRequest) (AcquireResult, bool, error) {
	pending, err := s.Pending(ctx)
	if err != nil {
		return AcquireResult{}, false, fmt.Errorf("acquire: running downloads: %w", err)
	}
	ih := ""
	for _, p := range pending {
		if p.Kind == req.Kind && p.TMDBID == req.TMDBID &&
			(req.Kind == KindMovie || p.Season == 0 || p.Season == req.Season) {
			ih = p.InfoHash
			if req.Episode == 0 || p.Episode == 0 || req.Episode >= p.Episode && req.Episode <= max(p.Episode, p.EpisodeEnd) {
				break
			}
		}
	}
	running := func() (AcquireResult, bool, error) {
		res := AcquireResult{FileIndex: -1, Existing: true}
		if ih != "" {
			res = s.existingResult(ih)
		}
		res.Served = true
		return res, true, nil
	}
	if req.Kind == KindMovie {
		if ih != "" {
			return running()
		}
		return AcquireResult{}, false, nil
	}
	cover := CoverOf(pending, req.TMDBID)
	if cover.Whole || cover.Packs[req.Season] {
		return running()
	}
	have := map[[2]int]bool{}
	if req.OnlyMissing {
		got, err := s.restHave(ctx, req.TMDBID)
		if err != nil {
			return AcquireResult{}, false, err
		}
		maps.Copy(have, got)
	}
	if req.Episode > 0 {
		if k := [2]int{req.Season, req.Episode}; cover.Episodes[k] || have[k] {
			return running()
		}
		return AcquireResult{}, false, nil
	}
	held, queued := 0, 0
	for k := range cover.Episodes {
		if k[0] == req.Season {
			queued++
		}
	}
	for k := range have {
		if k[0] == req.Season && !cover.Episodes[k] {
			held++
		}
	}
	if held+queued == 0 {
		return AcquireResult{}, false, nil
	}
	// the season is served once at most half of it is left, the measure by
	// which a season is one download at all (SeasonGap.Pack): a release often
	// counts an episode less than TMDB
	page, err := s.seasonPage(ctx, req.TMDBID, req.Season)
	if err != nil {
		if ctx.Err() != nil {
			return AcquireResult{}, false, ctx.Err()
		}
		s.log.Warn("acquire: the season's length", "tmdb", req.TMDBID, "season", req.Season, "err", err)
		if queued > 1 {
			return running()
		}
		return AcquireResult{}, false, nil
	}
	if (held+queued)*2 >= len(page.Episodes) {
		return running()
	}
	return AcquireResult{}, false, nil
}
