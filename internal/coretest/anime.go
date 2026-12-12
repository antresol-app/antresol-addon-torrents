package coretest

import "github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/animeseason"

// AnimeTMDBID is the TMDB id of AnimeMap's title.
const AnimeTMDBID = 220542

// AnimeMap is an anime TMDB lists in one season of 59 episodes while its
// releases count three seasons: season 1 is TMDB episodes 1–24, season 2
// 25–48, season 3 49–59.
func AnimeMap() *animeseason.Map {
	span := func(from, to int) [][2]int {
		var out [][2]int
		for e := from; e <= to; e++ {
			out = append(out, [2]int{1, e})
		}
		return out
	}
	return &animeseason.Map{TMDBID: AnimeTMDBID, Listed: map[int]int{0: 2, 1: 59}, Seasons: []animeseason.Season{
		{Number: 1, Name: "Season 1", Episodes: span(1, 24)},
		{Number: 2, Name: "Season 2", Episodes: span(25, 48)},
		{Number: 3, Name: "Season 3", Episodes: span(49, 59)},
	}}
}

// AnimeSeasons is a source of AnimeMap for AnimeTMDBID.
func AnimeSeasons() animeseason.Static {
	return animeseason.Static{AnimeTMDBID: AnimeMap()}
}
