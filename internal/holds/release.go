package holds

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/antresol-app/antresol-addon-torrents/internal/acquire"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/i18n"
	"github.com/antresol-app/antresol/addonkit"
)

// releaseBody is files.release: the holds (keys) and the refs that keep
// library files the admin asked to let go (the media optimizer's
// «Отпустить»). Both are info hashes here.
type releaseBody struct {
	Keys []string `json:"keys"`
	Refs []string `json:"refs"`
}

type releaseAnswer struct {
	Keys    []string         `json:"keys"`
	Refs    []string         `json:"refs"`
	Refused []releaseRefusal `json:"refused"`
}

type releaseRefusal struct {
	Key   string `json:"key,omitempty"`
	Ref   string `json:"ref,omitempty"`
	Error string `json:"error"`
}

// release (files.release {keys, refs}) lets each torrent go as «Отпустить
// сейчас» does (Release: the torrent leaves the list, the library keeps its
// files, the ref is unbound) and pushes the holds without them before it
// answers, so the core finds the files free. A torrent the release rules
// keep (not finished, «Не отпускать», pinned, files outside the library…)
// is refused with the rule's words, in the profile's language.
func (h *Hooks) release(ctx context.Context, u *addonkit.User, in json.RawMessage) (any, error) {
	var b releaseBody
	if err := decode(in, &b); err != nil {
		return nil, err
	}
	var ihs []string
	for _, k := range slices.Concat(b.Keys, b.Refs) {
		if k = lower(k); k != "" && !slices.Contains(ihs, k) {
			ihs = append(ihs, k)
		}
	}
	slices.Sort(ihs)
	failed := map[string]string{}
	for _, ih := range ihs {
		if err := h.Release(ctx, ih); err != nil {
			h.log().Info("torrents: files.release kept a torrent", "infohash", ih, "err", err)
			failed[ih] = releaseText(u, err)
		}
	}
	if len(failed) < len(ihs) {
		h.changed()
		if h.Push != nil {
			// a failed push is retried by the Pusher; the core then finds
			// the files still held and leaves them out of the queue
			if err := h.Push(ctx); err != nil {
				h.log().Warn("torrents: files.release: holds push", "err", err)
			}
		}
	}
	out := releaseAnswer{Keys: []string{}, Refs: []string{}, Refused: []releaseRefusal{}}
	for _, k := range b.Keys {
		if msg, no := failed[lower(k)]; no {
			out.Refused = append(out.Refused, releaseRefusal{Key: k, Error: msg})
		} else if lower(k) != "" {
			out.Keys = append(out.Keys, k)
		}
	}
	for _, r := range b.Refs {
		if msg, no := failed[lower(r)]; no {
			out.Refused = append(out.Refused, releaseRefusal{Ref: r, Error: msg})
		} else if lower(r) != "" {
			out.Refs = append(out.Refs, r)
		}
	}
	return out, nil
}

// releaseText is why a torrent was kept, in the profile's language.
func releaseText(u *addonkit.User, err error) string {
	ctx := context.Background()
	if u != nil && u.Lang != "" {
		ctx = i18n.WithLanguage(ctx, u.Lang)
	}
	if m, ok := acquire.UserMessage(err); ok {
		return i18n.Message(ctx, userMsg{m, err})
	}
	return i18n.T(ctx, "Не удалось отпустить торрент. Попробуйте ещё раз")
}
