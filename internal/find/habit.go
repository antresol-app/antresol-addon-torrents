package find

// The voice-over a profile goes on with in a series: which of the releases is
// in it (ways.offers), which voice a torrent's episode plays in and for how
// long (play.progress), and, near the end of an episode watched from a torrent
// in that voice, the next one made ready: the start of its file fetched, from
// the same release or one that plays while it downloads. Nothing is saved to
// the library, at most one episode ahead, and upload rules are untouched.

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/coreadapt"
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol/addonkit"
)

// Voices is the server's voice-over memory (coreadapt.Voices).
type Voices interface {
	// Match is the place in names of the first that is userID's habit in the
	// series (-1: none, or no habit).
	Match(ctx context.Context, userID int64, tmdbID int, names []coreadapt.VoiceName) (int, error)
	Watched(ctx context.Context, w coreadapt.VoiceWatched) error
}

// Playing is what one of the addon's inputs plays.
type Playing struct {
	UserID                        int64
	IH                            string
	Kind                          string
	TMDBID, Season, Episode, File int
	// Release is the release's name.
	Release string
	// Stream: watched, not saved to the library.
	Stream bool
}

const (
	// prepareLeft is how much of an episode is left when the next is made
	// ready, never before half of it
	prepareLeft = 8 * time.Minute
	// prepareBudget bounds making the next episode ready
	prepareBudget = 5 * time.Minute
	// preparedKeep is how long a prepared episode is remembered, and not
	// prepared again
	preparedKeep = 6 * time.Hour
	// offersVoiceWait bounds the match inside the hook's 1.5 s
	offersVoiceWait = 300 * time.Millisecond
	maxVoiceNames   = 100 // the server takes no more
	maxHeard        = 1000
)

type preparedKey struct {
	uid                   string
	tmdb, season, episode int
}

type preparedEntry struct {
	at time.Time
	// release, once the start of its file is here
	rel   indexer.ScoredRelease
	ready bool
}

// Prepared remembers the next episodes made ready. The zero value is empty;
// a nil one remembers nothing.
type Prepared struct {
	mu  sync.Mutex
	m   map[preparedKey]*preparedEntry
	now func() time.Time // tests
}

func (p *Prepared) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

// claim takes k for one preparation; false: it was taken lately.
func (p *Prepared) claim(k preparedKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock()
	for kk, e := range p.m {
		if now.Sub(e.at) >= preparedKeep {
			delete(p.m, kk)
		}
	}
	if p.m[k] != nil {
		return false
	}
	if p.m == nil {
		p.m = map[preparedKey]*preparedEntry{}
	}
	p.m[k] = &preparedEntry{at: now}
	return true
}

func (p *Prepared) done(k preparedKey, rel indexer.ScoredRelease) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if e := p.m[k]; e != nil {
		e.rel, e.ready = rel, true
	}
}

// release is the one made ready for k.
func (p *Prepared) release(k preparedKey) (indexer.ScoredRelease, bool) {
	if p == nil {
		return indexer.ScoredRelease{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	e := p.m[k]
	if e == nil || !e.ready || p.clock().Sub(e.at) >= preparedKeep {
		return indexer.ScoredRelease{}, false
	}
	return e.rel, true
}

// candidate is a release the habit's voice is looked for in, with its offer.
type candidate struct {
	rel   indexer.ScoredRelease
	link  string
	src   int64
	offer addonkit.Offer
}

func soon(o addonkit.Offer) bool { return o.Start == addonkit.OfferNow || o.Live }

// voiceKind is the kind of a release's voice-over, "" none or unknown.
func voiceKind(r indexer.ScoredRelease) string {
	for _, k := range voiceKindOf {
		if slices.Contains(r.Info.Audio, k.audio) {
			return k.dub
		}
	}
	return ""
}

// voicesOf are the voices c has: each studio's voice-over, else what its offer
// says of the sound.
func voicesOf(c candidate) []coreadapt.VoiceName {
	var out []coreadapt.VoiceName
	for _, s := range c.rel.Info.Studios {
		out = append(out, coreadapt.VoiceName{Voice: s, Lang: "ru", Dub: voiceKind(c.rel)})
	}
	if len(out) == 0 && c.offer.VoiceLang != "" {
		dub := c.offer.Dub
		if c.offer.Original {
			dub = "original"
		}
		out = append(out, coreadapt.VoiceName{Lang: c.offer.VoiceLang, Dub: dub})
	}
	return out
}

// inHabit is the first of cands in the voice userID goes on with in the
// series, one that starts soon before the others, its offer saying that
// voice. false: none, no habit, or the server did not say.
func (o *offers) inHabit(ctx context.Context, userID int64, tmdbID int, cands []candidate) (candidate, bool) {
	if o.d.Voices == nil || userID <= 0 || len(cands) == 0 {
		return candidate{}, false
	}
	cands = slices.Clone(cands)
	slices.SortStableFunc(cands, func(a, b candidate) int {
		switch {
		case soon(a.offer) == soon(b.offer):
			return 0
		case soon(a.offer):
			return -1
		}
		return 1
	})
	var names []coreadapt.VoiceName
	var of []int
	for i, c := range cands {
		for _, n := range voicesOf(c) {
			if len(names) < maxVoiceNames {
				names, of = append(names, n), append(of, i)
			}
		}
	}
	i, err := o.d.Voices.Match(ctx, userID, tmdbID, names)
	if err != nil {
		slog.Warn("find: the series' voice", "tmdbId", tmdbID, "err", err)
		return candidate{}, false
	}
	if i < 0 || i >= len(names) {
		return candidate{}, false
	}
	c := cands[of[i]]
	if n := names[i]; n.Voice != "" {
		c.offer.Studio, c.offer.VoiceLang, c.offer.Dub, c.offer.Original = n.Voice, n.Lang, n.Dub, false
	}
	return c, true
}

// preparedCandidate is the release made ready for u's episode, while the
// engine still has it: the start of its file is here, so it is live.
func (v offerView) preparedCandidate(uid string) (candidate, bool) {
	rel, ok := v.o.d.Prepared.release(preparedKey{uid, v.key.id, v.key.season, v.key.episode})
	if !ok {
		return candidate{}, false
	}
	known, well, _ := v.o.liveness(infoHash(rel))
	if !known {
		return candidate{}, false
	}
	for _, r := range v.found.releases {
		if h := infoHash(r); h != "" && h == infoHash(rel) {
			rel = r
			break
		}
	}
	c := candidate{rel: rel, link: releaseLink(rel), src: rel.SourceID}
	if c.offer, ok = v.offer(c.rel, c.link, c.src); !ok {
		return candidate{}, false
	}
	c.offer.Live = c.offer.Start == addonkit.OfferPrepare && well
	return c, true
}

// --- play.progress ---

type heardKey struct {
	uid                   int64
	tmdb, season, episode int
}

type heardPlay struct {
	voice  string
	posMs  int64
	played time.Duration
	at     time.Time
}

type heardPlays struct {
	mu sync.Mutex
	m  map[heardKey]*heardPlay
}

// count adds a saved position: the time played so far in this voice, false
// when nothing was added. A change of voice starts anew; a way forward longer
// than could have played since the last save is a seek.
func (h *heardPlays) count(k heardKey, voice string, posMs int64, now time.Time) (time.Duration, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.m[k]
	if p == nil || p.voice != voice || now.Sub(p.at) >= inputLife {
		if h.m == nil || len(h.m) >= maxHeard {
			h.m = map[heardKey]*heardPlay{}
		}
		h.m[k] = &heardPlay{voice: voice, posMs: posMs, at: now}
		return 0, false
	}
	delta := time.Duration(posMs-p.posMs) * time.Millisecond
	added := delta > 0 && delta <= 2*min(now.Sub(p.at), 30*time.Second)+5*time.Second
	if added {
		p.played += delta
	}
	p.posMs, p.at = posMs, now
	return p.played, added
}

// inputLife is how long a play is followed with no save.
const inputLife = 12 * time.Hour

// playedVoice is the voice-over release name plays to a profile of langs, when
// there is only one it can be: a Russian release with one studio, or with a
// full dub and no studio named, for a profile that hears Russian first (the
// player starts there). Which track the viewer switched to is not known.
func playedVoice(name string, langs []string) (coreadapt.VoiceName, bool) {
	if len(langs) == 0 || langs[0] != "ru" {
		return coreadapt.VoiceName{}, false
	}
	r := indexer.Named(name)
	kinds := 0
	for _, k := range voiceKindOf {
		if slices.Contains(r.Info.Audio, k.audio) {
			kinds++
		}
	}
	switch {
	case kinds > 1 || len(r.Info.Studios) > 1:
	case len(r.Info.Studios) == 1:
		return coreadapt.VoiceName{Voice: r.Info.Studios[0], Lang: "ru", Dub: voiceKind(r)}, true
	case voiceKind(r) == addonkit.OfferDub && strings.ContainsFunc(name, func(c rune) bool { return unicode.Is(unicode.Cyrillic, c) }):
		return coreadapt.VoiceName{Voice: "Дубляж", Lang: "ru", Dub: addonkit.OfferDub}, true
	}
	return coreadapt.VoiceName{}, false
}

// langsOf are u's «Языки», else its interface language.
func (o *offers) langsOf(ctx context.Context, u addonkit.User) []string {
	if o.Languages != nil {
		if l := o.Languages(ctx, u.ID); len(l) > 0 {
			return l
		}
	}
	if u.Lang != "" {
		return []string{u.Lang}
	}
	return nil
}

// progress is play.progress: the voice the episode plays in is kept, and near
// its end the next one is made ready.
func (o *offers) progress(ctx context.Context, u *addonkit.User, in json.RawMessage) (any, error) {
	var ev addonkit.PlayProgress
	if err := json.Unmarshal(in, &ev); err != nil {
		return nil, err
	}
	if u == nil || u.IsKid || o.d.Voices == nil || o.d.Playing == nil {
		return nil, nil
	}
	p, ok := o.d.Playing(ev.InputID)
	if !ok || p.UserID != u.ID || p.Kind != acquire.KindSeries || p.TMDBID <= 0 || p.Episode <= 0 {
		return nil, nil
	}
	mine := o.langsOf(ctx, *u)
	voice, ok := playedVoice(p.Release, mine)
	if !ok {
		return nil, nil
	}
	hid := u.HistoryUser().ID
	if played, ok := o.heard.count(heardKey{hid, p.TMDBID, p.Season, p.Episode}, voice.Voice, int64(ev.PositionSec*1000), o.d.Now()); ok {
		err := o.d.Voices.Watched(ctx, coreadapt.VoiceWatched{UserID: hid, Kind: p.Kind, TMDBID: p.TMDBID, Season: p.Season,
			Episode: p.Episode, VoiceName: voice, PlayedMs: played.Milliseconds()})
		if err != nil {
			slog.Warn("find: keep the series' voice", "tmdbId", p.TMDBID, "err", err)
		}
	}
	nearEnd := ev.DurationSec > 0 && ev.DurationSec-ev.PositionSec <= prepareLeft.Seconds() && ev.PositionSec >= ev.DurationSec/2
	if nearEnd && p.Stream && p.Season > 0 && o.d.Prepared != nil && o.d.Prefetch != nil && o.d.Seasons != nil {
		go o.prepare(*u, p, voice, mine)
	}
	return nil, nil
}

// prepare makes the episode after p ready for u, once.
func (o *offers) prepare(u addonkit.User, p Playing, voice coreadapt.VoiceName, mine []string) {
	ctx, cancel := context.WithTimeout(o.d.Run, prepareBudget)
	defer cancel()
	warn := func(what string, err error) {
		slog.Warn("find: next episode: "+what, "tmdbId", p.TMDBID, "err", err)
	}
	// only while the episode plays in the habit's voice
	if i, err := o.d.Voices.Match(ctx, u.HistoryUser().ID, p.TMDBID, []coreadapt.VoiceName{voice}); err != nil || i != 0 {
		return
	}
	season, episode, ok := o.nextEpisode(ctx, p.TMDBID, p.Season, p.Episode)
	if !ok {
		return
	}
	k := preparedKey{u.UID, p.TMDBID, season, episode}
	if !o.d.Prepared.claim(k) {
		return
	}
	if o.d.InLibrary != nil {
		if have, err := o.d.InLibrary(ctx, p.Kind, p.TMDBID, season, episode); err != nil || have {
			return
		}
	}
	var rel indexer.ScoredRelease
	idx, held := 0, false
	if o.d.EpisodeFile != nil {
		idx, held = o.d.EpisodeFile(ctx, p.IH, p.TMDBID, p.Season, season, episode)
	}
	ih := p.IH
	if held {
		rel = indexer.Named(p.Release)
		rel.InfoHash, rel.Magnet = ih, "magnet:?xt=urn:btih:"+ih
	} else {
		var ok bool
		if rel, ok = o.nextRelease(ctx, u, p, season, episode, mine); !ok {
			return
		}
		res, err := o.acquireFor(ctx, u, mine, acquire.AcquireRequest{TMDBID: p.TMDBID, Kind: p.Kind, Season: season, Episode: episode,
			Mode: acquire.ModeStream, ReleaseLink: releaseLink(rel), ReleaseTitle: rel.Title, SourceID: rel.SourceID}, true)
		if err != nil {
			warn("start", err)
			return
		}
		ih, idx = strings.ToLower(res.InfoHash), res.FileIndex
		rel.InfoHash = ih
	}
	if err := o.d.Prefetch(ctx, ih, idx); err != nil {
		warn("fetch its start", err)
		return
	}
	o.d.Prepared.done(k, rel)
}

// nextEpisode is the one after season/episode as TMDB counts them.
func (o *offers) nextEpisode(ctx context.Context, tmdbID, season, episode int) (int, int, bool) {
	seasons, err := o.d.Seasons(ctx, tmdbID)
	if err != nil {
		slog.Warn("find: next episode: seasons", "tmdbId", tmdbID, "err", err)
		return 0, 0, false
	}
	count := map[int]int{}
	for _, s := range seasons {
		count[s.Number] = s.Episodes
	}
	switch {
	case episode < count[season]:
		return season, episode + 1, true
	case count[season] > 0 && count[season+1] > 0:
		return season + 1, 1, true
	}
	return 0, 0, false
}

// nextRelease is a release of the episode in the habit's voice that plays
// while it downloads, one of the current picture first. The search is the
// offers' own, so the sources see no more of it.
func (o *offers) nextRelease(ctx context.Context, u addonkit.User, p Playing, season, episode int, mine []string) (indexer.ScoredRelease, bool) {
	key := offerKey{offerTitle: offerTitle{kind: p.Kind, id: p.TMDBID}, season: season, episode: episode}
	e := o.ask(key, mine)
	select {
	case <-e.finished:
	case <-ctx.Done():
		return indexer.ScoredRelease{}, false
	}
	o.mu.Lock()
	found := *e
	o.mu.Unlock()
	v := offerView{o: o, ctx: ctx, key: key, exact: true, req: addonkit.OffersRequest{Kind: p.Kind, Langs: mine}, found: found}
	var cands []candidate
	for _, r := range v.usable(u, nil) {
		// what this viewer's screen shows is not known here
		if indexer.DolbyVisionOnly(r.Title) {
			continue
		}
		c := candidate{rel: r, link: releaseLink(r), src: r.SourceID}
		var ok bool
		if c.offer, ok = v.offer(r, c.link, c.src); ok && soon(c.offer) {
			cands = append(cands, c)
		}
	}
	class := resolutionClass(indexer.Named(p.Release).Info.Resolution)
	other := func(c candidate) int {
		if resolutionClass(c.offer.Height) == class {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(cands, func(a, b candidate) int { return other(a) - other(b) })
	c, ok := o.inHabit(ctx, u.HistoryUser().ID, p.TMDBID, cands)
	return c.rel, ok
}
