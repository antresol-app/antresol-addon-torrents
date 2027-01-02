// Code copied from the core by tools/corecopy.sh. DO NOT EDIT.

// Package wikidata finds books on Wikidata by a title in any language: the
// catalog of Russian titles Open Library lacks («Шантарам» is not on Open
// Library, Wikidata knows it is «Shantaram» by Gregory David Roberts, Open
// Library work OL19061442W). It also reads the Rotten Tomatoes scores of
// movies and series by their IMDb id (reviews.go).
package wikidata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/metadata"
)

// DefaultMinInterval spaces requests when Client.Limiter is nil (a search
// is up to six requests).
const DefaultMinInterval = 100 * time.Millisecond

const maxRetries = 2 // after HTTP 429 / 503

var retryDelay = 2 * time.Second

// Client talks to the Wikidata API (wbsearchentities, wbgetentities).
type Client struct {
	BaseURL   string // https://www.wikidata.org
	UserAgent string // Wikimedia asks for one with a contact
	HTTP      *http.Client
	Limiter   *metadata.Limiter
	// Enabled (nil: always) is asked before every request: false is
	// «Внешние сервисы» turning Wikidata off, and requests fail with ErrOff.
	Enabled func() bool

	once sync.Once
	lim  *metadata.Limiter
	// addonSem: the addons' pass-through calls (Raw), a budget of their
	// own besides the shared limiter, so their bulk traffic takes at most
	// maxAddonLookups of the limiter's turns at once and the library's
	// enrichment keeps its own
	addonSem chan struct{}
}

// Work is a written work found by a search: the work itself when an edition
// (a translation) matched.
type Work struct {
	ID       string // Q2373810
	TitleRU  string // the Russian label or Russian title, "" = none
	TitleEN  string // the English label, "" = none
	Original string // the title in its own language (P1476), "" = unknown
	// AuthorsRU and AuthorsEN: author names in Russian and English (each
	// falls back to the other language when a label is missing).
	AuthorsRU, AuthorsEN []string
	Year                 int    // first publication (P577), 0 = unknown
	OpenLibrary          string // "/works/OL19061442W" (P648), "" = none
	Sitelinks            int    // Wikipedia articles: how known the work is
	Found                Found  // how the search came to it
	// Series: the series (its item id) the work was listed as a part of,
	// "" = it was not; the parts of one stand in reading order.
	Series string
}

// ErrOff: Wikidata is switched off in the settings («Внешние сервисы»).
var ErrOff = errors.New("wikidata: off in the settings")

// Active reports whether the client asks Wikidata now: set, and not
// switched off (Enabled).
func (c *Client) Active() bool { return c != nil && (c.Enabled == nil || c.Enabled()) }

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
	return metadata.Getter{Service: "wikidata", HTTP: c.HTTP, Limiter: c.limiter(), UserAgent: c.UserAgent,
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
	if !c.Active() {
		return 0, "", nil, ErrOff
	}
	g := c.getter() // initialises addonSem
	return g.RawWithin(ctx, c.addonSem, c.BaseURL, p, q)
}

func (c *Client) get(ctx context.Context, q url.Values, out any) error {
	if !c.Active() {
		return ErrOff
	}
	q.Set("format", "json")
	u := strings.TrimRight(c.BaseURL, "/") + "/w/api.php?" + q.Encode()
	path := "/w/api.php " + q.Get("action")
	var raw json.RawMessage
	if err := c.getter().JSON(ctx, u, path, &raw); err != nil {
		return err
	}
	// a refused request is HTTP 200 with {"error":{"code","info"}}
	var e struct {
		Error *struct {
			Code string `json:"code"`
			Info string `json:"info"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Error != nil {
		return fmt.Errorf("wikidata %s: %s: %s", path, e.Error.Code, e.Error.Info)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &metadata.DecodeError{Service: "wikidata", Path: path, Err: err}
	}
	return nil
}

type snak struct {
	DataValue struct {
		Value any `json:"value"`
	} `json:"datavalue"`
}

type claim struct {
	Mainsnak   snak              `json:"mainsnak"`
	Rank       string            `json:"rank"` // preferred | normal | deprecated
	Qualifiers map[string][]snak `json:"qualifiers"`
}

type entity struct {
	ID        string                              `json:"id"`
	Labels    map[string]struct{ Value string }   `json:"labels"`
	Aliases   map[string][]struct{ Value string } `json:"aliases"`
	Claims    map[string][]claim                  `json:"claims"`
	Sitelinks map[string]json0                    `json:"sitelinks"`
}

// json0 skips a value.
type json0 struct{}

func (json0) UnmarshalJSON([]byte) error { return nil }

func (e entity) label(lang string) string { return strings.TrimSpace(e.Labels[lang].Value) }

// items are the item ids of property p.
func (e entity) items(p string) []string {
	var out []string
	for _, c := range e.Claims[p] {
		if m, ok := c.Mainsnak.DataValue.Value.(map[string]any); ok {
			if id, _ := m["id"].(string); id != "" {
				out = append(out, id)
			}
		}
	}
	return out
}

// str is the first string value of p.
func (e entity) str(p string) string {
	for _, c := range e.Claims[p] {
		if s, ok := c.Mainsnak.DataValue.Value.(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// title is the first monolingual title (P1476): text and language.
func (e entity) title() (string, string) {
	for _, c := range e.Claims["P1476"] {
		if m, ok := c.Mainsnak.DataValue.Value.(map[string]any); ok {
			t, _ := m["text"].(string)
			l, _ := m["language"].(string)
			if t = strings.TrimSpace(t); t != "" {
				return t, l
			}
		}
	}
	return "", ""
}

// year is the earliest year of P577.
func (e entity) year() int {
	y := 0
	for _, c := range e.Claims["P577"] {
		m, ok := c.Mainsnak.DataValue.Value.(map[string]any)
		if !ok {
			continue
		}
		t, _ := m["time"].(string) // "+2003-00-00T00:00:00Z"
		t = strings.TrimPrefix(t, "+")
		if i := strings.IndexByte(t, '-'); i > 0 {
			if n, err := strconv.Atoi(t[:i]); err == nil && n > 0 && (y == 0 || n < y) {
				y = n
			}
		}
	}
	return y
}

// claimsBatch: items whose claims are read in one wbgetentities. A film's
// claims (cast, awards, identifiers) run to a few hundred KB: fifty of them
// overran the answer limit (metadata.MaxRaw), the cut JSON failed every
// franchise pass of a big library.
const claimsBatch = 10

func (c *Client) entities(ctx context.Context, ids []string, props string) (map[string]entity, error) {
	out := map[string]entity{}
	batch := 50
	if props == "claims" { // the franchise walk; a book search asks for twelve at most
		batch = claimsBatch
	}
	for len(ids) > 0 {
		n := min(len(ids), batch)
		if err := c.entitiesPart(ctx, ids[:n], props, out); err != nil {
			return nil, err
		}
		ids = ids[n:]
	}
	return out, nil
}

// entitiesPart reads ids into out; an answer cut at metadata.MaxRaw (items
// with thousands of claims: a big franchise's own item, a much-awarded
// film) is asked again in halves, down to one item a time.
func (c *Client) entitiesPart(ctx context.Context, ids []string, props string, out map[string]entity) error {
	var raw struct {
		Entities map[string]entity `json:"entities"`
	}
	q := url.Values{"action": {"wbgetentities"}, "ids": {strings.Join(ids, "|")}, "props": {props}, "languages": {"ru|en"}}
	if err := c.get(ctx, q, &raw); err != nil {
		var de *metadata.DecodeError
		if len(ids) > 1 && ctx.Err() == nil && (errors.As(err, &de) || errors.Is(err, metadata.ErrTooLarge)) {
			h := len(ids) / 2
			if err := c.entitiesPart(ctx, ids[:h], props, out); err != nil {
				return err
			}
			return c.entitiesPart(ctx, ids[h:], props, out)
		}
		return err
	}
	for k, e := range raw.Entities {
		out[k] = e
	}
	return nil
}
