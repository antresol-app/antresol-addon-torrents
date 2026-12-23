package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func open(t *testing.T, p string) *sql.DB {
	t.Helper()
	d, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func versions(t *testing.T, d *sql.DB) []int {
	t.Helper()
	rows, err := d.Query(`SELECT version FROM schema_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

// TestStore_MigratesFresh: a new torrents.db gets the twelve replayed
// migrations, the addon's own ones (0013–0021) and the family's tables; no core
// table is referenced (a follow of user 42 goes in with no users table).
func TestStore_MigratesFresh(t *testing.T) {
	d := open(t, filepath.Join(t.TempDir(), "torrents.db"))
	if got, want := versions(t, d), []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21}; !slices.Equal(got, want) {
		t.Fatalf("versions %v, want %v", got, want)
	}
	for _, tbl := range []string{"torrents", "torrent_pieces", "sources", "acquisitions", "follows", "release_attempts", "release_switch_failures", "pinned_releases"} {
		var n int
		if err := d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&n); err != nil || n != 1 {
			t.Fatalf("table %s: %d %v", tbl, n, err)
		}
	}
	for _, tbl := range []string{"users", "tracked_titles", "title_marks", "items"} {
		var n int
		d.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name=?`, tbl).Scan(&n)
		if n != 0 {
			t.Fatalf("core table %s in torrents.db", tbl)
		}
	}
	if _, err := d.Exec(`INSERT INTO follows (kind, tmdb_id, title, user_id, created_at) VALUES ('movie', 1, 'Дюна', 42, 'x')`); err != nil {
		t.Fatalf("follow of user 42: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO pinned_releases (title_id, infohash, pinned_by, pinned_at) VALUES (7, 'aa', 42, 'x')`); err != nil {
		t.Fatalf("pin of title 7: %v", err)
	}
	// 0015: the rows' profile by uid
	for _, col := range [][2]string{{"follows", "user_uid"}, {"pinned_releases", "pinned_by_uid"}, {"torrents", "added_by_uid"}, {"acquisitions", "added_by_uid"}} {
		var n int
		if err := d.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name=?`, col[0], col[1]).Scan(&n); err != nil || n != 1 {
			t.Fatalf("column %s.%s: %d %v", col[0], col[1], n, err)
		}
	}
	// 0016: where a source came from
	for _, col := range []string{"origin", "synced_at"} {
		var n int
		if err := d.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('sources') WHERE name=?`, col).Scan(&n); err != nil || n != 1 {
			t.Fatalf("column sources.%s: %d %v", col, n, err)
		}
	}
	// 0017: when a source last answered a title's scan
	if _, err := d.Exec(`INSERT INTO torrent_scan_answers (title_id, source_id, answered_at) VALUES (7, 3, 'x')`); err != nil {
		t.Fatalf("scan answer of title 7 (no core table to reference): %v", err)
	}
	if _, err := d.Exec(`INSERT INTO torrent_scan_answers (title_id, source_id, answered_at) VALUES (7, 3, 'y')`); err == nil {
		t.Fatal("one row per title and source")
	}
	// 0018: «Не отпускать» of a torrent, off for every row
	var keep int
	if err := d.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('torrents') WHERE name='keep_listed' AND "notnull"=1 AND dflt_value='0'`).Scan(&keep); err != nil || keep != 1 {
		t.Fatalf("column torrents.keep_listed (NOT NULL DEFAULT 0): %d %v", keep, err)
	}
	// 0018: released torrents whose ref is still to be unbound, one row each
	if _, err := d.Exec(`INSERT INTO pending_unbinds (infohash) VALUES ('ab')`); err != nil {
		t.Fatalf("pending unbind: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO pending_unbinds (infohash) VALUES ('ab')`); err == nil {
		t.Fatal("one pending unbind per infohash")
	}
	// 0019: the downloads that left the list with their files in the
	// library, one row each, newest first by ended_at
	if _, err := d.Exec(`INSERT INTO download_history (infohash, kind, title, ended_at, end_reason) VALUES ('ab', 'movie', 'Матрица', '2026-12-07T16:35:25Z', 'released')`); err != nil {
		t.Fatalf("history row: %v", err)
	}
	var h struct {
		tmdb, size, files int64
		paths, poster     string
	}
	if err := d.QueryRow(`SELECT tmdb_id, size, files, paths_json, poster FROM download_history WHERE infohash='ab'`).Scan(&h.tmdb, &h.size, &h.files, &h.paths, &h.poster); err != nil || h.paths != "[]" || h.tmdb != 0 || h.size != 0 || h.files != 0 || h.poster != "" {
		t.Fatalf("history defaults %+v %v", h, err)
	}
	if _, err := d.Exec(`INSERT INTO download_history (infohash, kind, title, ended_at, end_reason) VALUES ('ab', 'movie', 'Матрица', 'x', 'removed')`); err == nil {
		t.Fatal("one history row per infohash")
	}
	// 0020: the household's default release of a title ('' profile) and
	// each profile's own, one row each
	if _, err := d.Exec(`INSERT INTO release_choices (kind, tmdb_id, link, chosen_at) VALUES ('series', 86831, 'magnet:?xt=urn:btih:ab', 'x')`); err != nil {
		t.Fatalf("default choice: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO release_choices (kind, tmdb_id, user_uid, link, chosen_at) VALUES ('series', 86831, 'u1', 'magnet:?xt=urn:btih:cd', 'x')`); err != nil {
		t.Fatalf("own choice: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO release_choices (kind, tmdb_id, user_uid, link, chosen_at) VALUES ('series', 86831, '', 'magnet:?xt=urn:btih:ef', 'y')`); err == nil {
		t.Fatal("one default per title")
	}
	var eps string
	if err := d.QueryRow(`SELECT episodes_json FROM release_choices WHERE user_uid=''`).Scan(&eps); err != nil || eps != "[]" {
		t.Fatalf("episodes default %q %v", eps, err)
	}
	var fk int
	if err := d.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil || fk != 1 {
		t.Fatalf("foreign_keys %d %v", fk, err)
	}
	var mode string
	if err := d.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "wal" {
		t.Fatalf("journal_mode %q %v", mode, err)
	}
}

// TestStore_Reopen: a second open applies nothing again (the rows stay).
func TestStore_Reopen(t *testing.T) {
	p := filepath.Join(t.TempDir(), "torrents.db")
	d, err := Open(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO sources (id, definition_id, name) VALUES (1, 'kinozal', 'Kinozal'), (2, 'kinozal', 'Kinozal')`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	d = open(t, p)
	if got := versions(t, d); len(got) != 21 {
		t.Fatalf("versions %v", got)
	}
	var n int
	d.QueryRow(`SELECT COUNT(*) FROM sources`).Scan(&n)
	if n != 2 { // 0008's dedupe ran once, on the empty table
		t.Fatalf("sources %d after reopen", n)
	}
}

// TestStore_RefusesDuplicateVersion: two files of one version apply nothing.
func TestStore_RefusesDuplicateVersion(t *testing.T) {
	fsys := fstest.MapFS{
		"m/0001_a.sql": {Data: []byte(`CREATE TABLE a (x)`)},
		"m/0001_b.sql": {Data: []byte(`CREATE TABLE b (x)`)},
	}
	d, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	err = migrate(d, fsys, "m")
	if err == nil || !strings.Contains(err.Error(), "used twice") {
		t.Fatalf("err %v", err)
	}
	var n int
	d.QueryRow(`SELECT COUNT(*) FROM sqlite_master`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d objects after a refused set", n)
	}
}

// TestSourcesDedupe (0008, the core's 0040): of exact copies of a source
// the oldest stays; a source that differs in any of those is kept.
func TestSourcesDedupe(t *testing.T) {
	p := filepath.Join(t.TempDir(), "torrents.db")
	d := open(t, p)
	for _, q := range []string{
		`INSERT INTO sources (id, definition_id, name, settings_json) VALUES
		  (1, 'noname-club', 'NoNaMe Club', '{"cookie":"a=1"}'),
		  (2, 'noname-club', 'NoNaMe Club', '{"cookie":"a=1"}'),
		  (3, 'noname-club', 'NoNaMe Club', '{"cookie":"a=2"}'),
		  (4, 'noname-club', 'NoNaMe Club 2', '{"cookie":"a=1"}'),
		  (5, 'noname-clubl', 'NoNaMe Club', '{"cookie":"a=1"}'),
		  (6, 'noname-club', 'NoNaMe Club', '{"cookie":"a=1"}'),
		  (7, 'kinozal', 'Kinozal', '{}')`,
		`DELETE FROM schema_migrations WHERE version = 8`,
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	d.Close()
	d = open(t, p)
	rows, err := d.Query(`SELECT id FROM sources ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		got = append(got, id)
	}
	if want := []int{1, 3, 4, 5, 7}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("sources %v, want %v", got, want)
	}
}

// TestFollowQuality (0012, the core's 10002 without its marks): every
// follow keeps what it was and gains the household resolution (”).
func TestFollowQuality(t *testing.T) {
	p := filepath.Join(t.TempDir(), "torrents.db")
	d := open(t, p)
	for _, q := range []string{
		`INSERT INTO follows (id, kind, tmdb_id, title, user_id, active, created_at) VALUES
		  (1, 'movie', 100, 'Дюна', 1, 1, 'x'), (2, 'movie', 200, 'Брат', 2, 0, 'x'), (3, 'series', 400, 'Тьма', NULL, 1, 'x')`,
		`ALTER TABLE follows DROP COLUMN resolution`,
		`ALTER TABLE pinned_releases DROP COLUMN stale_json`,
		`DELETE FROM schema_migrations WHERE version = 12`,
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	d.Close()
	d = open(t, p)
	rows, err := d.Query(`SELECT id, active, resolution FROM follows ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var id, active int
		var res string
		if err := rows.Scan(&id, &active, &res); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%d:%d:%q", id, active, res))
	}
	if want := `[1:1:"" 2:0:"" 3:1:""]`; fmt.Sprint(got) != want {
		t.Fatalf("follows %v, want %s", got, want)
	}
}

// TestUnbindRemoved (0021): the downloads the admin removed are to be
// unbound; a released one is unbound already, one listed again keeps its ref.
func TestUnbindRemoved(t *testing.T) {
	p := filepath.Join(t.TempDir(), "torrents.db")
	d := open(t, p)
	for _, q := range []string{
		`INSERT INTO download_history (infohash, kind, ended_at, end_reason) VALUES
		  ('aa', 'series', 'x', 'removed'), ('bb', 'movie', 'x', 'released'), ('cc', 'movie', 'x', 'removed'), ('direct-1', 'album', 'x', 'direct')`,
		`INSERT INTO torrents (infohash, name, mode, save_dir, added_at) VALUES ('CC', 'x', 'download', '/t', 'x')`,
		`DELETE FROM schema_migrations WHERE version = 21`,
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	d.Close()
	d = open(t, p)
	var got string
	if err := d.QueryRow(`SELECT group_concat(infohash) FROM pending_unbinds`).Scan(&got); err != nil || got != "aa" {
		t.Fatalf("pending unbinds %q %v, want aa", got, err)
	}
}
