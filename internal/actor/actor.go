// Package actor performs the destructive side of Triagearr: it consumes a
// Decider run that has been resolved to mode "live" and executes the
// arr-first, qBit-second deletion pipeline described in
// docs/HARDLINK_TOPOLOGY.md and ADR-0003.
//
// One Execute call processes the run's items in order: for each candidate
// it fans out per-file *arr DELETEs, runs the nlink re-check
// (HARDLINK_TOPOLOGY.md), then issues the whole-torrent qBit DELETE. Failures
// are logged per-file in audit_log so a post-mortem can reconstruct partial
// states (8 OK + 1 failed + 1 not-attempted on a season pack). Cross-seed
// safety is enforced at action time by the nlink re-check; ADR-0023 makes the
// stat namespace-safe.
package actor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Triagearr/Triagearr/internal/pollers"
	"github.com/Triagearr/Triagearr/internal/triagearr"
	"github.com/Triagearr/Triagearr/internal/x/retry"
)

// Source is the subset of *store.Store the Actor reads and writes. Tests
// pass an in-memory fake satisfying this interface.
type Source interface {
	GetRun(ctx context.Context, id int64) (triagearr.Run, []triagearr.RunItem, error)
	MarkRunStatus(ctx context.Context, id int64, status string) error
	// MarkRunStopped records an operator-requested clean stop (status "stopped",
	// reason user_stopped), distinct from MarkRunStatus's error/normal states.
	MarkRunStopped(ctx context.Context, id int64) error
	InsertAction(ctx context.Context, a triagearr.Action) (int64, error)
	FinishAction(ctx context.Context, id int64, status triagearr.ActionStatus, finishedAt time.Time, freedBytes int64) error
	AppendAudit(ctx context.Context, e triagearr.AuditEntry) error
	LinksByHash(ctx context.Context, hash triagearr.Hash) ([]triagearr.Link, error)
	// ForgetTorrent evicts a reaped torrent (and its dependent rows) from the
	// store. Called only after a fully successful delete so a later run can't
	// re-target a dead hash.
	ForgetTorrent(ctx context.Context, hash triagearr.Hash) error
	// TorrentExclusion returns why the torrent must not be deleted (protected by
	// the operator since the plan, excluded by the scorer), or "".
	TorrentExclusion(ctx context.Context, hash triagearr.Hash) (string, error)
}

// TorrentClient is the download-client subset the Actor uses: the torrent's
// current state, its files (for the nlink re-check sweep), the other torrents
// (one may seed the same files) and the destructive whole-torrent delete.
// Implemented by *qbit.Client today; any future client (Deluge, etc.) must satisfy the same interface. Per ADR-0027 the Actor retries only its own
// writes (Delete); reads must self-retry transient failures
// inside the client, so the Actor calls them once.
type TorrentClient interface {
	ListTorrents(ctx context.Context) ([]triagearr.Torrent, error)
	Torrent(ctx context.Context, h triagearr.Hash) (triagearr.Torrent, error)
	TorrentFiles(ctx context.Context, h triagearr.Hash) ([]triagearr.TorrentFile, error)
	Delete(ctx context.Context, h triagearr.Hash, opts triagearr.DeleteOpts) error
}

// DeleterResolver returns the *arr FileDeleter for an instance kind, or
// (nil, false) when the instance has `act: false`, is unknown, or doesn't
// implement FileDeleter (stub *arr types).
type DeleterResolver func(arrKind string) (triagearr.FileDeleter, bool)

// Options configures an Actor.
type Options struct {
	Source             Source
	Client             TorrentClient
	Deleter            DeleterResolver
	MaxDeletionsPerRun int           // 0 → unlimited (not recommended outside tests)
	InterActionDelay   time.Duration // sleep between two whole-torrent qBit deletes
	// AddImportExclusion forwards to *arr — when true, deleted releases are
	// added to the import exclusion list so *arr won't re-grab them.
	AddImportExclusion bool
	// Exclusions applies the configured category/tag filters to the client's
	// current answer. Nil means no filter.
	Exclusions func(t triagearr.Torrent) []string
	// Stat is the hardlink-count probe. nil falls back to
	// pollers.DefaultStatNlink (Linux syscall.Stat_t). Tests inject a fake to
	// drive nlink scenarios without touching the filesystem.
	Stat pollers.StatNlink

	now   func() time.Time      // injected in tests
	sleep func(d time.Duration) // injected in tests
}

// Actor executes destructive runs.
type Actor struct {
	opts Options
}

// New constructs an Actor. nil values for the now/sleep hooks fall back to
// time.Now / time.Sleep.
func New(opts Options) *Actor {
	if opts.Source == nil {
		panic("actor: Source is required")
	}
	if opts.Client == nil {
		panic("actor: Client is required")
	}
	if opts.Deleter == nil {
		panic("actor: Deleter resolver is required")
	}
	if opts.now == nil {
		opts.now = func() time.Time { return time.Now().UTC() }
	}
	if opts.sleep == nil {
		opts.sleep = time.Sleep
	}
	if opts.Stat == nil {
		opts.Stat = pollers.DefaultStatNlink
	}
	return &Actor{opts: opts}
}

// Execute drives the destructive pipeline for runID. A run not in mode
// "live" is a no-op (defense in depth against caller mistakes). Runs from
// triggers outside the allowed set (cron, future schedulers) are refused
// per ADR-0015.
func (a *Actor) Execute(ctx context.Context, runID int64) error {
	// opCtx shields the setup reads, the per-candidate pipeline, and the
	// bookkeeping writes from the stop signal: a clean stop must never tear down
	// a candidate mid-flight (the arr→qBit order is atomic, ADR-0003) nor fail
	// loading the run. Cancellation is observed only between candidates via ctx,
	// while the work itself runs on opCtx.
	opCtx := context.WithoutCancel(ctx)

	run, items, err := a.opts.Source.GetRun(opCtx, runID)
	if err != nil {
		return fmt.Errorf("actor: loading run %d: %w", runID, err)
	}
	if run.Mode != string(triagearr.RunModeLive) {
		slog.Debug("actor: run is not live, skipping", "run_id", runID, "mode", run.Mode)
		return nil
	}
	switch run.TriggeredBy {
	case triagearr.RunTriggerDiskPressure, triagearr.RunTriggerHTTP, triagearr.RunTriggerCLI:
	default:
		// ADR-0015: cron and any future scheduled trigger never execute.
		return fmt.Errorf("actor: trigger %q is not allowed to execute (ADR-0015)", run.TriggeredBy)
	}

	if err := a.opts.Source.MarkRunStatus(opCtx, runID, "running"); err != nil {
		return fmt.Errorf("actor: marking run running: %w", err)
	}

	limit := a.opts.MaxDeletionsPerRun
	stopped := false
	for i, item := range items {
		// An operator stop takes effect at the next candidate boundary, leaving
		// the previous candidate fully completed.
		if ctx.Err() != nil {
			slog.Info("actor: stop requested, halting between candidates", "run_id", runID, "processed", i)
			stopped = true
			break
		}
		if limit > 0 && i >= limit {
			slog.Info("actor: rate cap reached", "run_id", runID, "cap", limit, "processed", i)
			break
		}
		if err := a.processCandidate(opCtx, runID, item); err != nil {
			// processCandidate already persisted its terminal state.
			slog.Warn("actor: candidate aborted", "run_id", runID, "hash", item.TorrentHash, "err", err)
		}
		if i+1 < len(items) && a.opts.InterActionDelay > 0 {
			a.opts.sleep(a.opts.InterActionDelay)
		}
	}

	if stopped {
		// Return nil: the run reached a clean terminal state, so the caller must
		// not overwrite it with "aborted".
		if err := a.opts.Source.MarkRunStopped(opCtx, runID); err != nil {
			return fmt.Errorf("actor: marking run stopped: %w", err)
		}
		return nil
	}

	if err := a.opts.Source.MarkRunStatus(opCtx, runID, "completed"); err != nil {
		return fmt.Errorf("actor: marking run completed: %w", err)
	}
	return nil
}

// audit appends one audit_log row for the given action/step. Errors are
// swallowed because audit failures must never abort the destructive
// pipeline — the action's terminal status is still recorded by finish().
func (a *Actor) audit(ctx context.Context, actionID int64, step triagearr.AuditStep, outcome triagearr.AuditOutcome, arrType string, fileID int64, detail string) {
	_ = a.opts.Source.AppendAudit(ctx, triagearr.AuditEntry{
		ActionID:  actionID,
		Timestamp: a.opts.now(),
		Step:      step,
		Outcome:   outcome,
		ArrType:   arrType,
		ArrFileID: fileID,
		Detail:    detail,
	})
}

// processCandidate runs one candidate end-to-end. Errors are non-fatal at
// the run level — the caller continues to the next candidate — but they
// drive the action's terminal status and the audit_log narrative.
func (a *Actor) processCandidate(ctx context.Context, runID int64, item triagearr.RunItem) error {
	started := a.opts.now()
	actionID, err := a.opts.Source.InsertAction(ctx, triagearr.Action{
		RunID:       runID,
		Rank:        item.Rank,
		TorrentHash: item.TorrentHash,
		TorrentName: item.TorrentName,
		StartedAt:   started,
		Status:      triagearr.ActionRunning,
	})
	if err != nil {
		return fmt.Errorf("insert action: %w", err)
	}

	// The plan can be minutes old and the last client poll older still. Ask
	// again: a torrent protected, tagged or moved since then must be honoured.
	torrent, reason, err := a.recheck(ctx, item.TorrentHash)
	if err != nil {
		a.audit(ctx, actionID, triagearr.AuditStepEligibility, triagearr.AuditOutcomeFailed, "", 0, truncate(err.Error()))
		return a.finish(ctx, actionID, triagearr.ActionAbortedNlinkCheck, 0, err)
	}
	if reason != "" {
		a.audit(ctx, actionID, triagearr.AuditStepEligibility, triagearr.AuditOutcomeSkipped, "", 0, truncate(reason))
		return a.finish(ctx, actionID, triagearr.ActionSkippedExcluded, 0, nil)
	}

	links, err := a.opts.Source.LinksByHash(ctx, item.TorrentHash)
	if err != nil {
		a.audit(ctx, actionID, triagearr.AuditStepArrDelete, triagearr.AuditOutcomeFailed, "", 0, fmt.Sprintf("resolving links: %v", err))
		return a.finish(ctx, actionID, triagearr.ActionAbortedArrFail, 0, err)
	}

	files, err := a.torrentFiles(ctx, actionID, torrent.Hash)
	if err != nil {
		return a.finish(ctx, actionID, triagearr.ActionAbortedNlinkCheck, 0, err)
	}
	// Two torrents on the very same paths leave no trace in the hardlink count:
	// deleting one with its files empties the other.
	peer, err := a.samePathPeer(ctx, torrent, files)
	if err != nil {
		a.audit(ctx, actionID, triagearr.AuditStepEligibility, triagearr.AuditOutcomeFailed, "", 0, truncate(err.Error()))
		return a.finish(ctx, actionID, triagearr.ActionAbortedNlinkCheck, 0, err)
	}
	if peer != "" {
		a.audit(ctx, actionID, triagearr.AuditStepEligibility, triagearr.AuditOutcomeSkipped, "", 0, truncate("same files as torrent "+peer))
		return a.finish(ctx, actionID, triagearr.ActionSkippedCrossSeed, 0, nil)
	}
	for _, lk := range links {
		if unrelated(lk, files) {
			err := fmt.Errorf("%s file %d (%s) does not look like it came from this torrent", lk.ArrType, lk.FileID, lk.LivePath)
			a.audit(ctx, actionID, triagearr.AuditStepArrDelete, triagearr.AuditOutcomeSkipped, string(lk.ArrType), lk.FileID, truncate(err.Error()))
			return a.finish(ctx, actionID, triagearr.ActionAbortedArrFail, 0, err)
		}
	}

	// Preflight — same sweep as the re-check below, before anything is destroyed. *arr deletes
	// are irreversible: a torrent the client no longer knows, or a cross-seed
	// peer that appeared since the last files poll, must be caught here, not
	// after the library copy is gone.
	if skip, err := a.checkNlink(ctx, actionID, torrent, files, a.hardlinkCount(links), false); err != nil {
		return a.finish(ctx, actionID, triagearr.ActionAbortedNlinkCheck, 0, err)
	} else if skip {
		return a.finish(ctx, actionID, triagearr.ActionSkippedCrossSeed, 0, nil)
	}

	if err := a.fanoutArr(ctx, actionID, links); err != nil {
		return a.finish(ctx, actionID, triagearr.ActionAbortedArrFail, 0, err)
	}

	// Per-file hardlink re-check (HARDLINK_TOPOLOGY.md). The
	// Decider already filtered cross-seed candidates at election time, but a
	// new cross-seed peer can appear in the TOCTOU window between scoring
	// and action. If ANY file still has nlink > 1 after the *arr deletes, the
	// qBit delete would either free no disk (cross-seed) or break a peer.
	// We abort the qBit step; *arr deletes are NOT rolled back — *arr will
	// re-monitor and re-grab, and the surviving nlink protects the disk.
	files, err = a.torrentFiles(ctx, actionID, torrent.Hash)
	if err != nil {
		return a.finish(ctx, actionID, triagearr.ActionAbortedNlinkCheck, 0, err)
	}
	if skip, err := a.checkNlink(ctx, actionID, torrent, files, 0, true); err != nil {
		// Distinct from ActionAbortedArrFail: fanoutArr already succeeded above,
		// so blaming the *arr layer in the post-mortem would mislead the operator.
		// The audit chain (AuditStepNlinkCheck failed) names the actual culprit.
		return a.finish(ctx, actionID, triagearr.ActionAbortedNlinkCheck, 0, err)
	} else if skip {
		return a.finish(ctx, actionID, triagearr.ActionSkippedCrossSeed, 0, nil)
	}

	delOpts := triagearr.DeleteOpts{DeleteFiles: true, AddImportExclusion: a.opts.AddImportExclusion}
	if err := retry.Do(ctx, func() error {
		return a.opts.Client.Delete(ctx, item.TorrentHash, delOpts)
	}, retry.WithSleep(a.opts.sleep)); err != nil {
		a.audit(ctx, actionID, triagearr.AuditStepQbitDelete, triagearr.AuditOutcomeFailed, "", 0, truncate(err.Error()))
		return a.finish(ctx, actionID, triagearr.ActionFailedQbit, 0, err)
	}
	a.audit(ctx, actionID, triagearr.AuditStepQbitDelete, triagearr.AuditOutcomeOK, "", 0, "")

	if err := a.finish(ctx, actionID, triagearr.ActionSucceeded, item.SizeBytes, nil); err != nil {
		return err
	}
	// The reap is durable: *arr and qBit both deleted. Evict the torrent from
	// our store so a later run can't re-target a dead hash (the 7-day prune
	// grace is for transient qBit disappearances, not torrents we deleted).
	// A failure here is non-fatal — the deletion genuinely happened, the action
	// stays succeeded, and the daily prune cleans up the leftover row.
	if err := a.opts.Source.ForgetTorrent(ctx, item.TorrentHash); err != nil {
		slog.Warn("actor: forgetting reaped torrent", "hash", item.TorrentHash, "err", err)
	}
	return nil
}

// recheck returns the client's current view of the torrent and, when it must no
// longer be deleted, the reason.
func (a *Actor) recheck(ctx context.Context, hash triagearr.Hash) (triagearr.Torrent, string, error) {
	reason, err := a.opts.Source.TorrentExclusion(ctx, hash)
	if err != nil || reason != "" {
		return triagearr.Torrent{}, reason, err
	}
	t, err := a.opts.Client.Torrent(ctx, hash)
	if err != nil {
		return triagearr.Torrent{}, "", fmt.Errorf("reading torrent %s: %w", hash, err)
	}
	if t.State.Busy() {
		return t, "busy: " + string(t.State), nil
	}
	if a.opts.Exclusions != nil {
		reason = strings.Join(a.opts.Exclusions(t), ",")
	}
	return t, reason, nil
}

// torrentFiles fetches the torrent's current file list from the client:
// authoritative, where the in-store snapshot can lag up to one poll.
func (a *Actor) torrentFiles(ctx context.Context, actionID int64, hash triagearr.Hash) ([]triagearr.TorrentFile, error) {
	// The client self-retries transient read failures (ADR-0027), so this is a
	// single call here.
	files, err := a.opts.Client.TorrentFiles(ctx, hash)
	if err != nil {
		a.audit(ctx, actionID, triagearr.AuditStepNlinkCheck, triagearr.AuditOutcomeFailed, "", 0, fmt.Sprintf("qbit files: %v", err))
		return nil, fmt.Errorf("qbit files %s: %w", hash, err)
	}
	// Empty file list means qBit has no data for this hash; deleting without
	// verification could silently nuke inodes referenced by other torrents.
	if len(files) == 0 {
		a.audit(ctx, actionID, triagearr.AuditStepNlinkCheck, triagearr.AuditOutcomeFailed, "", 0, "qbit returned no files")
		return nil, fmt.Errorf("qbit returned no files for hash %s; refusing to delete unverified", hash)
	}
	return files, nil
}

// samePathPeer names another torrent of the client that seeds one of files from
// the same path, or returns "". Only torrents whose content overlaps have their
// file list read.
func (a *Actor) samePathPeer(ctx context.Context, t triagearr.Torrent, files []triagearr.TorrentFile) (string, error) {
	all, err := a.opts.Client.ListTorrents(ctx)
	if err != nil {
		return "", fmt.Errorf("listing torrents: %w", err)
	}
	own := make(map[string]bool, len(files))
	for _, f := range files {
		own[filepath.Join(t.SavePath, f.Name)] = true
	}
	for _, p := range all {
		if p.Hash == t.Hash || !pathsOverlap(contentPath(t), contentPath(p)) {
			continue
		}
		peerFiles, err := a.opts.Client.TorrentFiles(ctx, p.Hash)
		if err != nil {
			return "", fmt.Errorf("reading files of torrent %s: %w", p.Hash, err)
		}
		for _, f := range peerFiles {
			if own[filepath.Join(p.SavePath, f.Name)] {
				return fmt.Sprintf("%s (%s)", p.Hash, p.Name), nil
			}
		}
	}
	return "", nil
}

func contentPath(t triagearr.Torrent) string {
	return cmp.Or(t.ContentPath, t.SavePath)
}

func pathsOverlap(a, b string) bool {
	a, b = strings.TrimRight(a, "/")+"/", strings.TrimRight(b, "/")+"/"
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}

// unrelated reports that nothing ties the *arr's current file to the torrent: its
// name is not the imported one, and its size is none of the torrent's. That is
// what an *arr reinstalled or restored from a backup looks like: it hands out
// again the file IDs our import history holds, for other titles. The same folder
// proves nothing (another episode of the season), except for an archived release,
// whose files have no size to compare.
func unrelated(lk triagearr.Link, files []triagearr.TorrentFile) bool {
	if lk.LivePath == "" || lk.ImportedPath == "" || lk.Size == 0 {
		return false
	}
	if filepath.Base(lk.LivePath) == filepath.Base(lk.ImportedPath) ||
		slices.ContainsFunc(files, func(f triagearr.TorrentFile) bool { return f.Size == lk.Size }) {
		return false
	}
	return filepath.Dir(lk.LivePath) != filepath.Dir(lk.ImportedPath) ||
		slices.ContainsFunc(files, func(f triagearr.TorrentFile) bool { return isVideo(f.Name) })
}

// refuseEmptyDir returns an error when the directory holds nothing, or can't be
// read: the bare mount point of a volume that is gone.
func refuseEmptyDir(path string) error {
	entries, err := os.ReadDir(path)
	if err == nil && len(entries) == 0 {
		err = errors.New("empty directory, is the volume mounted?")
	}
	return err
}

// hardlinkCount counts the *arr files that may hold a second hardlink on the
// torrent's. One that is alone on its inode is a copy.
func (a *Actor) hardlinkCount(links []triagearr.Link) int64 {
	var n int64
	for _, lk := range links {
		if lk.LivePath != "" {
			if _, nlink, err := a.opts.Stat(lk.LivePath); err == nil && nlink == 1 {
				continue
			}
		}
		n++
	}
	return n
}

// isVideo tells the files an *arr tracks one by one from the subtitles and other
// extras it imports, and deletes, along with them.
func isVideo(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mkv", ".mp4", ".m4v", ".avi", ".ts", ".m2ts", ".wmv":
		return true
	}
	return false
}

// checkNlink stats every file of the torrent, in Triagearr's namespace (safe per
// ADR-0023), and reports skip=true when a hardlink will outlive the *arr deletes.
// arrLinks is how many hardlinks those deletes are still to drop: it runs as a
// preflight, then with 0 as the re-check after them. auditOK records the clean
// outcome; the preflight only audits when it stops the candidate.
// ENOENT is not a conflict: someone (cleanup script, the user, a prior failed
// run) already removed the inode — proceed with the qBit delete to keep state
// consistent. Unless the save path itself is missing or empty: that is a lost
// mount, and "no file found" then proves nothing. A genuine FS error returns an err so the
// caller aborts the candidate.
func (a *Actor) checkNlink(ctx context.Context, actionID int64, t triagearr.Torrent, files []triagearr.TorrentFile, arrLinks int64, auditOK bool) (bool, error) {
	savePath := t.SavePath
	ceiling := int64(1)
	if arrLinks > 0 {
		ceiling = 2 // torrent + *arr import
	}
	var checked, gone int
	var shared int64 // videos with a second hardlink
	for _, f := range files {
		abs := filepath.Join(savePath, f.Name)
		_, nlink, statErr := a.opts.Stat(abs)
		if errors.Is(statErr, os.ErrNotExist) {
			gone++
			continue
		}
		if statErr != nil {
			a.audit(ctx, actionID, triagearr.AuditStepNlinkCheck, triagearr.AuditOutcomeFailed, "", 0,
				truncate(fmt.Sprintf("stat %s: %v", abs, statErr)))
			return false, fmt.Errorf("stat %s: %w", abs, statErr)
		}
		checked++
		if nlink > 1 && isVideo(f.Name) {
			shared++
		}
		// More shared videos than *arr files: one of them has another holder, and
		// the library would be deleted only to find it afterwards.
		if nlink > ceiling || shared > arrLinks {
			a.audit(ctx, actionID, triagearr.AuditStepNlinkCheck, triagearr.AuditOutcomeSkipped, "", 0,
				truncate(fmt.Sprintf("nlink=%d %s", nlink, abs)))
			return true, nil
		}
	}
	if checked == 0 {
		_, _, err := a.opts.Stat(savePath)
		if err == nil {
			err = refuseEmptyDir(savePath)
		}
		if err != nil {
			a.audit(ctx, actionID, triagearr.AuditStepNlinkCheck, triagearr.AuditOutcomeFailed, "", 0,
				truncate(fmt.Sprintf("save path %s: %v", savePath, err)))
			return false, fmt.Errorf("save path %s is not reachable: %w", savePath, err)
		}
	}
	if auditOK {
		a.audit(ctx, actionID, triagearr.AuditStepNlinkCheck, triagearr.AuditOutcomeOK, "", 0,
			fmt.Sprintf("%d file(s) with no other hardlink, %d already gone", checked, gone))
	}
	return false, nil
}

// fanoutArr issues per-file DELETEs against the *arr instances that own each
// link. On the first failure the remaining links are recorded as not_attempted
// and the function returns an error.
// Already-deleted *arr files are NOT rolled back (see HARDLINK_TOPOLOGY case 4).
//
// Two-pass: all Deleters are resolved before any DELETE is issued so a missing
// deleter (act=false or unknown kind) never leaves a partially-deleted torrent.
func (a *Actor) fanoutArr(ctx context.Context, actionID int64, links []triagearr.Link) error {
	deleters := make([]triagearr.FileDeleter, len(links))
	for i, lk := range links {
		kind := string(lk.ArrType)
		d, ok := a.opts.Deleter(kind)
		if !ok {
			a.audit(ctx, actionID, triagearr.AuditStepArrDelete, triagearr.AuditOutcomeSkipped, kind, lk.FileID, "instance act=false or no deleter")
			a.markRemaining(ctx, actionID, links[i+1:])
			return fmt.Errorf("instance %q is not actable", kind)
		}
		deleters[i] = d
	}
	delOpts := triagearr.DeleteOpts{DeleteFiles: true, AddImportExclusion: a.opts.AddImportExclusion}
	for i, lk := range links {
		kind := string(lk.ArrType)
		err := retry.Do(ctx, func() error {
			return deleters[i].DeleteMediaFile(ctx, lk.FileID, delOpts)
		}, retry.WithSleep(a.opts.sleep))
		// Upgraded or removed by hand since the last *arr poll (or deleted by an
		// attempt whose response was lost): nothing left to delete. The nlink re-check still
		// vetoes the qBit step if the inode has another holder.
		if errors.Is(err, triagearr.ErrNotFound) {
			a.audit(ctx, actionID, triagearr.AuditStepArrDelete, triagearr.AuditOutcomeOK, kind, lk.FileID, "already gone")
			continue
		}
		if err != nil {
			a.audit(ctx, actionID, triagearr.AuditStepArrDelete, triagearr.AuditOutcomeFailed, kind, lk.FileID, truncate(err.Error()))
			a.markRemaining(ctx, actionID, links[i+1:])
			return fmt.Errorf("arr delete for file %d on %q: %w", lk.FileID, kind, err)
		}
		a.audit(ctx, actionID, triagearr.AuditStepArrDelete, triagearr.AuditOutcomeOK, kind, lk.FileID, "")
	}
	return nil
}

func (a *Actor) markRemaining(ctx context.Context, actionID int64, rest []triagearr.Link) {
	for _, lk := range rest {
		a.audit(ctx, actionID, triagearr.AuditStepArrDelete, triagearr.AuditOutcomeNotAttempted, string(lk.ArrType), lk.FileID, "")
	}
}

func (a *Actor) finish(ctx context.Context, actionID int64, status triagearr.ActionStatus, freed int64, cause error) error {
	finishedAt := a.opts.now()
	if err := a.opts.Source.FinishAction(ctx, actionID, status, finishedAt, freed); err != nil {
		// Persistence failure is logged so an oncall hits it in slog before the
		// caller does. We surface it alongside the original cause so a panicked
		// status in the audit log can be traced back: errors.Join(nil, x) == x,
		// so the cause-less path keeps the same shape.
		slog.Error("actor: finishing action", "action_id", actionID, "status", status, "err", err)
		return errors.Join(cause, fmt.Errorf("persisting terminal status %s: %w", status, err))
	}
	return cause
}

func truncate(s string) string {
	const limit = 500
	if len(s) <= limit {
		return s
	}
	return s[:limit] + "…"
}
