-- keep_listed: «Не отпускать» — the admin keeps this torrent in the list
-- after it finishes, whatever «Отпускать торренты после загрузки» says.
ALTER TABLE torrents ADD COLUMN keep_listed INTEGER NOT NULL DEFAULT 0;
