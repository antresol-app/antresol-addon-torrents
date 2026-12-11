package organize

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/release"
	"github.com/antresol-app/antresol-addon-torrents/internal/dashep"
)

// FileSeason is the season of a release's file p ("/"-separated): the code
// in its name (S03E01, S03), else the nearest folder naming exactly one
// season («Season 3», «Suits.S03.1080p»); 0 when none does, or the nearest
// folder naming seasons names several («S01-S03»).
func FileSeason(p string) int {
	if s := release.Parse(path.Base(p)).Season; s > 0 {
		return s
	}
	if s, _, _ := dashep.SeasonEpisodes(p); s > 0 {
		return s // «Show 3rd Season - 05.mkv»
	}
	return FolderSeason(p)
}

// FolderSeason is the season the nearest folder of p naming seasons names
// («Season 3», «Сезон 3», «S03», «3 сезон», «Suits.S03.1080p»); 0 when no
// folder names one, or the nearest names several («S01-S03»).
func FolderSeason(p string) int {
	for d := path.Dir(p); d != "." && d != "/" && d != ""; d = path.Dir(d) {
		if lo, hi := FolderSeasons(path.Base(d)); lo > 0 {
			if lo == hi {
				return lo
			}
			return 0
		}
	}
	return 0
}

// reSeasonFolder: a folder named for its season alone («Season 3», «Сезон 3»).
var reSeasonFolder = regexp.MustCompile(`(?i)^(?:season|сезон)[\s._-]*(\d{1,2})$`)

// FolderSeasons are the seasons a folder name names (0, 0: none): lo < hi
// for a range or several.
func FolderSeasons(name string) (lo, hi int) {
	if m := reSeasonFolder.FindStringSubmatch(strings.TrimSpace(name)); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n, n
	}
	if fi := release.Parse(name); fi.Episode > 0 && !fi.IsSeasonPack {
		return 0, 0 // an episode's folder
	}
	if lo, hi = release.SeasonRange(name); lo > 0 {
		return lo, hi
	}
	if n, first, last := dashep.SeasonEpisodes(name); n > 0 && (first == 0 || last > first) {
		return n, n // «[Group] Show 3rd Season [1080p]», «Show S3 [01-11]»
	}
	return 0, 0
}
