package acquire

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/library"
)

// «История» of «Загрузки»: the downloads that left the list with their
// files in the library — released after download («Отпускать торренты
// после загрузки», «Отпустить сейчас»), removed by the admin («Удалить из
// списка», with the torrent's own data or without: the library's files
// always stay) or a direct download no longer listed. A row is written as
// the download leaves, in the transaction that drops its acquisition
// (removeWith), and only for a download that was put into the library;
// nothing else ever deletes one but the admin («Убрать из истории»,
// «Очистить историю») and the cap. Forgetting a row never touches the
// library or the disk: a title's files go from its page in the library.

// Why a download left the list (download_history.end_reason).
const (
	HistoryReleased = "released"
	HistoryRemoved  = "removed"
	HistoryDirect   = "direct"
)

// historyCap is how many rows history keeps, the newest by when they left.
const historyCap = 1000

// HistoryEntry is one row of «История».
type HistoryEntry struct {
	InfoHash string `json:"infoHash"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Year     int    `json:"year,omitempty"`
	// TmdbID, Season and Episode: the movie or series (and season, 0 =
	// all) it was added for; 0 = not a TMDB title.
	TmdbID  int `json:"tmdbId,omitempty"`
	Season  int `json:"season,omitempty"`
	Episode int `json:"episode,omitempty"`
	// Name is the torrent's (or the downloaded file's) own name.
	Name string `json:"name,omitempty"`
	// Poster: a file of the image cache ("" = none kept).
	Poster string `json:"poster,omitempty"`
	// Size: the bytes downloaded (the selected files); Files and Paths:
	// the library files it became.
	Size  int64 `json:"size"`
	Files int   `json:"files"`
	// Paths stay on the server (the list shows Files).
	Paths []string `json:"-"`
	// ItemID: the library item to open when it is not a TMDB title (the
	// album, the book); nil = by TmdbID, or none known.
	ItemID *int64 `json:"itemId,omitempty"`
	// AddedByName: the profile that added it ("" = unknown or deleted).
	AddedByName string `json:"addedByName,omitempty"`
	// RFC 3339 times; "" = not known.
	AddedAt     string `json:"addedAt,omitempty"`
	CompletedAt string `json:"completedAt,omitempty"`
	OrganizedAt string `json:"organizedAt,omitempty"`
	EndedAt     string `json:"endedAt"`
	// Reason: HistoryReleased, HistoryRemoved or HistoryDirect.
	Reason string `json:"reason"`
}

// historyRow is what is written: the entry and what is kept besides.
type historyRow struct {
	HistoryEntry
	extID      string
	meta       string
	addedBy    *int64
	addedByUID string
}

const historyTime = time.RFC3339

func timeText(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format(historyTime)
}

// historySnapshot is the history row of torrent ih as it leaves the list
// (taken before the engine forgets it); nil for what history does not keep:
// not a download, never put into the library (or failed to), added by hand.
func (s *Service) historySnapshot(ctx context.Context, ih string) *historyRow {
	if IsDirect(ih) {
		return nil
	}
	a, err := s.acquisition(ctx, ih)
	if err != nil || !a.OrganizedAt.Valid || a.Error != "" {
		return nil
	}
	h, ok := s.o.Engine.Get(ih)
	if !ok {
		return nil
	}
	st := h.Status()
	if st.Mode != ModeDownload {
		return nil
	}
	var pathsJSON, meta string
	if err := s.o.DB.QueryRowContext(ctx, `SELECT paths_json, meta_json FROM acquisitions WHERE infohash=?`, ih).Scan(&pathsJSON, &meta); err != nil {
		return nil
	}
	var paths []string
	_ = json.Unmarshal([]byte(pathsJSON), &paths)
	r := &historyRow{HistoryEntry: HistoryEntry{
		InfoHash: ih, Kind: a.Kind, Title: a.Title, Year: a.Year, TmdbID: a.TMDBID, Season: a.Season, Episode: a.Episode,
		Name: st.Name, Poster: a.Poster, Size: st.Size, AddedAt: timeText(&st.AddedAt), CompletedAt: timeText(st.CompletedAt),
		OrganizedAt: a.OrganizedAt.String,
	}, extID: a.ExtID, meta: meta, addedByUID: a.AddedByUID}
	if a.AddedBy != 0 {
		id := a.AddedBy
		r.addedBy = &id
	} else {
		r.addedBy = st.AddedBy
	}
	if r.addedByUID == "" {
		r.addedByUID = st.AddedByUID
	}
	if r.Title == "" {
		r.Title = a.Meta.Artist // a whole artist (no album asked for)
	}
	tmdbTitle := r.TmdbID > 0 && (r.Kind == KindMovie || r.Kind == KindSeries)
	if s.o.Library != nil && (len(paths) == 0 || !tmdbTitle) {
		// the library's files of the download: its ref is still bound
		if files, err := s.o.Library.RefFiles(ctx, ih); err == nil && len(files) > 0 {
			if len(paths) == 0 {
				for _, f := range files {
					paths = append(paths, f.Path)
				}
			}
			if !tmdbTitle {
				r.ItemID = s.historyItem(ctx, files[0].ItemID)
			}
		}
	}
	if r.ItemID == nil && !tmdbTitle && st.ItemID != nil {
		id := *st.ItemID
		r.ItemID = &id
	}
	if paths == nil {
		paths = []string{}
	}
	r.Paths, r.Files = paths, len(paths)
	return r
}

// historyItem is the item to open for a library file's item id: the album
// of a track, the series of an episode, the comic of a volume.
func (s *Service) historyItem(ctx context.Context, id int64) *int64 {
	for range 4 {
		if id <= 0 {
			return nil
		}
		it, err := s.o.Library.Item(ctx, id)
		if err != nil {
			return nil
		}
		switch it.Kind {
		case library.KindTrack, library.KindEpisode, library.KindSeason, library.KindComicVolume:
			if it.ParentID > 0 {
				id = it.ParentID
				continue
			}
		}
		return &id
	}
	return nil
}

// forgetAcquisition drops the acquisition of ih, which has left the list,
// and writes its history row (r, when not nil) in the same transaction —
// not cancelled with the request: the torrent is gone whatever the client
// does now. History never keeps the acquisition: when the row cannot be
// written the acquisition is dropped alone, as before history; a failure
// of that is logged, and the start's reconcile drops it then.
func (s *Service) forgetAcquisition(ctx context.Context, ih string, r *historyRow, reason string) {
	ctx = context.WithoutCancel(ctx)
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if r != nil {
			r.Reason, r.EndedAt = reason, time.Now().UTC().Format(historyTime)
			if err := insertHistory(ctx, tx, r); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM acquisitions WHERE infohash=?`, ih)
		return err
	})
	if err == nil {
		return
	}
	if r != nil {
		s.log.Warn("history of a download", "infohash", ih, "err", err)
	}
	if _, err := s.o.DB.ExecContext(ctx, `DELETE FROM acquisitions WHERE infohash=?`, ih); err != nil {
		s.log.Warn("delete acquisition", "infohash", ih, "err", err)
	}
}

func (s *Service) inTx(ctx context.Context, f func(tx *sql.Tx) error) error {
	tx, err := s.o.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := f(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// insertHistory writes r (the download's earlier row, if any, replaced)
// and drops the rows past historyCap.
func insertHistory(ctx context.Context, tx *sql.Tx, r *historyRow) error {
	paths, err := json.Marshal(r.Paths)
	if err != nil {
		return err
	}
	meta := r.meta
	if meta == "" {
		meta = "{}"
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO download_history
		(infohash, kind, tmdb_id, ext_id, title, year, season, episode, meta_json, poster, name, size, files, paths_json, item_id,
		 added_by, added_by_uid, added_at, completed_at, organized_at, ended_at, end_reason)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.InfoHash, r.Kind, r.TmdbID, r.extID, r.Title, r.Year, r.Season, r.Episode, meta, r.Poster, r.Name, r.Size, r.Files, string(paths), r.ItemID,
		r.addedBy, r.addedByUID, r.AddedAt, r.CompletedAt, r.OrganizedAt, r.EndedAt, r.Reason); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM download_history WHERE infohash NOT IN
		(SELECT infohash FROM download_history ORDER BY ended_at DESC, rowid DESC LIMIT ?)`, historyCap)
	return err
}

// recordDirect writes the history row of a direct download put into the
// library at placed; the list shows it instead while it is listed.
func (s *Service) recordDirect(ctx context.Context, j *directJob, placed string) {
	ctx = context.WithoutCancel(ctx)
	v := j.snapshot()
	r := &historyRow{HistoryEntry: HistoryEntry{
		InfoHash: j.id, Kind: j.kind, Title: j.title, Name: v.Name, Size: v.Size, Files: 1, Paths: []string{placed},
		AddedAt: timeText(&v.AddedAt), CompletedAt: timeText(v.CompletedAt), OrganizedAt: timeText(v.CompletedAt),
		EndedAt: timeText(v.CompletedAt), Reason: HistoryDirect,
	}, addedBy: j.addedBy, addedByUID: j.addedByUID}
	if r.EndedAt == "" {
		r.EndedAt = time.Now().UTC().Format(historyTime)
	}
	if err := s.inTx(ctx, func(tx *sql.Tx) error { return insertHistory(ctx, tx, r) }); err != nil {
		s.log.Warn("record a direct download in history", "id", j.id, "err", err)
	}
}

// directLeft moves the history row of a finished direct download that the
// admin took out of the list to the top: it left now.
func (s *Service) directLeft(ctx context.Context, id string) {
	if _, err := s.o.DB.ExecContext(ctx, `UPDATE download_history SET ended_at=? WHERE infohash=?`, time.Now().UTC().Format(historyTime), id); err != nil {
		s.log.Warn("history of a direct download", "id", id, "err", err)
	}
}

// History is «История»: newest first by when they left, without the
// downloads that are listed again.
func (s *Service) History(ctx context.Context) ([]HistoryEntry, error) {
	listed := map[string]bool{}
	for _, st := range s.o.Engine.List() {
		listed[strings.ToLower(st.InfoHash)] = true
	}
	s.direct.mu.Lock()
	for id := range s.direct.jobs {
		listed[id] = true
	}
	s.direct.mu.Unlock()
	rows, err := s.o.DB.QueryContext(ctx, `SELECT infohash, kind, tmdb_id, title, year, season, episode, poster, name, size, files, paths_json, item_id,
		added_by_uid, added_at, completed_at, organized_at, ended_at, end_reason FROM download_history ORDER BY ended_at DESC, rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HistoryEntry{}
	uids := map[int]string{}
	for rows.Next() {
		var e HistoryEntry
		var paths, uid string
		var item sql.NullInt64
		if err := rows.Scan(&e.InfoHash, &e.Kind, &e.TmdbID, &e.Title, &e.Year, &e.Season, &e.Episode, &e.Poster, &e.Name, &e.Size, &e.Files, &paths, &item,
			&uid, &e.AddedAt, &e.CompletedAt, &e.OrganizedAt, &e.EndedAt, &e.Reason); err != nil {
			return nil, err
		}
		if listed[strings.ToLower(e.InfoHash)] {
			continue
		}
		if json.Unmarshal([]byte(paths), &e.Paths) != nil || e.Paths == nil {
			e.Paths = []string{}
		}
		if item.Valid {
			id := item.Int64
			e.ItemID = &id
		}
		if uid != "" {
			uids[len(out)] = uid
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(uids) > 0 {
		names := s.userNames(ctx)
		for i, uid := range uids {
			out[i].AddedByName = names[uid]
		}
	}
	return out, nil
}

// ForgetHistory is «Убрать из истории»: the row goes, the library's files
// stay.
func (s *Service) ForgetHistory(ctx context.Context, ih string) error {
	res, err := s.o.DB.ExecContext(ctx, `DELETE FROM download_history WHERE infohash=?`, strings.ToLower(ih))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return uerr(ErrNotFound, "Этой загрузки нет в истории")
	}
	return nil
}

// ClearHistory is «Очистить историю»: every row goes, the files stay.
func (s *Service) ClearHistory(ctx context.Context) error {
	_, err := s.o.DB.ExecContext(ctx, `DELETE FROM download_history`)
	return err
}
