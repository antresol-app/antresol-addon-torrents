package acquire

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/extaudio"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/animeseason"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/release"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/subtitles"
	"github.com/antresol-app/antresol-addon-torrents/internal/dashep"
	"github.com/antresol-app/antresol-addon-torrents/internal/organize"
	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
)

// Which files of a release belong to which episode, and an episode
// request's file selection: an episode asked for from a release that holds
// several (a season's pack, a pack of seasons) downloads that episode's
// files, never the whole pack: the others are in the library already, or
// are asked for by a request of their own, which grows the selection
// (growSeason).

const msgNoEpisodeInRelease = "В раздаче нет %d серии %d сезона. Выберите другую раздачу"

var subtitleExts = subtitles.Codecs

// MediaFile: a file that can belong to an episode (a video, an external
// audio track or a subtitle).
func MediaFile(p string) bool {
	ext := strings.ToLower(path.Ext(p))
	_, sub := subtitleExts[ext]
	return organize.IsVideo(p) || extaudio.IsAudio(p) || sub
}

// fileEpisodes are the episodes a file's own name names: its SxxEyy code
// (a range counts each episode), an anime-style «S3 - 08» or «3rd Season
// - 08», or « - 08», the season from organize.FileSeason or defaultSeason;
// m (nil: none) turns an anime's own seasons into TMDB's episodes.
func fileEpisodes(p string, defaultSeason int, m *animeseason.Map) [][2]int {
	base := path.Base(p)
	info := release.Parse(base)
	first, last := info.Episode, info.EpisodeEnd
	season := info.Season
	if first == 0 {
		if se, f, l := dashep.SeasonEpisodes(base); se > 0 && f > 0 {
			season, first, last = se, f, l
		} else {
			// the same numbers organize places the file by
			first, last = dashep.DashEpisodes(base)
		}
	}
	if first <= 0 {
		return nil
	}
	if last < first {
		last = first
	}
	if season == 0 {
		season = organize.FileSeason(p)
	}
	if season == 0 {
		season = defaultSeason
	}
	return m.Keys(season, first, last)
}

// EpisodesOf maps each episode a release holds, {season, episode}, to its
// files' indexes (the videos and the external audio and subtitle tracks,
// each by its own name) in index order; padding and other files are left
// out.
func EpisodesOf(files []torrent.FileEntry, defaultSeason int) map[[2]int][]int {
	return AnimeEpisodesOf(files, defaultSeason, nil)
}

// AnimeEpisodesOf is EpisodesOf in TMDB's numbering of a title whose
// releases count their own seasons (m, see animeseason; nil: EpisodesOf).
func AnimeEpisodesOf(files []torrent.FileEntry, defaultSeason int, m *animeseason.Map) map[[2]int][]int {
	out := map[[2]int][]int{}
	for _, f := range files {
		if f.Padding || !MediaFile(f.Path) {
			continue
		}
		for _, k := range fileEpisodes(f.Path, defaultSeason, m) {
			out[k] = append(out[k], f.Index)
		}
	}
	for k := range out {
		slices.Sort(out[k])
		out[k] = slices.Compact(out[k])
	}
	return out
}

// episodeFiles selects the files of episode of season from a release's
// file list: nil (the whole torrent) when the files tell fewer than two
// episodes (a release of one episode, or names that tell none: as before,
// organize reads them), else the files of that episode, or ErrNoFiles when
// the release has none of it (the next release is tried).
func episodeFiles(entries []torrent.FileEntry, season, episode int, m *animeseason.Map) ([]int, error) {
	eps := AnimeEpisodesOf(entries, season, m)
	if len(eps) < 2 {
		return nil, nil
	}
	files := eps[[2]int{season, episode}]
	if len(files) == 0 {
		return nil, uerr(ErrNoFiles, fmt.Sprintf(msgNoEpisodeInRelease, episode, season))
	}
	return files, nil
}

// requestFiles selects the files a season or episode request takes from a
// release's file list: an episode request, the files of that episode
// (episodeFiles); any other, or an episode request whose release tells no
// episodes, those of the season (seasonFiles). perEpisode: the selection
// is episodes' files, not whole seasons'.
func requestFiles(entries []torrent.FileEntry, req AcquireRequest, m *animeseason.Map) (files []int, perEpisode bool, err error) {
	if req.Episode > 0 {
		if files, err = episodeFiles(entries, req.Season, req.Episode, m); files != nil || err != nil {
			return files, true, err
		}
	}
	files, err = seasonFiles(entries, req.Season, m)
	return files, false, err
}

// namesOneEpisode reports whether a release name says one episode (not a
// range, not a whole season): only then is it no pack.
func namesOneEpisode(title string) bool {
	if se, _ := dashSeasonEpisode(title); se > 0 {
		return true // «S3 - 08»
	}
	if se, f, l := dashep.SeasonEpisodes(title); se > 0 && f > 0 {
		return l <= f // «Show 3rd Season - 08»
	}
	info := release.Parse(title)
	return info.Episode > 0 && info.EpisodeEnd <= info.Episode && !info.IsSeasonPack
}

// mayBePackFor is mayBePack for a request: an episode asked for from a
// release whose name does not say one episode may be taken from a pack,
// whose files must be read to select the episode's.
func mayBePackFor(req AcquireRequest, title string) bool {
	return mayBePack(title) || req.Episode > 0 && !namesOneEpisode(title)
}
