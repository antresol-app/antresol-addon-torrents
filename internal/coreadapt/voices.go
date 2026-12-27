package coreadapt

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/antresol-app/antresol/addonkit"
)

// The server's memory of the voice-over a profile goes on with in a series,
// whatever plays it (POST /voices/…, permission progress). The server decides
// what the same voice is. A small client of its own: the addonkit this builds
// on has no calls for it. A server without the routes answers 404, which is
// taken as no habit.

// VoiceName is a voice-over as a release names it.
type VoiceName struct {
	Voice string `json:"voice"`
	Lang  string `json:"lang,omitempty"`
	// Dub: dub | multi | single | original | "".
	Dub string `json:"dub,omitempty"`
}

// VoiceWatched is how long a profile has played an episode in one voice in
// one go.
type VoiceWatched struct {
	UserID  int64  `json:"userId"`
	Kind    string `json:"kind"`
	TMDBID  int    `json:"tmdbId"`
	Season  int    `json:"season"`
	Episode int    `json:"episode"`
	VoiceName
	PlayedMs int64 `json:"playedMs"`
}

// Voices is the client.
type Voices struct {
	base, token string
	http        *http.Client
}

// voiceWait bounds one call; the offers give it less.
const voiceWait = 2 * time.Second

// NewVoices is the memory of the server env names.
func NewVoices(env addonkit.Env) *Voices {
	return &Voices{base: strings.TrimSuffix(env.CoreURL, "/") + "/api/addon-core/v1", token: env.Token,
		// a redirect is the server's answer: the token must not follow it
		http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// Match is POST /voices/match: the place in names of the first that is the
// profile's habit in the series; -1: none, or no habit.
func (v *Voices) Match(ctx context.Context, userID int64, tmdbID int, names []VoiceName) (int, error) {
	out := struct {
		Index int `json:"index"`
	}{Index: -1}
	err := v.post(ctx, "/voices/match", map[string]any{"userId": userID, "tmdbId": tmdbID, "voices": names}, &out)
	if addonkit.IsNotFound(err) {
		err = nil
	}
	if err != nil || out.Index < 0 || out.Index >= len(names) {
		return -1, err
	}
	return out.Index, nil
}

// Watched is POST /voices/watched.
func (v *Voices) Watched(ctx context.Context, w VoiceWatched) error {
	err := v.post(ctx, "/voices/watched", w, nil)
	if addonkit.IsNotFound(err) {
		return nil
	}
	return err
}

func (v *Voices) post(ctx context.Context, path string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, voiceWait)
	defer cancel()
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, v.base+path, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+v.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := v.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &addonkit.APIError{Status: resp.StatusCode, Message: http.StatusText(resp.StatusCode)}
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(out)
}
