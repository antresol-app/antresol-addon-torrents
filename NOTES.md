## Watching is not downloading

- A film that is only watched online is no longer listed as a download: the downloads page shows it under «Watching now», and it is left out of «Downloading: N» and the header count.
- On a core that draws progress (0.8.47 and later) the header download badge shows the downloads' overall progress as a ring around its arrow.

## Download history

- The downloads page has a new last section, «History»: the downloads that left the list with their files in the library — released after download, removed from the list (with the torrent's own files or without), or a direct download no longer listed. Each row shows the title, why and when it left, the season, the size, how many files and who added it (a phone keeps it to one line).
- «Open in Library» opens the title; «Remove from History» forgets one row and «Clear History…» every row. The library's files are never touched.
- Only downloads that were put into the library are kept, at most the newest 1000. A download added again shows in the list, not in history. Downloads that left before this version are not in it.

## Download the rest of a series

- The download sheet of a series now shows each season's state (downloaded, «6 of 10 episodes», none, downloading) and offers «Everything missing» or «Pick seasons». The button says exactly what will be queued («Download: 4 episodes + 1 season»).
- The rest is fetched with the quality of what the library already has. A fully aired season with more than half missing is fetched as one season pack; otherwise episode by episode. Held episodes are never downloaded again: when an episode lands in a season pack, only the missing episodes' files are selected in it, and a pack that covers several seasons records each one, so every season is placed and can be cancelled on its own.
- Trackers are spared: one search per season, at least two seconds between downloads, at most 40 per press (the sheet says when the rest needs another press). A second press while a run is going queues nothing.
- The sheet asks the server only when it opens; season data from the movie database is kept for ten minutes. If that database is unavailable, the old season picker is shown.

## Leftover copies of torrents that are gone

- With «Release torrents after download» on, the sweep also removes the leftovers of torrents that are no longer in the list: a file in the torrents folder that is a second name (a hard link) of a library file used to stop the core's media optimizer («File has hard links») for ever. Only the torrents folder's name goes; the library's file and its data stay.
- Conservative: only regular files in the addon's own torrents folder (no symlinks followed, never left), not owned by any torrent in the list (any state; judged by device and inode, not by path), with another name that is found inside a library folder outside the torrents folder (checked again right before the removal), not changed for a day (ctime and mtime). A file with no other name is never touched. Folders left empty are removed, never the torrents folder or a download folder.
- The addon keeps no record of the names its removed torrents had, so a top-level entry that holds another client's files (`.!qB`, `.parts`, `.torrent`, a `.qbt-import` folder) is left alone and logged.
- Looked at once an hour, the library only when there is a candidate. `releasable.orphans` / `orphanBytes` is what the last pass found and left (nothing before the first pass; the settings page walks nothing).

## All seasons from the apps

- «Download» in the native apps now offers «All Seasons» in the season step of a series with more than one season (the web page had it already). After the quality, the step lists packs of several seasons to pick by hand, and «Best release of each season» as the first row.
- «Best release of each season» looks for each season in turn, in the background, so the answer comes at once and the seasons appear in «Downloads» as they are found. A complete-series pack the first pick takes is joined by the seasons after it.
- Seasons the library already has complete, and seasons that are downloading or paused, are left alone; the answer names them. A season with no release is skipped. A second tap while the search runs does nothing.
- The app protocol is unchanged (one more flag inside the opaque `ref`): the row is a plain step row, so the apps need no update. Requires core 0.8.38 or newer, as before.

## Release after download

- New option «Release torrents after download» in the download settings. When on, a finished torrent whose files are already in the library leaves the torrent list and the torrent's own copies of the files are removed. The library's files stay and are no longer tied to a download, so the core's media optimizer can compress them.
- Off by default. A released torrent cannot get new episodes or be re-verified; the setting says so before it is turned on. Torrents of series that are still coming out, followed titles and torrents marked «Do not release» stay.
- Books and comics count as media, like video and audio.
- Nothing inside any library folder is ever deleted.
- Pending unbinds survive a restart.
- Requires core 0.8.38 or newer.

## Release

- The release assets are now built by GitHub Actions from the tag.
