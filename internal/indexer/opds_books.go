package indexer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/version"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer/cardigann"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer/opds"
)

// The household's OPDS catalogs: what every use of them shares (one request
// at a time per catalog, the search template), and what the book search of
// an app reads from them (CatalogBooks, CatalogCover).

const (
	// opdsTimeout bounds one search of an OPDS source, and one question of
	// CatalogBooks that goes on in the background.
	opdsTimeout = 45 * time.Second
	// templateTTL: how long a catalog's search template is trusted.
	templateTTL = time.Hour
	// booksTTL: how long CatalogBooks keeps an answer, booksKept how many.
	booksTTL  = 10 * time.Minute
	booksKept = 64
	// coversKept pictures can be asked for, each of at most coverBytes.
	coversKept = 2000
	coverBytes = 5 << 20
	// coverTimeout bounds one picture, coversAtOnce those read from one
	// catalog at a time.
	coverTimeout = 15 * time.Second
	coversAtOnce = 2
	// pictureBytes of pictures are kept in memory: each app that shows a
	// book asks for its picture, and a catalog at times refuses one.
	pictureBytes = 24 << 20
)

// ErrNoCover: no such picture, or the catalog did not give one.
var ErrNoCover = errors.New("indexer: no cover")

// CatalogBook is a book an OPDS catalog has.
type CatalogBook struct {
	Title, Lang string
	Authors     []string
	// Cover is the key of its picture (CatalogCover), "" = none.
	Cover string
}

// opdsState is what the Manager keeps of its OPDS catalogs; mu guards it.
type opdsState struct {
	mu sync.Mutex
	// channels by source: gates holds one request at a time, asking one
	// CatalogBooks question, pictures a few covers
	gates, asking, pictures map[int64]chan struct{}
	templates               map[string]cachedTemplate
	books                   map[string]*bookFlight
	latest                  map[int64]string // source -> its newest question
	answers                 map[string]*catalogAnswer
	newest                  map[int64]*catalogAnswer // source -> its newest release question
	reading                 map[int64]chan struct{}  // one release question at a time
	pages                   map[string]*titlePage
	covers                  map[string]catalogCover
	coverKeys               []string // oldest first
	// pictures read lately, pictureBytes of them at most
	seen      map[string]picture
	seenKeys  []string // oldest first
	seenBytes int
}

type cachedTemplate struct {
	t  opds.Template
	at time.Time
}

// bookFlight is one question to one catalog: being asked, or answered.
type bookFlight struct {
	done    chan struct{}
	books   []CatalogBook
	at      time.Time // when answered
	waiters int
}

type picture struct {
	data  []byte
	ctype string
}

type catalogCover struct {
	source int64
	url    string
}

// channelOf is the channel of source id in set, made of size n on first use.
func (m *Manager) channelOf(set *map[int64]chan struct{}, id int64, n int) chan struct{} {
	m.opds.mu.Lock()
	defer m.opds.mu.Unlock()
	if *set == nil {
		*set = map[int64]chan struct{}{}
	}
	c, ok := (*set)[id]
	if !ok {
		c = make(chan struct{}, n)
		(*set)[id] = c
	}
	return c
}

// opdsSearchClient is opdsClient for searching: one request at a time per
// catalog.
func (m *Manager) opdsSearchClient(s Source) *opds.Client {
	c := opdsClient(s)
	c.Gate = m.channelOf(&m.opds.gates, s.ID, 1)
	return c
}

func templateKey(s Source) string {
	sum := sha256.Sum256([]byte(s.Settings["username"] + "\x00" + s.Settings["password"] + "\x00" + s.Settings["allow_local"]))
	return catalogKey(s) + "\x00" + hex.EncodeToString(sum[:8])
}

// opdsTemplate is the search template of s, read once in templateTTL.
func (m *Manager) opdsTemplate(ctx context.Context, s Source, c *opds.Client) (opds.Template, error) {
	key := templateKey(s)
	m.opds.mu.Lock()
	old, ok := m.opds.templates[key]
	m.opds.mu.Unlock()
	if ok && m.now().Sub(old.at) < templateTTL {
		return old.t, nil
	}
	t, err := c.Template(ctx)
	if err != nil {
		return t, err
	}
	rememberCatalogHost(s, t.Host())
	m.opds.mu.Lock()
	defer m.opds.mu.Unlock()
	if m.opds.templates == nil {
		m.opds.templates = map[string]cachedTemplate{}
	}
	m.opds.templates[key] = cachedTemplate{t, m.now()}
	return t, nil
}

// forgetTemplate: a search by it failed, the next one reads it anew.
func (m *Manager) forgetTemplate(s Source) {
	m.opds.mu.Lock()
	defer m.opds.mu.Unlock()
	delete(m.opds.templates, templateKey(s))
}

// catalogLink: a link of the catalog's own site (its configured host, or
// the one its address redirects to). Fetch and the covers refuse others.
func catalogLink(s Source, link string) bool {
	host := ""
	if u, err := url.Parse(strings.TrimSpace(s.Settings["url"])); err == nil {
		host = u.Hostname()
	}
	known, _ := catalogHosts.Load(catalogKey(s))
	catHost, _ := known.(string)
	return cardigann.HostOnSite([]string{link}, host, false) || cardigann.HostOnSite([]string{link}, catHost, false)
}

// CatalogBooks asks every enabled OPDS source for the books titled q, one
// page each, and returns what has answered when ctx ends, in the sources'
// order. A catalog that has not goes on in the background (opdsTimeout), and
// its answer is kept for booksTTL. A failing catalog gives nothing: a search
// of releases is what says how a source is doing.
func (m *Manager) CatalogBooks(ctx context.Context, q string) []CatalogBook {
	q = strings.TrimSpace(q)
	if foldTitle(q) == "" {
		return nil
	}
	all, err := m.Sources(ctx)
	if err != nil {
		m.log.Warn("indexer: catalog books", "err", err)
		return nil
	}
	var sources []Source
	for _, s := range all {
		if isOPDS(s) && s.Enabled && s.FallbackFor == 0 {
			sources = append(sources, s)
		}
	}
	sortSources(sources)
	flights := make([]*bookFlight, len(sources))
	for i, s := range sources {
		flights[i] = m.askBooks(s, q)
	}
	var out []CatalogBook
	for _, f := range flights {
		select {
		case <-f.done:
		case <-ctx.Done():
			select {
			case <-f.done: // answered all the same
			default:
				continue
			}
		}
		out = append(out, f.books...)
	}
	m.opds.mu.Lock()
	for _, f := range flights {
		f.waiters--
	}
	m.opds.mu.Unlock()
	return out
}

// askBooks is the flight of s and q: the one in the air or answered lately,
// else a new one. The caller waits for it (waiters).
func (m *Manager) askBooks(s Source, q string) *bookFlight {
	key := templateKey(s) + "\x00" + foldTitle(q)
	m.opds.mu.Lock()
	defer m.opds.mu.Unlock()
	if m.opds.books == nil {
		m.opds.books, m.opds.latest = map[string]*bookFlight{}, map[int64]string{}
	}
	m.opds.latest[s.ID] = key
	if f, ok := m.opds.books[key]; ok && (f.at.IsZero() || m.now().Sub(f.at) < booksTTL) {
		f.waiters++
		return f
	}
	for len(m.opds.books) >= booksKept {
		oldest, at := "", m.now()
		for k, f := range m.opds.books {
			if !f.at.IsZero() && (oldest == "" || f.at.Before(at)) {
				oldest, at = k, f.at
			}
		}
		if oldest == "" {
			break // all in the air
		}
		delete(m.opds.books, oldest)
	}
	f := &bookFlight{done: make(chan struct{}), waiters: 1}
	m.opds.books[key] = f
	go m.fetchBooks(s, q, key, f)
	return f
}

// fetchBooks answers a flight. It waits for the catalog's turn, and gives up
// a question nobody waits for once a newer one has been asked.
func (m *Manager) fetchBooks(s Source, q, key string, f *bookFlight) {
	defer close(f.done)
	ctx, cancel := context.WithTimeout(context.Background(), m.opdsTimeout)
	defer cancel()
	drop := func() {
		if m.opds.books[key] == f {
			delete(m.opds.books, key)
		}
	}
	turn := m.channelOf(&m.opds.asking, s.ID, 1)
	select {
	case turn <- struct{}{}:
		defer func() { <-turn }()
	case <-ctx.Done():
		m.opds.mu.Lock()
		drop()
		m.opds.mu.Unlock()
		return
	}
	m.opds.mu.Lock()
	if f.waiters == 0 && m.opds.latest[s.ID] != key {
		drop()
		m.opds.mu.Unlock()
		return
	}
	m.opds.mu.Unlock()

	books, err := m.catalogPage(ctx, s, q)
	m.opds.mu.Lock()
	defer m.opds.mu.Unlock()
	if err != nil {
		m.log.Info("indexer: OPDS book search failed", "source", s.Name, "query", q, "err", cardigann.RedactText(err.Error()))
		drop()
		return
	}
	f.books, f.at = books, m.now()
}

// titlePage is the first page a catalog gave for a title; its channel (of
// size 1) is held while the catalog is asked.
type titlePage struct {
	asking chan struct{}
	page   opds.Page
	at     time.Time // zero: none yet; at is guarded by asking
}

// firstPage is the first page of the titles q, asked once in booksTTL: the
// search of an app shows the books, and the step of a card it opens looks for
// the same title again.
func (m *Manager) firstPage(ctx context.Context, s Source, c *opds.Client, t opds.Template, q string) (opds.Page, error) {
	key := templateKey(s) + "\x00" + foldTitle(q)
	m.opds.mu.Lock()
	p, ok := m.opds.pages[key]
	if !ok {
		if m.opds.pages == nil || len(m.opds.pages) >= booksKept {
			m.opds.pages = map[string]*titlePage{} // those in use go on by their own pointer
		}
		p = &titlePage{asking: make(chan struct{}, 1)}
		m.opds.pages[key] = p
	}
	m.opds.mu.Unlock()
	select {
	case p.asking <- struct{}{}:
		defer func() { <-p.asking }()
	case <-ctx.Done():
		return opds.Page{}, ctx.Err()
	}
	if !p.at.IsZero() && m.now().Sub(p.at) < booksTTL && !IsBackground(ctx) {
		return p.page, nil
	}
	page, err := c.Page(ctx, t, q)
	if err != nil {
		if ctx.Err() == nil {
			m.forgetTemplate(s)
		}
		return page, err
	}
	p.page, p.at = page, m.now()
	return page, nil
}

// catalogPage is the books of one page of q's results that a release search
// would offer (a link in a format the library opens, on the catalog's site).
func (m *Manager) catalogPage(ctx context.Context, s Source, q string) ([]CatalogBook, error) {
	c := m.opdsSearchClient(s)
	t, err := m.opdsTemplate(ctx, s, c)
	if err != nil {
		return nil, err
	}
	p, err := m.firstPage(ctx, s, c, t, q)
	if err != nil {
		return nil, err
	}
	var out []CatalogBook
	for _, e := range p.Entries {
		l, ok := opds.Best(e.Links, opds.BookFormats)
		if !ok || !catalogLink(s, l.Href) {
			continue
		}
		b := CatalogBook{Title: e.Title, Lang: e.Lang, Authors: e.Authors}
		if e.Cover != "" && catalogLink(s, e.Cover) {
			b.Cover = m.keepCover(s.ID, e.Cover)
		}
		out = append(out, b)
	}
	return out, nil
}

// keepCover remembers a picture a catalog named and returns its key: only
// these are ever fetched (CatalogCover takes no address).
func (m *Manager) keepCover(source int64, link string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%d\x00%s", source, link))
	key := hex.EncodeToString(sum[:16])
	m.opds.mu.Lock()
	defer m.opds.mu.Unlock()
	if m.opds.covers == nil {
		m.opds.covers = map[string]catalogCover{}
	}
	if _, ok := m.opds.covers[key]; !ok {
		if len(m.opds.coverKeys) >= coversKept {
			delete(m.opds.covers, m.opds.coverKeys[0])
			m.opds.coverKeys = m.opds.coverKeys[1:]
		}
		m.opds.coverKeys = append(m.opds.coverKeys, key)
	}
	m.opds.covers[key] = catalogCover{source, link}
	return key
}

// coverTypes are the pictures passed on (no SVG: it can hold scripts).
var coverTypes = []string{"image/jpeg", "image/png", "image/gif", "image/webp"}

// CatalogCover is the picture of key, as read lately or from its catalog now.
// A failed connection is tried once more.
func (m *Manager) CatalogCover(ctx context.Context, key string) ([]byte, string, error) {
	m.opds.mu.Lock()
	cv, ok := m.opds.covers[key]
	m.opds.mu.Unlock()
	if !ok {
		return nil, "", ErrNoCover
	}
	s, err := m.Get(ctx, cv.source)
	if err != nil || !s.Enabled || !isOPDS(s) || !catalogLink(s, cv.url) {
		return nil, "", ErrNoCover
	}
	if p, ok := m.picture(key); ok {
		return p.data, p.ctype, nil
	}
	turn := m.channelOf(&m.opds.pictures, s.ID, coversAtOnce)
	select {
	case turn <- struct{}{}:
		defer func() { <-turn }()
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	if p, ok := m.picture(key); ok {
		return p.data, p.ctype, nil // read while this one waited its turn
	}
	data, ctype, err := m.readCover(ctx, s, cv.url)
	var broken *url.Error
	if (errors.As(err, &broken) || errors.Is(err, io.ErrUnexpectedEOF)) && ctx.Err() == nil {
		data, ctype, err = m.readCover(ctx, s, cv.url)
	}
	if err != nil {
		return nil, "", err
	}
	m.opds.mu.Lock()
	defer m.opds.mu.Unlock()
	if _, ok := m.opds.seen[key]; !ok {
		if m.opds.seen == nil {
			m.opds.seen = map[string]picture{}
		}
		m.opds.seen[key] = picture{data, ctype}
		m.opds.seenKeys = append(m.opds.seenKeys, key)
		m.opds.seenBytes += len(data)
		for m.opds.seenBytes > pictureBytes {
			old := m.opds.seenKeys[0]
			m.opds.seenKeys = m.opds.seenKeys[1:]
			m.opds.seenBytes -= len(m.opds.seen[old].data)
			delete(m.opds.seen, old)
		}
	}
	return data, ctype, nil
}

func (m *Manager) picture(key string) (picture, bool) {
	m.opds.mu.Lock()
	defer m.opds.mu.Unlock()
	p, ok := m.opds.seen[key]
	return p, ok
}

// readCover reads a picture of catalog s with the client a source's downloads
// use (no home network unless the admin allowed it), on the catalog's login.
// Only a picture of at most coverBytes is returned.
func (m *Manager) readCover(ctx context.Context, s Source, link string) ([]byte, string, error) {
	base, err := url.Parse(strings.TrimSpace(s.Settings["url"]))
	if err != nil {
		return nil, "", ErrNoCover
	}
	ctx, cancel := context.WithTimeout(ctx, coverTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, "", ErrNoCover
	}
	req.Header.Set("User-Agent", version.UserAgent)
	if user := s.Settings["username"]; user != "" && strings.EqualFold(req.URL.Hostname(), base.Hostname()) {
		// an https catalog behind a proxy often names its pictures by http:
		// the login does not go in the clear
		if base.Scheme == "https" && req.URL.Scheme == "http" {
			req.URL.Scheme, req.URL.Host, req.Host = "https", base.Host, base.Host
		}
		req.SetBasicAuth(user, s.Settings["password"])
	}
	resp, err := opds.SameSite(opdsHTTP(s), base.Hostname(), false).Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrNoCover, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("%w: HTTP %d", ErrNoCover, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, coverBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrNoCover, err)
	}
	ctype := http.DetectContentType(data)
	if len(data) > coverBytes || !slices.Contains(coverTypes, ctype) {
		return nil, "", ErrNoCover
	}
	return data, ctype, nil
}
