package cardigann

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// topicLinks are the .torrent and the topic page of the release link names,
// on the source's own mirror (where its session is); ok false: the link
// carries no id, or the definition has no topic pages.
func (r *Runner) topicLinks(link string) (file, page string, ok bool) {
	d := r.Def.Download
	if d == nil || d.Topic == nil || d.Topic.Magnet == nil {
		return "", "", false
	}
	u, err := url.Parse(link)
	if err != nil {
		return "", "", false
	}
	id := u.Query().Get(d.Topic.Param)
	if id == "" {
		return "", "", false
	}
	q := url.Values{d.Topic.Param: {id}}.Encode()
	if file, err = resolve(r.base, d.Topic.File); err != nil {
		return "", "", false
	}
	if page, err = resolve(r.base, d.Topic.Page); err != nil {
		return "", "", false
	}
	return appendQuery(file, q), appendQuery(page, q), true
}

// downloadTopic is Download of a release with a topic page: its .torrent,
// or the magnet of the page when the site does not give the file: a bot
// check stands before it (FlareSolverr answers with pages, never with a
// file, so it is not asked for one) or the sign-in failed.
func (r *Runner) downloadTopic(ctx context.Context, file, page string) (DownloadResult, error) {
	err := r.ensureLogin(ctx)
	if err == nil {
		var res DownloadResult
		if res, err = r.fetchTorrentReq(ctx, &request{method: http.MethodGet, url: file, follow: true, referer: page, noSolver: true}); err == nil {
			return res, nil
		}
	}
	if ctx.Err() != nil {
		return DownloadResult{}, err
	}
	magnet, merr := r.topicMagnet(ctx, page)
	if merr != nil {
		r.log().Info("cardigann: neither the file nor the magnet of a topic", "source", r.Def.Name, "topic", page, "file", err, "magnet", merr)
		if errors.Is(err, ErrCloudflare) {
			err = merr // of the two the page was the one to open
		}
		return DownloadResult{}, err
	}
	return DownloadResult{Magnet: magnet}, nil
}

func (r *Runner) topicMagnet(ctx context.Context, page string) (string, error) {
	resp, err := r.do(ctx, &request{method: http.MethodGet, url: page, follow: true, referer: r.base.String()})
	if err != nil {
		return "", err
	}
	if resp.status != http.StatusOK {
		return "", fmt.Errorf("%w (HTTP %d)", ErrBadResponse, resp.status)
	}
	m, err := r.matchSelector(resp, r.Def.Download.Topic.Magnet, r.baseVars())
	if err != nil {
		return "", err
	}
	if m = strings.TrimSpace(m); !strings.HasPrefix(m, "magnet:") {
		return "", fmt.Errorf("%w (%s)", ErrNotTorrent, r.Def.Name)
	}
	return m, nil
}
