package store

import (
	"context"
	"fmt"
	"time"

	"github.com/Triagearr/Triagearr/internal/triagearr"
)

// TorrentFileRow is the persisted view used by the Decider's cross-seed
// pre-filter (max-nlink lookup) and the Actor's nlink re-check.
type TorrentFileRow struct {
	TorrentHash string     `db:"torrent_hash"`
	RelPath     string     `db:"rel_path"`
	SizeBytes   int64      `db:"size_bytes"`
	Nlink       *int64     `db:"nlink"`
	SampledAt   *time.Time `db:"sampled_at"`
	// StatFailed is set by the files poller when it could not read the file
	// (other than "not found"). Never stored.
	StatFailed bool `db:"-"`
}

const upsertTorrentFileSQL = `
	INSERT INTO torrent_files(torrent_hash, rel_path, size_bytes, nlink, sampled_at)
	VALUES (?, ?, ?, ?, ?)
	ON CONFLICT(torrent_hash, rel_path) DO UPDATE SET
		size_bytes=excluded.size_bytes,
		nlink=excluded.nlink,
		sampled_at=excluded.sampled_at`

// UpsertTorrentFile records one (hash, rel_path) row, refreshing nlink and
// sampled_at when the files-poller revisits. nlink is nullable: a fresh row
// from a qBit-only snapshot (no stat yet) carries NULL until the next poll.
func (s *Store) UpsertTorrentFile(ctx context.Context, hash triagearr.Hash, relPath string, size int64, nlink *int64, sampledAt time.Time) error {
	var sampledArg any
	if sampledAt.IsZero() {
		sampledArg = nil
	} else {
		sampledArg = ts(sampledAt)
	}
	_, err := s.writer.ExecContext(ctx, upsertTorrentFileSQL, string(hash), relPath, size, nlink, sampledArg)
	if err != nil {
		return fmt.Errorf("upserting torrent_file %s/%s: %w", hash, relPath, err)
	}
	return nil
}

// SyncTorrentFiles makes the stored files of one torrent match rows, which must
// hold every file the client lists. Rows of files the torrent no longer has go
// away: their last nlink would otherwise block its election forever. Unchanged
// rows are not rewritten, so a steady-state poll writes nothing; sampled_at is
// thus the time the values last changed. A row flagged StatFailed keeps whatever
// is stored for it.
func (s *Store) SyncTorrentFiles(ctx context.Context, hash triagearr.Hash, rows []TorrentFileRow) error {
	stored, err := s.TorrentFilesByHash(ctx, hash)
	if err != nil {
		return err
	}
	stale := make(map[string]TorrentFileRow, len(stored))
	for _, r := range stored {
		stale[r.RelPath] = r
	}
	var changed []TorrentFileRow
	for _, r := range rows {
		old, known := stale[r.RelPath]
		delete(stale, r.RelPath)
		same := known && old.SizeBytes == r.SizeBytes && (old.Nlink == nil) == (r.Nlink == nil) &&
			(r.Nlink == nil || *old.Nlink == *r.Nlink)
		if !same && !r.StatFailed {
			changed = append(changed, r)
		}
	}
	if len(changed) == 0 && len(stale) == 0 {
		return nil
	}
	tx, err := s.writer.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx for torrent_files of %s: %w", hash, err)
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PreparexContext(ctx, upsertTorrentFileSQL)
	if err != nil {
		return fmt.Errorf("prepare torrent_files upsert: %w", err)
	}
	defer func() { _ = stmt.Close() }()
	for _, r := range changed {
		var sampledArg any
		if r.SampledAt != nil && !r.SampledAt.IsZero() {
			sampledArg = ts(*r.SampledAt)
		}
		if _, err := stmt.ExecContext(ctx, string(hash), r.RelPath, r.SizeBytes, r.Nlink, sampledArg); err != nil {
			return fmt.Errorf("upserting torrent_file %s/%s: %w", hash, r.RelPath, err)
		}
	}
	for path := range stale {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM torrent_files WHERE torrent_hash = ? AND rel_path = ?`, string(hash), path); err != nil {
			return fmt.Errorf("removing torrent_file %s/%s: %w", hash, path, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit torrent_files of %s: %w", hash, err)
	}
	return nil
}

// TorrentFilesByHash returns all files tracked for the given torrent.
func (s *Store) TorrentFilesByHash(ctx context.Context, hash triagearr.Hash) ([]TorrentFileRow, error) {
	var rows []TorrentFileRow
	if err := s.reader.SelectContext(ctx, &rows, `
		SELECT torrent_hash, rel_path, size_bytes, nlink, sampled_at
		FROM torrent_files
		WHERE torrent_hash = ?
		ORDER BY rel_path
	`, string(hash)); err != nil {
		return nil, fmt.Errorf("listing torrent_files for %s: %w", hash, err)
	}
	return rows, nil
}

// MaxNlinkByHashes returns the max(nlink) per torrent hash, scoped to the
// passed hash set. Hashes with no sampled file (all NULL) are absent from the
// result — callers treat absence as "unsampled, keep eligible" (the Decider
// pre-filter), letting the nlink re-check catch the conflict atomically at action time.
func (s *Store) MaxNlinkByHashes(ctx context.Context, hashes []triagearr.Hash) (map[triagearr.Hash]int64, error) {
	out := map[triagearr.Hash]int64{}
	if len(hashes) == 0 {
		return out, nil
	}
	placeholders, args := hashPlaceholders(hashes)
	q := `SELECT torrent_hash, MAX(nlink) AS m
	      FROM torrent_files
	      WHERE nlink IS NOT NULL AND torrent_hash IN (` + placeholders + `)
	      GROUP BY torrent_hash`
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("max nlink: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var h string
		var m int64
		if err := rows.Scan(&h, &m); err != nil {
			return nil, fmt.Errorf("scanning max nlink: %w", err)
		}
		out[triagearr.Hash(h)] = m
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating max nlink: %w", err)
	}
	return out, nil
}

// SharedPathHashes returns the torrents seeding a file that another torrent
// seeds from the same path. Those last seen before seenSince left the client and
// do not count.
func (s *Store) SharedPathHashes(ctx context.Context, seenSince time.Time) (map[triagearr.Hash]bool, error) {
	var hashes []string
	if err := s.reader.SelectContext(ctx, &hashes, `
		WITH f AS (
			SELECT tf.torrent_hash AS hash, RTRIM(t.save_path, '/') || '/' || tf.rel_path AS path
			FROM torrent_files tf
			JOIN torrents t ON t.hash = tf.torrent_hash
			WHERE t.last_seen >= ?
		)
		SELECT DISTINCT hash FROM f
		WHERE path IN (SELECT path FROM f GROUP BY path HAVING COUNT(*) > 1)`, ts(seenSince)); err != nil {
		return nil, fmt.Errorf("listing torrents on shared paths: %w", err)
	}
	out := make(map[triagearr.Hash]bool, len(hashes))
	for _, h := range hashes {
		out[triagearr.Hash(h)] = true
	}
	return out, nil
}
