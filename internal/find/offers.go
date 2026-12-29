package find

// The ways.offers hook: what «Смотреть сейчас» could play of a title or an
// episode, so that an app starts the best way by itself. An offer's ref is
// the watch way's, as x/app/run takes it. Asking changes nothing: nothing is
// added, fetched from peers or remembered.
//
// The answer comes at once: the remembered release, and what a search has
// found so far. The search goes on after the call; the trackers see little
// of it (accounts are banned for flooding):
//
//   - at most one search of a title per offersKeep, whatever episode is
//     asked (another episode of a season is scored from the same answers);
//   - one search at a time, offersQueue waiting, the oldest dropped;
//   - after the searches a person waits for, and with their answers;
//   - no sign-in, no bot check, no release page, no site that failed lately
//     (indexer.ForOffers).

import (
	"context"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/choice"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/i18n"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
	"github.com/antresol-app/antresol/addonkit"
)

const (
	// the core gives the hook 1.5 s: the answer leaves before that
	offersWait   = 1100 * time.Millisecond
	offersLookup = 800 * time.Millisecond
	// how long a search's answer is kept, and how long a title is not
	// searched again
	offersKeep = 30 * time.Minute
	// an empty answer (the next ask reads the sources' answers again, without
	// asking them), one that failed before any source was asked, and that
	// the library has the title
	offersShortKeep    = time.Minute
	offersLibraryKeep  = 5 * time.Minute
	offersSearchBudget = 45 * time.Second
	offersIdleWait     = time.Minute
	// searches waiting for their turn
	offersQueue = 4
	// answers kept at most
	offersEntries = 64
	maxOffers     = 5
)

// OffersDeps are what the hook needs beside the app routes'.
type OffersDeps struct {
	AppDeps
	// PinnedRelease is the release of the title's pin u may see when it
	// holds the episode (followapi.Deps.PinnedRelease). nil: no pins.
	PinnedRelease func(ctx context.Context, u addonkit.User, kind string, tmdbID int64, season, episode int) (choice.Choice, bool, error)
	// InLibrary says the library has the film or the episode: it plays its
	// own file, so no tracker is asked. nil: not known.
	InLibrary func(ctx context.Context, kind string, tmdbID, season, episode int) (bool, error)
	// Facts are a title's running time in minutes and original language
	// (acquire.Service.TitleFacts). nil: unknown.
	Facts func(ctx context.Context, kind string, tmdbID int) (runtime int, origLang string, err error)
	// Ready says the server has the torrent's file in full
	// (acquire.Service.Ready). nil: unknown.
	Ready func(ih string, season, episode int) bool
	// Idle waits until no search a person waits for runs
	// (indexer.Manager.Idle). nil: nothing to wait for.
	Idle func(ctx context.Context) error
	// Run ends the searches when the addon stops (nil: never).
	Run context.Context
	// Voices is the server's voice-over memory (nil: none is kept or asked).
	Voices Voices
	// Swarm is torrent ih as the engine has it (false: it does not). nil:
	// unknown.
	Swarm func(ih string) (torrent.Status, bool)
	// Playing is what the input plays (watch.Inputs). nil: play.progress
	// does nothing.
	Playing func(inputID string) (Playing, bool)
	// EpisodeFile is the video of torrent ih that names the episode, a file
	// naming no season taken for defaultSeason's
	// (acquire.Service.EpisodeFile). nil: none.
	EpisodeFile func(ctx context.Context, ih string, tmdbID, defaultSeason, season, episode int) (int, bool)
	// Prefetch fetches the start of the file (watch.Deps.Prefetch). nil:
	// no next episode is made ready.
	Prefetch func(ctx context.Context, ih string, idx int) error
	// Wait (default offersWait) and Now (default time.Now): tests.
	Wait time.Duration
	Now  func() time.Time
}

// RegisterOffers answers ways.offers and play.progress on m.
func RegisterOffers(m *addonkit.HookMux, d OffersDeps) {
	o := newOffers(d)
	m.Handle("ways.offers", o.hook)
	m.Handle("play.progress", o.progress)
}

func newOffers(d OffersDeps) *offers {
	if d.Wait == 0 {
		d.Wait = offersWait
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Run == nil {
		d.Run = context.Background()
	}
	return &offers{handlers: handlers{d.Deps}, d: d, entries: map[offerKey]*offerEntry{}, searched: map[offerTitle]time.Time{}}
}

type offerTitle struct {
	kind string
	id   int
}

type offerKey struct {
	offerTitle
	season, episode int
}

// offerEntry is the search of one title or episode and what it found.
// Equal questions share it; offers.mu guards its fields.
type offerEntry struct {
	key   offerKey
	langs []string
	// finished is closed when the search is over (or dropped from the queue)
	finished chan struct{}
	done     bool
	until    time.Time // done: the answer is kept until then
	releases []indexer.ScoredRelease
	studios  []string // the household's favourite ones
	runtime  int
	origLang string
}

type offers struct {
	handlers
	d OffersDeps

	mu      sync.Mutex
	entries map[offerKey]*offerEntry
	// queue: the searches waiting, the oldest first; working: the one that
	// runs them does; current: the title it searches
	queue   []*offerEntry
	working bool
	current offerTitle
	// searched: when a title's sources were last asked
	searched map[offerTitle]time.Time

	heard heardPlays
}

func (o *offers) hook(ctx context.Context, u *addonkit.User, in json.RawMessage) (any, error) {
	began := time.Now()
	var req addonkit.OffersRequest
	if err := json.Unmarshal(in, &req); err != nil {
		return nil, err
	}
	movie := req.Kind == acquire.KindMovie
	if u == nil || u.IsKid || !movie && req.Kind != acquire.KindSeries || req.TMDBID <= 0 || req.TMDBID > 1<<31-1 ||
		req.Season < 0 || req.Season > 10_000 || req.Episode < 0 || req.Episode > 100_000 {
		return nil, nil
	}
	// what x/app/run would not start is not offered
	if o.d.HasMetadata != nil && !o.d.HasMetadata() {
		return nil, nil
	}
	if o.d.HasSources != nil {
		if ok, err := o.d.HasSources(ctx); err != nil || !ok {
			return nil, err
		}
	}
	key := offerKey{offerTitle: offerTitle{kind: req.Kind, id: int(req.TMDBID)}}
	if !movie {
		key.season, key.episode = req.Season, req.Episode
	}
	// before the answers kept: they are not a profile's
	gctx, stop := context.WithTimeout(ctx, offersLookup)
	see, err := o.Rating.Title(gctx, *u, key.kind, key.id)
	stop()
	if err != nil {
		slog.Warn("find: offers: title rating", "kind", key.kind, "tmdbId", key.id, "err", err)
	}
	if !see {
		return nil, nil
	}
	// one film, or one episode: else only the remembered release
	exact := movie || key.season > 0 && key.episode > 0

	lctx, cancel := context.WithTimeout(ctx, offersLookup)
	remembered := o.remembered(lctx, *u, key, exact)
	cancel()

	var found offerEntry
	more := false
	if exact {
		e := o.ask(key, req.Langs)
		t := time.NewTimer(o.d.Wait - time.Since(began))
		defer t.Stop()
		select {
		case <-e.finished:
		case <-t.C:
		case <-ctx.Done():
		}
		o.mu.Lock()
		found, more = *e, !e.done
		o.mu.Unlock()
	}
	list := o.build(i18n.WithLanguage(ctx, u.Lang), *u, req, key, exact, remembered, found)
	if len(list) == 0 && !more {
		return nil, nil
	}
	return addonkit.OffersAnswer{Offers: list, More: more}, nil
}

// remembered is the release «Смотреть сейчас» plays for u without a choice
// (currentLink's order: its own, the household's pinned, the household's
// default), when it holds what is asked; for a series as a whole (exact
// false) the last chosen one.
func (o *offers) remembered(ctx context.Context, u addonkit.User, key offerKey, exact bool) *choice.Choice {
	kind, id, s, e := key.kind, key.id, key.season, key.episode
	warn := func(what string, err error) {
		if err != nil {
			slog.Warn("find: offers: "+what, "kind", kind, "tmdbId", id, "err", err)
		}
	}
	if o.Choices != nil && u.UID != "" {
		var c choice.Choice
		var ok bool
		var err error
		if exact {
			c, ok, err = o.Choices.Own(ctx, kind, id, u.UID, s, e)
		} else {
			c, ok, err = o.Choices.Latest(ctx, kind, id, u.UID)
		}
		warn("own choice", err)
		if ok {
			return &c
		}
	}
	if o.d.PinnedRelease != nil {
		c, ok, err := o.d.PinnedRelease(ctx, u, kind, int64(id), s, e)
		warn("pinned release", err)
		if ok {
			return &c
		}
	}
	if o.Choices != nil {
		var c choice.Choice
		var ok bool
		var err error
		if exact {
			c, ok, err = o.houseDefault(ctx, kind, id, s, e)
		} else {
			c, ok, err = o.Choices.Latest(ctx, kind, id, "")
			ok = ok && !indexer.DolbyVisionOnly(c.ReleaseTitle)
		}
		warn("household's default", err)
		if ok {
			return &c
		}
	}
	return nil
}

// ask is the search of key: the one that runs or waits, the answer kept, or
// a new one.
func (o *offers) ask(key offerKey, langs []string) *offerEntry {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := o.d.Now()
	for k, e := range o.entries {
		if e.done && !now.Before(e.until) {
			delete(o.entries, k)
		}
	}
	for t, at := range o.searched {
		if now.Sub(at) >= offersKeep {
			delete(o.searched, t)
		}
	}
	if e := o.entries[key]; e != nil {
		return e
	}
	for len(o.entries) >= offersEntries {
		var oldest *offerEntry
		for _, e := range o.entries {
			if e.done && (oldest == nil || e.until.Before(oldest.until)) {
				oldest = e
			}
		}
		if oldest == nil {
			break
		}
		delete(o.entries, oldest.key)
	}
	e := &offerEntry{key: key, langs: slices.Clone(langs), finished: make(chan struct{})}
	o.entries[key] = e
	// a title searched lately asks no source: it needs no turn
	if _, lately := o.searched[key.offerTitle]; lately && !o.pending(key.offerTitle) {
		go o.search(e)
		return e
	}
	if len(o.queue) >= offersQueue {
		old := o.queue[0]
		o.queue = o.queue[1:]
		delete(o.entries, old.key)
		old.done = true
		close(old.finished)
	}
	o.queue = append(o.queue, e)
	if !o.working {
		o.working = true
		go o.work()
	}
	return e
}

// pending: a search of the title runs or waits for its turn (under mu).
func (o *offers) pending(t offerTitle) bool {
	return o.current == t || slices.ContainsFunc(o.queue, func(e *offerEntry) bool { return e.key.offerTitle == t })
}

// work runs the waiting searches, one at a time.
func (o *offers) work() {
	for {
		o.mu.Lock()
		if len(o.queue) == 0 {
			o.working = false
			o.mu.Unlock()
			return
		}
		e := o.queue[0]
		o.queue = o.queue[1:]
		o.current = e.key.offerTitle
		o.mu.Unlock()
		o.search(e)
		o.mu.Lock()
		o.current = offerTitle{}
		o.mu.Unlock()
	}
}

// search finds e's releases: the sources are asked unless the title was
// lately, then only their kept answers are scored.
func (o *offers) search(e *offerEntry) {
	ctx, cancel := context.WithTimeout(o.d.Run, offersIdleWait+offersSearchBudget)
	defer cancel()
	keep := offersShortKeep
	defer func() {
		o.mu.Lock()
		defer o.mu.Unlock()
		if len(e.releases) > 0 && keep == offersShortKeep {
			keep = offersKeep
		}
		e.done, e.until = true, o.d.Now().Add(keep)
		close(e.finished)
	}()
	k := e.key
	if o.d.InLibrary != nil {
		have, err := o.d.InLibrary(ctx, k.kind, k.id, k.season, k.episode)
		if err != nil {
			slog.Warn("find: offers: library", "kind", k.kind, "tmdbId", k.id, "err", err)
		}
		if have {
			keep = offersLibraryKeep
			return
		}
	}
	o.mu.Lock()
	_, lately := o.searched[k.offerTitle]
	o.mu.Unlock()
	if !lately {
		if o.d.Idle != nil {
			ictx, stop := context.WithTimeout(ctx, offersIdleWait)
			err := o.d.Idle(ictx)
			stop()
			if err != nil {
				return
			}
		}
		o.mu.Lock()
		o.searched[k.offerTitle] = o.d.Now()
		o.mu.Unlock()
	}
	if o.d.Facts != nil {
		runtime, lang, err := o.d.Facts(ctx, k.kind, k.id)
		if err != nil {
			slog.Debug("find: offers: title", "kind", k.kind, "tmdbId", k.id, "err", err)
		}
		o.mu.Lock()
		e.runtime, e.origLang = runtime, lang
		o.mu.Unlock()
	}
	sctx := indexer.ForOffers(ctx)
	if lately {
		sctx = indexer.CacheOnly(sctx)
	}
	sctx, stop := context.WithTimeout(sctx, offersSearchBudget)
	defer stop()
	take := func(resp indexer.SearchResponse) {
		o.mu.Lock()
		defer o.mu.Unlock()
		e.releases = resp.Releases
		if resp.Prefs != nil {
			e.studios = resp.Prefs.Studios
		}
	}
	resp, err := o.Acquire.Releases(sctx, acquire.ReleaseRequest{TMDBID: k.id, Kind: k.kind, Season: k.season, Episode: k.episode, Langs: e.langs},
		func(p indexer.Progress) { take(p.SearchResponse) })
	if err != nil {
		slog.Info("find: offers: search", "kind", k.kind, "tmdbId", k.id, "err", err)
		if !lately && !errors.Is(err, acquire.ErrSource) && sctx.Err() == nil {
			// no source was asked (TMDB, the sources' list): it may be again
			o.mu.Lock()
			delete(o.searched, k.offerTitle)
			o.mu.Unlock()
		}
		return
	}
	take(resp)
}

// usable are the releases found that may be offered, without the remembered
// one, in the search's order.
func (v offerView) usable(u addonkit.User, remembered *choice.Choice) []indexer.ScoredRelease {
	var list []indexer.ScoredRelease
	for _, r := range v.found.releases {
		switch {
		case r.Direct || releaseLink(r) == "" || remembered != nil && sameRelease(r, *remembered):
		case r.Seeders < indexer.StartSources && !v.ready(r):
		// the server refuses Dolby Vision without a base layer on a
		// screen that does not show it
		case indexer.DolbyVisionOnly(r.Title) && v.req.Caps.DVProfiles != nil && !slices.Contains(v.req.Caps.DVProfiles, 5):
		default:
			list = append(list, r)
		}
	}
	// «Качество вне дома»: nothing taller while there is one within it
	if limit := u.MaxHeight; limit > 0 && slices.ContainsFunc(list, func(r indexer.ScoredRelease) bool { return r.Info.Resolution <= limit }) {
		list = slices.DeleteFunc(list, func(r indexer.ScoredRelease) bool { return r.Info.Resolution > limit })
	}
	return list
}

// build is the answer of what is known: a series' release in the habit's
// voice, the remembered one, then the best of each resolution of those found,
// in the search's order.
func (o *offers) build(ctx context.Context, u addonkit.User, req addonkit.OffersRequest, key offerKey, exact bool, remembered *choice.Choice, found offerEntry) []addonkit.Offer {
	v := offerView{o: o, ctx: ctx, key: key, exact: exact, req: req, found: found}
	out := []addonkit.Offer{}
	filled := map[int]bool{}
	list := v.usable(u, remembered)
	var kept *candidate // the remembered release
	if remembered != nil {
		rel, ok := indexer.ScoredRelease{}, false
		for _, r := range found.releases {
			if sameRelease(r, *remembered) {
				rel, ok = r, true
				break
			}
		}
		if !ok {
			rel = indexer.Named(remembered.ReleaseTitle)
			rel.InfoHash = remembered.InfoHash
		}
		if offer, ok := v.offer(rel, remembered.Link, remembered.SourceID); ok {
			kept = &candidate{rel: rel, link: remembered.Link, src: remembered.SourceID, offer: offer}
		}
	}
	// a series' episode: the release in the habit's voice comes first
	var mine candidate
	habit := false
	if exact && key.kind == acquire.KindSeries && o.d.Voices != nil {
		var cands []candidate
		if c, ok := v.preparedCandidate(u.UID); ok {
			cands = append(cands, c)
		}
		if kept != nil {
			cands = append(cands, *kept)
		}
		for _, r := range list {
			c := candidate{rel: r, link: releaseLink(r), src: r.SourceID}
			var ok bool
			if c.offer, ok = v.offer(r, c.link, c.src); ok {
				cands = append(cands, c)
			}
		}
		hctx, stop := context.WithTimeout(ctx, offersVoiceWait)
		mine, habit = o.inHabit(hctx, u.HistoryUser().ID, key.id, cands)
		stop()
	}
	same := func(r indexer.ScoredRelease, link string) bool {
		h := infoHash(r)
		return habit && (link == mine.link || h != "" && h == infoHash(mine.rel))
	}
	if habit {
		out = append(out, mine.offer)
		list = slices.DeleteFunc(list, func(r indexer.ScoredRelease) bool { return same(r, releaseLink(r)) })
	}
	if kept != nil && !same(kept.rel, kept.link) {
		out = append(out, kept.offer)
		if c := resolutionClass(kept.offer.Height); c != 0 {
			filled[c] = true
		}
	}
	best := map[int]int{} // class -> the first of it in list
	for i, r := range list {
		if c := resolutionClass(r.Info.Resolution); !filled[c] {
			if _, ok := best[c]; !ok {
				best[c] = i
			}
		}
	}
	// a release of no named resolution only when there is no other
	if len(best) > 1 || len(out) > 0 {
		delete(best, 0)
	}
	picks := make([]int, 0, len(best))
	for _, i := range best {
		picks = append(picks, i)
	}
	slices.Sort(picks)
	for _, i := range picks {
		if len(out) >= maxOffers {
			break
		}
		if offer, ok := v.offer(list[i], releaseLink(list[i]), list[i].SourceID); ok {
			out = append(out, offer)
		}
	}
	return out
}

// resolutionClass is the class the server sorts a nominal height in; 0
// unknown.
func resolutionClass(height int) int {
	switch {
	case height <= 0:
		return 0
	case height >= 1700:
		return 2160
	case height >= 900:
		return 1080
	case height >= 600:
		return 720
	}
	return 480
}

func releaseLink(r indexer.ScoredRelease) string {
	if r.Link != "" {
		return r.Link
	}
	return r.Magnet
}

// infoHash is the release's, as its source gave it or its magnet names it
// (hex, lower case; "" unknown).
func infoHash(r indexer.ScoredRelease) string {
	if h := strings.ToLower(strings.TrimSpace(r.InfoHash)); h != "" {
		return h
	}
	link := releaseLink(r)
	if r.Magnet != "" {
		link = r.Magnet
	}
	return magnetHash(link)
}

func magnetHash(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "magnet" {
		return ""
	}
	h, ok := strings.CutPrefix(u.Query().Get("xt"), "urn:btih:")
	switch {
	case !ok:
		return ""
	case len(h) == 40:
		return strings.ToLower(h)
	case len(h) == 32:
		b, err := base32.StdEncoding.DecodeString(strings.ToUpper(h))
		if err == nil {
			return hex.EncodeToString(b)
		}
	}
	return ""
}

func sameRelease(r indexer.ScoredRelease, c choice.Choice) bool {
	if l := releaseLink(r); l != "" && l == c.Link {
		return true
	}
	h := infoHash(r)
	return h != "" && (strings.EqualFold(h, c.InfoHash) || h == magnetHash(c.Link))
}

// offerView is one question's: what turns a release into its offer.
type offerView struct {
	o     *offers
	ctx   context.Context // the viewer's language
	key   offerKey
	exact bool
	req   addonkit.OffersRequest
	found offerEntry
}

func (v offerView) ready(r indexer.ScoredRelease) bool {
	h := infoHash(r)
	return v.exact && h != "" && v.o.d.Ready != nil && v.o.d.Ready(h, v.key.season, v.key.episode)
}

var offerCodecs = map[string]string{"x264": "h264", "x265": "hevc", "HEVC": "hevc", "AV1": "av1", "XviD": "mpeg4"}

// offer is release r started by link (of source src); false: its ref would
// be too long. What r does not say is left out.
func (v offerView) offer(r indexer.ScoredRelease, link string, src int64) (addonkit.Offer, bool) {
	ref := appRef{K: refRelease, O: true}
	if v.exact { // a series as a whole starts the episode the app names
		ref.S, ref.E, ref.L, ref.Src, ref.T = v.key.season, v.key.episode, link, src, refTitle(r.Title)
	}
	offer := addonkit.Offer{Way: wayWatch, Ref: ref.encode(), Start: addonkit.OfferPrepare, Server: true,
		Height: r.Info.Resolution, Codec: offerCodecs[r.Info.Codec]}
	if len(offer.Ref) > maxRef {
		return offer, false
	}
	offer.HDR, offer.DV = indexer.PictureRange(r.Title, r.Info)
	v.voice(&offer, r)
	if v.ready(r) {
		offer.Start = addonkit.OfferNow
	}
	info := r.Info
	// a pack's size says nothing of one episode
	one := v.key.kind == acquire.KindMovie || info.Episode > 0 && !info.IsSeasonPack && info.EpisodeEnd <= info.Episode
	if r.Size > 0 {
		if one {
			offer.SizeBytes, offer.Note = r.Size, sizeIn(v.ctx, r.Size)
			if v.found.runtime > 0 {
				offer.BitrateKbps = int(float64(r.Size) * 8 / 1000 / float64(v.found.runtime*60))
			}
		} else if info.IsSeasonPack {
			offer.Note = i18n.T(v.ctx, "весь сезон") + " · " + sizeIn(v.ctx, r.Size)
		}
	}
	offer.Live = offer.Start == addonkit.OfferPrepare && v.o.live(r, offer)
	return offer, true
}

var voiceKindOf = []struct{ audio, dub string }{
	{"Dub", addonkit.OfferDub}, {"MVO", addonkit.OfferMultiVoice}, {"AVO", addonkit.OfferSingleVoice},
}

// voice sets the sound track offered of release r: the first of the
// profile's languages it has, else its Russian voice-over, else its
// original. A voice-over's kind (Dub, MVO, AVO) means Russian only where the
// release is a Russian one: a Russian tracker's, or a name in Cyrillic or
// with a known studio.
func (v offerView) voice(offer *addonkit.Offer, r indexer.ScoredRelease) {
	kind := ""
	for _, k := range voiceKindOf {
		if slices.Contains(r.Info.Audio, k.audio) {
			kind = k.dub
			break
		}
	}
	russian := r.Russian || len(r.Info.Studios) > 0 || strings.ContainsFunc(r.Title, func(c rune) bool { return unicode.Is(unicode.Cyrillic, c) })
	ru := russian && (kind != "" || slices.Contains(r.Tracks.Langs, "ru")) ||
		kind == "" && slices.Contains(r.Tracks.Langs, "ru")
	var named []string // languages of other tracks
	for _, l := range r.Tracks.Langs {
		if l != "ru" && l != "orig" {
			named = append(named, l)
		}
	}
	orig := v.found.origLang
	marked := slices.Contains(r.Info.Audio, "Original")
	russianTrack := func() {
		offer.VoiceLang, offer.Dub = "ru", kind
		offer.Original = kind == "" && orig == "ru"
		if len(r.Info.Studios) > 0 {
			offer.Studio = r.Info.Studios[0]
			for _, f := range v.found.studios {
				if i := slices.IndexFunc(r.Info.Studios, func(s string) bool { return strings.EqualFold(s, f) }); i >= 0 {
					offer.Studio = r.Info.Studios[i]
					break
				}
			}
		}
	}
	for _, l := range v.req.Langs {
		switch {
		case l == "ru" && ru:
			russianTrack()
		case l != "ru" && slices.Contains(named, l):
			offer.VoiceLang, offer.Original = l, l == orig
		case l == orig && marked:
			offer.VoiceLang, offer.Original = l, true
		default:
			continue
		}
		return
	}
	switch {
	case ru:
		russianTrack()
	case marked:
		offer.VoiceLang, offer.Original = orig, true
	case len(named) > 0:
		offer.VoiceLang, offer.Original = named[0], named[0] == orig
	}
}
