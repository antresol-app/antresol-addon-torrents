## Let go of downloads for the media optimizer

- The addon answers the core's new `files.release` hook (core 0.8.51 and later): when the media optimizer is asked to let go of library files a finished download keeps, the addon releases those downloads as «Release now» does — the files stay in the library, the download leaves the list and goes into history — and the optimizer can then compress them.
- A download the release rules keep (a series still airing, a followed title, extra files) is refused with the reason in the profile's language.
