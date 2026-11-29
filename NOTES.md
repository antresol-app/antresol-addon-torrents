## Release after download

- New option «Release torrents after download» in the download settings. When on, a finished torrent whose files are already in the library leaves the torrent list and the torrent's own copies of the files are removed. The library's files stay and are no longer tied to a download, so the core's media optimizer can compress them.
- Off by default. A released torrent cannot get new episodes or be re-verified; the setting says so before it is turned on. Torrents of series that are still coming out, followed titles and torrents marked «Do not release» stay.
- Books and comics count as media, like video and audio.
- Nothing inside any library folder is ever deleted.
- Pending unbinds survive a restart.
- Requires core 0.8.38 or newer.

## Release

- The release assets are now built by GitHub Actions from the tag.
