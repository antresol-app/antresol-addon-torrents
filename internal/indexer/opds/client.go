// Package opds reads OPDS 1.x catalogs (Flibusta and the like) as an
// acquisition source: search through the catalog's OpenSearch template,
// entries with their direct download links.
package opds

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/version"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// maxFeedBytes limits one response: a feed page, an OpenSearch description.
const maxFeedBytes = 8 << 20

// MaxPages is how many pages of one query's results are read.
const MaxPages = 3

// Error is a failure with a Russian message for the sources screen; Is
// matches the sentinel it was made from.
type Error struct {
	Msg  string
	Err  error
	kind *Error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Msg + ": " + e.Err.Error()
	}
	return e.Msg
}

func (e *Error) Unwrap() error { return e.Err }

func (e *Error) Is(t error) bool {
	k := e.kind
	if k == nil {
		k = e
	}
	return t == error(k)
}

func wrap(kind *Error, err error) error { return &Error{Msg: kind.Msg, Err: err, kind: kind} }

// Errors of a catalog.
var (
	ErrBadURL     = &Error{Msg: "Неверный адрес каталога: нужен адрес вида https://…"}
	ErrPrivate    = &Error{Msg: "Адрес ведёт в домашнюю сеть или на сам сервер. Если так и задумано, включите «Разрешить адреса домашней сети» в настройках источника."}
	ErrNotCatalog = &Error{Msg: "По этому адресу нет OPDS-каталога. Проверьте адрес — обычно он заканчивается на /opds."}
	ErrAuth       = &Error{Msg: "Каталог не принял логин и пароль."}
	ErrNoSearch   = &Error{Msg: "Каталог не поддерживает поиск."}
	ErrTooLarge   = &Error{Msg: "Каталог прислал слишком большой ответ."}
	ErrStatus     = &Error{Msg: "Каталог ответил ошибкой. Возможно, он временно недоступен."}
	// ErrForeignHost: the catalog points at another site (searches and
	// downloads stay on the catalog's host).
	ErrForeignHost = &Error{Msg: "Каталог ссылается на другой сайт"}
)

// AcqLink is a download link of an entry (Href is absolute).
type AcqLink struct {
	Href, Type string
	Size       int64
}

// Entry is a book of a result feed. Details is its web page (absolute),
// Lang its dc:language. Author is Authors joined. Cover is the address of
// its picture ("" = none), the full one before the thumbnail.
type Entry struct {
	Title, Author, ID, Details string
	Authors                    []string
	Lang, Cover                string
	Links                      []AcqLink
}

// Client reads one catalog. HTTP should come from NewHTTPClient (nil: one
// that refuses the home network).
type Client struct {
	URL, Username, Password string
	HTTP                    *http.Client
	// Gate, when set (a channel of capacity 1), is held for each request:
	// clients that share it ask the catalog one thing at a time.
	Gate chan struct{}
	// Hang is how long a request may take before it is given up and tried
	// once more, with twice the time (0: hangAfter).
	Hang time.Duration
}

// hangAfter: a catalog that has not answered by then is likely stuck on
// that request, and answers the same one asked again.
const hangAfter = 15 * time.Second

// Atom as OPDS catalogs send it (tags match any namespace).
type atomLink struct {
	Rel    string `xml:"rel,attr"`
	Href   string `xml:"href,attr"`
	Type   string `xml:"type,attr"`
	Length string `xml:"length,attr"`
}

type atomEntry struct {
	Title   string `xml:"title"`
	ID      string `xml:"id"`
	Authors []struct {
		Name string `xml:"name"`
	} `xml:"author"`
	Lang  string     `xml:"language"`
	Links []atomLink `xml:"link"`
}

type atomFeed struct {
	XMLName xml.Name
	Links   []atomLink  `xml:"link"`
	Entries []atomEntry `xml:"entry"`
}

type openSearch struct {
	XMLName xml.Name
	URLs    []struct {
		Type     string `xml:"type,attr"`
		Template string `xml:"template,attr"`
	} `xml:"Url"`
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return NewHTTPClient(false)
}

// base is the catalog root URL, checked.
func (c *Client) base() (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(c.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, ErrBadURL
	}
	return u, nil
}

// site is a catalog as reached: the configured root URL (the only host the
// login goes to) and the catalog's host, the host of the root feed after
// redirects (a mirror, www.). Documents linked from the catalog must be on
// one of the two; redirects may go anywhere (the address guard and the
// https→http refusal apply on every hop).
type site struct {
	root *url.URL
	host string
}

func (st *site) allowed(u *url.URL) bool {
	h := u.Hostname()
	return strings.EqualFold(h, st.root.Hostname()) || (st.host != "" && strings.EqualFold(h, st.host))
}

// Host is the catalog's host after redirects ("" before the root feed was
// read).
func (t Template) Host() string {
	if t.site == nil {
		return ""
	}
	return t.site.host
}

// get fetches one document of at most maxFeedBytes and returns it with its
// final URL (relative links resolve against it). It waits for the Gate, and
// asks a second time when the first answer does not come (Hang) or its
// connection fails; what the catalog did answer is final.
func (c *Client) get(ctx context.Context, st *site, u *url.URL) ([]byte, *url.URL, error) {
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, nil, ErrBadURL
	}
	if !st.allowed(u) {
		return nil, nil, ErrForeignHost
	}
	if c.Gate != nil {
		select {
		case c.Gate <- struct{}{}:
			defer func() { <-c.Gate }()
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	hang := c.Hang
	if hang <= 0 {
		hang = hangAfter
	}
	for attempt := 1; ; attempt++ {
		actx, cancel := context.WithTimeout(ctx, time.Duration(attempt)*hang)
		body, final, err := c.fetch(actx, st, u)
		hung := errors.Is(actx.Err(), context.DeadlineExceeded)
		cancel()
		var said *Error
		if err != nil && (hung || !errors.As(err, &said)) && ctx.Err() == nil && attempt == 1 {
			continue
		}
		return body, final, err
	}
}

// fetch is one attempt of get.
func (c *Client) fetch(ctx context.Context, st *site, u *url.URL) ([]byte, *url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, wrap(ErrBadURL, err)
	}
	req.Header.Set("Accept", "application/atom+xml, application/opensearchdescription+xml;q=0.9, application/xml;q=0.8, */*;q=0.5")
	req.Header.Set("User-Agent", version.UserAgent)
	credHost := st.root.Hostname()
	if c.Username != "" && strings.EqualFold(u.Hostname(), credHost) {
		// an https catalog behind a proxy often links its own pages by http:
		// the login does not go in the clear
		if st.root.Scheme == "https" && u.Scheme == "http" {
			req.URL.Scheme, req.URL.Host, req.Host = "https", st.root.Host, st.root.Host
		}
		req.SetBasicAuth(c.Username, c.Password)
	}
	resp, err := SameSite(c.http(), credHost, false).Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, nil, ErrAuth
	case resp.StatusCode != http.StatusOK:
		return nil, nil, wrap(ErrStatus, fmt.Errorf("HTTP %d", resp.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFeedBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(body) > maxFeedBytes {
		return nil, nil, ErrTooLarge
	}
	final := u
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL
	}
	return body, final, nil
}

// decode parses XML; non-UTF-8 documents are read as Windows-1251 (the
// only other charset Russian catalogs use).
func decode(body []byte, v any) error {
	d := xml.NewDecoder(bytes.NewReader(body))
	d.Strict = false
	d.CharsetReader = func(label string, in io.Reader) (io.Reader, error) {
		switch strings.ToLower(label) {
		case "windows-1251", "cp1251":
			return charmap.Windows1251.NewDecoder().Reader(in), nil
		case "utf-8", "utf8", "":
			return in, nil
		}
		return nil, fmt.Errorf("charset %s", label)
	}
	return d.Decode(v)
}

func (c *Client) feed(ctx context.Context, st *site, u *url.URL) (atomFeed, *url.URL, error) {
	body, final, err := c.get(ctx, st, u)
	if err != nil {
		return atomFeed{}, nil, err
	}
	var f atomFeed
	if err := decode(body, &f); err != nil || f.XMLName.Local != "feed" {
		if err == nil {
			err = fmt.Errorf("root element %q", f.XMLName.Local)
		}
		return atomFeed{}, nil, wrap(ErrNotCatalog, err)
	}
	return f, final, nil
}

// open reads the root feed; the host it ends on becomes the catalog's.
func (c *Client) open(ctx context.Context) (*site, atomFeed, *url.URL, error) {
	root, err := c.base()
	if err != nil {
		return nil, atomFeed{}, nil, err
	}
	st := &site{root: root}
	f, final, err := c.feed(ctx, st, root)
	if err != nil {
		return nil, atomFeed{}, nil, err
	}
	st.host = final.Hostname()
	return st, f, final, nil
}

// CatalogHost reads the root feed and returns the catalog's host after
// redirects.
func (c *Client) CatalogHost(ctx context.Context) (string, error) {
	st, _, _, err := c.open(ctx)
	if err != nil {
		return "", err
	}
	return st.host, nil
}

// Template is a catalog's search template, found once for several queries
// and safe to share between them.
type Template struct {
	site  *site
	state *templateState
}

// templateState: the search in use, and the OpenSearch descriptions kept
// for when the preferred Atom search fails.
type templateState struct {
	mu    sync.Mutex
	cur   searchTemplate
	spare []atomLink
	root  *url.URL
}

// Template reads the root feed's search link: an Atom template, or an
// OpenSearch description.
func (c *Client) Template(ctx context.Context) (Template, error) {
	st, f, final, err := c.open(ctx)
	if err != nil {
		return Template{}, err
	}
	state, err := c.template(ctx, st, final, f)
	if err != nil {
		return Template{}, err
	}
	return Template{st, state}, nil
}

// Page is one page of a search's results; Next leads to the following one
// (nil: none).
type Page struct {
	Entries []Entry
	Next    *url.URL
}

// Page reads the first page of the results of q. When the preferred search
// of the catalog fails, its OpenSearch description's is tried, and kept if
// it answers.
func (c *Client) Page(ctx context.Context, t Template, q string) (Page, error) {
	if t.site == nil {
		return Page{}, ErrNoSearch
	}
	t.state.mu.Lock()
	cur, spare, root := t.state.cur, t.state.spare, t.state.root
	t.state.mu.Unlock()
	p, err := c.first(ctx, t.site, cur, q)
	if err == nil || len(spare) == 0 || ctx.Err() != nil || errors.Is(err, ErrAuth) {
		return p, err
	}
	other, derr := c.described(ctx, t.site, root, spare)
	if derr != nil || other.template == "" {
		return p, err
	}
	p, err = c.first(ctx, t.site, other, q)
	if err == nil {
		t.state.mu.Lock()
		t.state.cur, t.state.spare = other, nil
		t.state.mu.Unlock()
	}
	return p, err
}

// first reads the first page of q by tmpl; a navigation answer («search
// books» / «search authors») is followed to the books.
func (c *Client) first(ctx context.Context, st *site, tmpl searchTemplate, q string) (Page, error) {
	u, err := url.Parse(fillTemplate(tmpl.template, q))
	if err != nil {
		return Page{}, wrap(ErrNoSearch, err)
	}
	p, books, err := c.page(ctx, st, tmpl.base.ResolveReference(u))
	if err == nil && len(p.Entries) == 0 && books != nil {
		p, _, err = c.page(ctx, st, books)
	}
	return p, err
}

// NextPage reads the page a Page's Next leads to.
func (c *Client) NextPage(ctx context.Context, t Template, next *url.URL) (Page, error) {
	if t.site == nil || next == nil {
		return Page{}, ErrNoSearch
	}
	p, _, err := c.page(ctx, t.site, next)
	return p, err
}

// page reads one result feed; books is its «search books» link.
func (c *Client) page(ctx context.Context, st *site, u *url.URL) (Page, *url.URL, error) {
	f, cur, err := c.feed(ctx, st, u)
	if err != nil {
		return Page{}, nil, err
	}
	var p Page
	for _, e := range f.Entries {
		if ent, ok := entryOf(cur, e); ok {
			p.Entries = append(p.Entries, ent)
		}
	}
	for _, l := range f.Links {
		if l.Rel == "next" && l.Href != "" {
			if nu, err := cur.Parse(l.Href); err == nil {
				p.Next = nu
			}
			break
		}
	}
	books, _ := bookSearchLink(cur, f)
	return p, books, nil
}

// SearchWith reads the result feed of q for up to 3 pages (rel="next").
func (c *Client) SearchWith(ctx context.Context, t Template, q string) ([]Entry, error) {
	var out []Entry
	seen := map[string]bool{}
	p, err := c.Page(ctx, t, q)
	if err != nil {
		return nil, err
	}
	for page := 1; ; page++ {
		for _, e := range p.Entries {
			key := e.ID
			if key == "" {
				key = e.Links[0].Href
			}
			if !seen[key] {
				seen[key] = true
				out = append(out, e)
			}
		}
		if p.Next == nil || page >= MaxPages {
			return out, nil
		}
		if p, err = c.NextPage(ctx, t, p.Next); err != nil {
			return out, nil // later pages are a bonus
		}
	}
}

type searchTemplate struct {
	template string
	base     *url.URL
}

// template finds the search links of the root feed (read from rootURL). An
// Atom search of the searchTerm kind is preferred, asked for books: it
// answers without the description, and on the catalogs that have both it is
// much the faster one. Else the OpenSearch description's, then the Atom one.
func (c *Client) template(ctx context.Context, st *site, rootURL *url.URL, f atomFeed) (*templateState, error) {
	var osd, atom []atomLink
	for _, l := range f.Links {
		if l.Rel != "search" || l.Href == "" {
			continue
		}
		if strings.Contains(l.Type, "opensearchdescription") {
			osd = append(osd, l)
		} else if strings.Contains(l.Href, "{searchTerms}") {
			atom = append(atom, l)
		}
	}
	for _, l := range atom {
		if href, ok := booksSearch(l.Href); ok {
			return &templateState{cur: searchTemplate{href, rootURL}, spare: osd, root: rootURL}, nil
		}
	}
	found, err := c.described(ctx, st, rootURL, osd)
	if err != nil && len(atom) == 0 {
		return nil, err
	}
	if found.template == "" {
		if len(atom) == 0 {
			return nil, ErrNoSearch
		}
		found = searchTemplate{atom[0].Href, rootURL}
	}
	return &templateState{cur: found}, nil
}

// booksSearch is an Atom template of the «?searchTerm=» kind asked for books
// alone (searchType=books): without it such a catalog answers with a choice
// of what to search, or not at all.
func booksSearch(href string) (string, bool) {
	if !strings.Contains(href, "searchTerm={searchTerms}") {
		return "", false
	}
	if !strings.Contains(href, "searchType=") {
		href += "&searchType=books"
	}
	return href, true
}

// described is the search template of the first OpenSearch description of
// osd that has one ("" when none has).
func (c *Client) described(ctx context.Context, st *site, rootURL *url.URL, osd []atomLink) (searchTemplate, error) {
	for _, l := range osd {
		u, err := rootURL.Parse(l.Href)
		if err != nil {
			continue
		}
		body, final, err := c.get(ctx, st, u)
		if err != nil {
			return searchTemplate{}, err
		}
		var d openSearch
		if decode(body, &d) != nil {
			continue
		}
		best := ""
		for _, x := range d.URLs {
			if !strings.Contains(x.Template, "{searchTerms}") {
				continue
			}
			if strings.Contains(x.Type, "atom") {
				best = x.Template
				break
			}
			if best == "" {
				best = x.Template
			}
		}
		if best != "" {
			return searchTemplate{best, final}, nil
		}
	}
	return searchTemplate{}, nil
}

var reOptionalParam = regexp.MustCompile(`\{[A-Za-z:]+\?\}`)

// fillTemplate puts q into {searchTerms} and drops optional parameters.
func fillTemplate(t, q string) string {
	t = strings.ReplaceAll(t, "{searchTerms}", url.QueryEscape(q))
	t = strings.ReplaceAll(t, "{startPage}", "1")
	t = strings.ReplaceAll(t, "{count}", "50")
	return reOptionalParam.ReplaceAllString(t, "")
}

// bookSearchLink is the «search books» entry of a navigation answer.
func bookSearchLink(cur *url.URL, f atomFeed) (*url.URL, bool) {
	for _, e := range f.Entries {
		for _, l := range e.Links {
			if strings.Contains(l.Href, "searchType=books") {
				if u, err := cur.Parse(l.Href); err == nil {
					return u, true
				}
			}
		}
	}
	return nil, false
}

// coverRel ranks the links of an entry's picture.
var coverRel = map[string]int{
	"http://opds-spec.org/image": 2, "http://opds-spec.org/cover": 2, "x-stanza-cover-image": 2,
	"http://opds-spec.org/image/thumbnail": 1, "http://opds-spec.org/thumbnail": 1, "x-stanza-cover-image-thumbnail": 1,
}

// entryOf converts an entry with acquisition links (relative to cur).
func entryOf(cur *url.URL, e atomEntry) (Entry, bool) {
	out := Entry{Title: clean(e.Title), ID: strings.TrimSpace(e.ID), Lang: strings.ToLower(strings.TrimSpace(e.Lang))}
	var authors []string
	for _, a := range e.Authors {
		if n := clean(a.Name); n != "" {
			authors = append(authors, n)
		}
	}
	out.Author, out.Authors = strings.Join(authors, ", "), authors
	cover := 0 // rank of out.Cover: 2 = the picture, 1 = its thumbnail
	for _, l := range e.Links {
		u, err := cur.Parse(strings.TrimSpace(l.Href))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		switch {
		case strings.HasPrefix(l.Rel, "http://opds-spec.org/acquisition"):
			size, _ := strconv.ParseInt(l.Length, 10, 64)
			out.Links = append(out.Links, AcqLink{Href: u.String(), Type: strings.ToLower(strings.TrimSpace(l.Type)), Size: max(size, 0)})
		case l.Rel == "alternate" && strings.Contains(l.Type, "html") && out.Details == "":
			out.Details = u.String()
		case coverRel[l.Rel] > cover:
			cover, out.Cover = coverRel[l.Rel], u.String()
		}
	}
	return out, len(out.Links) > 0 && out.Title != ""
}

func clean(s string) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	return strings.Join(strings.Fields(s), " ")
}

// Formats: an acquisition type → format name, in order of preference.
type Formats []struct{ Format, Type string }

// BookFormats: EPUB > FB2 > MOBI > PDF (what the book scanner opens).
var BookFormats = Formats{
	{"EPUB", "application/epub+zip"},
	{"FB2", "application/x-fictionbook+xml"}, {"FB2", "application/fb2+zip"}, {"FB2", "application/x-zip-compressed-fb2"},
	{"FB2", "application/fb2"}, {"FB2", "text/fb2+xml"},
	{"MOBI", "application/x-mobipocket-ebook"}, {"AZW3", "application/x-mobi8-ebook"}, {"AZW3", "application/vnd.amazon.ebook"},
	{"PDF", "application/pdf"},
}

// ComicFormats: CBZ > CBR > CB7 (what the comics scanner opens).
var ComicFormats = Formats{
	{"CBZ", "application/vnd.comicbook+zip"}, {"CBZ", "application/x-cbz"},
	{"CBR", "application/vnd.comicbook-rar"}, {"CBR", "application/x-cbr"},
	{"CB7", "application/x-cb7"},
}

// mediaType strips parameters ("application/epub+zip; charset=…").
func mediaType(t string) string {
	t, _, _ = strings.Cut(strings.ToLower(t), ";")
	return strings.TrimSpace(t)
}

// FormatOf names the format of an acquisition type ("" = unknown).
func FormatOf(typ string) string {
	t := mediaType(typ)
	for _, fs := range []Formats{BookFormats, ComicFormats} {
		for _, f := range fs {
			if f.Type == t {
				return f.Format
			}
		}
	}
	return ""
}

// Best picks the most preferred link of formats; ok is false when the
// entry has none of them.
func Best(links []AcqLink, formats Formats) (AcqLink, bool) {
	for _, f := range formats {
		for _, l := range links {
			if mediaType(l.Type) == f.Type {
				return l, true
			}
		}
	}
	return AcqLink{}, false
}

// ErrorMessage is the Russian message of a catalog error ("" when err is
// not one: a network failure, a timeout).
func ErrorMessage(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Msg
	}
	return ""
}
