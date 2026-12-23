// Package decider turns the scorer's verdicts into an ordered run plan: the
// set of torrents to delete to bring a volume back above its
// target_free_percent. A dry-run stops there; a live run hands the plan to the
// Actor.
package decider

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Triagearr/Triagearr/internal/store"
	"github.com/Triagearr/Triagearr/internal/triagearr"
)

// Volume binds a watched filesystem mount to its pressure thresholds.
// Triagearr's config.VolumeConfig already carries this — Decider re-declares
// the shape to keep the package decoupled.
type Volume struct {
	Name              string
	Path              string
	TargetFreePercent float64
}

// Source is the data contract the Decider reads from. *store.Store satisfies it.
type Source interface {
	ListScores(ctx context.Context, opts store.ListScoresOpts) ([]store.ScoreRow, error)
	ListTorrentsBasic(ctx context.Context) ([]store.TorrentBasic, error)
	LatestDiskUsage(ctx context.Context) (*triagearr.DiskUsage, error)
	// MaxNlinkByHashes feeds the cross-seed pre-filter (SCORING.md): the
	// Decider drops candidates whose max(nlink) > 2 because their on-disk
	// inode is referenced by an additional non-arr peer (cross-seed), so
	// deleting the torrent frees zero bytes. Hashes absent from the result
	// are conservatively kept eligible — the Actor re-checks at action time.
	MaxNlinkByHashes(ctx context.Context, hashes []triagearr.Hash) (map[triagearr.Hash]int64, error)
	// SharedPathHashes returns the torrents, among those seen since the given
	// time, that seed a file another one of them seeds from the same path. Their
	// hardlink count says nothing of it, and deleting one breaks the other.
	SharedPathHashes(ctx context.Context, seenSince time.Time) (map[triagearr.Hash]bool, error)
	// ArrTypesByHash returns, per hash, the *arr kinds that still hold a file
	// imported from it.
	ArrTypesByHash(ctx context.Context) (map[triagearr.Hash][]triagearr.ArrType, error)
}

// MaxAllowedNlink is the per-file hardlink-count ceiling enforced at election
// time. 2 = qBit + *arr import, the only "healthy" topology. 3+ means a
// cross-seed peer or another holder of the inode — deleting frees no disk.
const MaxAllowedNlink = 2

// lastSeenTolerance absorbs write jitter inside one client poll; a torrent older
// than that was missing from the latest listing.
const lastSeenTolerance = 30 * time.Second

// RunPlan is the Decider's output: an ordered candidate list plus the volume
// snapshot that justified it.
type RunPlan struct {
	Volume Volume
	// Disk is the measurement the budget was computed from.
	Disk                triagearr.DiskUsage
	FreePctAtFire       float64
	EstimatedFreedBytes int64
	StopReason          triagearr.RunStopReason
	Items               []triagearr.RunItem
	// FilteredCrossSeed counts candidates removed by the cross-seed pre-filter
	// (max(nlink) > MaxAllowedNlink, or files another torrent seeds in place).
	// Surfaced for logging and the dashboard so the user can see why the plan is shorter than the score list suggests.
	FilteredCrossSeed int
	// FilteredNotActable counts candidates left out because an *arr holding
	// their files may not delete (see Decider.Actable).
	FilteredNotActable int
}

// Decider produces RunPlans. Safe for concurrent use once its fields are set.
type Decider struct {
	src Source
	// Measure reads the volume's free space at planning time. The stored sample
	// can predate deletions another run just made, and planning against it frees
	// the same gap twice. Nil falls back to the latest stored sample.
	Measure func(ctx context.Context) (triagearr.DiskUsage, error)
	// Actable reports whether an *arr kind may delete. The Actor refuses the
	// others, so electing their torrents would spend the budget on deletions that
	// never happen and leave the disk full. Nil accepts every kind.
	Actable func(kind triagearr.ArrType) bool
}

// New returns a Decider backed by src.
func New(src Source) *Decider {
	return &Decider{src: src}
}

// disk returns the measurement to plan against. A failed measurement is an
// error, never a fallback: deleting on an unknown free space is the one thing
// to avoid.
func (d *Decider) disk(ctx context.Context) (triagearr.DiskUsage, error) {
	if d.Measure != nil {
		usage, err := d.Measure(ctx)
		if err != nil {
			return triagearr.DiskUsage{}, fmt.Errorf("decider: measuring free space: %w", err)
		}
		return usage, nil
	}
	snap, err := d.src.LatestDiskUsage(ctx)
	if err != nil {
		return triagearr.DiskUsage{}, fmt.Errorf("decider: reading disk usage: %w", err)
	}
	if snap == nil {
		return triagearr.DiskUsage{}, fmt.Errorf("decider: no disk_usage snapshot recorded yet")
	}
	return *snap, nil
}

// Plan computes a run plan for v. It measures the disk to determine
// need_bytes (the gap to target_free_percent), then walks scores in DESC
// order, keeping only torrents whose save_path is under v.Path, until the
// budget is met or candidates are exhausted.
func (d *Decider) Plan(ctx context.Context, v Volume) (RunPlan, error) {
	snap, err := d.disk(ctx)
	if err != nil {
		return RunPlan{}, err
	}

	needBytes := NeededBytes(snap.TotalBytes, snap.FreePercent, v.TargetFreePercent)
	// Target already met: nothing to free. Return an empty plan rather than
	// electing the top-scored torrent — the budget check below appends a
	// candidate before testing it, so needBytes == 0 would otherwise delete one
	// torrent under no pressure (manual HTTP/CLI runs aren't threshold-gated).
	if needBytes == 0 {
		return RunPlan{Volume: v, Disk: snap, FreePctAtFire: snap.FreePercent, StopReason: triagearr.StopTargetReached}, nil
	}

	scores, err := d.src.ListScores(ctx, store.ListScoresOpts{IncludeExcluded: false})
	if err != nil {
		return RunPlan{}, fmt.Errorf("decider: listing scores: %w", err)
	}
	torrents, err := d.src.ListTorrentsBasic(ctx)
	if err != nil {
		return RunPlan{}, fmt.Errorf("decider: listing torrents: %w", err)
	}
	byHash := make(map[string]store.TorrentBasic, len(torrents))
	// Torrents the client stopped listing linger in the store for the prune
	// grace, and unfinished downloads free little and lose the user's grab:
	// neither is a candidate.
	var lastPoll time.Time
	for _, t := range torrents {
		if t.LastSeen.After(lastPoll) {
			lastPoll = t.LastSeen
		}
	}
	for _, t := range torrents {
		// Protected is read here, not only through the score: a scoring pass that
		// started before the click can write back an unprotected verdict.
		if t.Protected || lastPoll.Sub(t.LastSeen) > lastSeenTolerance || triagearr.TorrentState(t.State).Busy() {
			continue
		}
		byHash[t.Hash] = t
	}

	volumePath := strings.TrimRight(v.Path, "/")
	prefix := volumePath + "/"

	// Cross-seed pre-filter: load max(nlink) for every torrent in scope (one
	// query). Hashes with no sampled file stay eligible — see SCORING.md.
	scopedHashes := make([]triagearr.Hash, 0, len(scores))
	for _, sc := range scores {
		if t, ok := byHash[sc.Hash]; ok {
			sp := strings.TrimRight(t.SavePath, "/")
			if sp == volumePath || strings.HasPrefix(sp, prefix) {
				scopedHashes = append(scopedHashes, triagearr.Hash(sc.Hash))
			}
		}
	}
	maxNlink, err := d.src.MaxNlinkByHashes(ctx, scopedHashes)
	if err != nil {
		return RunPlan{}, fmt.Errorf("decider: max nlink: %w", err)
	}
	samePath, err := d.src.SharedPathHashes(ctx, lastPoll.Add(-lastSeenTolerance))
	if err != nil {
		return RunPlan{}, fmt.Errorf("decider: shared paths: %w", err)
	}
	arrLinked, err := d.src.ArrTypesByHash(ctx)
	if err != nil {
		return RunPlan{}, fmt.Errorf("decider: arr imports set: %w", err)
	}

	plan := RunPlan{Volume: v, Disk: snap, FreePctAtFire: snap.FreePercent}
	var rank int
	for _, sc := range scores {
		// A negative score means a veto fired (HnR window, rare content): never
		// elected, however full the disk is.
		if sc.Score < 0 {
			continue
		}
		t, ok := byHash[sc.Hash]
		if !ok {
			continue
		}
		sp := strings.TrimRight(t.SavePath, "/")
		if sp != volumePath && !strings.HasPrefix(sp, prefix) {
			continue
		}
		// Without an *arr import, no *arr delete will drop the second link: the
		// Actor would find it still there and skip the torrent.
		kinds := arrLinked[triagearr.Hash(sc.Hash)]
		if d.Actable != nil && slices.ContainsFunc(kinds, func(k triagearr.ArrType) bool { return !d.Actable(k) }) {
			plan.FilteredNotActable++
			continue
		}
		ceiling := MaxAllowedNlink
		if len(kinds) == 0 {
			ceiling = 1
		}
		if n, ok := maxNlink[triagearr.Hash(sc.Hash)]; samePath[triagearr.Hash(sc.Hash)] || ok && n > int64(ceiling) {
			plan.FilteredCrossSeed++
			continue
		}
		plan.Items = append(plan.Items, triagearr.RunItem{
			Rank:           rank,
			TorrentHash:    triagearr.Hash(sc.Hash),
			TorrentName:    sc.Name,
			Score:          sc.Score,
			SizeBytes:      t.Size,
			WouldFreeBytes: t.Size,
		})
		plan.EstimatedFreedBytes += t.Size
		rank++

		if plan.EstimatedFreedBytes >= needBytes {
			plan.StopReason = triagearr.StopTargetReached
			return plan, nil
		}
	}
	plan.StopReason = triagearr.StopNoMoreCandidates
	return plan, nil
}

// NeededBytes returns how many bytes must be freed to reach targetPct.
// Zero when current free% already meets or exceeds target. Exported so the
// disk-pressure watcher reports the same gap the planner budgets against.
func NeededBytes(totalBytes uint64, freePct, targetPct float64) int64 {
	if freePct >= targetPct {
		return 0
	}
	gap := targetPct - freePct
	return int64(float64(totalBytes) * gap / 100.0)
}
