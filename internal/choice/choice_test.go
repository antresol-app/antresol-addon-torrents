package choice

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/store"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	d, err := store.Open(filepath.Join(t.TempDir(), "torrents.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	at := time.Date(2026, 12, 16, 18, 37, 0, 0, time.UTC)
	return &Store{DB: d, Now: func() time.Time { at = at.Add(time.Minute); return at }}
}

var season1 = [][2]int{{1, 1}, {1, 2}, {1, 3}}

// A profile's pick is its own choice and the household's default; another
// profile gets the default, and its own pick then wins for it only, while
// the default follows the last pick.
func TestRecordOwnAndDefault(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	a := Choice{Link: "https://tracker.example/t/1", SourceID: 3, InfoHash: "AA", Episodes: season1}
	if err := s.Record(ctx, KindSeries, 86831, "uid-a", a); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.For(ctx, KindSeries, 86831, "uid-b", 1, 2)
	if err != nil || !ok || got.Link != a.Link || got.SourceID != 3 || got.InfoHash != "aa" || got.Own {
		t.Fatalf("another profile gets the default: %+v %v %v", got, ok, err)
	}
	got, ok, _ = s.For(ctx, KindSeries, 86831, "uid-a", 1, 2)
	if !ok || !got.Own || got.Link != a.Link {
		t.Fatalf("the picker gets its own: %+v %v", got, ok)
	}
	b := Choice{Link: "magnet:?xt=urn:btih:bb", Episodes: season1}
	if err := s.Record(ctx, KindSeries, 86831, "uid-b", b); err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := s.For(ctx, KindSeries, 86831, "uid-a", 1, 3); !ok || got.Link != a.Link || !got.Own {
		t.Fatalf("a's own choice stays a's: %+v %v", got, ok)
	}
	if got, ok, _ := s.For(ctx, KindSeries, 86831, "uid-c", 1, 3); !ok || got.Link != b.Link || got.Own {
		t.Fatalf("the default is the last pick: %+v %v", got, ok)
	}
	if got, ok, _ := s.For(ctx, KindSeries, 86831, "", 1, 3); !ok || got.Link != b.Link {
		t.Fatalf("a profile without uid gets the default: %+v %v", got, ok)
	}
	if _, ok, _ := s.Own(ctx, KindSeries, 86831, "uid-c", 1, 3); ok {
		t.Fatal("a profile that never chose has no own choice")
	}
}

// A series' choice is used only for an episode its release holds; a film's
// always; another title or kind has none.
func TestCovers(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	if err := s.Record(ctx, KindSeries, 1, "u", Choice{Link: "l", Episodes: season1}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		season, episode int
		want            bool
	}{{1, 1, true}, {1, 3, true}, {1, 4, false}, {2, 1, false}, {1, 0, false}, {0, 2, true}} {
		if _, ok, _ := s.For(ctx, KindSeries, 1, "u", c.season, c.episode); ok != c.want {
			t.Errorf("S%dE%d: %v, want %v", c.season, c.episode, ok, c.want)
		}
	}
	if err := s.Record(ctx, KindSeries, 2, "u", Choice{Link: "l"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.For(ctx, KindSeries, 2, "u", 1, 1); ok {
		t.Error("a series release whose episodes are unknown covers none")
	}
	if err := s.Record(ctx, KindMovie, 1, "u", Choice{Link: "m", Episodes: season1}); err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := s.For(ctx, KindMovie, 1, "v", 0, 0); !ok || got.Link != "m" || len(got.Episodes) != 0 {
		t.Errorf("a film's choice: %+v %v", got, ok)
	}
	if _, ok, _ := s.For(ctx, KindMovie, 3, "u", 0, 0); ok {
		t.Error("another title has no choice")
	}
}

// Nothing is kept without a link, a title or a known kind; a nil store
// keeps nothing and has nothing.
func TestRecordRefuses(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	for _, c := range []struct {
		kind string
		id   int
		link string
	}{{KindSeries, 0, "l"}, {"music", 1, "l"}, {KindMovie, 1, " "}} {
		if err := s.Record(ctx, c.kind, c.id, "u", Choice{Link: c.link}); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := s.DB.QueryRow(`SELECT COUNT(*) FROM release_choices`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("rows %d %v", n, err)
	}
	var none *Store
	if err := none.Record(ctx, KindMovie, 1, "u", Choice{Link: "l"}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := none.For(ctx, KindMovie, 1, "u", 0, 0); ok || err != nil {
		t.Fatal("a nil store has no choice")
	}
}

// For is what the profile watches the title from without choosing: its own
// choice, else the household's default (each only when it holds what is
// asked).
func (s *Store) For(ctx context.Context, kind string, tmdbID int, uid string, season, episode int) (Choice, bool, error) {
	if c, ok, err := s.Own(ctx, kind, tmdbID, uid, season, episode); err != nil || ok {
		return c, ok, err
	}
	return s.Default(ctx, kind, tmdbID, season, episode)
}
