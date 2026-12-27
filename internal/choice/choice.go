// Package choice keeps the release a film or a series is watched from
// («Смотреть сейчас»), chosen by hand: the household's default, the last
// release any adult profile chose for the title, and each profile's own
// choice, which wins for that profile only. A series' choice holds the
// episodes the release has, and is used only for those: «Смотреть сейчас»
// of the next episode goes on in the same release while it has it.
// Watching history is not kept here (it stays per profile in the core).
package choice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Kinds a choice is kept for.
const (
	KindMovie  = "movie"
	KindSeries = "series"
)

// Choice is a release chosen for a title.
type Choice struct {
	// Link starts the release again: the source's link (with SourceID) or
	// a magnet.
	Link     string
	SourceID int64
	InfoHash string
	// ReleaseTitle is the release's name (the source's title, else the
	// torrent's own name); "" when unknown.
	ReleaseTitle string
	// Episodes are the [season, episode] pairs a series' release holds
	// (nil for a film).
	Episodes [][2]int
	// Own: the profile's own choice; false: the household's default.
	Own bool
	At  time.Time
}

// Covers: the choice holds what is asked: a film always, a series'
// episode only when the release has it (an unknown episode never: a
// stream of the wrong file is worse than another release).
func (c Choice) Covers(kind string, season, episode int) bool {
	if kind != KindSeries {
		return true
	}
	if episode <= 0 {
		return false
	}
	for _, k := range c.Episodes {
		if k[1] == episode && (season <= 0 || k[0] == season) {
			return true
		}
	}
	return false
}

// Store is release_choices of the addon's database.
type Store struct {
	DB  *sql.DB
	Now func() time.Time // nil: time.Now
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func validKind(kind string) bool { return kind == KindMovie || kind == KindSeries }

// Record keeps c as the household's default release of the title and, when
// uid is given, as that profile's own choice.
func (s *Store) Record(ctx context.Context, kind string, tmdbID int, uid string, c Choice) error {
	if s == nil || s.DB == nil || !validKind(kind) || tmdbID <= 0 || strings.TrimSpace(c.Link) == "" {
		return nil
	}
	eps := c.Episodes
	if eps == nil || kind != KindSeries {
		eps = [][2]int{}
	}
	b, err := json.Marshal(eps)
	if err != nil {
		return err
	}
	at := s.now().UTC().Format(time.RFC3339)
	uids := []string{""}
	if uid != "" {
		uids = append(uids, uid)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, u := range uids {
		if _, err := tx.ExecContext(ctx, `INSERT INTO release_choices (kind, tmdb_id, user_uid, link, source_id, infohash, release_title, episodes_json, chosen_at)
			VALUES (?,?,?,?,?,?,?,?,?)
			ON CONFLICT(kind, tmdb_id, user_uid) DO UPDATE SET link=excluded.link, source_id=excluded.source_id,
			  infohash=excluded.infohash, release_title=excluded.release_title, episodes_json=excluded.episodes_json,
			  chosen_at=excluded.chosen_at`,
			kind, tmdbID, u, c.Link, max(c.SourceID, 0), strings.ToLower(c.InfoHash), strings.TrimSpace(c.ReleaseTitle), string(b), at); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Own is the profile's own choice of the title when it holds what is asked
// (Covers); false without one (or without uid).
func (s *Store) Own(ctx context.Context, kind string, tmdbID int, uid string, season, episode int) (Choice, bool, error) {
	if uid == "" {
		return Choice{}, false, nil
	}
	return s.get(ctx, kind, tmdbID, uid, season, episode)
}

// Latest is the release last chosen for the title, whatever episodes it
// holds: the profile's own (uid), or with uid "" the household's default.
func (s *Store) Latest(ctx context.Context, kind string, tmdbID int, uid string) (Choice, bool, error) {
	return s.read(ctx, kind, tmdbID, uid)
}

// Default is the household's default release of the title when it holds
// what is asked.
func (s *Store) Default(ctx context.Context, kind string, tmdbID int, season, episode int) (Choice, bool, error) {
	return s.get(ctx, kind, tmdbID, "", season, episode)
}

func (s *Store) get(ctx context.Context, kind string, tmdbID int, uid string, season, episode int) (Choice, bool, error) {
	c, ok, err := s.read(ctx, kind, tmdbID, uid)
	if err != nil || !ok || !c.Covers(kind, season, episode) {
		return Choice{}, false, err
	}
	return c, true, nil
}

func (s *Store) read(ctx context.Context, kind string, tmdbID int, uid string) (Choice, bool, error) {
	if s == nil || s.DB == nil || !validKind(kind) || tmdbID <= 0 {
		return Choice{}, false, nil
	}
	var c Choice
	var eps, at string
	err := s.DB.QueryRowContext(ctx, `SELECT link, source_id, infohash, release_title, episodes_json, chosen_at FROM release_choices
		WHERE kind=? AND tmdb_id=? AND user_uid=?`, kind, tmdbID, uid).Scan(&c.Link, &c.SourceID, &c.InfoHash, &c.ReleaseTitle, &eps, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return Choice{}, false, nil
	}
	if err != nil {
		return Choice{}, false, err
	}
	if err := json.Unmarshal([]byte(eps), &c.Episodes); err != nil {
		c.Episodes = nil // a broken row covers no episode
	}
	c.Own = uid != ""
	c.At, _ = time.Parse(time.RFC3339, at)
	return c, true, nil
}
