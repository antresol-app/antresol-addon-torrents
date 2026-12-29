package rating

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/library"
	"github.com/antresol-app/antresol-addon-torrents/internal/coretest"
	"github.com/antresol-app/antresol/addonkit"
)

var limited = addonkit.User{ID: 5, MaxRating: "12+"}

// A title in the library goes by its item's rating, one outside it by its
// certification, looked up once; without a rating, and without a gate, it
// is hidden from a limited profile. A profile without a limit asks nothing.
func TestGateTitle(t *testing.T) {
	var asked atomic.Int32
	down := errors.New("no TMDB")
	g := &Gate{
		Library: &coretest.Library{Items: []library.Item{
			{ID: 1, Kind: "movie", TmdbID: 1, Rating: "18+"},
			{ID: 2, Kind: "movie", TmdbID: 2, Rating: "6+"}}},
		Cert: func(_ context.Context, _ string, id int) (string, error) {
			asked.Add(1)
			switch id {
			case 3:
				return "12+", nil
			case 4:
				return "16+", nil
			case 6:
				return "", down
			}
			return "", nil
		},
	}
	ctx := context.Background()
	for id, want := range map[int]bool{1: false, 2: true, 3: true, 4: false, 5: false} {
		for range 2 {
			if got, err := g.Title(ctx, limited, "movie", id); got != want || err != nil {
				t.Errorf("title %d: %v %v, want %v", id, got, err, want)
			}
		}
	}
	if n := asked.Load(); n != 3 {
		t.Errorf("%d lookups, want one for each title outside the library", n)
	}
	if ok, err := g.Title(ctx, limited, "movie", 6); ok || !errors.Is(err, down) {
		t.Errorf("without TMDB: %v %v", ok, err)
	}
	ids := func(l []int) []int {
		return Filter(ctx, g, limited, l, func(id int) (string, int) { return "movie", id })
	}
	if got := ids([]int{6, 5, 4, 3, 2, 1}); !slices.Equal(got, []int{3, 2}) {
		t.Errorf("filtered %v, want [3 2]", got)
	}
	var none *Gate
	if ok, _ := none.Title(ctx, limited, "movie", 2); ok {
		t.Error("no gate let a limited profile through")
	}
	asked.Store(0)
	if ok, err := none.Title(ctx, addonkit.User{ID: 1}, "movie", 1); !ok || err != nil {
		t.Errorf("no limit: %v %v", ok, err)
	}
	if ok, err := g.Title(ctx, addonkit.User{ID: 1}, "movie", 4); !ok || err != nil || asked.Load() != 0 {
		t.Errorf("no limit: %v %v, %d lookups", ok, err, asked.Load())
	}
}
