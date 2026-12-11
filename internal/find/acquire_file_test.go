package find

import (
	"encoding/base64"
	"strings"
	"testing"
)

// The add takes an own .torrent file as base64 ("file", padded or not) and
// hands its bytes to the service; a bad encoding or a file over the bound
// is a 400 before the service is asked.
func TestAcquire_OwnTorrentFile(t *testing.T) {
	e := newEnv(t)
	file := []byte("d8:announce3:x:4:infod4:name1:aee")
	for _, enc := range []string{base64.StdEncoding.EncodeToString(file), base64.RawStdEncoding.EncodeToString(file)} {
		w := do(e.api, "POST", "/api/acquire", adultU, `{"tmdbId":603,"kind":"movie","mode":"download","file":"`+enc+`"}`)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	r := e.acq.acquired[1]
	if string(r.TorrentFile) != string(file) || r.UserID != 5 || r.TMDBID != 603 || r.ReleaseLink != "" {
		t.Fatalf("%+v", r)
	}
	big := base64.StdEncoding.EncodeToString(make([]byte, maxTorrentFile+1))
	for name, body := range map[string]string{
		"bad base64": `{"tmdbId":603,"kind":"movie","mode":"download","file":"!!!"}`,
		"too large":  `{"tmdbId":603,"kind":"movie","mode":"download","file":"` + big + `"}`,
		"over body":  `{"tmdbId":603,"kind":"movie","x":"` + strings.Repeat("a", maxAcquireBody) + `"}`,
	} {
		if w := do(e.api, "POST", "/api/acquire", adultU, body); w.Code != 400 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if len(e.acq.acquired) != 2 {
		t.Fatalf("acquired %d", len(e.acq.acquired))
	}
	// a request without a file is as before
	if w := do(e.api, "POST", "/api/acquire", adultU, `{"tmdbId":1,"kind":"movie","mode":"download"}`); w.Code != 200 || e.acq.acquired[2].TorrentFile != nil {
		t.Fatalf("plain: %d", w.Code)
	}
}
