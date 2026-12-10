package holds

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/antresol-app/antresol/addonkit"
)

// files.release lets each torrent go once (a key and a ref of the same
// torrent are one release), pushes the holds before it answers, and names
// what it kept with why.
func TestFilesRelease(t *testing.T) {
	var released []string
	var pushed, changed int
	h := &Hooks{
		Release: func(_ context.Context, ih string) error {
			released = append(released, ih)
			if ih == "bbbb" {
				return errors.New("keep listed")
			}
			return nil
		},
		Push:    func(context.Context) error { pushed++; return nil },
		Changed: func() { changed++ },
	}
	got, err := h.release(context.Background(), nil, json.RawMessage(`{"keys": ["AAAA", "bbbb"], "refs": ["aaaa", "cccc"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"aaaa", "bbbb", "cccc"}; !reflect.DeepEqual(released, want) {
		t.Errorf("released %v, want %v", released, want)
	}
	if pushed != 1 || changed != 1 {
		t.Errorf("pushed %d changed %d", pushed, changed)
	}
	want := releaseAnswer{Keys: []string{"AAAA"}, Refs: []string{"aaaa", "cccc"},
		Refused: []releaseRefusal{{Key: "bbbb", Error: "Не удалось отпустить торрент. Попробуйте ещё раз"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("answer %+v, want %+v", got, want)
	}
}

// Nothing let go pushes nothing; the refusal is in the profile's language.
func TestFilesReleaseAllKept(t *testing.T) {
	pushed := 0
	h := &Hooks{
		Release: func(context.Context, string) error { return errors.New("no") },
		Push:    func(context.Context) error { pushed++; return nil },
	}
	got, err := h.release(context.Background(), &addonkit.User{Lang: "en"}, json.RawMessage(`{"keys": [], "refs": ["dddd"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if pushed != 0 {
		t.Errorf("pushed %d", pushed)
	}
	want := releaseAnswer{Keys: []string{}, Refs: []string{}, Refused: []releaseRefusal{{Ref: "dddd", Error: "Couldn’t release the torrent. Try again"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("answer %+v, want %+v", got, want)
	}
}

// files.release is served only with Release set; a bad body is a failure.
func TestFilesReleaseRegistered(t *testing.T) {
	const hook = "files.release"
	post := func(m *addonkit.HookMux, body string) int {
		w := httptest.NewRecorder()
		m.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hooks/"+hook, bytes.NewReader([]byte(body))))
		return w.Code
	}
	without := &addonkit.HookMux{}
	(&Hooks{}).Register(without)
	if code := post(without, `{}`); code != http.StatusNotFound {
		t.Errorf("without Release: %d", code)
	}
	with := &addonkit.HookMux{}
	(&Hooks{Release: func(context.Context, string) error { return nil }}).Register(with)
	if code := post(with, `{"keys": ["aaaa"]}`); code != http.StatusOK {
		t.Errorf("with Release: %d", code)
	}
	if code := post(with, `{"keys": 1}`); code == http.StatusOK || code == http.StatusConflict {
		t.Errorf("a bad body: %d", code)
	}
}
