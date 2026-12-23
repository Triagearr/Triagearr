package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Triagearr/Triagearr/internal/triagearr"
)

// InsertRun persists a Run header and returns its assigned ID.
func (s *Store) InsertRun(ctx context.Context, r triagearr.Run) (int64, error) {
	res, err := s.writer.ExecContext(ctx, `
		INSERT INTO runs(triggered_by, triggered_at, mode,
		                 free_pct_at_fire, target_free_pct,
		                 estimated_freed_bytes, stop_reason, status)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, string(r.TriggeredBy), ts(r.TriggeredAt), r.Mode,
		r.FreePctAtFire, r.TargetFreePct,
		r.EstimatedFreedBytes, string(r.StopReason), r.Status)
	if err != nil {
		return 0, fmt.Errorf("inserting run: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("reading inserted run id: %w", err)
	}
	return id, nil
}

// InsertRunItems writes the candidate set for a run in a single transaction.
func (s *Store) InsertRunItems(ctx context.Context, runID int64, items []triagearr.RunItem) error {
	if len(items) == 0 {
		return nil
	}
	tx, err := s.writer.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx for run_items: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PreparexContext(ctx, `
		INSERT INTO run_items(run_id, rank, torrent_hash, torrent_name, score, size_bytes, would_free_bytes)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return fmt.Errorf("prepare run_items insert: %w", err)
	}
	defer func() { _ = stmt.Close() }()
	for _, it := range items {
		if _, err := stmt.ExecContext(ctx, runID, it.Rank, string(it.TorrentHash), it.TorrentName, it.Score, it.SizeBytes, it.WouldFreeBytes); err != nil {
			return fmt.Errorf("insert run_item rank=%d: %w", it.Rank, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit run_items: %w", err)
	}
	return nil
}

// MarkRunStatus updates only the status column of an existing run.
func (s *Store) MarkRunStatus(ctx context.Context, id int64, status string) error {
	return s.updateRun(ctx, id, `UPDATE runs SET status = ? WHERE id = ?`, status)
}

// MarkRunStopped marks a run cut short by an operator: status "stopped" plus
// the user_stopped reason, so the UI can distinguish a clean stop from an error
// abort or a target-reached completion.
func (s *Store) MarkRunStopped(ctx context.Context, id int64) error {
	return s.updateRun(ctx, id,
		`UPDATE runs SET status = 'stopped', stop_reason = ? WHERE id = ?`,
		string(triagearr.StopUserStopped))
}

// AbortInterruptedRuns closes live runs, and their unfinished actions, that a
// dead process left "pending" or "running". Callers must hold the run lock, so
// no such run can still be alive. finished_at stays NULL: nobody knows when.
func (s *Store) AbortInterruptedRuns(ctx context.Context) (int, error) {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE runs SET status = 'aborted' WHERE mode = 'live' AND status IN ('pending', 'running')`)
	if err != nil {
		return 0, fmt.Errorf("aborting interrupted runs: %w", err)
	}
	if _, err := s.writer.ExecContext(ctx,
		`UPDATE actions SET status = ? WHERE status IN (?, ?)`,
		string(triagearr.ActionInterrupted), string(triagearr.ActionPending), string(triagearr.ActionRunning)); err != nil {
		return 0, fmt.Errorf("closing interrupted actions: %w", err)
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// updateRun runs a single-row UPDATE against runs keyed by id (passed last) and
// reports "run not found" when nothing matched, sparing each marker the same
// exec/rows-affected boilerplate.
func (s *Store) updateRun(ctx context.Context, id int64, query string, args ...any) error {
	res, err := s.writer.ExecContext(ctx, query, append(args, id)...)
	if err != nil {
		return fmt.Errorf("updating run %d: %w", id, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected on run %d: %w", id, err)
	}
	if n == 0 {
		return fmt.Errorf("run %d not found", id)
	}
	return nil
}

// runRow is the on-disk shape of one runs row.
type runRow struct {
	ID                  int64           `db:"id"`
	TriggeredBy         string          `db:"triggered_by"`
	TriggeredAt         time.Time       `db:"triggered_at"`
	Mode                string          `db:"mode"`
	FreePctAtFire       sql.NullFloat64 `db:"free_pct_at_fire"`
	TargetFreePct       sql.NullFloat64 `db:"target_free_pct"`
	EstimatedFreedBytes int64           `db:"estimated_freed_bytes"`
	StopReason          string          `db:"stop_reason"`
	Status              string          `db:"status"`
}

func (r runRow) toRun() triagearr.Run {
	return triagearr.Run{
		ID:                  r.ID,
		TriggeredBy:         triagearr.RunTrigger(r.TriggeredBy),
		TriggeredAt:         r.TriggeredAt,
		Mode:                r.Mode,
		FreePctAtFire:       r.FreePctAtFire.Float64,
		TargetFreePct:       r.TargetFreePct.Float64,
		EstimatedFreedBytes: r.EstimatedFreedBytes,
		StopReason:          triagearr.RunStopReason(r.StopReason),
		Status:              r.Status,
	}
}

// GetRun returns a run by id. Returns sql.ErrNoRows when unknown.
func (s *Store) GetRun(ctx context.Context, id int64) (triagearr.Run, []triagearr.RunItem, error) {
	var row runRow
	if err := s.reader.GetContext(ctx, &row, `
		SELECT id, triggered_by, triggered_at, mode,
		       free_pct_at_fire, target_free_pct,
		       estimated_freed_bytes, stop_reason, status
		FROM runs WHERE id = ?
	`, id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return triagearr.Run{}, nil, err
		}
		return triagearr.Run{}, nil, fmt.Errorf("loading run %d: %w", id, err)
	}
	type itemRow struct {
		Rank           int     `db:"rank"`
		TorrentHash    string  `db:"torrent_hash"`
		TorrentName    string  `db:"torrent_name"`
		Score          float64 `db:"score"`
		SizeBytes      int64   `db:"size_bytes"`
		WouldFreeBytes int64   `db:"would_free_bytes"`
	}
	var items []itemRow
	if err := s.reader.SelectContext(ctx, &items, `
		SELECT rank, torrent_hash, torrent_name, score, size_bytes, would_free_bytes
		FROM run_items WHERE run_id = ? ORDER BY rank ASC
	`, id); err != nil {
		return triagearr.Run{}, nil, fmt.Errorf("loading items for run %d: %w", id, err)
	}
	out := make([]triagearr.RunItem, len(items))
	for i, it := range items {
		out[i] = triagearr.RunItem{
			RunID:          id,
			Rank:           it.Rank,
			TorrentHash:    triagearr.Hash(it.TorrentHash),
			TorrentName:    it.TorrentName,
			Score:          it.Score,
			SizeBytes:      it.SizeBytes,
			WouldFreeBytes: it.WouldFreeBytes,
		}
	}
	return row.toRun(), out, nil
}

// TorrentBasic is the slim torrent view the Decider needs: hash + save_path
// (sanity filter against the volume path) + size (for budget accumulation).
type TorrentBasic struct {
	Hash     string `db:"hash"`
	SavePath string `db:"save_path"`
	Size     int64  `db:"size"`
	// LastSeen is the client poll that last listed the torrent; State is qBit's
	// state at the latest snapshot ("" when none).
	LastSeen time.Time `db:"last_seen"`
	State    string    `db:"state"`
	// Protected is the operator's flag itself, not the scorer's copy of it.
	Protected bool `db:"protected"`
}

// ListTorrentsBasic returns every torrent in the store, slim columns only.
// The result is unordered; the Decider zips it with ListScores by hash.
func (s *Store) ListTorrentsBasic(ctx context.Context) ([]TorrentBasic, error) {
	var rows []TorrentBasic
	if err := s.reader.SelectContext(ctx, &rows, `
		SELECT t.hash, t.save_path, t.size, t.last_seen, t.protected,
		       COALESCE((SELECT s.state FROM snapshots_raw s
		                 WHERE s.torrent_hash = t.hash ORDER BY s.ts DESC LIMIT 1), '') AS state
		FROM torrents t
	`); err != nil {
		return nil, fmt.Errorf("listing torrents basic: %w", err)
	}
	return rows, nil
}

// ListRunsOpts tunes ListRuns.
type ListRunsOpts struct {
	Limit int
}

// ListRuns returns runs ordered by triggered_at descending (most recent first).
func (s *Store) ListRuns(ctx context.Context, opts ListRunsOpts) ([]triagearr.Run, error) {
	q := `
		SELECT id, triggered_by, triggered_at, mode,
		       free_pct_at_fire, target_free_pct,
		       estimated_freed_bytes, stop_reason, status
		FROM runs
		ORDER BY triggered_at DESC, id DESC
	`
	if opts.Limit > 0 {
		q += fmt.Sprintf(" LIMIT %d", opts.Limit)
	}
	var rows []runRow
	if err := s.reader.SelectContext(ctx, &rows, q); err != nil {
		return nil, fmt.Errorf("listing runs: %w", err)
	}
	out := make([]triagearr.Run, len(rows))
	for i, r := range rows {
		out[i] = r.toRun()
	}
	return out, nil
}
