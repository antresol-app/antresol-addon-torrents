package dashep

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Anime releases name a season of their own count, which may not be the
// TMDB season: «[Group] Show S3 - 05 [1080p]», «Show 3rd Season - 05»,
// «Show Season 3 (01-11)», «Show S3 [01-11]». SeasonEpisodes reads those
// names; animeseason turns their numbers into the TMDB ones.

// reSeasonMark: the season a name says in the anime way, «S3» (before a
// spaced dash or a bracketed range), «3rd Season», «Season 3».
var reSeasonMark = regexp.MustCompile(`(?i)(?:(?:^|[\s\[(._])S(\d{1,2})(?:\s+-\s|\s*[\[(]\d)|(?:^|[\s\[(._-])(\d{1,2})(?:st|nd|rd|th)[\s._]+season(?:$|[\s\])._-])|(?:^|[\s\[(._-])season[\s._]*(\d{1,2})(?:$|[\s\])._-]))`)

// reAfterSeason: the episodes after the season mark, « - 05», « - 01-11»,
// «(01-11)», «[01-11]», «(05)».
var reAfterSeason = regexp.MustCompile(`^[\s._\])]*(?:-\s+(\d{1,4})(?:v\d)?(?:\s*[-~]\s*(\d{1,4})(?:v\d)?)?(?:$|[\s\[(.])|[\[(](\d{1,4})(?:\s*[-~]\s*(\d{1,4}))?[\])])`)

// SeasonEpisodes are the season and episodes an anime-style name says:
// «S3 - 05» is season 3, episode 5; «Show 3rd Season - 01-11» and «Show
// Season 3 (01-11)» season 3, episodes 1–11; «Show 2nd Season [1080p]»
// season 2 with no episode (0, 0: the whole season). Season 0: the name
// says no season this way. The extension and the folders are ignored.
func SeasonEpisodes(name string) (season, first, last int) {
	base := path.Base(strings.ReplaceAll(name, `\`, "/"))
	if ext := path.Ext(base); len(ext) >= 3 && len(ext) <= 5 && !strings.ContainsAny(ext, " ]") {
		base = strings.TrimSuffix(base, ext)
	}
	loc := reSeasonMark.FindStringSubmatchIndex(base)
	if loc == nil {
		return 0, 0, 0
	}
	for g := 1; g <= 3; g++ {
		if loc[2*g] >= 0 {
			season, _ = strconv.Atoi(base[loc[2*g]:loc[2*g+1]])
			break
		}
	}
	if season <= 0 {
		return 0, 0, 0
	}
	// the episodes follow the mark: «S3» ends at its number (its mark
	// reads on into « - » or «[0»), the others at the mark's end
	end := loc[1]
	if loc[2] >= 0 {
		end = loc[3]
	}
	rest := base[end:]
	m := reAfterSeason.FindStringSubmatch(rest)
	if m == nil {
		return season, 0, 0
	}
	a, b := m[1], m[2]
	if a == "" {
		a, b = m[3], m[4]
	}
	first, _ = strconv.Atoi(a)
	if first <= 0 || len(a) == 4 && first >= 1900 && first <= 2099 {
		return season, 0, 0 // «Season 2 (2024)»: a year
	}
	last = first
	if n, _ := strconv.Atoi(b); n > first && n-first < 500 {
		last = n
	}
	return season, first, last
}
