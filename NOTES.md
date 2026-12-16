## Core 0.8.55 or later

- The addon now needs core 0.8.55 or later (minCore), the first release that carries the anime season mapping the addon takes from the core.

## The release a title plays from

- A release chosen by hand in «Смотреть сейчас» is remembered for the title: it is that profile's own choice and the household's default. The apps' next episode and a quick «Смотреть сейчас» play it while it holds the episode: a profile's own choice first, then the household's pinned release, then the default; the list of releases marks it and puts it first. A remembered release that no longer starts falls back to the server's pick. Downloads do not change it.
- A Dolby Vision only release is not the household's default for the other profiles: on a screen without Dolby Vision the server refuses it, so they get the server's pick.

## Dolby Vision only releases

- A release named with Dolby Vision and no HDR10 or HLG (profile 5) has the badge «Только Dolby Vision» and ranks a little lower, so an HDR10 or SDR copy of the same quality comes first. Without a Dolby Vision decoder its picture comes out green and purple, and the server 0.8.64 refuses to play it there.

## Season packs

- An episode watched from a season pack is the one its file names, not the episode the pack was first started for, so watching progress and the next episode follow the right one.
