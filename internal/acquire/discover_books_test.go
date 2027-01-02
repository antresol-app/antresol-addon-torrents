package acquire

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/openlibrary"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/wikidata"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
)

// fakeCatalogs are the household's catalogs: they answer books, or hold the
// question until it is given up (slow).
type fakeCatalogs struct {
	books []indexer.CatalogBook
	slow  bool
	asked atomic.Int32
}

func (f *fakeCatalogs) CatalogBooks(ctx context.Context, _ string) []indexer.CatalogBook {
	f.asked.Add(1)
	if f.slow {
		<-ctx.Done()
		return nil
	}
	return f.books
}

// sagaWork is the n-th part of a saga as Wikidata lists it.
func sagaWork(n int, ru, en string) wikidata.Work {
	return wikidata.Work{ID: fmt.Sprintf("Q%d", n), TitleRU: ru, TitleEN: en, Original: "Orig " + en,
		AuthorsRU: []string{"Иван Петров"}, AuthorsEN: []string{"Ivan Petrov"}, Year: 1990 + n,
		OpenLibrary: fmt.Sprintf("/works/OL%dW", n), Found: wikidata.FoundSeries, Series: "Q100", Sitelinks: n}
}

var sagaWorks = []wikidata.Work{
	sagaWork(1, "Первая книга", "First Book"),
	sagaWork(2, "Вторая книга", "Second Book"),
	sagaWork(3, "Третья книга", "Third Book"),
}

func titles(cs []Candidate) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Title)
	}
	return out
}

func books(t *testing.T, e *env, q string) []Candidate {
	t.Helper()
	cs, err := e.svc.DiscoverMedia(context.Background(), KindBook, q)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// A series keeps the order Wikidata gave it (not the popularity one), and
// every book gets its cover: the works in one request, the misses by title.
func TestDiscoverBooksSeriesInOrderWithCovers(t *testing.T) {
	e := newEnv(t)
	e.svc.o.Wikidata = &fakeWD{works: sagaWorks}
	e.ol.docs = []openlibrary.Doc{{Key: "/works/OL9W", Title: "Saga companion", Authors: []string{"Someone"}}}
	e.ol.works = map[string]openlibrary.Doc{"/works/OL1W": {Key: "/works/OL1W", CoverID: 11}}
	e.ol.byTitle = map[string]openlibrary.Doc{
		"Orig Second Book|Ivan Petrov": {CoverID: 22},
		"Third Book|Ivan Petrov":       {CoverID: 33},
	}
	cs := books(t, e, "сага")
	want := []string{"Первая книга", "Вторая книга", "Третья книга", "Saga companion"}
	if !slices.Equal(titles(cs), want) {
		t.Fatalf("%v", titles(cs))
	}
	if cs[0].Poster != "https://covers/11" || cs[1].Poster != "https://covers/22" || cs[2].Poster != "https://covers/33" {
		t.Fatalf("%+v", cs)
	}
	if len(e.ol.asked) != 1 || !slices.Equal(e.ol.asked[0], []string{"/works/OL1W", "/works/OL2W", "/works/OL3W", "/works/OL9W"}) {
		t.Fatalf("one request for the works: %v", e.ol.asked)
	}
}

func TestDiscoverBooksBoundsCoverLookups(t *testing.T) {
	e := newEnv(t)
	var works []wikidata.Work
	for i := range 15 {
		works = append(works, sagaWork(i+1, fmt.Sprintf("Том %d", i+1), fmt.Sprintf("Volume %d", i+1)))
	}
	e.svc.o.Wikidata = &fakeWD{works: works}
	if cs := books(t, e, "сага"); len(cs) != 15 {
		t.Fatalf("%d", len(cs))
	}
	if n := len(e.ol.lookups); n != coverLookups {
		t.Fatalf("%d lookups", n)
	}
}

// An English query with a series lists it in order, before Open Library's
// other finds.
func TestDiscoverBooksEnglishSeries(t *testing.T) {
	e := newEnv(t)
	e.svc.o.Wikidata = &fakeWD{works: sagaWorks}
	e.ol.docs = []openlibrary.Doc{
		{Key: "/works/OL50W", Title: "The saga guide", Authors: []string{"Someone"}, CoverID: 5},
		{Key: "/works/OL3W", Title: "Third Book", Authors: []string{"Ivan Petrov"}, CoverID: 6, Year: 1993},
	}
	cs := books(t, e, "saga")
	want := []string{"First Book", "Second Book", "Third Book", "The saga guide"}
	if !slices.Equal(titles(cs), want) {
		t.Fatalf("%v", titles(cs))
	}
	if cs[2].Poster != "https://covers/6" || cs[0].Subtitle != "Ivan Petrov" || !slices.Contains(cs[0].Aliases, "Первая книга") {
		t.Fatalf("%+v", cs)
	}
}

// The household's catalogs are asked in the search itself: the same book is
// one card whatever the order of the author's names, theirs alone are added,
// and they give a cover where there is none.
func TestDiscoverBooksMergesTheCatalogs(t *testing.T) {
	e := newEnv(t)
	e.svc.o.Wikidata = &fakeWD{works: sagaWorks}
	e.ol.works = map[string]openlibrary.Doc{"/works/OL1W": {Key: "/works/OL1W", CoverID: 11}}
	e.svc.o.Catalogs = &fakeCatalogs{books: []indexer.CatalogBook{
		{Title: "Первая книга", Authors: []string{"Петров Иван"}, Cover: "k1"},
		{Title: "Вторая книга (сборник)", Authors: []string{"Петров Иван Сергеевич"}, Cover: "k2"},
		{Title: "Сага. Третья книга", Authors: []string{"Петров Иван"}, Cover: "k3"},
		{Title: "Четвёртая книга [litres]", Authors: []string{"Петров Иван"}, Cover: "k4"},
		{Title: "Четвертая книга", Authors: []string{"И. Петров"}},
		{Title: "Первая книга", Authors: []string{"Петр Сидоров"}},
		{Title: "Четвертая книга"},
	}}
	cs := books(t, e, "сага")
	want := []string{"Первая книга", "Вторая книга", "Третья книга", "Четвёртая книга", "Первая книга"}
	if !slices.Equal(titles(cs), want) {
		t.Fatalf("%v", titles(cs))
	}
	posters := []string{"https://covers/11", catalogCoverPath + "k2", catalogCoverPath + "k3", catalogCoverPath + "k4", ""}
	for i, c := range cs {
		if c.Poster != posters[i] {
			t.Errorf("#%d %q, want %q", i, c.Poster, posters[i])
		}
	}
	// the catalogs' own author is spelt as the rest spell it
	if cs[3].Subtitle != "Иван Петров" || !strings.HasPrefix(cs[3].ExtID, "opds:") || cs[3].ExtID == cs[4].ExtID {
		t.Fatalf("%+v", cs[3:])
	}
}

// With no series the exact title comes first, whichever catalog has it.
func TestDiscoverBooksExactTitleFirst(t *testing.T) {
	e := newEnv(t)
	e.svc.o.Wikidata = &fakeWD{works: []wikidata.Work{{ID: "Q7", TitleRU: "Пикник в горах", AuthorsRU: []string{"А Б"}, AuthorsEN: []string{"A B"}, Found: wikidata.FoundTitle}}}
	e.svc.o.Catalogs = &fakeCatalogs{books: []indexer.CatalogBook{{Title: "Пикник", Authors: []string{"Стругацкий Аркадий"}}}}
	if cs := books(t, e, "пикник"); !slices.Equal(titles(cs), []string{"Пикник", "Пикник в горах"}) {
		t.Fatalf("%v", titles(cs))
	}
}

// A slow catalog is left out when the search's time for it ends; the public
// catalogs down, the household's alone answer.
func TestDiscoverBooksSlowAndAloneCatalogs(t *testing.T) {
	budget, wait := bookBudget, catalogWait
	t.Cleanup(func() { bookBudget, catalogWait = budget, wait })
	bookBudget, catalogWait = 400*time.Millisecond, 300*time.Millisecond

	e := newEnv(t)
	e.svc.o.Wikidata = &fakeWD{works: sagaWorks}
	e.svc.o.Catalogs = &fakeCatalogs{slow: true}
	began := time.Now()
	if cs := books(t, e, "сага"); len(cs) != 3 {
		t.Fatalf("%v", titles(cs))
	}
	if d := time.Since(began); d > time.Second {
		t.Fatalf("took %s", d)
	}

	e.svc.o.Wikidata, e.ol.err = &fakeWD{err: errors.New("down")}, errors.New("down")
	e.svc.o.Catalogs = &fakeCatalogs{books: []indexer.CatalogBook{{Title: "Сага", Authors: []string{"Петров Иван"}}}}
	if cs := books(t, e, "сага"); !slices.Equal(titles(cs), []string{"Сага"}) {
		t.Fatalf("%v", titles(cs))
	}
	e.svc.o.Catalogs = &fakeCatalogs{}
	if _, err := e.svc.DiscoverMedia(context.Background(), KindBook, "сага"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("nothing anywhere: %v", err)
	}
}

// A search that must stay with the public catalogs (a kid's request) does
// not ask the household's: they mark nothing as adult.
func TestDiscoverBooksPublicCatalogsOnly(t *testing.T) {
	e := newEnv(t)
	c := &fakeCatalogs{books: []indexer.CatalogBook{{Title: "x"}}}
	e.svc.o.Catalogs = c
	cs, err := e.svc.DiscoverMedia(PublicCatalogs(context.Background()), KindBook, "x")
	if err != nil || len(cs) != 0 || c.asked.Load() != 0 {
		t.Fatalf("%v %v %d", cs, err, c.asked.Load())
	}
}

// A Russian query that lists a series or an author's books: Open Library's
// own work of that author under a foreign title is one of them again.
func TestDiscoverBooksRussianListDropsForeignTwins(t *testing.T) {
	e := newEnv(t)
	e.svc.o.Wikidata = &fakeWD{works: sagaWorks}
	e.ol.docs = []openlibrary.Doc{
		{Key: "/works/OL60W", Title: "Pierwsza ksiega", Authors: []string{"Ivan Petrov"}},
		{Key: "/works/OL61W", Title: "Another story", Authors: []string{"Someone Else"}},
		{Key: "/works/OL62W", Title: "Другая повесть", Authors: []string{"Ivan Petrov"}},
	}
	cs := books(t, e, "сага")
	want := []string{"Первая книга", "Вторая книга", "Третья книга", "Another story", "Другая повесть"}
	if !slices.Equal(titles(cs), want) {
		t.Fatalf("%v", titles(cs))
	}
}

// An English query without a series keeps Open Library's order; the
// catalogs' books follow it.
func TestDiscoverBooksEnglishOrderKeptWithCatalogs(t *testing.T) {
	e := newEnv(t)
	e.ol.docs = []openlibrary.Doc{
		{Key: "/works/OL1W", Title: "Picnic handbook", Authors: []string{"A B"}},
		{Key: "/works/OL2W", Title: "Picnic", Authors: []string{"C D"}},
	}
	e.svc.o.Catalogs = &fakeCatalogs{books: []indexer.CatalogBook{{Title: "Picnic", Authors: []string{"E F"}}}}
	if cs := books(t, e, "picnic"); !slices.Equal(titles(cs), []string{"Picnic handbook", "Picnic", "Picnic"}) {
		t.Fatalf("%v", titles(cs))
	}
}

// An English query with a series keeps the author's other books Open Library
// has: their English titles are not foreign twins of the listed ones.
func TestDiscoverBooksEnglishSeriesKeepsTheAuthorsOtherBooks(t *testing.T) {
	e := newEnv(t)
	e.svc.o.Wikidata = &fakeWD{works: sagaWorks}
	e.ol.docs = []openlibrary.Doc{{Key: "/works/OL70W", Title: "The saga cookbook", Authors: []string{"Ivan Petrov"}}}
	cs := books(t, e, "saga")
	want := []string{"First Book", "Second Book", "Third Book", "The saga cookbook"}
	if !slices.Equal(titles(cs), want) {
		t.Fatalf("%v", titles(cs))
	}
}

// Another author's book of the same title is not the work: it stays its own
// card and gives no cover to it.
func TestDiscoverBooksSameTitleOfAnotherAuthor(t *testing.T) {
	for q, want := range map[string]string{"сага": "Первая книга", "saga": "First Book"} {
		e := newEnv(t)
		e.svc.o.Wikidata = &fakeWD{works: sagaWorks}
		e.ol.docs = []openlibrary.Doc{{Key: "/works/OL80W", Title: "First Book", Authors: []string{"Jane Doe"}, CoverID: 99}}
		e.ol.works = map[string]openlibrary.Doc{"/works/OL1W": {Key: "/works/OL1W", CoverID: 11}}
		cs := books(t, e, q)
		if len(cs) != 4 || cs[0].Title != want || cs[0].Poster != "https://covers/11" {
			t.Fatalf("%s: %+v", q, cs)
		}
		if cs[3].Title != "First Book" || cs[3].Subtitle != "Jane Doe" {
			t.Fatalf("%s: %+v", q, cs[3])
		}
	}
}
