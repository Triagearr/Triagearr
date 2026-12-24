package pollers

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/Triagearr/Triagearr/internal/triagearr"
)

// ArrStore is the subset of store operations the arr poller needs.
type ArrStore interface {
	UpsertArrInstance(ctx context.Context, typ triagearr.ArrType, url string, healthy bool, lastErr string) error
	UpsertMediaItems(ctx context.Context, items []triagearr.MediaItem) error
	SyncMediaFiles(ctx context.Context, arrType triagearr.ArrType, mediaID triagearr.MediaID, files []triagearr.MediaFile) error
	PruneMedia(ctx context.Context, arrType triagearr.ArrType, before time.Time) (int, error)
	UpsertArrImports(ctx context.Context, arrType triagearr.ArrType, recs []triagearr.ImportRecord) error
	ReplaceArrImports(ctx context.Context, arrType triagearr.ArrType, recs []triagearr.ImportRecord) error
	LastArrImport(ctx context.Context, arrType triagearr.ArrType) (triagearr.ImportRecord, error)
}

// ArrPoller iterates the configured *arr instances and refreshes media + health.
// URLs maps "<type>/<name>" → configured URL, used only to record the latest URL
// in the arr_instances table.
//
// When an instance implements triagearr.FileLister, the poller fans out one
// per-file API call per media item (Sonarr: episodefile, Radarr: moviefile),
// spaced by FileFanoutMinInterval to avoid hammering the *arr.
type ArrPoller struct {
	Instances             []triagearr.ArrInstance
	URLs                  map[string]string
	Store                 ArrStore
	Interval              time.Duration
	FileFanoutMinInterval time.Duration
	// Notify, when non-nil, is signalled after each successful tick so the
	// scorer can re-score against the freshly persisted *arr state.
	Notify chan<- struct{}
}

// URLKey is the lookup key for the URLs map — the arr type string.
func URLKey(typ triagearr.ArrType) string {
	return string(typ)
}

// Name implements Poller.
func (p *ArrPoller) Name() string { return "arr" }

// Run blocks until ctx is cancelled.
func (p *ArrPoller) Run(ctx context.Context) error {
	return TickLoop(ctx, p.Name(), p.Interval, p.tick, p.Notify)
}

func (p *ArrPoller) tick(ctx context.Context) error {
	for _, inst := range p.Instances {
		p.pollOne(ctx, inst)
	}
	return nil
}

func (p *ArrPoller) pollOne(ctx context.Context, inst triagearr.ArrInstance) {
	logger := slog.With("arr", inst.Type())
	url := p.URLs[URLKey(inst.Type())]
	healthErr := inst.HealthCheck(ctx)
	healthy := healthErr == nil
	lastErr := ""
	if healthErr != nil {
		lastErr = healthErr.Error()
	}
	if err := p.Store.UpsertArrInstance(ctx, inst.Type(), url, healthy, lastErr); err != nil {
		logger.Warn("upsert arr_instance failed", "err", err)
	}
	if !healthy {
		logger.Info("arr unhealthy", "err", healthErr)
		return
	}
	pollStart := time.Now().UTC()
	items, err := inst.ListMedia(ctx)
	if err != nil {
		// Stub clients return "not implemented" — log at debug to keep noise down.
		if errors.Is(err, context.Canceled) {
			return
		}
		logger.Debug("list media failed", "err", err)
		return
	}
	// Persist the whole media set in one batched write rather than one Exec per
	// item; media_files has no FK to media, so the per-item file fanout below
	// is unaffected if this batch fails.
	if err := p.Store.UpsertMediaItems(ctx, items); err != nil {
		logger.Warn("upsert media batch failed", "err", err)
	} else if len(items) > 0 {
		// An empty library is more likely a misbehaving *arr than a real wipe.
		if n, err := p.Store.PruneMedia(ctx, inst.Type(), pollStart); err != nil {
			logger.Warn("prune media failed", "err", err)
		} else if n > 0 {
			logger.Info("removed media pruned", "count", n)
		}
	}

	lister, hasFileLister := inst.(triagearr.FileLister)
	filesTotal, filesFailed := 0, 0
	if hasFileLister {
		minInterval := p.FileFanoutMinInterval
		lastFileCall := time.Time{}
		for _, m := range items {
			// Throttle the per-media file API call (the fanout, not the DB).
			if minInterval > 0 && !lastFileCall.IsZero() {
				elapsed := time.Since(lastFileCall)
				if wait := minInterval - elapsed; wait > 0 {
					select {
					case <-ctx.Done():
						return
					case <-time.After(wait):
					}
				}
			}
			lastFileCall = time.Now()
			files, err := lister.ListMediaFiles(ctx, m.ID)
			if err != nil {
				logger.Debug("list media files failed", "id", m.ID, "err", err)
				filesFailed++
				continue
			}
			if err := p.Store.SyncMediaFiles(ctx, inst.Type(), m.ID, files); err != nil {
				logger.Warn("storing media_files failed", "id", m.ID, "err", err)
				continue
			}
			filesTotal += len(files)
		}
	}
	imports, importsFailed := p.syncImports(ctx, inst, logger)
	logger.Info("arr tick complete",
		"media", len(items),
		"files", filesTotal, "files_failed", filesFailed,
		"imports_new", imports, "imports_failed", importsFailed)
}

// syncImports pulls the *arr-side import history delta (from the last import
// stored) and upserts arr_imports. Skipped silently when the client doesn't
// implement ImportLister (stub clients).
//
// The last import is asked for again: when the *arr no longer has it, it was
// reinstalled or restored from a backup and hands out the same IDs to other
// titles (or the title was removed from it, history included). What we remember
// is then replaced by the history it has now.
func (p *ArrPoller) syncImports(ctx context.Context, inst triagearr.ArrInstance, logger *slog.Logger) (ok, failed int) {
	lister, hasImportLister := inst.(triagearr.ImportLister)
	if !hasImportLister {
		return 0, 0
	}
	last, err := p.Store.LastArrImport(ctx, inst.Type())
	if err != nil {
		logger.Warn("reading the last import failed", "err", err)
		return 0, 0
	}
	recs, err := lister.ListImports(ctx, max(last.HistoryID-1, 0))
	write := p.Store.UpsertArrImports
	if err == nil && last.HistoryID > 0 && !hasImport(recs, last) {
		// The delta stops at the first older record by date; look at all of them
		// before concluding.
		recs, err = lister.ListImports(ctx, 0)
		if err == nil && !hasImport(recs, last) {
			logger.Info("import history started over, reading it again", "last_history_id", last.HistoryID, "imports", len(recs))
			write = p.Store.ReplaceArrImports
		}
	}
	if err != nil {
		logger.Warn("list imports failed", "err", err)
		return 0, 0
	}
	if err := write(ctx, inst.Type(), recs); err != nil {
		logger.Warn("upsert arr_imports batch failed", "err", err)
		return 0, len(recs)
	}
	return len(recs), 0
}

func hasImport(recs []triagearr.ImportRecord, want triagearr.ImportRecord) bool {
	return slices.ContainsFunc(recs, func(r triagearr.ImportRecord) bool {
		return r.HistoryID == want.HistoryID && r.FileID == want.FileID && r.DownloadID == want.DownloadID
	})
}
