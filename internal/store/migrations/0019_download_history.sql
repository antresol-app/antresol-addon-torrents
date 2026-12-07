-- download_history: «История» of «Загрузки» — the downloads that left the
-- list (released after download, removed by the admin, a direct download
-- that is no longer listed) with their files in the library. Only a
-- download that was put into the library gets a row; the list hides a row
-- whose infohash is listed again. infohash is the torrent's (or the direct
-- download's id); the columns are the acquisition's and the torrent's at
-- the time it left: what it was (kind … meta_json, poster), how big
-- (size: the selected bytes; files: the library files it became,
-- paths_json), the library item to open (item_id, NULL = by tmdb_id or
-- none), who added it, when it was added, finished, put into the library
-- and left (ended_at), and why it left (end_reason: released | removed |
-- direct). At most the newest 1000 rows are kept (acquire.historyCap).
CREATE TABLE download_history (
  infohash     TEXT PRIMARY KEY,
  kind         TEXT NOT NULL,
  tmdb_id      INTEGER NOT NULL DEFAULT 0,
  ext_id       TEXT NOT NULL DEFAULT '',
  title        TEXT NOT NULL DEFAULT '',
  year         INTEGER NOT NULL DEFAULT 0,
  season       INTEGER NOT NULL DEFAULT 0,
  episode      INTEGER NOT NULL DEFAULT 0,
  meta_json    TEXT NOT NULL DEFAULT '{}',
  poster       TEXT NOT NULL DEFAULT '',
  name         TEXT NOT NULL DEFAULT '',
  size         INTEGER NOT NULL DEFAULT 0,
  files        INTEGER NOT NULL DEFAULT 0,
  paths_json   TEXT NOT NULL DEFAULT '[]',
  item_id      INTEGER NULL,
  added_by     INTEGER NULL,
  added_by_uid TEXT NOT NULL DEFAULT '',
  added_at     TEXT NOT NULL DEFAULT '',
  completed_at TEXT NOT NULL DEFAULT '',
  organized_at TEXT NOT NULL DEFAULT '',
  ended_at     TEXT NOT NULL,
  end_reason   TEXT NOT NULL
);
CREATE INDEX download_history_ended ON download_history (ended_at);
