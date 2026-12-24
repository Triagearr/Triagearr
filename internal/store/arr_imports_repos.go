package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/Triagearr/Triagearr/internal/triagearr"
)

// UpsertArrImport is UpsertArrImports for a single record.
func (s *Store) UpsertArrImport(ctx context.Context, arrType triagearr.ArrType, rec triagearr.ImportRecord) error {
	return s.UpsertArrImports(ctx, arrType, []triagearr.ImportRecord{rec})
}

// UpsertArrImports records one *arr import-delta (downloadFolderImported events)
// in a single transaction with one prepared statement.
// PK is (arr_type, file_id) — re-imports under the same fileId update the row;
// *arr's behaviour is to allocate a fresh fileId on every import, so collisions
// in practice are rare.
func (s *Store) UpsertArrImports(ctx context.Context, arrType triagearr.ArrType, recs []triagearr.ImportRecord) error {
	if len(recs) == 0 {
		return nil
	}
	return s.writeArrImports(ctx, arrType, recs, false)
}

// ReplaceArrImports swaps the whole import history of one *arr for recs, in one
// transaction: an *arr that starts its history over reuses the file IDs, and the
// old rows would name other titles.
func (s *Store) ReplaceArrImports(ctx context.Context, arrType triagearr.ArrType, recs []triagearr.ImportRecord) error {
	return s.writeArrImports(ctx, arrType, recs, true)
}

func (s *Store) writeArrImports(ctx context.Context, arrType triagearr.ArrType, recs []triagearr.ImportRecord, replace bool) error {
	tx, err := s.writer.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx for arr_imports batch: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if replace {
		if _, err := tx.ExecContext(ctx, `DELETE FROM arr_imports WHERE arr_type = ?`, string(arrType)); err != nil {
			return fmt.Errorf("clearing arr_imports of %s: %w", arrType, err)
		}
	}
	stmt, err := tx.PreparexContext(ctx, `
		INSERT INTO arr_imports(arr_type, file_id, download_id, dropped_path, imported_path, history_id, imported_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(arr_type, file_id) DO UPDATE SET
			download_id=excluded.download_id,
			dropped_path=excluded.dropped_path,
			imported_path=excluded.imported_path,
			history_id=excluded.history_id,
			imported_at=excluded.imported_at
	`)
	if err != nil {
		return fmt.Errorf("prepare arr_imports upsert: %w", err)
	}
	defer func() { _ = stmt.Close() }()
	for _, rec := range recs {
		if _, err := stmt.ExecContext(ctx,
			string(arrType), rec.FileID, string(rec.DownloadID),
			rec.DroppedPath, rec.ImportedPath, rec.HistoryID, ts(rec.ImportedAt),
		); err != nil {
			return fmt.Errorf("upserting arr_import %s/%d: %w", arrType, rec.FileID, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit arr_imports batch: %w", err)
	}
	return nil
}

// LastArrImport returns the import with the highest history.id we've ingested for
// one *arr (identifiers only), so the next poll can fetch only the delta. Zero
// when there is none.
func (s *Store) LastArrImport(ctx context.Context, arrType triagearr.ArrType) (triagearr.ImportRecord, error) {
	var row struct {
		HistoryID  int64  `db:"history_id"`
		FileID     int64  `db:"file_id"`
		DownloadID string `db:"download_id"`
	}
	err := s.reader.GetContext(ctx, &row, `
		SELECT history_id, file_id, download_id FROM arr_imports
		WHERE arr_type = ? ORDER BY history_id DESC LIMIT 1
	`, string(arrType))
	if errors.Is(err, sql.ErrNoRows) {
		return triagearr.ImportRecord{}, nil
	}
	if err != nil {
		return triagearr.ImportRecord{}, fmt.Errorf("last arr_import of %s: %w", arrType, err)
	}
	return triagearr.ImportRecord{HistoryID: row.HistoryID, FileID: row.FileID, DownloadID: triagearr.Hash(row.DownloadID)}, nil
}

// LinksByHash returns the per-file links for a torrent: every *arr file that
// was imported from this download_id AND still exists in media_files. The
// JOIN drops imports whose fileId no longer matches a current media_files
// entry (post-upgrade, manual delete) — keeping the linker output aligned
// with what the Actor can actually act on.
//
// Size comes from media_files (mf.size), the current on-disk file size pulled
// from the live *arr file API — not the import-history size, which old *arr
// versions omitted (recorded as 0) for libraries imported years ago.
func (s *Store) LinksByHash(ctx context.Context, hash triagearr.Hash) ([]triagearr.Link, error) {
	type row struct {
		ArrType      string `db:"arr_type"`
		FileID       int64  `db:"file_id"`
		MediaID      int64  `db:"media_id"`
		DownloadID   string `db:"download_id"`
		DroppedPath  string `db:"dropped_path"`
		ImportedPath string `db:"imported_path"`
		Size         int64  `db:"size"`
		LivePath     string `db:"live_path"`
		TitleSlug    string `db:"title_slug"`
	}
	var rows []row
	if err := s.reader.SelectContext(ctx, &rows, `
		SELECT ai.arr_type, ai.file_id, mf.media_id, ai.download_id,
		       ai.dropped_path, ai.imported_path, mf.size, mf.path AS live_path,
		       COALESCE(m.title_slug, '') AS title_slug
		FROM arr_imports ai
		JOIN media_files mf
		  ON mf.arr_type = ai.arr_type
		 AND mf.file_id  = ai.file_id
		LEFT JOIN media m
		  ON m.arr_type = mf.arr_type
		 AND m.id       = mf.media_id
		WHERE ai.download_id = ?
		ORDER BY ai.arr_type, ai.file_id
	`, strings.ToLower(string(hash))); err != nil {
		return nil, fmt.Errorf("listing links for %s: %w", hash, err)
	}
	out := make([]triagearr.Link, len(rows))
	for i, r := range rows {
		out[i] = triagearr.Link{
			ArrType:      triagearr.ArrType(r.ArrType),
			FileID:       r.FileID,
			MediaID:      r.MediaID,
			DownloadID:   triagearr.Hash(r.DownloadID),
			TitleSlug:    r.TitleSlug,
			DroppedPath:  r.DroppedPath,
			ImportedPath: r.ImportedPath,
			LivePath:     r.LivePath,
			Size:         r.Size,
		}
	}
	return out, nil
}

// CountArrImports returns the number of imports stored for one *arr instance,
// surfaced by `inspect imports`.
func (s *Store) CountArrImports(ctx context.Context, arrType triagearr.ArrType) (int, error) {
	var n int
	if err := s.reader.GetContext(ctx, &n,
		`SELECT COUNT(*) FROM arr_imports WHERE arr_type = ?`,
		string(arrType),
	); err != nil {
		return 0, fmt.Errorf("counting arr_imports: %w", err)
	}
	return n, nil
}
