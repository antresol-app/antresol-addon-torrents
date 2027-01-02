// Code copied from the core by tools/corecopy.sh. DO NOT EDIT.

package wikidata

import (
	"cmp"
	"context"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata"
)

// Found says how a book search came to a work.
type Found string

const (
	FoundTitle  Found = "title"  // its title or alias matched the query
	FoundSeries Found = "series" // a part of a series the query found
	FoundAuthor Found = "author" // a book of the author the query names
)

// Bounds of a book search, which is at most six requests: the title search,
// its items, the works of the editions among them, one statement search (the
// parts of the series, or the author's works), its items, the authors' names.
const (
	searchSize  = 12 // items of the title search
	listSize    = 50 // items of the statement search
	maxWorks    = 20 // works of an answer
	maxSeries   = 3  // series expanded at once
	enoughBooks = 3  // with this many books the short stories are left out
	knownLinks  = 5  // Wikipedia articles of a book without an Open Library work
)

const (
	humanClass      = "Q5"
	shortStoryClass = "Q49084"
	editionClass    = "Q3331189"
	// scholarlyArticle has authors too, but is not a book.
	scholarlyArticle = "Q13442814"
	// creativeSeries: a series of anything («series of creative works»)
	creativeSeries = "Q7725310"
)

// bookSeriesClasses are the classes of a series of books.
var bookSeriesClasses = []string{
	"Q277759",   // book series
	"Q1667921",  // novel series
	"Q47068459", // children's book series
	"Q614101",   // heptalogy
	"Q13593966", // literary trilogy
	"Q17710980", // literary tetralogy
}

// notBooks are the classes of what has an author (P50) and is not a book.
var notBooks = []string{
	scholarlyArticle,
	"Q191067",   // article
	"Q11424",    // film
	"Q5398426",  // television series
	"Q1259759",  // miniseries
	"Q24856",    // film series
	"Q7889",     // video game
	"Q7058673",  // video game series
	"Q196600",   // media franchise
	"Q4167410",  // disambiguation page
	"Q13406463", // list article
}

func (e entity) is(classes ...string) bool {
	return slices.ContainsFunc(e.items("P31"), func(c string) bool { return slices.Contains(classes, c) })
}

// screenOrOther: a film or a series (a director, P57, credits the book's
// author too), a game, an article.
func (e entity) screenOrOther() bool { return len(e.Claims["P57"]) > 0 || e.is(notBooks...) }

// written: an item a search may answer with (a book, or a series of them
// that has an author).
func (e entity) written() bool { return len(e.items("P50")) > 0 && !e.screenOrOther() }

// isSeries: a series of books; partOf says a work found names it (P179),
// which does not make a series of a book (one with an Open Library work).
func (e entity) isSeries(partOf bool) bool {
	if e.screenOrOther() {
		return false
	}
	return e.is(bookSeriesClasses...) ||
		len(e.items("P50")) > 0 && (e.is(creativeSeries) || partOf && e.openLibraryWork() == "")
}

// openLibraryWork is the first Open Library work id of P648 (editions, "…M",
// are passed over), "" = none.
func (e entity) openLibraryWork() string {
	for _, c := range e.Claims["P648"] {
		if s, ok := c.Mainsnak.DataValue.Value.(string); ok && strings.HasPrefix(s, "OL") && strings.HasSuffix(s, "W") {
			return "/works/" + s
		}
	}
	return ""
}

// titles are the item's Russian, English and original titles, normalised.
func (e entity) titles() []string {
	t, _ := e.title()
	var out []string
	for _, s := range []string{e.label("ru"), e.label("en"), t} {
		if n := metadata.NormTitle(s); n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// ordinal is the item's number in series (P1545 of its P179).
func (e entity) ordinal(series string) (float64, bool) {
	for _, c := range e.Claims["P179"] {
		if m, ok := c.Mainsnak.DataValue.Value.(map[string]any); !ok || m["id"] != series {
			continue
		}
		for _, q := range c.Qualifiers[propOrdinal] {
			s, _ := q.DataValue.Value.(string)
			if n, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && !math.IsNaN(n) {
				return n, true
			}
		}
	}
	return 0, false
}

// hit is a work of the answer before its authors are read.
type hit struct {
	id, series string
	found      Found
	twins      []string // items of the same title and author, dropped for it
}

// seed is a series to expand; by, when set, are the authors of the book that
// named it: its parts must share one (a publisher's series is not a saga).
type seed struct {
	id string
	by []string
}

// bookSearch is one SearchBooks call.
type bookSearch struct {
	c     *Client
	ctx   context.Context
	ents  map[string]entity
	edRU  map[string]string // work id -> the Russian title of its edition found
	query string            // normalised
}

// load reads the items of ids not read yet.
func (s *bookSearch) load(ctx context.Context, ids []string) error {
	var missing []string
	for _, id := range ids {
		if _, have := s.ents[id]; !have && !slices.Contains(missing, id) {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	more, err := s.c.entities(ctx, missing, "labels|claims|sitelinks")
	if err != nil {
		return err
	}
	for k, e := range more {
		s.ents[k] = e
	}
	return nil
}

// exact: a title of the work is the query.
func (s *bookSearch) exact(id string) bool {
	return slices.Contains(s.ents[id].titles(), s.query) || metadata.NormTitle(s.edRU[id]) == s.query
}

// SearchBooks finds what a reader asking q expects (lang: the language of q,
// "ru" or "en"):
//
//   - the written works whose label or alias matches q, in Wikidata's order
//     (an edition found, P629, stands for its work);
//   - a series found (or the series of a book asked by its own title) as its
//     parts: the novels and collections in reading order (P1545, else the
//     year), the short stories only when there are few books; the series
//     item itself gives way to them;
//   - for an author's name, that author's best-known books.
//
// Only items with an author (P50) count; one entry a title and author. Each
// work says how it was found (Found), and the order is the one to keep: the
// title asked for, then a series' parts or an author's books, then the other
// matches. At most six requests and twenty works.
func (c *Client) SearchBooks(ctx context.Context, q, lang string) ([]Work, error) {
	var found struct {
		Search []struct {
			ID    string `json:"id"`
			Match struct {
				Text string `json:"text"`
			} `json:"match"`
		} `json:"search"`
	}
	sq := url.Values{"action": {"wbsearchentities"}, "search": {q}, "language": {lang}, "uselang": {lang},
		"type": {"item"}, "limit": {strconv.Itoa(searchSize)}}
	if err := c.get(ctx, sq, &found); err != nil {
		return nil, err
	}
	if len(found.Search) == 0 {
		return []Work{}, nil
	}
	ids := make([]string, 0, len(found.Search))
	matched := map[string]string{} // id -> the label or alias that matched
	for _, f := range found.Search {
		ids = append(ids, f.ID)
		matched[f.ID] = f.Match.Text
	}
	s := &bookSearch{c: c, ctx: ctx, ents: map[string]entity{}, edRU: map[string]string{}, query: metadata.NormTitle(q)}
	if err := s.load(ctx, ids); err != nil {
		return nil, err
	}
	order, err := s.works(ids)
	if err != nil {
		return nil, err
	}

	var hits []hit
	if author := s.askedAuthor(ids, matched); author != "" {
		hits = s.byAuthor(order, author)
	} else {
		hits = s.bySeries(ids, order)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	hits = s.onePerTitle(hits)
	if len(hits) > maxWorks {
		hits = hits[:maxWorks]
	}
	return s.answer(hits)
}

// works are the written works of the items found, in their order: an
// edition found stands for its work, fetched when not found itself.
func (s *bookSearch) works(ids []string) ([]string, error) {
	var order, missing []string
	for _, id := range ids {
		e, ok := s.ents[id]
		if !ok || !e.written() {
			continue
		}
		work := id
		if of := e.items("P629"); len(of) > 0 {
			work = of[0]
			if t, l := e.title(); l == "ru" && s.edRU[work] == "" {
				s.edRU[work] = t
			} else if t := e.label("ru"); t != "" && s.edRU[work] == "" {
				s.edRU[work] = t
			}
			missing = append(missing, work)
		}
		if !slices.Contains(order, work) {
			order = append(order, work)
		}
	}
	if err := s.load(s.ctx, missing); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(order, func(id string) bool { _, ok := s.ents[id]; return !ok }), nil
}

// askedAuthor is the person the query names: one found before any book or
// series of books, whose names hold every word of the query, the surname
// among them. "" = the query is not an author's name.
func (s *bookSearch) askedAuthor(ids []string, matched map[string]string) string {
	words := strings.Fields(s.query)
	for _, id := range ids {
		e := s.ents[id]
		if e.written() || e.isSeries(false) {
			return ""
		}
		if !e.is(humanClass) || len(words) == 0 {
			continue
		}
		var names, surnames []string
		for _, n := range []string{e.label("ru"), e.label("en")} {
			if w := strings.Fields(metadata.NormTitle(n)); len(w) > 0 {
				names = append(names, w...)
				surnames = append(surnames, w[len(w)-1])
			}
		}
		names = append(names, strings.Fields(metadata.NormTitle(matched[id]))...)
		if slices.ContainsFunc(surnames, func(n string) bool { return slices.Contains(words, n) }) &&
			!slices.ContainsFunc(words, func(w string) bool { return !slices.Contains(names, w) }) {
			return id
		}
	}
	return ""
}

// list runs one statement search and reads what it lists, and extra. It is
// an addition to the title matches: it leaves a quarter of the caller's time
// for the rest of the answer, and failing it adds nothing.
func (s *bookSearch) list(search, sort string, extra []string) []string {
	ctx := s.ctx
	if d, ok := ctx.Deadline(); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, d.Add(-time.Until(d)/4))
		defer cancel()
	}
	var found struct {
		Query struct {
			Search []struct {
				Title string `json:"title"`
			} `json:"search"`
		} `json:"query"`
	}
	q := url.Values{"action": {"query"}, "list": {"search"}, "srsearch": {search}, "srprop": {""}, "srlimit": {strconv.Itoa(listSize)}}
	if sort != "" {
		q.Set("srsort", sort)
	}
	if err := s.c.get(ctx, q, &found); err != nil {
		return nil
	}
	var ids []string
	for _, f := range found.Query.Search {
		if strings.HasPrefix(f.Title, "Q") {
			ids = append(ids, f.Title)
		}
	}
	if len(ids) == 0 || s.load(ctx, append(slices.Clone(ids), extra...)) != nil {
		return nil
	}
	return ids
}

// enough splits ids into books and short stories (no Open Library work and
// hardly a Wikipedia article) and drops the stories when the books suffice.
func (s *bookSearch) enough(ids []string) []string {
	var books, stories []string
	for _, id := range ids {
		e := s.ents[id]
		if !e.is(shortStoryClass) && (e.openLibraryWork() != "" || len(e.Sitelinks) >= knownLinks) {
			books = append(books, id)
		} else {
			stories = append(stories, id)
		}
	}
	if len(books) >= enoughBooks {
		return books
	}
	return append(books, stories...)
}

// partOfList: a work a statement search lists that may stand in the answer
// (not an edition, not a series of its own).
func (s *bookSearch) partOfList(id string) bool {
	e := s.ents[id]
	return e.written() && !e.is(editionClass) && len(e.items("P629")) == 0 && !e.isSeries(false)
}

// byAuthor: the titles asked for, then the author's books by how known they
// are, then the other matches.
func (s *bookSearch) byAuthor(order []string, author string) []hit {
	search := "haswbstatement:P50=" + author
	for _, c := range []string{editionClass, shortStoryClass, "Q11424", scholarlyArticle, "Q191067"} {
		search += " -haswbstatement:P31=" + c
	}
	listed := s.list(search, "incoming_links_desc", nil)
	listed = slices.DeleteFunc(listed, func(id string) bool {
		return !s.partOfList(id) || s.ents[id].is(shortStoryClass) || !slices.Contains(s.ents[id].items("P50"), author)
	})
	slices.SortStableFunc(listed, func(a, b string) int { return cmp.Compare(len(s.ents[b].Sitelinks), len(s.ents[a].Sitelinks)) })
	books := s.enough(listed)

	var hits, rest []hit
	for _, id := range order {
		switch {
		case s.exact(id):
			hits = append(hits, hit{id: id, found: FoundTitle})
		case len(listed) == 0 || !slices.Contains(s.ents[id].items("P50"), author):
			rest = append(rest, hit{id: id, found: FoundTitle})
		}
	}
	for _, id := range books {
		if !slices.ContainsFunc(hits, func(h hit) bool { return h.id == id }) {
			hits = append(hits, hit{id: id, found: FoundAuthor})
		}
	}
	return append(hits, rest...)
}

// seeds are the series to expand: those found, and that of the first book
// asked by its own title.
func (s *bookSearch) seeds(ids, order []string) []seed {
	named := map[string]bool{} // the series the items found are parts of
	for _, id := range ids {
		for _, of := range s.ents[id].items("P179") {
			named[of] = true
		}
	}
	var out []seed
	add := func(x seed) {
		if len(out) < maxSeries && !slices.ContainsFunc(out, func(o seed) bool { return o.id == x.id }) {
			out = append(out, x)
		}
	}
	for _, id := range order {
		e := s.ents[id]
		if of := e.items("P179"); len(of) > 0 && s.exact(id) && !e.isSeries(named[id]) {
			add(seed{id: of[0], by: e.items("P50")})
			break
		}
	}
	for _, id := range ids {
		if s.ents[id].isSeries(named[id]) {
			add(seed{id: id})
		}
	}
	return out
}

// bySeries: the titles asked for, then the parts of the series, then the
// other matches. With no series to expand, the matches in their own order.
func (s *bookSearch) bySeries(ids, order []string) []hit {
	seeds := s.seeds(ids, order)
	var listed []string
	if len(seeds) > 0 {
		var terms, extra []string
		for _, x := range seeds {
			terms = append(terms, "P179="+x.id)
			extra = append(extra, x.id)
		}
		listed = s.list("haswbstatement:"+strings.Join(terms, "|"), "", extra)
	}

	type series struct {
		id    string
		parts []string
	}
	var expanded []series
	for _, x := range seeds {
		var parts []string
		for _, id := range listed {
			e := s.ents[id]
			if id != x.id && slices.Contains(e.items("P179"), x.id) && s.partOfList(id) &&
				(x.by == nil || slices.ContainsFunc(e.items("P50"), func(a string) bool { return slices.Contains(x.by, a) })) {
				parts = append(parts, id)
			}
		}
		if len(parts) > 0 {
			expanded = append(expanded, series{x.id, s.enough(s.inOrder(parts, x.id))})
		}
	}
	// the bigger series first
	slices.SortStableFunc(expanded, func(a, b series) int { return cmp.Compare(len(b.parts), len(a.parts)) })

	var hits, rest []hit
	for _, id := range order {
		if len(expanded) == 0 {
			hits = append(hits, hit{id: id, found: FoundTitle})
			continue
		}
		e := s.ents[id]
		var of string // the expanded series it belongs to
		for _, x := range expanded {
			if id == x.id {
				of = "itself"
				break
			}
			if slices.Contains(e.items("P179"), x.id) {
				of = x.id
				break
			}
		}
		switch {
		case of == "itself": // its parts stand for it
		// a story or a book called as its series takes its place in it
		case s.exact(id) && (of == "" || !sharesTitle(e, s.ents[of])):
			h := hit{id: id, found: FoundTitle, series: of}
			hits = append(hits, h)
		case of == "":
			rest = append(rest, hit{id: id, found: FoundTitle})
		}
	}
	for _, x := range expanded {
		for _, id := range x.parts {
			if slices.ContainsFunc(hits, func(h hit) bool { return h.id == id }) {
				continue
			}
			h := hit{id: id, found: FoundSeries, series: x.id}
			if s.exact(id) {
				h.found = FoundTitle
			}
			hits = append(hits, h)
		}
	}
	return append(hits, rest...)
}

func sharesTitle(a, b entity) bool {
	return slices.ContainsFunc(a.titles(), func(t string) bool { return slices.Contains(b.titles(), t) })
}

// inOrder puts a series' parts in reading order: by their number (P1545),
// those without one before the first numbered part published later; side
// pieces (0.5, 1.5) after them all.
func (s *bookSearch) inOrder(parts []string, series string) []string {
	var numbered, side, rest []string
	num := map[string]float64{}
	for _, id := range parts {
		n, ok := s.ents[id].ordinal(series)
		num[id] = n
		switch {
		case !ok:
			rest = append(rest, id)
		case n >= 1 && n == math.Trunc(n):
			numbered = append(numbered, id)
		default:
			side = append(side, id)
		}
	}
	byNum := func(a, b string) int { return cmp.Compare(num[a], num[b]) }
	slices.SortStableFunc(numbered, byNum)
	slices.SortStableFunc(side, byNum)
	year := func(id string) int { return cmp.Or(s.ents[id].year(), math.MaxInt) }
	slices.SortStableFunc(rest, func(a, b string) int { return cmp.Compare(year(a), year(b)) })
	for _, id := range rest {
		i := slices.IndexFunc(numbered, func(n string) bool { return s.ents[n].year() > year(id) })
		if i < 0 {
			i = len(numbered)
		}
		numbered = slices.Insert(numbered, i, id)
	}
	return append(numbered, side...)
}

// onePerTitle keeps one entry of a title and an author, in the place of the
// first: the better known one (a book before a series of the same name).
func (s *bookSearch) onePerTitle(hits []hit) []hit {
	at := map[string]int{} // author + title -> its entry
	better := func(a, b string) bool {
		x, y := s.ents[a], s.ents[b]
		if xs, ys := x.isSeries(false), y.isSeries(false); xs != ys {
			return ys
		}
		return len(x.Sitelinks) > len(y.Sitelinks)
	}
	var out []hit
	for _, h := range hits {
		e := s.ents[h.id]
		titles := e.titles()
		if t := metadata.NormTitle(s.edRU[h.id]); t != "" {
			titles = append(titles, t)
		}
		var keys []string
		for _, a := range e.items("P50") {
			for _, t := range titles {
				keys = append(keys, a+"\x00"+t)
			}
		}
		i := -1
		for _, k := range keys {
			if j, ok := at[k]; ok {
				i = j
				break
			}
		}
		if i < 0 {
			i = len(out)
			out = append(out, h)
		} else {
			kept := out[i]
			if better(h.id, kept.id) {
				kept.id, h.id = h.id, kept.id
				kept.series = cmp.Or(h.series, kept.series)
			}
			if h.found == FoundTitle {
				kept.found = FoundTitle
			}
			kept.twins = append(kept.twins, h.id)
			out[i] = kept
		}
		for _, k := range keys {
			at[k] = i
		}
	}
	return out
}

// answer reads the authors' names and builds the works of hits.
func (s *bookSearch) answer(hits []hit) ([]Work, error) {
	var authorIDs []string
	for _, h := range hits {
		for _, a := range s.ents[h.id].items("P50") {
			if !slices.Contains(authorIDs, a) {
				authorIDs = append(authorIDs, a)
			}
		}
	}
	authors := map[string]entity{}
	var unread []string
	for _, a := range authorIDs {
		if e, ok := s.ents[a]; ok {
			authors[a] = e
		} else {
			unread = append(unread, a)
		}
	}
	if len(unread) > 0 {
		more, err := s.c.entities(s.ctx, unread, "labels")
		if err != nil {
			return nil, err
		}
		for k, e := range more {
			authors[k] = e
		}
	}
	out := make([]Work, 0, len(hits))
	for _, h := range hits {
		e := s.ents[h.id]
		w := Work{ID: h.id, TitleRU: e.label("ru"), TitleEN: e.label("en"), Year: e.year(), Sitelinks: len(e.Sitelinks),
			OpenLibrary: e.openLibraryWork(), Found: h.found, Series: h.series}
		if t, l := e.title(); t != "" {
			w.Original = t
			if l == "ru" && w.TitleRU == "" {
				w.TitleRU = t
			}
		}
		if w.TitleRU == "" {
			w.TitleRU = s.edRU[h.id]
		}
		for _, id := range h.twins { // what only a twin knows
			w.TitleRU = cmp.Or(w.TitleRU, s.ents[id].label("ru"))
			w.TitleEN = cmp.Or(w.TitleEN, s.ents[id].label("en"))
			w.OpenLibrary = cmp.Or(w.OpenLibrary, s.ents[id].openLibraryWork())
			w.Year = cmp.Or(w.Year, s.ents[id].year())
		}
		for _, a := range e.items("P50") {
			ae := authors[a]
			ru, en := ae.label("ru"), ae.label("en")
			if ru == "" {
				ru = en
			}
			if en == "" {
				en = ru
			}
			if ru != "" {
				w.AuthorsRU = append(w.AuthorsRU, ru)
				w.AuthorsEN = append(w.AuthorsEN, en)
			}
		}
		if w.TitleRU == "" && w.TitleEN == "" && w.Original == "" {
			continue
		}
		out = append(out, w)
	}
	return out, nil
}
