// Code copied from the core by tools/corecopy.sh. DO NOT EDIT.

// Package openlibrary is a minimal Open Library client (search, works,
// covers) and the book and audiobook enricher built on it.
package openlibrary

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata"
)

// DefaultMinInterval spaces requests when Client.Limiter is nil (Open
// Library asks for moderation; 2 requests per second).
const DefaultMinInterval = 500 * time.Millisecond

const (
	maxRetries   = 3 // after HTTP 503 / 429
	searchFields = "key,title,author_name,first_publish_year,cover_i,isbn,language,subject"
)

// retryDelay is the pause before repeating a 503/429 request. A var for tests.
var retryDelay = 2 * time.Second

// ErrNotFound is returned for HTTP 404.
var ErrNotFound = metadata.ErrNotFound

// HTTPError is an answer other than 200 and 404 (after the retries).
type HTTPError = metadata.HTTPError

// Client talks to Open Library. All its requests share Limiter (nil: one
// is created with DefaultMinInterval).
type Client struct {
	BaseURL    string // https://openlibrary.org
	CoversBase string // https://covers.openlibrary.org ("" = no covers)
	UserAgent  string
	HTTP       *http.Client
	Limiter    *metadata.Limiter

	once sync.Once
	lim  *metadata.Limiter
	// addonSem: the addons' pass-through calls (Raw), a budget of their
	// own besides the shared limiter, so their bulk traffic takes at most
	// maxAddonLookups of the limiter's turns at once and the library's
	// enrichment keeps its own
	addonSem chan struct{}
}

// Doc is one search result (a work).
type Doc struct {
	Key       string // "/works/OL27448W"
	Title     string
	Authors   []string
	Year      int // first publish year, 0 = unknown
	CoverID   int // 0 = none
	ISBN      []string
	Languages []string // MARC codes: "rus", "eng"
	Subjects  []string // "Fiction", "Erotica"… (what a kid profile's search filters by)
}

// Work is the part of a work record the enricher uses.
type Work struct {
	Description string
	Subjects    []string
}

func (c *Client) limiter() *metadata.Limiter {
	c.once.Do(func() {
		c.lim = c.Limiter
		if c.lim == nil {
			c.lim = &metadata.Limiter{Interval: DefaultMinInterval}
		}
		c.addonSem = make(chan struct{}, maxAddonLookups)
	})
	return c.lim
}

func (c *Client) getter() metadata.Getter {
	return metadata.Getter{Service: "openlibrary", HTTP: c.HTTP, Limiter: c.limiter(), UserAgent: c.UserAgent,
		Retry:      func(s int) bool { return s == http.StatusServiceUnavailable || s == http.StatusTooManyRequests },
		RetryDelay: retryDelay, MaxRetries: maxRetries}
}

// maxAddonLookups: the addons' pass-through calls in flight at once.
const maxAddonLookups = 2

// Raw is the addons' pass-through: a GET of p (percent-encoded, below
// BaseURL; metadata.SafeRawPath) with q, sent with the client's User-Agent
// through its limiter and retries, waiting on addonSem
// (metadata.Getter.RawWithin). Any status is
// returned as it is; a body over metadata.MaxRaw is an error.
func (c *Client) Raw(ctx context.Context, p string, q url.Values) (status int, contentType string, body []byte, err error) {
	g := c.getter() // initialises addonSem
	return g.RawWithin(ctx, c.addonSem, c.BaseURL, p, q)
}

func (c *Client) get(ctx context.Context, p string, q url.Values, out any) error {
	u := strings.TrimRight(c.BaseURL, "/") + p
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	return c.getter().JSON(ctx, u, p, out)
}

// search runs a search.json query, reading searchFields unless q names
// other fields.
func (c *Client) search(ctx context.Context, q url.Values) ([]Doc, error) {
	if !q.Has("fields") {
		q.Set("fields", searchFields)
	}
	var raw struct {
		Docs []struct {
			Key       string   `json:"key"`
			Title     string   `json:"title"`
			Authors   []string `json:"author_name"`
			Year      int      `json:"first_publish_year"`
			CoverID   int      `json:"cover_i"`
			ISBN      []string `json:"isbn"`
			Languages []string `json:"language"`
			Subjects  []string `json:"subject"`
		} `json:"docs"`
	}
	if err := c.get(ctx, "/search.json", q, &raw); err != nil {
		return nil, err
	}
	out := make([]Doc, 0, len(raw.Docs))
	for _, d := range raw.Docs {
		out = append(out, Doc(d))
	}
	return out, nil
}

// Search looks a work up by title and author ("" = any author).
func (c *Client) Search(ctx context.Context, title, author string) ([]Doc, error) {
	q := url.Values{"title": {title}, "limit": {"5"}}
	if author = strings.TrimSpace(author); author != "" {
		q.Set("author", author)
	}
	return c.search(ctx, q)
}

// SearchQ runs a free-text search (the user's query).
func (c *Client) SearchQ(ctx context.Context, q string) ([]Doc, error) {
	return c.search(ctx, url.Values{"q": {q}, "limit": {"10"}})
}

// workFields are what a work lookup (Works) reads: no subjects and no
// covers, which are long for a well-known work.
const workFields = "key,title,author_name,isbn"

// Works finds the works of an edition's ISBN (isbn:…), else of a title and
// an author, with the ISBNs of all their editions (translations included:
// the work of a Penguin «The Master and Margarita» lists the Russian
// editions too). At most three.
func (c *Client) Works(ctx context.Context, title, author, isbn string) ([]Doc, error) {
	q := url.Values{"fields": {workFields}, "limit": {"3"}}
	switch {
	case isbn != "":
		q.Set("q", "isbn:"+isbn)
	case strings.TrimSpace(title) != "":
		q.Set("title", strings.TrimSpace(title))
		if author = strings.TrimSpace(author); author != "" {
			q.Set("author", author)
		}
	default:
		return []Doc{}, nil
	}
	var raw struct {
		Docs []struct {
			Key     string   `json:"key"`
			Title   string   `json:"title"`
			Authors []string `json:"author_name"`
			ISBN    []string `json:"isbn"`
		} `json:"docs"`
	}
	if err := c.get(ctx, "/search.json", q, &raw); err != nil {
		return nil, err
	}
	out := make([]Doc, 0, len(raw.Docs))
	for _, d := range raw.Docs {
		out = append(out, Doc{Key: d.Key, Title: d.Title, Authors: d.Authors, ISBN: d.ISBN})
	}
	return out, nil
}

var workKey = regexp.MustCompile(`^(?:/works/)?(OL\d+W)$`)

// Work fetches a work record by its key ("/works/OL1W" or "OL1W").
// Description may be a string or a {"type","value"} object upstream.
func (c *Client) Work(ctx context.Context, key string) (Work, error) {
	m := workKey.FindStringSubmatch(strings.TrimSpace(key))
	if m == nil {
		return Work{}, fmt.Errorf("openlibrary: bad work key %q", key)
	}
	var raw struct {
		Description json.RawMessage `json:"description"`
		Subjects    []string        `json:"subjects"`
	}
	if err := c.get(ctx, "/works/"+m[1]+".json", nil, &raw); err != nil {
		return Work{}, err
	}
	w := Work{Subjects: raw.Subjects}
	var s string
	if json.Unmarshal(raw.Description, &s) != nil {
		var obj struct {
			Value string `json:"value"`
		}
		if json.Unmarshal(raw.Description, &obj) == nil {
			s = obj.Value
		}
	}
	w.Description = strings.TrimSpace(s)
	return w, nil
}

// CoverURL is the large cover of a cover id, "" without CoversBase or id.
// default=false makes a missing cover a 404 instead of a placeholder.
func (c *Client) CoverURL(coverID int) string {
	if c.CoversBase == "" || coverID <= 0 {
		return ""
	}
	return strings.TrimRight(c.CoversBase, "/") + "/b/id/" + strconv.Itoa(coverID) + "-L.jpg?default=false"
}

// coverFields are what a cover lookup reads.
const coverFields = "key,title,author_name,first_publish_year,cover_i"

// Bounds of the cover lookups: the works of one WorkCovers request, and the
// results of a CoverByTitle search.
const (
	coverKeys    = 100
	coverResults = 20
)

// WorkCovers is the cover id and first publish year of many works in one
// request, by work key ("/works/OL1W"); keys may also be "OL1W", anything
// else is skipped. A work's cover is its own or one of its editions'; 0:
// neither has one. A key with no entry in the answer is not in the search
// index (a work merged into another, often): CoverByTitle finds it. At most
// coverKeys keys are asked.
func (c *Client) WorkCovers(ctx context.Context, keys []string) (map[string]Doc, error) {
	var want []string
	for _, k := range keys {
		m := workKey.FindStringSubmatch(strings.TrimSpace(k))
		if m == nil || len(want) == coverKeys || slices.Contains(want, "/works/"+m[1]) {
			continue
		}
		want = append(want, "/works/"+m[1])
	}
	out := map[string]Doc{}
	if len(want) == 0 {
		return out, nil
	}
	docs, err := c.search(ctx, url.Values{"q": {"key:(" + strings.Join(want, " OR ") + ")"},
		"fields": {"key,cover_i,first_publish_year"}, "limit": {strconv.Itoa(len(want))}})
	if err != nil {
		return nil, err
	}
	for _, d := range docs {
		d.CoverID = max(d.CoverID, 0)
		out[d.Key] = d
	}
	return out, nil
}

// CoverByTitle finds a work with a cover by its original title and author
// ("" = any): one of that title, accents aside; else one of the same
// author's whose title holds it (a volume of a series is often listed as
// «Saga 2. Title»). A title of one word is held by its sequels too, so only
// a longer one is looked for inside others. false: none has a cover.
func (c *Client) CoverByTitle(ctx context.Context, title, author string) (Doc, bool, error) {
	title, author = strings.TrimSpace(title), strings.TrimSpace(author)
	want := fold(title)
	if want == "" {
		return Doc{}, false, nil
	}
	q := url.Values{"title": {title}, "fields": {coverFields}, "limit": {strconv.Itoa(coverResults)}}
	if author != "" {
		q.Set("author", author)
	}
	docs, err := c.search(ctx, q)
	if err != nil {
		return Doc{}, false, err
	}
	for _, d := range docs {
		if d.CoverID > 0 && fold(d.Title) == want {
			return d, true, nil
		}
	}
	if !strings.Contains(want, " ") {
		return Doc{}, false, nil
	}
	ours := []string{fold(author)}
	if last, first, ok := strings.Cut(author, ","); ok { // «Surname, Name»
		ours = []string{fold(first + " " + last)}
	}
	for _, d := range docs {
		theirs := make([]string, len(d.Authors))
		for i, a := range d.Authors {
			if last, first, ok := strings.Cut(a, ","); ok {
				a = first + " " + last
			}
			theirs[i] = fold(a)
		}
		if d.CoverID > 0 && strings.Contains(" "+fold(d.Title)+" ", " "+want+" ") && surnameMatch(ours, theirs) {
			return d, true, nil
		}
	}
	return Doc{}, false, nil
}

// fold is a title or a name normalised for comparing spellings: as
// metadata.NormTitle, without the accents of Latin letters («й» stays).
func fold(s string) string {
	var b strings.Builder
	latin := false
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		if unicode.Is(unicode.Mn, r) {
			if !latin {
				b.WriteRune(r)
			}
			continue
		}
		latin = unicode.Is(unicode.Latin, r)
		switch r { // letters NFD does not take apart
		case 'ł':
			r = 'l'
		case 'ø':
			r = 'o'
		case 'đ':
			r = 'd'
		}
		b.WriteRune(r)
	}
	return metadata.NormTitle(b.String())
}

// patronymic reports a Russian patronymic ("Николаевич", "Ивановна"): in
// "Толстой Лев Николаевич" the surname is then the first word.
func patronymic(w string) bool {
	for _, s := range []string{"ович", "евич", "ич", "овна", "евна", "ична", "инична"} {
		if strings.HasSuffix(w, s) && utf8.RuneCountInString(w) > utf8.RuneCountInString(s)+2 {
			return true
		}
	}
	return false
}

// ourSurnames are the possible surnames in the item's author names. The
// last word always counts ("Лев Толстой", "Л. Н. Толстой"); the first word
// only where it is a surname by shape: a two-word "Толстой Лев", or
// "Толстой Лев Николаевич" ending in a patronymic. Initials never count.
func ourSurnames(authors []string) map[string]bool {
	out := map[string]bool{}
	add := func(s string) {
		if utf8.RuneCountInString(s) > 1 {
			out[s] = true
		}
	}
	for _, a := range authors {
		w := strings.Fields(metadata.NormTitle(a))
		if len(w) == 0 {
			continue
		}
		add(w[len(w)-1])
		if len(w) == 2 || (len(w) >= 3 && patronymic(w[len(w)-1])) {
			add(w[0])
		}
	}
	return out
}

// theirSurname is the surname of an Open Library author name: before the
// comma of "Толстой, Лев", else the last word.
func theirSurname(a string) string {
	if i := strings.Index(a, ","); i > 0 {
		a = a[:i]
	}
	w := strings.Fields(metadata.NormTitle(a))
	if len(w) == 0 {
		return ""
	}
	return w[len(w)-1]
}

func surnameMatch(ours, theirs []string) bool {
	set := ourSurnames(ours)
	for _, a := range theirs {
		if s := theirSurname(a); utf8.RuneCountInString(s) > 1 && set[s] {
			return true
		}
	}
	return false
}
