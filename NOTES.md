## Quieter log

- The hourly look for leftover torrent copies no longer writes a line when it finds none; it logs when it finds something, and each name it removes or cannot remove is logged as before.

## Anime seasons

- An anime TMDB lists in one long season while its releases count their own seasons («S03E01-11», «[Group] Show S3 - 05», «Show 3rd Season - 05», «Show Season 3 (01-11)») is read through the title's TMDB group of seasons: such a release or pinned release covers, downloads and places the TMDB episodes it holds (season 3, episode 5 is S01E53 when the first two seasons have 24 episodes each), and the daily search of a tracked anime asks for its own latest season. Absolute numbers («- 49») work as before; series that are not anime are not changed.
- «Выбрать раздачу…» of such an anime has «Сезон аниме»: «Все сезоны» or one of its own seasons with the library's episodes it holds («Сезон 3 · серии 49–59»). A season is searched by the names its releases use («… 3rd Season», «… S3», «… Season 3» and the plain titles), each release says which of the library's episodes it holds («серии 49–59»), and a picked release goes to the library's season it holds.

## A .torrent file from the browser

- Adding a film or a series (`x/acquire`) also takes the release as a .torrent file (`"file"`, base64, up to 8 MB) in place of a link: the browser extension fetches it with the tracker page's sign-in and sends it as it is, with the file's own magnet beside it (an older addon downloads that magnet instead of searching for a release of its own); any other link beside a file is refused.
