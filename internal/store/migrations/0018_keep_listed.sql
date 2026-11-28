-- keep_listed: «Не отпускать» — the admin keeps this torrent in the list
-- after it finishes, whatever «Отпускать торренты после загрузки» says.
ALTER TABLE torrents ADD COLUMN keep_listed INTEGER NOT NULL DEFAULT 0;

-- pending_unbinds: released torrents whose ref the core could not be asked to
-- drop yet (acquire.Service.ReleaseSweep retries them, unless a torrent with
-- that infohash is listed again by then).
CREATE TABLE pending_unbinds (
  infohash   TEXT PRIMARY KEY,
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);
