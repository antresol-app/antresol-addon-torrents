package coreadapt_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/coreadapt"
	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/i18n"
	"github.com/antresol-app/antresol-addon-torrents/internal/store"
	_ "github.com/antresol-app/antresol-addon-torrents/internal/strings"
	"github.com/antresol-app/antresol/addonkit"
)

// notifyCore is a fake core recording POST /notify bodies.
func notifyCore(t *testing.T, status int) (*addonkit.Client, func() []addonkit.NotifyRequest) {
	t.Helper()
	return notifyCoreBy(t, func(addonkit.NotifyRequest) int { return status })
}

// notifyCoreBy is notifyCore answering each letter with status(letter).
func notifyCoreBy(t *testing.T, status func(addonkit.NotifyRequest) int) (*addonkit.Client, func() []addonkit.NotifyRequest) {
	t.Helper()
	var mu sync.Mutex
	var got []addonkit.NotifyRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/addon-core/v1/notify" {
			http.NotFound(w, r)
			return
		}
		var n addonkit.NotifyRequest
		json.NewDecoder(r.Body).Decode(&n)
		mu.Lock()
		got = append(got, n)
		mu.Unlock()
		w.WriteHeader(status(n))
		w.Write([]byte(`{"queued":1}`))
	}))
	t.Cleanup(srv.Close)
	return addonkit.NewClient(addonkit.Env{CoreURL: srv.URL + "/", Token: "tok"}), func() []addonkit.NotifyRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]addonkit.NotifyRequest(nil), got...)
	}
}

func TestNotifier_Done(t *testing.T) {
	c, got := notifyCore(t, http.StatusAccepted)
	var asked string
	n := coreadapt.Notifier{C: c, T: i18n.TL, ItemPath: func(_ context.Context, key string) string {
		asked = key
		return "/item/7"
	}}
	if err := n.Finished(context.Background(), coreadapt.Finished{Key: "abc", Kind: "movie", Title: "Фильм", Year: 2020}); err != nil {
		t.Fatal(err)
	}
	rs := got()
	if len(rs) != 1 || asked != "abc" {
		t.Fatalf("%d requests, asked %q", len(rs), asked)
	}
	r := rs[0]
	if r.Topic != "downloads" || r.Audience != "admins" || r.UserIDs != nil || r.Key != "download:abc:done" ||
		r.Subject != (addonkit.Text{RU: "Загрузка завершилась: Фильм (2020)", EN: "Download finished: Фильм (2020)"}) ||
		r.Body != nil || r.Link != "/item/7" || r.Poster != "" {
		t.Fatalf("%+v", r)
	}
	// not in the library (yet): the downloads page; no year: the title alone
	n.ItemPath = func(context.Context, string) string { return "" }
	if err := n.Finished(context.Background(), coreadapt.Finished{Key: "def", Kind: "series", Title: "Сериал"}); err != nil {
		t.Fatal(err)
	}
	if r := got()[1]; r.Link != "/addons/torrents/downloads" || r.Subject.RU != "Загрузка завершилась: Сериал" {
		t.Fatalf("%+v", r)
	}
}

func TestNotifier_Failed(t *testing.T) {
	c, got := notifyCore(t, http.StatusAccepted)
	n := coreadapt.Notifier{C: c, T: i18n.TL, ItemPath: func(context.Context, string) string {
		t.Fatal("ItemPath asked for a failure")
		return ""
	}}
	f := coreadapt.Finished{Key: "abc", Kind: "movie", Title: "Фильм", Year: 2020, Failed: true, Error: "Не удалось сопоставить серии"}
	if err := n.Finished(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	r := got()[0]
	if r.Key != "download:abc:failed" || r.Link != "/addons/torrents/downloads" ||
		r.Subject != (addonkit.Text{RU: "Загрузка не удалась: Фильм (2020)", EN: "Download failed: Фильм (2020)"}) ||
		r.Body == nil || *r.Body != (addonkit.Text{RU: "Не удалось сопоставить серии", EN: "Couldn’t match the files to episodes"}) {
		t.Fatalf("%+v body %+v", r, r.Body)
	}
	// no error text: no body
	f.Key, f.Error = "def", ""
	n.Finished(context.Background(), f)
	if r := got()[1]; r.Body != nil {
		t.Fatalf("body %+v", r.Body)
	}
}

// A refused letter (and a down core) is an error for the caller to log.
func TestNotifier_CoreRefuses(t *testing.T) {
	c, _ := notifyCore(t, http.StatusBadRequest)
	n := coreadapt.Notifier{C: c, T: i18n.TL, ItemPath: func(context.Context, string) string { return "" }}
	if err := n.Finished(context.Background(), coreadapt.Finished{Key: "abc", Title: "Фильм"}); err == nil {
		t.Fatal("400 is not an error")
	}
	if err := n.Finished(context.Background(), coreadapt.Finished{Title: "без ключа"}); err != nil {
		t.Fatalf("no key: %v", err)
	}
}

// The letter's link is the core's page of the title a download brought: a
// movie or series of the acquisitions the library has, by its TMDB id.
func TestAcquisitionItemPath(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		`INSERT INTO acquisitions(infohash, kind, tmdb_id, title) VALUES('aaaa', 'movie', 603, 'Матрица')`,
		`INSERT INTO acquisitions(infohash, kind, tmdb_id, title) VALUES('bbbb', 'series', 42, 'Сёгун')`,
		`INSERT INTO acquisitions(infohash, kind, tmdb_id, title) VALUES('cccc', 'movie', 999, 'Нет в медиатеке')`,
		`INSERT INTO acquisitions(infohash, kind, tmdb_id, title) VALUES('dddd', 'music', 0, 'Альбом')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/addon-core/v1/library/tmdb/movie/603":
			w.Write([]byte(`{"id":7,"kind":"movie"}`))
		case "/api/addon-core/v1/library/tmdb/series/42":
			w.Write([]byte(`{"id":8,"kind":"series"}`))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"Не найдено"}`))
		}
	}))
	t.Cleanup(srv.Close)
	p := coreadapt.AcquisitionItemPath(db, addonkit.NewClient(addonkit.Env{CoreURL: srv.URL + "/", Token: "tok"}))
	for key, want := range map[string]string{"aaaa": "/item/7", "AAAA": "/item/7", "bbbb": "/item/8", "cccc": "", "dddd": "", "direct-1": ""} {
		if got := p(context.Background(), key); got != want {
			t.Errorf("%s: %q, want %q", key, got, want)
		}
	}
}

// Texts over the core's limits (subject 200, body 2000 characters per
// language) are cut, so the letter is never refused for its length.
func TestNotifier_CutsLongTexts(t *testing.T) {
	c, got := notifyCore(t, http.StatusAccepted)
	n := coreadapt.Notifier{C: c, T: i18n.TL, ItemPath: func(context.Context, string) string { return "" }}
	long := strings.Repeat("я", 3000)
	if err := n.Finished(context.Background(), coreadapt.Finished{Key: "abc", Title: long, Failed: true, Error: long}); err != nil {
		t.Fatal(err)
	}
	r := got()[0]
	for _, s := range []string{r.Subject.RU, r.Subject.EN} {
		if len([]rune(s)) != 200 {
			t.Fatalf("subject %d characters", len([]rune(s)))
		}
	}
	if len([]rune(r.Body.RU)) != 2000 || len([]rune(r.Body.EN)) != 2000 {
		t.Fatalf("body %d / %d characters", len([]rune(r.Body.RU)), len([]rune(r.Body.EN)))
	}
}

// A finished download's letter over the core's recorded answer (one queued).
func TestNotifier_Replayed(t *testing.T) {
	n := coreadapt.Notifier{C: replay(t), T: i18n.TL}
	if err := n.Finished(ctx, coreadapt.Finished{Key: "k-0001", Kind: "movie", Title: "Дюна", Year: 2021}); err != nil {
		t.Fatal(err)
	}
}

// profiles is a Notifier.ProfileID over the uids it lists (the others are
// gone), counting its questions.
func profiles(ids map[string]int64, asked *[]string) func(context.Context, string) int64 {
	return func(_ context.Context, uid string) int64 {
		*asked = append(*asked, uid)
		return ids[uid]
	}
}

// The profile that asked for a download hears of it too: a second letter,
// of the topic my-downloads, to that profile alone; the admins' letter is
// the same as ever.
func TestFinishedTellsRequester(t *testing.T) {
	c, got := notifyCore(t, http.StatusAccepted)
	var asked []string
	n := coreadapt.Notifier{C: c, T: i18n.TL, ProfileID: profiles(map[string]int64{"uid-7": 7}, &asked),
		ItemPath: func(context.Context, string) string { return "/item/7" }}
	if err := n.Finished(context.Background(), coreadapt.Finished{Key: "abc", Kind: "movie", Title: "Фильм", Year: 2020, AddedByUID: "uid-7"}); err != nil {
		t.Fatal(err)
	}
	rs := got()
	if len(rs) != 2 || len(asked) != 1 || asked[0] != "uid-7" {
		t.Fatalf("%d requests, asked %v", len(rs), asked)
	}
	admins, mine := rs[0], rs[1]
	if admins.Topic != "downloads" || admins.Audience != "admins" || admins.UserIDs != nil || admins.Key != "download:abc:done" {
		t.Fatalf("admins' letter %+v", admins)
	}
	if mine.Topic != "my-downloads" || mine.Audience != "" || len(mine.UserIDs) != 1 || mine.UserIDs[0] != 7 || mine.Key != "mydl:abc:done" ||
		mine.Subject != (addonkit.Text{RU: "Загрузка завершилась: Фильм (2020)", EN: "Download finished: Фильм (2020)"}) ||
		mine.Body != nil || mine.Link != "/item/7" || mine.Poster != "" {
		t.Fatalf("requester's letter %+v", mine)
	}
}

// A failure too: the same subject, body and link as the admins', under its
// own key.
func TestFinishedFailedTellsRequester(t *testing.T) {
	c, got := notifyCore(t, http.StatusAccepted)
	var asked []string
	n := coreadapt.Notifier{C: c, T: i18n.TL, ProfileID: profiles(map[string]int64{"uid-7": 7}, &asked)}
	f := coreadapt.Finished{Key: "abc", Kind: "movie", Title: "Фильм", Year: 2020, Failed: true, Error: "Не удалось сопоставить серии", AddedByUID: "uid-7"}
	if err := n.Finished(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	rs := got()
	if len(rs) != 2 {
		t.Fatalf("%d requests", len(rs))
	}
	mine := rs[1]
	if mine.Topic != "my-downloads" || len(mine.UserIDs) != 1 || mine.UserIDs[0] != 7 || mine.Key != "mydl:abc:failed" ||
		mine.Subject != rs[0].Subject || mine.Link != "/addons/torrents/downloads" ||
		mine.Body == nil || rs[0].Body == nil || *mine.Body != *rs[0].Body ||
		*mine.Body != (addonkit.Text{RU: "Не удалось сопоставить серии", EN: "Couldn’t match the files to episodes"}) {
		t.Fatalf("requester's letter %+v body %+v", mine, mine.Body)
	}
}

// Nobody to tell (no uid: a follow rule or the system asked; no profile
// with that uid any more; no way to look one up): the admins' letter alone.
func TestFinishedNoRequesterNoSecond(t *testing.T) {
	for name, tc := range map[string]struct {
		uid       string
		ids       map[string]int64
		noLookup  bool
		wantAsked int
	}{
		"no uid":     {uid: "", ids: map[string]int64{"uid-7": 7}},
		"no profile": {uid: "uid-9", ids: map[string]int64{"uid-7": 7}, wantAsked: 1},
		"no lookup":  {uid: "uid-7", noLookup: true},
	} {
		t.Run(name, func(t *testing.T) {
			c, got := notifyCore(t, http.StatusAccepted)
			var asked []string
			n := coreadapt.Notifier{C: c, T: i18n.TL}
			if !tc.noLookup {
				n.ProfileID = profiles(tc.ids, &asked)
			}
			if err := n.Finished(context.Background(), coreadapt.Finished{Key: "abc", Title: "Фильм", AddedByUID: tc.uid}); err != nil {
				t.Fatal(err)
			}
			rs := got()
			if len(rs) != 1 || rs[0].Topic != "downloads" {
				t.Fatalf("requests %+v", rs)
			}
			if len(asked) != tc.wantAsked {
				t.Fatalf("asked %v", asked)
			}
		})
	}
}

// The requester's letter is a courtesy: when the core refuses it, the
// caller hears nothing (the admins' letter went), and the refusal is
// logged. The other way round, the admins' error is still the one returned
// and the requester is told all the same.
func TestFinishedSecondErrorKeepsFirst(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	c, got := notifyCoreBy(t, func(r addonkit.NotifyRequest) int {
		if r.Topic == "my-downloads" {
			return http.StatusBadRequest
		}
		return http.StatusAccepted
	})
	var asked []string
	n := coreadapt.Notifier{C: c, T: i18n.TL, ProfileID: profiles(map[string]int64{"uid-7": 7}, &asked)}
	if err := n.Finished(context.Background(), coreadapt.Finished{Key: "abc", Title: "Фильм", AddedByUID: "uid-7"}); err != nil {
		t.Fatalf("the second letter's refusal reached the caller: %v", err)
	}
	if rs := got(); len(rs) != 2 || rs[0].Topic != "downloads" || rs[1].Topic != "my-downloads" {
		t.Fatalf("requests %+v", rs)
	}
	if s := buf.String(); !strings.Contains(s, "level=WARN") || !strings.Contains(s, "abc") {
		t.Fatalf("log %q", s)
	}

	c, got = notifyCoreBy(t, func(r addonkit.NotifyRequest) int {
		if r.Topic == "downloads" {
			return http.StatusBadRequest
		}
		return http.StatusAccepted
	})
	n = coreadapt.Notifier{C: c, T: i18n.TL, ProfileID: profiles(map[string]int64{"uid-7": 7}, &asked)}
	if err := n.Finished(context.Background(), coreadapt.Finished{Key: "abc", Title: "Фильм", AddedByUID: "uid-7"}); err == nil {
		t.Fatal("the admins' refusal is not an error")
	}
	if rs := got(); len(rs) != 2 || rs[1].Topic != "my-downloads" {
		t.Fatalf("requests %+v", rs)
	}
}
