package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Triagearr/Triagearr/internal/triagearr"
)

const upsertMediaFileSQL = `
	INSERT INTO media_files(arr_type, file_id, media_id, path, size, last_seen)
	VALUES (?, ?, ?, ?, ?, ?)
	ON CONFLICT(arr_type, file_id) DO UPDATE SET
		media_id=excluded.media_id,
		path=excluded.path,
		size=excluded.size,
		last_seen=excluded.last_seen
`

// UpsertMediaFile records (or refreshes) one *arr-owned file. The file_id is
// the *arr-side primary key (episodeFile.id / movieFile.id), reused by the
// Actor for granular DELETEs.
func (s *Store) UpsertMediaFile(ctx context.Context, f triagearr.MediaFile) error {
	now := time.Now().UTC()
	_, err := s.writer.ExecContext(ctx, upsertMediaFileSQL, string(f.ArrType), f.FileID, int64(f.MediaID), f.Path, f.Size, ts(now))
	if err != nil {
		return fmt.Errorf("upserting media_file %s/%d: %w", f.ArrType, f.FileID, err)
	}
	return nil
}

// SyncMediaFiles makes the stored files of one media item match files, the full
// list the *arr just returned. Upgraded and removed files go away: without that
// LinksByHash keeps targeting dead file IDs. Unchanged rows are not rewritten,
// so polling a steady library writes nothing here; last_seen is thus the time the
// file last changed.
func (s *Store) SyncMediaFiles(ctx context.Context, arrType triagearr.ArrType, mediaID triagearr.MediaID, files []triagearr.MediaFile) error {
	stored, err := s.ListMediaFilesByMedia(ctx, arrType, mediaID)
	if err != nil {
		return err
	}
	stale := make(map[int64]MediaFileRow, len(stored))
	for _, r := range stored {
		stale[r.FileID] = r
	}
	var changed []triagearr.MediaFile
	for _, f := range files {
		old, known := stale[f.FileID]
		delete(stale, f.FileID)
		if !known || old.Path != f.Path || old.Size != f.Size {
			changed = append(changed, f)
		}
	}
	if len(changed) == 0 && len(stale) == 0 {
		return nil
	}
	tx, err := s.writer.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx for media_files of %s/%d: %w", arrType, mediaID, err)
	}
	defer func() { _ = tx.Rollback() }()
	now := ts(time.Now().UTC())
	for _, f := range changed {
		if _, err := tx.ExecContext(ctx, upsertMediaFileSQL,
			string(arrType), f.FileID, int64(mediaID), f.Path, f.Size, now); err != nil {
			return fmt.Errorf("upserting media_file %s/%d: %w", arrType, f.FileID, err)
		}
	}
	for id := range stale {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM media_files WHERE arr_type = ? AND file_id = ?`, string(arrType), id); err != nil {
			return fmt.Errorf("removing media_file %s/%d: %w", arrType, id, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit media_files of %s/%d: %w", arrType, mediaID, err)
	}
	return nil
}

// MediaFileRow is the persisted view used by `inspect media` and the linker.
type MediaFileRow struct {
	ArrType  string    `db:"arr_type"`
	FileID   int64     `db:"file_id"`
	MediaID  int64     `db:"media_id"`
	Path     string    `db:"path"`
	Size     int64     `db:"size"`
	LastSeen time.Time `db:"last_seen"`
}

// ListMediaFilesByMedia returns the files attached to one media item.
func (s *Store) ListMediaFilesByMedia(ctx context.Context, arrType triagearr.ArrType, mediaID triagearr.MediaID) ([]MediaFileRow, error) {
	var rows []MediaFileRow
	if err := s.reader.SelectContext(ctx, &rows, `
		SELECT arr_type, file_id, media_id, path, size, last_seen
		FROM media_files
		WHERE arr_type = ? AND media_id = ?
		ORDER BY path
	`, string(arrType), int64(mediaID)); err != nil {
		return nil, fmt.Errorf("listing media_files: %w", err)
	}
	return rows, nil
}

// PruneMedia drops media items the *arr no longer lists, along with their files.
func (s *Store) PruneMedia(ctx context.Context, arrType triagearr.ArrType, before time.Time) (int, error) {
	tx, err := s.writer.BeginTxx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin prune media tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM media_files WHERE arr_type = ? AND media_id IN (
			SELECT id FROM media WHERE arr_type = ? AND last_seen < ?)
	`, string(arrType), string(arrType), ts(before)); err != nil {
		return 0, fmt.Errorf("pruning files of removed %s media: %w", arrType, err)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM media WHERE arr_type = ? AND last_seen < ?`, string(arrType), ts(before))
	if err != nil {
		return 0, fmt.Errorf("pruning %s media: %w", arrType, err)
	}
	n, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit prune media: %w", err)
	}
	return int(n), nil
}
