package actor_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Triagearr/Triagearr/internal/actor"
	"github.com/Triagearr/Triagearr/internal/triagearr"
)

// fakeSource is an in-memory Source. It mirrors enough of the store contract
// for the actor tests without needing SQLite.
type fakeSource struct {
	mu       sync.Mutex
	run      triagearr.Run
	items    []triagearr.RunItem
	links    map[triagearr.Hash][]triagearr.Link
	runs     map[int64]string                 // id → status
	actions  map[int64]*triagearr.Action      // by action id
	audit    map[int64][]triagearr.AuditEntry // action id → entries
	nextAct  int64
	insErr   error            // optional: error on InsertAction
	linksErr error            // optional: error on LinksByHash
	forgot   []triagearr.Hash // hashes evicted via ForgetTorrent

	excluded map[triagearr.Hash]string // TorrentExclusion answers

	stopReason string // set by MarkRunStopped
}

func newFakeSource(run triagearr.Run, items []triagearr.RunItem, links map[triagearr.Hash][]triagearr.Link) *fakeSource {
	run.ID = 1
	return &fakeSource{
		run:     run,
		items:   items,
		links:   links,
		runs:    map[int64]string{1: run.Status},
		actions: map[int64]*triagearr.Action{},
		audit:   map[int64][]triagearr.AuditEntry{},
	}
}

func (f *fakeSource) GetRun(_ context.Context, id int64) (triagearr.Run, []triagearr.RunItem, error) {
	if id != f.run.ID {
		return triagearr.Run{}, nil, errors.New("run not found")
	}
	return f.run, f.items, nil
}

func (f *fakeSource) MarkRunStatus(_ context.Context, id int64, status string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs[id] = status
	return nil
}

func (f *fakeSource) MarkRunStopped(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runs[id] = "stopped"
	f.stopReason = string(triagearr.StopUserStopped)
	return nil
}

func (f *fakeSource) InsertAction(_ context.Context, a triagearr.Action) (int64, error) {
	if f.insErr != nil {
		return 0, f.insErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextAct++
	a.ID = f.nextAct
	cp := a
	f.actions[a.ID] = &cp
	return a.ID, nil
}

func (f *fakeSource) FinishAction(_ context.Context, id int64, status triagearr.ActionStatus, finishedAt time.Time, freedBytes int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.actions[id]
	if !ok {
		return errors.New("action not found")
	}
	a.Status = status
	a.FinishedAt = finishedAt
	a.FreedBytes = freedBytes
	return nil
}

func (f *fakeSource) AppendAudit(_ context.Context, e triagearr.AuditEntry) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.audit[e.ActionID] = append(f.audit[e.ActionID], e)
	return nil
}

func (f *fakeSource) LinksByHash(_ context.Context, hash triagearr.Hash) ([]triagearr.Link, error) {
	if f.linksErr != nil {
		return nil, f.linksErr
	}
	return f.links[hash], nil
}

func (f *fakeSource) TorrentExclusion(_ context.Context, h triagearr.Hash) (string, error) {
	return f.excluded[h], nil
}

func (f *fakeSource) ForgetTorrent(_ context.Context, hash triagearr.Hash) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgot = append(f.forgot, hash)
	return nil
}

// fakeQbit records every Delete call and can be programmed to fail N times.
// Per-hash file lists drive the nlink re-check sweep.
type fakeQbit struct {
	mu         sync.Mutex
	calls      []triagearr.Hash
	files      map[triagearr.Hash][]triagearr.TorrentFile
	torrents   map[triagearr.Hash]triagearr.Torrent // overrides the default, idle torrent
	failN      int                                  // first N calls fail with the given error
	failErr    error                                // if nil, errors.New("boom") wrapped with ErrTransient when transient=true
	filesFailN int                                  // first N TorrentFiles calls fail with filesErr
	filesErr   error
	listErr    error
	filesCalls int
	onDelete   func(h triagearr.Hash) // optional: fired after recording each Delete
}

func (q *fakeQbit) ListTorrents(context.Context) ([]triagearr.Torrent, error) {
	out := make([]triagearr.Torrent, 0, len(q.torrents))
	for h, t := range q.torrents {
		t.Hash = h
		out = append(out, t)
	}
	return out, q.listErr
}

func (q *fakeQbit) Torrent(_ context.Context, h triagearr.Hash) (triagearr.Torrent, error) {
	if t, ok := q.torrents[h]; ok {
		t.Hash = h
		return t, nil
	}
	// A directory that exists: files missing from it are gone, not unmounted.
	return triagearr.Torrent{Hash: h, SavePath: os.TempDir(), State: "stalledUP"}, nil
}

func (q *fakeQbit) TorrentFiles(_ context.Context, h triagearr.Hash) ([]triagearr.TorrentFile, error) {
	q.mu.Lock()
	q.filesCalls++
	if q.filesFailN > 0 {
		q.filesFailN--
		err := q.filesErr
		q.mu.Unlock()
		return nil, err
	}
	q.mu.Unlock()
	if files, ok := q.files[h]; ok {
		return files, nil
	}
	// Default: one sentinel file so the nlink re-check can proceed. Tests that need specific
	// file lists (nlink scenarios) populate q.files explicitly.
	return []triagearr.TorrentFile{{Name: "file.mkv"}}, nil
}

func (q *fakeQbit) Delete(_ context.Context, h triagearr.Hash, _ triagearr.DeleteOpts) error {
	q.mu.Lock()
	q.calls = append(q.calls, h)
	failN := q.failN
	if q.failN > 0 {
		q.failN--
	}
	hook := q.onDelete
	q.mu.Unlock()
	if hook != nil {
		hook(h)
	}
	if failN > 0 {
		return q.failErr
	}
	return nil
}

// fakeDeleter is a per-arr FileDeleter that records the file_ids it sees and
// can be programmed to fail on specific calls.
type fakeDeleter struct {
	name     string
	mu       sync.Mutex
	calls    []int64
	failOn   map[int64]error // file_id → error to return
	failOnce map[int64]int   // how many remaining failures per file_id (decrement to 0)
}

func newFakeDeleter(name string) *fakeDeleter {
	return &fakeDeleter{name: name, failOn: map[int64]error{}, failOnce: map[int64]int{}}
}

func (d *fakeDeleter) DeleteMediaFile(_ context.Context, fileID int64, _ triagearr.DeleteOpts) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, fileID)
	if remaining, ok := d.failOnce[fileID]; ok && remaining > 0 {
		d.failOnce[fileID] = remaining - 1
		return d.failOn[fileID]
	}
	if err, ok := d.failOn[fileID]; ok {
		if _, transient := d.failOnce[fileID]; !transient {
			return err
		}
	}
	return nil
}

func resolverFor(deleters ...*fakeDeleter) actor.DeleterResolver {
	return func(name string) (triagearr.FileDeleter, bool) {
		for _, d := range deleters {
			if d.name == name {
				return d, true
			}
		}
		return nil, false
	}
}

func liveRun(items []triagearr.RunItem) triagearr.Run {
	return triagearr.Run{
		TriggeredBy: triagearr.RunTriggerDiskPressure,
		TriggeredAt: time.Now().UTC(),
		Mode:        string(triagearr.RunModeLive),
		StopReason:  triagearr.StopTargetReached,
		Status:      "pending",
	}
}

func TestActor_HappyPath_singleFile(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h1", TorrentName: "Some Show S01E01", SizeBytes: 1000}}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
		"h1": {{ArrType: triagearr.ArrTypeSonarr, FileID: 42}},
	})
	q := &fakeQbit{}
	d := newFakeDeleter("sonarr")
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d)})

	require.NoError(t, a.Execute(context.Background(), 1))

	require.Equal(t, "Some Show S01E01", src.actions[1].TorrentName, "name snapshotted onto the action")
	require.Equal(t, []int64{42}, d.calls)
	require.Equal(t, []triagearr.Hash{"h1"}, q.calls)
	require.Equal(t, "completed", src.runs[1])
	require.Len(t, src.actions, 1)
	act := src.actions[1]
	require.Equal(t, triagearr.ActionSucceeded, act.Status)
	require.Equal(t, int64(1000), act.FreedBytes)

	rows := src.audit[1]
	require.Len(t, rows, 3)
	require.Equal(t, triagearr.AuditStepArrDelete, rows[0].Step)
	require.Equal(t, triagearr.AuditOutcomeOK, rows[0].Outcome)
	require.Equal(t, triagearr.AuditStepNlinkCheck, rows[1].Step)
	require.Equal(t, triagearr.AuditOutcomeOK, rows[1].Outcome)
	require.Equal(t, triagearr.AuditStepQbitDelete, rows[2].Step)
	require.Equal(t, triagearr.AuditOutcomeOK, rows[2].Outcome)

	// A durable reap evicts the torrent from the store so a later run can't
	// re-target the dead hash.
	require.Equal(t, []triagearr.Hash{"h1"}, src.forgot)
}

// TestActor_StopBetweenCandidates verifies an operator stop (ctx cancelled
// mid-run) halts cleanly: the candidate in flight finishes fully, the next one
// is never touched, and the run lands in the dedicated "stopped" terminal state.
func TestActor_StopBetweenCandidates(t *testing.T) {
	items := []triagearr.RunItem{
		{Rank: 0, TorrentHash: "h1", TorrentName: "First", SizeBytes: 1000},
		{Rank: 1, TorrentHash: "h2", TorrentName: "Second", SizeBytes: 2000},
	}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
		"h1": {{ArrType: triagearr.ArrTypeSonarr, FileID: 1}},
		"h2": {{ArrType: triagearr.ArrTypeSonarr, FileID: 2}},
	})
	ctx, cancel := context.WithCancel(context.Background())
	// Cancel once the first candidate's qBit delete has been issued: candidate
	// h1 still completes (forget happens after Delete returns), and the loop
	// observes the cancellation before reaching h2.
	q := &fakeQbit{onDelete: func(_ triagearr.Hash) { cancel() }}
	d := newFakeDeleter("sonarr")
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d)})

	require.NoError(t, a.Execute(ctx, 1))

	require.Equal(t, "stopped", src.runs[1])
	require.Equal(t, string(triagearr.StopUserStopped), src.stopReason)
	// Only the first candidate ran, and it ran to completion.
	require.Equal(t, []triagearr.Hash{"h1"}, q.calls)
	require.Equal(t, []int64{1}, d.calls)
	require.Equal(t, []triagearr.Hash{"h1"}, src.forgot, "second candidate must be untouched")
	require.Len(t, src.actions, 1)
	require.Equal(t, triagearr.ActionSucceeded, src.actions[1].Status)
}

func TestActor_SeasonPack_8files_allOK(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "pack", SizeBytes: 80000}}
	var links []triagearr.Link
	for i := int64(1); i <= 8; i++ {
		links = append(links, triagearr.Link{ArrType: triagearr.ArrTypeSonarr, FileID: i})
	}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{"pack": links})
	q := &fakeQbit{}
	d := newFakeDeleter("sonarr")
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d)})

	require.NoError(t, a.Execute(context.Background(), 1))

	require.Len(t, d.calls, 8)
	require.Equal(t, []triagearr.Hash{"pack"}, q.calls)
	require.Equal(t, triagearr.ActionSucceeded, src.actions[1].Status)
	require.Len(t, src.audit[1], 10) // 8 arr + 1 nlink check + 1 qbit
}

func TestActor_ArrFailMidway_NotAttemptedRecorded(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "pack", SizeBytes: 80000}}
	var links []triagearr.Link
	for i := int64(1); i <= 10; i++ {
		links = append(links, triagearr.Link{ArrType: triagearr.ArrTypeSonarr, FileID: i})
	}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{"pack": links})
	q := &fakeQbit{}
	d := newFakeDeleter("sonarr")
	d.failOn[5] = errors.New("HTTP 404") // hard fail (not transient)
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d)})

	require.NoError(t, a.Execute(context.Background(), 1))

	// 4 OK (1..4) + 1 failed (5) + 5 not_attempted (6..10) ; qBit not called
	require.Empty(t, q.calls)
	rows := src.audit[1]
	require.Len(t, rows, 10)
	var ok, failed, notAttempted int
	for _, r := range rows {
		switch r.Outcome {
		case triagearr.AuditOutcomeOK:
			ok++
		case triagearr.AuditOutcomeFailed:
			failed++
		case triagearr.AuditOutcomeNotAttempted:
			notAttempted++
		}
	}
	require.Equal(t, 4, ok)
	require.Equal(t, 1, failed)
	require.Equal(t, 5, notAttempted)
	require.Equal(t, triagearr.ActionAbortedArrFail, src.actions[1].Status)
	require.Equal(t, int64(0), src.actions[1].FreedBytes)
}

func TestActor_QbitFail_ArrAlreadyDone(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h1", SizeBytes: 500}}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
		"h1": {{ArrType: triagearr.ArrTypeSonarr, FileID: 1}},
	})
	q := &fakeQbit{failN: 5, failErr: errors.New("connection refused")} // not transient → no retry
	d := newFakeDeleter("sonarr")
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d)})

	require.NoError(t, a.Execute(context.Background(), 1))
	require.Equal(t, triagearr.ActionFailedQbit, src.actions[1].Status)
	// arr was called (1 OK) before qBit failed
	require.Equal(t, []int64{1}, d.calls)
	// qBit called exactly once (no retry on non-transient)
	require.Len(t, q.calls, 1)
	// qBit still holds the torrent → it must NOT be forgotten from the store.
	require.Empty(t, src.forgot)
}

func TestActor_QbitTransientRetry(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h1", SizeBytes: 500}}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
		"h1": {{ArrType: triagearr.ArrTypeSonarr, FileID: 1}},
	})
	q := &fakeQbit{failN: 2, failErr: errTransient(errors.New("502"))}
	d := newFakeDeleter("sonarr")
	a := actor.New(actor.Options{
		Source:  src,
		Client:  q,
		Deleter: resolverFor(d),
	})
	require.NoError(t, a.Execute(context.Background(), 1))
	require.Equal(t, triagearr.ActionSucceeded, src.actions[1].Status)
	require.Len(t, q.calls, 3) // 2 transient fails + 1 success
}

func errTransient(inner error) error {
	return wrapTransient{inner: inner}
}

type wrapTransient struct{ inner error }

func (w wrapTransient) Error() string { return w.inner.Error() }
func (w wrapTransient) Is(target error) bool {
	return target == triagearr.ErrTransient
}

func TestActor_RateCap_StopsEarly(t *testing.T) {
	items := []triagearr.RunItem{
		{Rank: 0, TorrentHash: "a", SizeBytes: 1},
		{Rank: 1, TorrentHash: "b", SizeBytes: 1},
		{Rank: 2, TorrentHash: "c", SizeBytes: 1},
	}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
		"a": {{ArrType: triagearr.ArrTypeSonarr, FileID: 1}},
		"b": {{ArrType: triagearr.ArrTypeSonarr, FileID: 2}},
		"c": {{ArrType: triagearr.ArrTypeSonarr, FileID: 3}},
	})
	q := &fakeQbit{}
	d := newFakeDeleter("sonarr")
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d), MaxDeletionsPerRun: 2})

	require.NoError(t, a.Execute(context.Background(), 1))
	require.Len(t, src.actions, 2) // c never inserted
	require.Equal(t, []triagearr.Hash{"a", "b"}, q.calls)
}

func TestActor_DryRunMode_NoCallsMade(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h", SizeBytes: 1}}
	run := liveRun(items)
	run.Mode = "dry-run"
	src := newFakeSource(run, items, map[triagearr.Hash][]triagearr.Link{
		"h": {{ArrType: triagearr.ArrTypeSonarr, FileID: 1}},
	})
	q := &fakeQbit{}
	d := newFakeDeleter("sonarr")
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d)})

	require.NoError(t, a.Execute(context.Background(), 1))
	require.Empty(t, q.calls)
	require.Empty(t, d.calls)
	require.Empty(t, src.actions)
}

func TestActor_CronTriggered_Refused(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h", SizeBytes: 1}}
	run := liveRun(items)
	run.TriggeredBy = triagearr.RunTrigger("cron")
	src := newFakeSource(run, items, map[triagearr.Hash][]triagearr.Link{
		"h": {{ArrType: triagearr.ArrTypeSonarr, FileID: 1}},
	})
	q := &fakeQbit{}
	d := newFakeDeleter("sonarr")
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d)})

	err := a.Execute(context.Background(), 1)
	require.Error(t, err)
	require.Empty(t, q.calls)
}

// TestActor_NlinkRecheck_SkipsCrossSeed exercises the atomic nlink re-check: a file
// reporting nlink>1 after the *arr fan-out indicates a cross-seed peer (or
// some other inode-sharing holder) appeared between scoring and action. The
// qBit delete must be aborted so the peer keeps seeding.
func TestActor_NlinkRecheck_SkipsCrossSeed(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h", SizeBytes: 1000}}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
		"h": {{ArrType: triagearr.ArrTypeSonarr, FileID: 1}},
	})
	q := &fakeQbit{files: map[triagearr.Hash][]triagearr.TorrentFile{
		"h": {{Name: "ep01.mkv"}, {Name: "ep02.mkv"}},
	}}
	d := newFakeDeleter("sonarr")
	// Second file reports nlink=2 → cross-seed conflict, abort qBit step.
	stat := func(path string) (int64, int64, error) {
		if filepath.Base(path) == "ep02.mkv" {
			return 0, 2, nil
		}
		return 0, 1, nil
	}
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d), Stat: stat})

	require.NoError(t, a.Execute(context.Background(), 1))
	require.Empty(t, q.calls, "qBit delete must not run when the nlink re-check sees nlink>1")
	require.Equal(t, []int64{1}, d.calls, "*arr deletes already happened (not rolled back)")
	require.Equal(t, triagearr.ActionSkippedCrossSeed, src.actions[1].Status)
	require.Equal(t, int64(0), src.actions[1].FreedBytes)
	// Torrent is still alive in qBit (cross-seed) → must NOT be forgotten.
	require.Empty(t, src.forgot)

	rows := src.audit[1]
	require.Len(t, rows, 2) // 1 arr_delete OK + 1 nlink_check Skipped
	require.Equal(t, triagearr.AuditStepArrDelete, rows[0].Step)
	require.Equal(t, triagearr.AuditStepNlinkCheck, rows[1].Step)
	require.Equal(t, triagearr.AuditOutcomeSkipped, rows[1].Outcome)
	require.Contains(t, rows[1].Detail, "nlink=2")
}

// TestActor_NlinkRecheck_StatErrorAborts exercises the "fanoutArr succeeded then nlink re-check
// stat hit a non-ENOENT error" case (EACCES / EIO / lost mount). The action
// must record ActionAbortedNlinkCheck — not ActionAbortedArrFail, which would
// misdirect the post-mortem to the *arr layer that actually succeeded.
func TestActor_NlinkRecheck_StatErrorAborts(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h", SizeBytes: 1000}}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
		"h": {{ArrType: triagearr.ArrTypeSonarr, FileID: 1}},
	})
	q := &fakeQbit{files: map[triagearr.Hash][]triagearr.TorrentFile{
		"h": {{Name: "ep01.mkv"}},
	}}
	d := newFakeDeleter("sonarr")
	calls := 0
	stat := func(_ string) (int64, int64, error) {
		if calls++; calls == 1 {
			return 0, 2, nil // the preflight passes, the mount is lost afterwards
		}
		return 0, 0, errors.New("permission denied")
	}
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d), Stat: stat})

	require.NoError(t, a.Execute(context.Background(), 1))
	require.Empty(t, q.calls, "qBit delete must not run when the stat failed")
	require.Equal(t, []int64{1}, d.calls, "*arr deletes already happened (not rolled back)")
	require.Equal(t, triagearr.ActionAbortedNlinkCheck, src.actions[1].Status,
		"must NOT be ActionAbortedArrFail — the *arr layer succeeded")
}

// TestActor_NlinkRecheck_EnoentProceeds: a stale qBit file list pointing at an inode
// already removed (cleanup script, manual rm, prior crash) is not a conflict
// — nothing to protect on the *arr side. Proceed with qBit delete.
func TestActor_NlinkRecheck_EnoentProceeds(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h", SizeBytes: 1000}}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
		"h": {{ArrType: triagearr.ArrTypeSonarr, FileID: 1}},
	})
	q := &fakeQbit{files: map[triagearr.Hash][]triagearr.TorrentFile{
		"h": {{Name: "ep01.mkv"}},
	}}
	d := newFakeDeleter("sonarr")
	stat := func(path string) (int64, int64, error) {
		if path == os.TempDir() {
			return 0, 2, nil
		}
		return 0, 0, os.ErrNotExist
	}
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d), Stat: stat})

	require.NoError(t, a.Execute(context.Background(), 1))
	require.Equal(t, []triagearr.Hash{"h"}, q.calls)
	require.Equal(t, triagearr.ActionSucceeded, src.actions[1].Status)
}

// When the save path is the mount point itself, a lost volume leaves it there,
// empty: the files are not gone, they are out of sight.
func TestActor_EmptySavePath_IsALostMount(t *testing.T) {
	items := []triagearr.RunItem{{TorrentHash: "h", SizeBytes: 1000}}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
		"h": {{ArrType: triagearr.ArrTypeSonarr, FileID: 1}},
	})
	q := &fakeQbit{
		torrents: map[triagearr.Hash]triagearr.Torrent{"h": {SavePath: t.TempDir(), State: "stalledUP"}},
		files:    map[triagearr.Hash][]triagearr.TorrentFile{"h": {{Name: "ep01.mkv"}}},
	}
	d := newFakeDeleter("sonarr")
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d)})

	require.NoError(t, a.Execute(context.Background(), 1))
	require.Empty(t, d.calls)
	require.Empty(t, q.calls)
	require.Equal(t, triagearr.ActionAbortedNlinkCheck, src.actions[1].Status)
}

// TestActor_TorrentFilesNotRetried pins ADR-0027: the Actor retries only its
// own writes, not the TorrentFiles read. A transient failure there is surfaced
// after a single call (the client owns read retries), aborting on the nlink step.
func TestActor_TorrentFilesNotRetried(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h", SizeBytes: 1000}}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
		"h": {{ArrType: triagearr.ArrTypeSonarr, FileID: 1}},
	})
	q := &fakeQbit{filesFailN: 1, filesErr: errTransient(errors.New("503"))}
	d := newFakeDeleter("sonarr")
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d)})

	require.NoError(t, a.Execute(context.Background(), 1))
	require.Equal(t, 1, q.filesCalls, "Actor must not retry the TorrentFiles read")
	require.Empty(t, q.calls, "qBit delete must not run when the nlink read failed")
	require.Equal(t, triagearr.ActionAbortedNlinkCheck, src.actions[1].Status)
}

func TestActor_ActFalse_Skips(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h", SizeBytes: 100}}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
		"h": {{ArrType: triagearr.ArrTypeSonarr, FileID: 1}},
	})
	q := &fakeQbit{}
	// No deleter registered for "sonarr-readonly" → resolver returns false.
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor()})

	require.NoError(t, a.Execute(context.Background(), 1))
	require.Empty(t, q.calls)
	require.Equal(t, triagearr.ActionAbortedArrFail, src.actions[1].Status)
	rows := src.audit[1]
	require.Len(t, rows, 1)
	require.Equal(t, triagearr.AuditOutcomeSkipped, rows[0].Outcome)
	require.Contains(t, rows[0].Detail, "act=false")
}

// A torrent the client no longer has must stop the candidate before the *arr
// copy is destroyed: the library file is then the user's only one.
func TestActor_Preflight_TorrentGone_KeepsLibraryFile(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h", SizeBytes: 1000}}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
		"h": {{ArrType: triagearr.ArrTypeRadarr, FileID: 1}},
	})
	q := &fakeQbit{filesFailN: 1, filesErr: errors.New("HTTP 404")}
	d := newFakeDeleter("radarr")
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d)})

	require.NoError(t, a.Execute(context.Background(), 1))
	require.Empty(t, d.calls, "no *arr delete once the torrent is known to be gone")
	require.Empty(t, q.calls)
	require.Equal(t, triagearr.ActionAbortedNlinkCheck, src.actions[1].Status)
}

// What the operator did after the plan was made wins over the plan.
func TestActor_Recheck_KeepsWhatChangedSinceThePlan(t *testing.T) {
	keep := func(t triagearr.Torrent) []string {
		if t.Tags == "keep" {
			return []string{"qbit_tag:keep"}
		}
		return nil
	}
	for name, tc := range map[string]struct {
		excluded string
		torrent  triagearr.Torrent
		want     triagearr.ActionStatus
		detail   string
	}{
		"protected":   {"triagearr_protected", triagearr.Torrent{}, triagearr.ActionSkippedExcluded, "triagearr_protected"},
		"tagged":      {"", triagearr.Torrent{SavePath: os.TempDir(), Tags: "keep"}, triagearr.ActionSkippedExcluded, "qbit_tag:keep"},
		"moving":      {"", triagearr.Torrent{SavePath: os.TempDir(), State: "moving"}, triagearr.ActionSkippedExcluded, "busy: moving"},
		"downloading": {"", triagearr.Torrent{SavePath: os.TempDir(), State: "forcedDL"}, triagearr.ActionSkippedExcluded, "busy: forcedDL"},
		"lost_mount":  {"", triagearr.Torrent{SavePath: "/nonexistent/mount"}, triagearr.ActionAbortedNlinkCheck, "/nonexistent/mount"},
	} {
		t.Run(name, func(t *testing.T) {
			items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h", SizeBytes: 1000}}
			src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
				"h": {{ArrType: triagearr.ArrTypeRadarr, FileID: 1}},
			})
			src.excluded = map[triagearr.Hash]string{"h": tc.excluded}
			q := &fakeQbit{torrents: map[triagearr.Hash]triagearr.Torrent{"h": tc.torrent}}
			d := newFakeDeleter("radarr")
			a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d), Exclusions: keep})

			require.NoError(t, a.Execute(context.Background(), 1))
			require.Empty(t, d.calls)
			require.Empty(t, q.calls)
			require.Equal(t, tc.want, src.actions[1].Status)
			require.Len(t, src.audit[1], 1)
			require.Contains(t, src.audit[1][0].Detail, tc.detail)
		})
	}
}

// The hardlinks are counted where the client says the files are now, not where
// they were at the last poll.
func TestActor_StatsTheCurrentSavePath(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h", SizeBytes: 1000}}
	src := newFakeSource(liveRun(items), items, nil)
	q := &fakeQbit{torrents: map[triagearr.Hash]triagearr.Torrent{"h": {SavePath: "/data/moved", State: "stalledUP"}}}
	stat := func(path string) (int64, int64, error) {
		require.Equal(t, "/data/moved/file.mkv", path)
		return 0, 2, nil // cross-seeded
	}
	a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(), Stat: stat})

	require.NoError(t, a.Execute(context.Background(), 1))
	require.Empty(t, q.calls)
	require.Equal(t, triagearr.ActionSkippedCrossSeed, src.actions[1].Status)
}

func TestActor_Preflight_CrossSeed_KeepsLibraryFile(t *testing.T) {
	for name, tc := range map[string]struct {
		links []triagearr.Link
		nlink int64
	}{
		"arr_linked_third_holder": {[]triagearr.Link{{ArrType: triagearr.ArrTypeRadarr, FileID: 1}}, 3},
		"qbit_only_second_holder": {nil, 2},
	} {
		t.Run(name, func(t *testing.T) {
			items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h", SizeBytes: 1000}}
			src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{"h": tc.links})
			q := &fakeQbit{}
			d := newFakeDeleter("radarr")
			stat := func(string) (int64, int64, error) { return 1000, tc.nlink, nil }
			a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d), Stat: stat})

			require.NoError(t, a.Execute(context.Background(), 1))
			require.Empty(t, d.calls)
			require.Empty(t, q.calls)
			require.Equal(t, triagearr.ActionSkippedCrossSeed, src.actions[1].Status)
		})
	}
}

type goneDeleter struct{}

func (goneDeleter) DeleteMediaFile(context.Context, int64, triagearr.DeleteOpts) error {
	return fmt.Errorf("HTTP 404: %w", triagearr.ErrNotFound)
}

func TestActor_ArrFileAlreadyGone_Continues(t *testing.T) {
	items := []triagearr.RunItem{{Rank: 0, TorrentHash: "h", SizeBytes: 1000}}
	src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
		"h": {{ArrType: triagearr.ArrTypeRadarr, FileID: 1}},
	})
	q := &fakeQbit{}
	a := actor.New(actor.Options{Source: src, Client: q,
		Deleter: func(string) (triagearr.FileDeleter, bool) { return goneDeleter{}, true }})

	require.NoError(t, a.Execute(context.Background(), 1))
	require.Equal(t, []triagearr.Hash{"h"}, q.calls)
	require.Equal(t, triagearr.ActionSucceeded, src.actions[1].Status)
	require.Equal(t, "already gone", src.audit[1][0].Detail)
}

// Two torrents seeding the same path: nlink stays at torrent + *arr, yet deleting
// one with its files empties the other.
func TestActor_SamePathPeer_KeepsEverything(t *testing.T) {
	const name = "Show.S01/e1.mkv"
	for label, tc := range map[string]struct {
		peer    triagearr.Torrent
		file    string
		listErr error
		want    triagearr.ActionStatus
	}{
		"same_folder":       {triagearr.Torrent{SavePath: "/data/tv", ContentPath: "/data/tv/Show.S01"}, name, nil, triagearr.ActionSkippedCrossSeed},
		"trailing_slash":    {triagearr.Torrent{SavePath: "/data/tv/", ContentPath: "/data/tv/Show.S01"}, name, nil, triagearr.ActionSkippedCrossSeed},
		"nested_save_path":  {triagearr.Torrent{SavePath: "/data/tv/Show.S01", ContentPath: "/data/tv/Show.S01/e1.mkv"}, "e1.mkv", nil, triagearr.ActionSkippedCrossSeed},
		"no_content_path":   {triagearr.Torrent{SavePath: "/data/tv"}, name, nil, triagearr.ActionSkippedCrossSeed},
		"other_file":        {triagearr.Torrent{SavePath: "/data/tv", ContentPath: "/data/tv/Show.S01"}, "Show.S01/e2.mkv", nil, triagearr.ActionSucceeded},
		"other_path":        {triagearr.Torrent{SavePath: "/data/cross", ContentPath: "/data/cross/Show.S01"}, name, nil, triagearr.ActionSucceeded},
		"cannot_list_peers": {triagearr.Torrent{}, name, errors.New("HTTP 500"), triagearr.ActionAbortedNlinkCheck},
	} {
		t.Run(label, func(t *testing.T) {
			items := []triagearr.RunItem{{TorrentHash: "h", SizeBytes: 1000}}
			src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
				"h": {{ArrType: triagearr.ArrTypeSonarr, FileID: 1}},
			})
			q := &fakeQbit{
				listErr: tc.listErr,
				torrents: map[triagearr.Hash]triagearr.Torrent{
					"h":    {SavePath: "/data/tv", ContentPath: "/data/tv/Show.S01", State: "stalledUP"},
					"peer": tc.peer,
				},
				files: map[triagearr.Hash][]triagearr.TorrentFile{"h": {{Name: name}}, "peer": {{Name: tc.file}}},
			}
			d := newFakeDeleter("sonarr")
			stat := func(string) (int64, int64, error) { return 1000, int64(2 - len(d.calls)), nil }
			a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d), Stat: stat})

			require.NoError(t, a.Execute(context.Background(), 1))
			require.Equal(t, tc.want, src.actions[1].Status)
			if tc.want != triagearr.ActionSucceeded {
				require.Empty(t, d.calls)
				require.Empty(t, q.calls)
			}
		})
	}
}

// A hardlink the *arr deletes cannot drop is known before them: the library must
// not be deleted only to skip the torrent afterwards.
func TestActor_Preflight_HardlinkNotFromArr_KeepsLibrary(t *testing.T) {
	link := func(id int64, path string) triagearr.Link {
		return triagearr.Link{ArrType: triagearr.ArrTypeSonarr, FileID: id, LivePath: path}
	}
	for name, tc := range map[string]struct {
		links []triagearr.Link
		nlink map[string]int64
		want  triagearr.ActionStatus
	}{
		"second_episode_cross_seeded": {
			[]triagearr.Link{link(1, "/lib/e1.mkv")},
			map[string]int64{"e1.mkv": 2, "e2.mkv": 2}, triagearr.ActionSkippedCrossSeed,
		},
		"library_holds_a_copy": {
			[]triagearr.Link{link(1, "/lib/copy.mkv")},
			map[string]int64{"e1.mkv": 2, "e2.mkv": 1, "copy.mkv": 1}, triagearr.ActionSkippedCrossSeed,
		},
		"subtitles_follow_their_episode": {
			[]triagearr.Link{link(1, "/lib/e1.mkv")},
			map[string]int64{"e1.mkv": 2, "e2.mkv": 1, "e1.srt": 2}, triagearr.ActionSucceeded,
		},
	} {
		t.Run(name, func(t *testing.T) {
			items := []triagearr.RunItem{{TorrentHash: "h", SizeBytes: 1000}}
			src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{"h": tc.links})
			q := &fakeQbit{files: map[triagearr.Hash][]triagearr.TorrentFile{
				"h": {{Name: "e1.mkv"}, {Name: "e2.mkv"}, {Name: "e1.srt"}},
			}}
			d := newFakeDeleter("sonarr")
			stat := func(path string) (int64, int64, error) {
				if len(d.calls) > 0 {
					return 1, 1, nil
				}
				return 1, max(tc.nlink[filepath.Base(path)], 1), nil
			}
			a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d), Stat: stat})

			require.NoError(t, a.Execute(context.Background(), 1))
			require.Equal(t, tc.want, src.actions[1].Status)
			if tc.want != triagearr.ActionSucceeded {
				require.Empty(t, d.calls)
				require.Empty(t, q.calls)
			}
		})
	}
}

// A reinstalled *arr hands out the same file IDs again, for other titles.
func TestActor_ReusedFileID_KeepsTheOtherTitle(t *testing.T) {
	const imported = "/lib/Old Movie (2001)/Old Movie.mkv"
	for name, tc := range map[string]struct {
		live string
		size int64
		file string
		want triagearr.ActionStatus
	}{
		"another_title":       {"/lib/New Movie (2024)/New Movie.mkv", 5, "old.mkv", triagearr.ActionAbortedArrFail},
		"another_episode":     {"/lib/Old Movie (2001)/Other Episode.mkv", 5, "old.mkv", triagearr.ActionAbortedArrFail},
		"renamed":             {"/lib/Old Movie (2001)/Old Movie [1080p].mkv", 1000, "old.mkv", triagearr.ActionSucceeded},
		"renamed_archive":     {"/lib/Old Movie (2001)/Old Movie [1080p].mkv", 5, "old.rar", triagearr.ActionSucceeded},
		"library_moved":       {"/films/Old Movie (2001)/Old Movie.mkv", 5, "old.mkv", triagearr.ActionSucceeded},
		"renamed_and_moved":   {"/films/Old Movie/Old Movie [1080p].mkv", 1000, "old.mkv", triagearr.ActionSucceeded},
		"replaced_same_place": {imported, 5, "old.mkv", triagearr.ActionSucceeded},
	} {
		t.Run(name, func(t *testing.T) {
			items := []triagearr.RunItem{{TorrentHash: "h", SizeBytes: 1000}}
			src := newFakeSource(liveRun(items), items, map[triagearr.Hash][]triagearr.Link{
				"h": {{ArrType: triagearr.ArrTypeRadarr, FileID: 12, ImportedPath: imported, LivePath: tc.live, Size: tc.size}},
			})
			q := &fakeQbit{files: map[triagearr.Hash][]triagearr.TorrentFile{"h": {{Name: tc.file, Size: 1000}}}}
			d := newFakeDeleter("radarr")
			stat := func(string) (int64, int64, error) { return 1000, int64(2 - len(d.calls)), nil }
			a := actor.New(actor.Options{Source: src, Client: q, Deleter: resolverFor(d), Stat: stat})

			require.NoError(t, a.Execute(context.Background(), 1))
			require.Equal(t, tc.want, src.actions[1].Status)
			if tc.want != triagearr.ActionSucceeded {
				require.Empty(t, d.calls)
				require.Empty(t, q.calls)
			}
		})
	}
}
