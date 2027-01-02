package acquire

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/openlibrary"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata/wikidata"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/release"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
)

// Wikidata is the part of *wikidata.Client the service uses: the catalog
// of book titles in Russian (Open Library has few Russian editions and
// finds nothing for «Шантарам»).
type Wikidata interface {
	SearchBooks(ctx context.Context, q, lang string) ([]wikidata.Work, error)
}

// The time of a book search (vars for tests): it answers within bookBudget,
// what a slow catalog has not said by then is left out.
var (
	bookBudget = 8 * time.Second
	// publicTimeout bounds Open Library's and Wikidata's searches, so that
	// there is time left for the covers; one answers alone when the other is
	// slow.
	publicTimeout = 6 * time.Second
	// catalogWait: how long the household's catalogs are waited for; what
	// they say later is there for the next search (indexer.CatalogBooks).
	catalogWait = 7 * time.Second
)

const (
	// coverLookups: the covers asked of Open Library by a title, one request
	// each, coversAtOnce at a time (the works' own come in one request).
	coverLookups = 6
	coversAtOnce = 2
	// catalogCoverPath is where the apps and the web read a cover of the
	// household's catalogs (find: GET /api/app/cover).
	catalogCoverPath = "/api/addons/torrents/x/app/cover?c="
)

// BookCatalogs are the household's own book catalogs (*indexer.Manager).
type BookCatalogs interface {
	// CatalogBooks are the books titled q they have answered with by the
	// time ctx ends.
	CatalogBooks(ctx context.Context, q string) []indexer.CatalogBook
}

type publicKey struct{}

// PublicCatalogs marks a search that stays with the public catalogs: a
// kid's request, as the household's catalogs mark nothing as adult.
func PublicCatalogs(ctx context.Context) context.Context {
	return context.WithValue(ctx, publicKey{}, true)
}

// bookCandidate is a found book before it becomes a Candidate.
type bookCandidate struct {
	c     Candidate
	olKey string
	tier  int // relevance: 0 = the title is the query … 3 = neither holds the other
	// authors: the author's names, every spelling known; titles: every title,
	// bare (see bareTitle); by: what a cover is looked up by
	authors, titles []string
	by              []coverQuery
}

type coverQuery struct{ title, author string }

// relevance ranks a title against the query: the same, a prefix, holds it,
// or another; the best of the title and its aliases.
func relevance(q string, titles ...string) int {
	k := release.Normalize(q)
	best := 3
	for _, t := range titles {
		n := release.Normalize(t)
		switch {
		case n == "" || k == "":
		case n == k:
			best = min(best, 0)
		case strings.HasPrefix(n, k+" "):
			best = min(best, 1)
		case strings.Contains(" "+n+" ", " "+k+" "):
			best = min(best, 2)
		}
	}
	return best
}

// discoverBooks searches Open Library, Wikidata and the household's catalogs
// for books and audiobooks at once and merges them, within bookBudget.
//
// Wikidata knows a work in every language («Шантарам» is «Shantaram») and
// the parts of a series or an author's books, in an order that is kept. So a
// Russian query lists its works first, then Open Library's and the
// catalogs' other books; an English one does the same when Wikidata listed a
// series or an author, and else keeps Open Library's order and adds the
// works it lacks. Without such a list an exact title comes first.
//
// Covers: Open Library's, the works' in one request and a few more by title;
// where it has none, the catalogs' own.
func (s *Service) discoverBooks(ctx context.Context, kind, q string) ([]Candidate, error) {
	ru := release.HasCyrillic(q)
	var (
		docs            []openlibrary.Doc
		works           []wikidata.Work
		theirs          []indexer.CatalogBook
		olErr, wdErr    error
		wg, catalogs    sync.WaitGroup
		haveWD, hasOL   = s.o.Wikidata != nil, s.o.OpenLibrary != nil
		public, _       = ctx.Value(publicKey{}).(bool)
		hasOwn          = s.o.Catalogs != nil && !public
		began           = time.Now()
		bctx, cancelAll = context.WithTimeout(ctx, bookBudget)
	)
	defer cancelAll()
	if !haveWD && !hasOL && !hasOwn {
		return nil, uerr(ErrUnavailable, CatalogOffline)
	}
	if hasOL {
		wg.Go(func() {
			octx, cancel := context.WithTimeout(bctx, publicTimeout)
			defer cancel()
			docs, olErr = s.o.OpenLibrary.SearchQ(octx, q)
		})
	}
	if haveWD {
		wg.Go(func() {
			wctx, cancel := context.WithTimeout(bctx, publicTimeout)
			defer cancel()
			lang := "en"
			if ru {
				lang = "ru"
			}
			works, wdErr = s.o.Wikidata.SearchBooks(wctx, q, lang)
		})
	}
	if hasOwn {
		catalogs.Go(func() {
			cctx, cancel := context.WithDeadline(bctx, began.Add(catalogWait))
			defer cancel()
			theirs = s.o.Catalogs.CatalogBooks(cctx, q)
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if wdErr != nil {
		s.log.Warn("catalog search", "source", "wikidata", "err", wdErr)
	}
	if olErr != nil {
		docs = nil
	}
	var failed error
	source := "openlibrary"
	switch {
	case olErr != nil && (!haveWD || wdErr != nil):
		failed = olErr
	case !hasOL && wdErr != nil:
		failed, source = wdErr, "wikidata"
	case olErr != nil:
		s.log.Warn("catalog search", "source", "openlibrary", "err", olErr)
	}

	list := s.publicBooks(kind, q, ru, docs, works)
	if len(list) > discoverLimit {
		list = list[:discoverLimit]
	}
	var lookups atomic.Int32
	if hasOL {
		s.workCovers(bctx, list)
		s.titleCovers(bctx, list, &lookups)
	}
	catalogs.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	// a list's order, and Open Library's for an English query, are kept
	list = mergeCatalogs(kind, q, list, theirs, listed(works) || !ru)
	if failed != nil && len(list) == 0 {
		return nil, s.catalogErr(ctx, source, failed)
	}
	if len(list) > discoverLimit {
		list = list[:discoverLimit]
	}
	if hasOL {
		s.titleCovers(bctx, list, &lookups)
	}

	out := make([]Candidate, 0, len(list))
	for _, b := range list {
		c := b.c
		author := c.Subtitle
		if it, ok := s.libraryItem(ctx, acquisition{Kind: kind, Title: c.Title, Meta: acquisitionMeta{Author: author}}); ok {
			id := it.ID
			c.InLibrary, c.LibraryItemID = true, &id
		}
		out = append(out, c)
	}
	return out, nil
}

// listed: Wikidata answered with a series' parts or an author's books.
func listed(works []wikidata.Work) bool {
	return slices.ContainsFunc(works, func(w wikidata.Work) bool {
		return w.Found == wikidata.FoundSeries || w.Found == wikidata.FoundAuthor
	})
}

// publicBooks merges what Wikidata and Open Library found, in the order of
// discoverBooks.
func (s *Service) publicBooks(kind, q string, ru bool, docs []openlibrary.Doc, works []wikidata.Work) []bookCandidate {
	fromDoc := func(d openlibrary.Doc) bookCandidate {
		author := ""
		if len(d.Authors) > 0 {
			author = d.Authors[0]
		}
		c := Candidate{Kind: kind, ExtID: d.Key, Title: d.Title, Subtitle: author, Year: d.Year, Explicit: ExplicitSubjects(d.Subjects)}
		if s.o.OpenLibrary != nil {
			c.Poster = s.o.OpenLibrary.CoverURL(d.CoverID)
		}
		b := bookCandidate{c: c, olKey: d.Key, tier: relevance(q, d.Title), authors: d.Authors, titles: bareTitles(d.Title)}
		if d.Title != "" {
			b.by = []coverQuery{{d.Title, author}}
		}
		return b
	}
	// fromWork: a work in the query's language
	fromWork := func(w wikidata.Work) bookCandidate {
		title, names := cmp.Or(w.TitleEN, w.Original, w.TitleRU), w.AuthorsEN
		other := w.TitleRU
		if ru {
			title, names, other = cmp.Or(w.TitleRU, w.Original, w.TitleEN), w.AuthorsRU, w.TitleEN
		}
		author, authorEN := "", ""
		if len(names) > 0 {
			author = names[0]
		}
		if len(w.AuthorsEN) > 0 {
			authorEN = w.AuthorsEN[0]
		}
		c := Candidate{Kind: kind, ExtID: cmp.Or(w.OpenLibrary, "wikidata:"+w.ID), Title: title, Subtitle: author, Year: w.Year,
			Aliases: otherTitles(title, w.Original, other)}
		b := bookCandidate{c: c, olKey: w.OpenLibrary, tier: relevance(q, title), authors: slices.Concat(w.AuthorsRU, w.AuthorsEN),
			titles: bareTitles(title, w.TitleRU, w.TitleEN, w.Original)}
		for _, t := range []string{w.Original, w.TitleEN} {
			if t != "" && !slices.ContainsFunc(b.by, func(c coverQuery) bool { return c.title == t }) {
				b.by = append(b.by, coverQuery{t, authorEN})
			}
		}
		if len(b.by) == 0 {
			b.by = []coverQuery{{title, authorEN}}
		}
		return b
	}
	// the work of an Open Library doc: the same Open Library key, else the
	// same title (in English or the original language) of the same author
	workOf := func(d openlibrary.Doc) int {
		for i, w := range works {
			if w.OpenLibrary != "" && w.OpenLibrary == d.Key {
				return i
			}
		}
		t := release.Normalize(d.Title)
		for i, w := range works {
			if t != "" && (t == release.Normalize(w.TitleEN) || t == release.Normalize(w.Original)) &&
				shareName(slices.Concat(w.AuthorsRU, w.AuthorsEN), d.Authors) {
				return i
			}
		}
		return -1
	}
	// takeDoc gives a work what its doc knows: the cover, the year, the mark
	takeDoc := func(b *bookCandidate, d openlibrary.Doc) {
		if b.c.Poster == "" && s.o.OpenLibrary != nil {
			b.c.Poster = s.o.OpenLibrary.CoverURL(d.CoverID)
		}
		b.c.Year = cmp.Or(b.c.Year, d.Year)
		b.c.Explicit = b.c.Explicit || ExplicitSubjects(d.Subjects)
	}

	if !ru && !listed(works) {
		used := make([]bool, len(works))
		var list []bookCandidate
		for _, d := range docs {
			b := fromDoc(d)
			if i := workOf(d); i >= 0 {
				used[i] = true
				w := works[i]
				b.c.Aliases = otherTitles(d.Title, w.TitleRU, w.Original)
				b.titles = bareTitles(d.Title, w.TitleRU, w.TitleEN, w.Original)
				b.authors = slices.Concat(b.authors, w.AuthorsRU, w.AuthorsEN)
			}
			list = append(list, b)
		}
		for i, w := range works {
			if used[i] || w.OpenLibrary != "" && slices.ContainsFunc(list, func(b bookCandidate) bool { return b.olKey == w.OpenLibrary }) {
				continue
			}
			list = append(list, fromWork(w))
		}
		return dedupBooks(list)
	}
	var list, rest []bookCandidate
	for _, w := range works {
		list = append(list, fromWork(w))
	}
	// theirs: for a Russian query, a work by an author of the list under a
	// foreign title is, as a rule, one of the listed books in its own language
	theirs := func(d openlibrary.Doc) bool {
		return ru && listed(works) && !release.HasCyrillic(d.Title) && len(d.Authors) > 0 &&
			slices.ContainsFunc(list, func(b bookCandidate) bool { return len(b.authors) > 0 && sameAuthor(b.authors, d.Authors) })
	}
	for _, d := range docs {
		switch i := workOf(d); {
		case i >= 0:
			takeDoc(&list[i], d)
		case !theirs(d):
			rest = append(rest, fromDoc(d))
		}
	}
	return ordered(dedupBooks(list), rest, listed(works))
}

// ordered puts the other finds after list, by how they match the query;
// unless list's order is kept (a series, an author's books), it is ranked
// among them.
func ordered(list, others []bookCandidate, keep bool) []bookCandidate {
	byTier := func(a, b bookCandidate) int { return cmp.Compare(a.tier, b.tier) }
	if keep {
		slices.SortStableFunc(others, byTier)
		return dedupBooks(append(list, others...))
	}
	all := append(list, others...)
	slices.SortStableFunc(all, byTier)
	return dedupBooks(all)
}

// mergeCatalogs adds the books of the household's catalogs: one that is in
// list gives it a cover when it has none, the others follow (see ordered;
// keep: list's own order stays).
func mergeCatalogs(kind, q string, list []bookCandidate, theirs []indexer.CatalogBook, keep bool) []bookCandidate {
	var others []bookCandidate
	for _, t := range theirs {
		title := strings.Join(strings.Fields(reSquare.ReplaceAllString(t.Title, " ")), " ")
		if release.Normalize(title) == "" {
			continue
		}
		b := bookCandidate{authors: t.Authors, titles: bareTitles(title), tier: relevance(q, bareTitle(title))}
		author := ""
		if len(t.Authors) > 0 {
			author = t.Authors[0]
		}
		sum := sha256.Sum256([]byte(release.Normalize(title) + "\x00" + strings.Join(nameWords(author), " ")))
		b.c = Candidate{Kind: kind, ExtID: "opds:" + hex.EncodeToString(sum[:8]), Title: title, Subtitle: author}
		if t.Cover != "" {
			b.c.Poster = catalogCoverPath + t.Cover
		}
		b.by = []coverQuery{{bareOf(title), author}}
		// the part after the series' name («Saga. Title»), for a book of a
		// known author
		whole := b.titles
		if i := strings.LastIndex(title, ". "); i > 0 && author != "" {
			whole = append(slices.Clone(whole), bareTitles(title[i+2:])...)
		}
		i := slices.IndexFunc(list, func(k bookCandidate) bool {
			if !sameAuthor(k.authors, b.authors) {
				return false
			}
			names := b.titles
			if len(k.authors) > 0 {
				names = whole
			}
			return shareTitle(k.titles, names)
		})
		if i >= 0 {
			list[i].c.Poster = cmp.Or(list[i].c.Poster, b.c.Poster)
			continue
		}
		others = append(others, b)
	}
	// the author as the other books spell the name
	for i := range others {
		for _, k := range list {
			if k.c.Subtitle != "" && sameWords(nameWords(k.c.Subtitle), nameWords(others[i].c.Subtitle)) {
				others[i].c.Subtitle = k.c.Subtitle
				break
			}
		}
	}
	if len(others) == 0 {
		return list
	}
	return ordered(list, others, keep)
}

// workCovers reads the covers of the listed works in one request.
func (s *Service) workCovers(ctx context.Context, list []bookCandidate) {
	var keys []string
	for _, b := range list {
		if b.c.Poster == "" && strings.HasPrefix(b.olKey, "/works/") {
			keys = append(keys, b.olKey)
		}
	}
	if len(keys) == 0 {
		return
	}
	docs, err := s.o.OpenLibrary.WorkCovers(ctx, keys)
	if err != nil {
		s.log.Debug("catalog covers", "err", err) // a cover is a nicety
		return
	}
	for i := range list {
		b := &list[i]
		if d, ok := docs[b.olKey]; ok && b.c.Poster == "" {
			b.c.Poster = s.o.OpenLibrary.CoverURL(d.CoverID)
			b.c.Year = cmp.Or(b.c.Year, d.Year)
		}
	}
}

// titleCovers looks the books still without a cover up by their titles, the
// first ones first, coverLookups requests in all (asked counts them).
func (s *Service) titleCovers(ctx context.Context, list []bookCandidate, asked *atomic.Int32) {
	var wg sync.WaitGroup
	slot := make(chan struct{}, coversAtOnce)
	for i := range list {
		b := &list[i]
		if b.c.Poster != "" || len(b.by) == 0 {
			continue
		}
		slot <- struct{}{}
		if ctx.Err() != nil || asked.Add(1) > coverLookups {
			<-slot
			break
		}
		queries := b.by
		b.by = nil // asked once
		wg.Go(func() {
			defer func() { <-slot }()
			for n, q := range queries {
				if n > 0 && (ctx.Err() != nil || asked.Add(1) > coverLookups) {
					break
				}
				d, ok, err := s.o.OpenLibrary.CoverByTitle(ctx, q.title, q.author)
				if err == nil && ok {
					b.c.Poster = s.o.OpenLibrary.CoverURL(d.CoverID)
					b.c.Year = cmp.Or(b.c.Year, d.Year)
					break
				}
			}
		})
	}
	wg.Wait()
}

var (
	reSquare   = regexp.MustCompile(`\[[^\]]*\]`)
	reBrackets = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]`)
)

// bareOf is a title without its notes in brackets («(сборник)», «[litres]»).
func bareOf(t string) string {
	if b := strings.Join(strings.Fields(reBrackets.ReplaceAllString(t, " ")), " "); release.Normalize(b) != "" {
		return b
	}
	return t
}

// bareTitle is bareOf folded for comparing.
func bareTitle(t string) string { return release.Normalize(bareOf(t)) }

func bareTitles(titles ...string) []string {
	var out []string
	for _, t := range titles {
		if k := bareTitle(t); k != "" && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

func shareTitle(a, b []string) bool {
	return slices.ContainsFunc(a, func(t string) bool { return slices.Contains(b, t) })
}

// nameWords are the words of a name in any order, initials left out.
func nameWords(name string) []string {
	var out []string
	for _, w := range strings.Fields(release.Normalize(name)) {
		if utf8.RuneCountInString(w) > 1 {
			out = append(out, w)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func within(a, b []string) bool {
	return len(a) > 0 && !slices.ContainsFunc(a, func(w string) bool { return !slices.Contains(b, w) })
}

func sameWords(a, b []string) bool { return within(a, b) && within(b, a) }

// sameAuthor: one of the names of a is one of b, in any order of its words
// and with or without some («Петров», «Петров Иван», «Иван Петров»). A book
// without an author is taken for any.
func sameAuthor(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	return slices.ContainsFunc(a, func(x string) bool {
		return slices.ContainsFunc(b, func(y string) bool {
			wx, wy := nameWords(x), nameWords(y)
			return within(wx, wy) || within(wy, wx)
		})
	})
}

// shareName: a name of a and one of b have a word in common (spellings of a
// name differ more than by word order: «F. Dostoyevsky»). A book without an
// author is taken for any.
func shareName(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	words := nameWords(strings.Join(b, " "))
	return slices.ContainsFunc(nameWords(strings.Join(a, " ")), func(w string) bool { return slices.Contains(words, w) })
}

// otherTitles: the titles that are not title (folded), without repeats.
func otherTitles(title string, more ...string) []string {
	seen := map[string]bool{release.Normalize(title): true}
	var out []string
	for _, t := range more {
		if k := release.Normalize(t); k != "" && !seen[k] {
			seen[k] = true
			out = append(out, strings.TrimSpace(t))
		}
	}
	return out
}

// dedupBooks keeps one entry of a title and an author, in the place of the
// first (Open Library lists editions of one book as several works, catalogs
// every file of it): an entry without an author gives way to one with, and a
// cover goes to the one that has none.
func dedupBooks(list []bookCandidate) []bookCandidate {
	var out []bookCandidate
	for _, b := range list {
		i := slices.IndexFunc(out, func(k bookCandidate) bool {
			return bareTitle(k.c.Title) == bareTitle(b.c.Title) && sameAuthor(k.authors, b.authors)
		})
		if i < 0 {
			out = append(out, b)
			continue
		}
		k := &out[i]
		poster := cmp.Or(k.c.Poster, b.c.Poster)
		if k.c.Subtitle == "" && b.c.Subtitle != "" {
			*k = b
		}
		k.c.Poster = cmp.Or(k.c.Poster, poster)
	}
	return out
}
