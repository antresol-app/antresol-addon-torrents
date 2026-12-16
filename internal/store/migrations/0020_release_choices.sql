-- release_choices: the release a film or a series is watched from
-- («Смотреть сейчас»), chosen by hand. user_uid '' is the household's
-- default (the last release any adult profile chose for the title); any
-- other row is that profile's own choice, which wins for that profile
-- only. link and source_id start the release again (a magnet of infohash
-- for an own .torrent file); episodes_json is the [season, episode] pairs
-- the release holds, so a choice is only used for an episode it has (a
-- film: []). Watching history stays per profile elsewhere.
CREATE TABLE release_choices (
  kind          TEXT NOT NULL,
  tmdb_id       INTEGER NOT NULL,
  user_uid      TEXT NOT NULL DEFAULT '',
  link          TEXT NOT NULL,
  source_id     INTEGER NOT NULL DEFAULT 0,
  infohash      TEXT NOT NULL DEFAULT '',
  release_title TEXT NOT NULL DEFAULT '',
  episodes_json TEXT NOT NULL DEFAULT '[]',
  chosen_at     TEXT NOT NULL,
  PRIMARY KEY (kind, tmdb_id, user_uid)
);
