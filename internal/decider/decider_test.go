package decider_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Triagearr/Triagearr/internal/decider"
	"github.com/Triagearr/Triagearr/internal/store"
	"github.com/Triagearr/Triagearr/internal/triagearr"
)

type fakeSrc struct {
	scores     []store.ScoreRow
	torrents   []store.TorrentBasic
	disk       *triagearr.DiskUsage
	maxN       map[triagearr.Hash]int64
	arrImports map[triagearr.Hash][]triagearr.ArrType
	samePath   map[triagearr.Hash]bool
}

func (f *fakeSrc) ListScores(_ context.Context, _ store.ListScoresOpts) ([]store.ScoreRow, error) {
	return f.scores, nil
}
func (f *fakeSrc) ListTorrentsBasic(_ context.Context) ([]store.TorrentBasic, error) {
	return f.torrents, nil
}
func (f *fakeSrc) LatestDiskUsage(_ context.Context) (*triagearr.DiskUsage, error) {
	return f.disk, nil
}
func (f *fakeSrc) MaxNlinkByHashes(_ context.Context, hashes []triagearr.Hash) (map[triagearr.Hash]int64, error) {
	if f.maxN == nil {
		return map[triagearr.Hash]int64{}, nil
	}
	out := map[triagearr.Hash]int64{}
	for _, h := range hashes {
		if n, ok := f.maxN[h]; ok {
			out[h] = n
		}
	}
	return out, nil
}
func (f *fakeSrc) SharedPathHashes(context.Context, time.Time) (map[triagearr.Hash]bool, error) {
	return f.samePath, nil
}
func (f *fakeSrc) ArrTypesByHash(_ context.Context) (map[triagearr.Hash][]triagearr.ArrType, error) {
	return f.arrImports, nil
}

func TestPlan_TargetReached(t *testing.T) {
	const oneGiB = int64(1024 * 1024 * 1024)
	src := &fakeSrc{
		scores: []store.ScoreRow{
			{Hash: "a", Score: 100},
			{Hash: "b", Score: 90},
			{Hash: "c", Score: 80},
		},
		torrents: []store.TorrentBasic{
			{Hash: "a", SavePath: "/data/dl/movies", Size: 3 * oneGiB},
			{Hash: "b", SavePath: "/data/dl/tv", Size: 2 * oneGiB},
			{Hash: "c", SavePath: "/data/dl/tv", Size: 10 * oneGiB},
		},
		disk: &triagearr.DiskUsage{TotalBytes: 100 * uint64(oneGiB), FreePercent: 5},
	}
	d := decider.New(src)
	plan, err := d.Plan(context.Background(), decider.Volume{
		Name: "data", Path: "/data", TargetFreePercent: 10,
	})
	require.NoError(t, err)
	require.Equal(t, triagearr.StopTargetReached, plan.StopReason)
	// need = (10-5)% of 100GiB = 5 GiB ; a(3) + b(2) = 5 → target met after 2 items
	require.Len(t, plan.Items, 2)
	require.Equal(t, triagearr.Hash("a"), plan.Items[0].TorrentHash)
	require.Equal(t, triagearr.Hash("b"), plan.Items[1].TorrentHash)
}

func TestPlan_NoMoreCandidates(t *testing.T) {
	const oneGiB = int64(1024 * 1024 * 1024)
	src := &fakeSrc{
		scores: []store.ScoreRow{{Hash: "a", Score: 1}},
		torrents: []store.TorrentBasic{
			{Hash: "a", SavePath: "/data/x", Size: 1 * oneGiB},
		},
		disk: &triagearr.DiskUsage{TotalBytes: 1000 * uint64(oneGiB), FreePercent: 0},
	}
	d := decider.New(src)
	plan, err := d.Plan(context.Background(), decider.Volume{
		Name: "data", Path: "/data", TargetFreePercent: 50,
	})
	require.NoError(t, err)
	require.Equal(t, triagearr.StopNoMoreCandidates, plan.StopReason)
	require.Len(t, plan.Items, 1)
}

func TestPlan_VolumeFilterByPrefix(t *testing.T) {
	const oneGiB = int64(1024 * 1024 * 1024)
	src := &fakeSrc{
		scores: []store.ScoreRow{
			{Hash: "a", Score: 100},
			{Hash: "b", Score: 90},
			{Hash: "c", Score: 80},
		},
		torrents: []store.TorrentBasic{
			{Hash: "a", SavePath: "/other/volume/movies", Size: 10 * oneGiB},
			{Hash: "b", SavePath: "/data/dl", Size: 4 * oneGiB},
			{Hash: "c", SavePath: "/data", Size: 1 * oneGiB},
		},
		disk: &triagearr.DiskUsage{TotalBytes: 100 * uint64(oneGiB), FreePercent: 0},
	}
	d := decider.New(src)
	plan, err := d.Plan(context.Background(), decider.Volume{
		Name: "data", Path: "/data", TargetFreePercent: 1,
	})
	require.NoError(t, err)
	// 'a' filtered out (outside the volume path) ; 'b' brings 4 GiB > need
	// (1% of 100GiB = 1GiB)
	require.Equal(t, triagearr.StopTargetReached, plan.StopReason)
	require.Len(t, plan.Items, 1)
	require.Equal(t, triagearr.Hash("b"), plan.Items[0].TorrentHash)
}

func TestPlan_AlreadyAboveTarget(t *testing.T) {
	const oneGiB = int64(1024 * 1024 * 1024)
	src := &fakeSrc{
		scores: []store.ScoreRow{{Hash: "a", Score: 100}},
		torrents: []store.TorrentBasic{
			{Hash: "a", SavePath: "/data", Size: 1 * oneGiB},
		},
		disk: &triagearr.DiskUsage{TotalBytes: 100 * uint64(oneGiB), FreePercent: 80},
	}
	d := decider.New(src)
	plan, err := d.Plan(context.Background(), decider.Volume{
		Name: "data", Path: "/data", TargetFreePercent: 20,
	})
	require.NoError(t, err)
	// need = 0 → target already met → empty plan, no candidate elected
	require.Equal(t, triagearr.StopTargetReached, plan.StopReason)
	require.Empty(t, plan.Items)
	require.Zero(t, plan.EstimatedFreedBytes)
}

func TestPlan_NoSnapshot(t *testing.T) {
	src := &fakeSrc{} // disk nil — no disk_usage recorded yet
	d := decider.New(src)
	_, err := d.Plan(context.Background(), decider.Volume{Name: "data", Path: "/data"})
	require.Error(t, err)
}

func TestPlan_FiltersCrossSeed(t *testing.T) {
	const oneGiB = int64(1024 * 1024 * 1024)
	src := &fakeSrc{
		scores: []store.ScoreRow{
			{Hash: "a", Score: 100}, // cross-seed (nlink=3) → filtered
			{Hash: "b", Score: 90},  // arr-managed, nlink=2 (qBit+*arr) → kept
			{Hash: "c", Score: 80},  // unsampled (no nlink row) → kept, the nlink re-check will catch
			{Hash: "d", Score: 70},  // qbit-only nlink=2 → filtered (stricter ceiling)
		},
		torrents: []store.TorrentBasic{
			{Hash: "a", SavePath: "/data", Size: 5 * oneGiB},
			{Hash: "b", SavePath: "/data", Size: 5 * oneGiB},
			{Hash: "c", SavePath: "/data", Size: 5 * oneGiB},
			{Hash: "d", SavePath: "/data", Size: 5 * oneGiB},
		},
		disk:       &triagearr.DiskUsage{TotalBytes: 100 * uint64(oneGiB), FreePercent: 0},
		maxN:       map[triagearr.Hash]int64{"a": 3, "b": 2, "d": 2},
		arrImports: map[triagearr.Hash][]triagearr.ArrType{"a": {triagearr.ArrTypeSonarr}, "b": {triagearr.ArrTypeSonarr}}, // d is qbit-only
	}
	d := decider.New(src)
	plan, err := d.Plan(context.Background(), decider.Volume{
		Name: "data", Path: "/data", TargetFreePercent: 100,
	})
	require.NoError(t, err)
	require.Equal(t, 2, plan.FilteredCrossSeed, "a (nlink=3) and d (qbit-only nlink=2) filtered")
	require.Len(t, plan.Items, 2)
	require.Equal(t, triagearr.Hash("b"), plan.Items[0].TorrentHash)
	require.Equal(t, triagearr.Hash("c"), plan.Items[1].TorrentHash)
}

func TestPlan_MeasuresInsteadOfTrustingTheStoredSample(t *testing.T) {
	src := &fakeSrc{
		disk:     &triagearr.DiskUsage{TotalBytes: 1000, FreePercent: 0}, // taken before the last run
		scores:   []store.ScoreRow{{Hash: "a", Score: 90}},
		torrents: []store.TorrentBasic{{Hash: "a", SavePath: "/data", Size: 1}},
	}
	d := decider.New(src)
	v := decider.Volume{Path: "/data", TargetFreePercent: 50}

	d.Measure = func(context.Context) (triagearr.DiskUsage, error) {
		return triagearr.DiskUsage{TotalBytes: 1000, FreePercent: 60}, nil
	}
	plan, err := d.Plan(context.Background(), v)
	require.NoError(t, err)
	require.Empty(t, plan.Items, "the previous run already met the target")
	require.InDelta(t, 60, plan.FreePctAtFire, 0.001)

	d.Measure = func(context.Context) (triagearr.DiskUsage, error) {
		return triagearr.DiskUsage{}, errors.New("volume unmounted")
	}
	_, err = d.Plan(context.Background(), v)
	require.ErrorContains(t, err, "volume unmounted")
}

func TestPlan_ProtectedWinsOverStaleScore(t *testing.T) {
	src := &fakeSrc{
		disk:   &triagearr.DiskUsage{TotalBytes: 1000, FreePercent: 0},
		scores: []store.ScoreRow{{Hash: "kept", Score: 90, Excluded: false}},
		torrents: []store.TorrentBasic{
			{Hash: "kept", SavePath: "/data", Size: 1, Protected: true},
		},
	}
	plan, err := decider.New(src).Plan(context.Background(), decider.Volume{Path: "/data", TargetFreePercent: 50})
	require.NoError(t, err)
	require.Empty(t, plan.Items)
}

func TestPlan_SkipsGhostsAndUnfinishedDownloads(t *testing.T) {
	now := time.Now()
	src := &fakeSrc{
		disk: &triagearr.DiskUsage{TotalBytes: 1000, FreePercent: 0},
		scores: []store.ScoreRow{
			{Hash: "ghost", Score: 9}, {Hash: "dl", Score: 8}, {Hash: "ok", Score: 7},
		},
		torrents: []store.TorrentBasic{
			{Hash: "ghost", SavePath: "/data", Size: 1, LastSeen: now.Add(-time.Hour), State: "stalledUP"},
			{Hash: "dl", SavePath: "/data", Size: 1, LastSeen: now, State: "stalledDL"},
			{Hash: "ok", SavePath: "/data", Size: 1, LastSeen: now, State: "stalledUP"},
		},
	}
	plan, err := decider.New(src).Plan(context.Background(), decider.Volume{Path: "/data", TargetFreePercent: 50})
	require.NoError(t, err)
	require.Len(t, plan.Items, 1)
	require.Equal(t, triagearr.Hash("ok"), plan.Items[0].TorrentHash)
}

// Running out of candidates must not reach the vetoed ones: a torrent inside its
// hit-and-run window, or one the swarm still depends on, scores below zero.
func TestPlan_NeverElectsVetoedTorrents(t *testing.T) {
	src := &fakeSrc{
		disk: &triagearr.DiskUsage{TotalBytes: 1000, FreePercent: 0},
		scores: []store.ScoreRow{
			{Hash: "ok", Score: 12}, {Hash: "zero", Score: 0}, {Hash: "rare", Score: -940}, {Hash: "hnr", Score: -9990},
		},
		torrents: []store.TorrentBasic{
			{Hash: "ok", SavePath: "/data", Size: 1}, {Hash: "zero", SavePath: "/data", Size: 1},
			{Hash: "rare", SavePath: "/data", Size: 1}, {Hash: "hnr", SavePath: "/data", Size: 1},
		},
	}
	plan, err := decider.New(src).Plan(context.Background(), decider.Volume{Path: "/data", TargetFreePercent: 50})
	require.NoError(t, err)
	require.Equal(t, triagearr.StopNoMoreCandidates, plan.StopReason)
	require.Len(t, plan.Items, 2)
	require.Equal(t, triagearr.Hash("ok"), plan.Items[0].TorrentHash)
	require.Equal(t, triagearr.Hash("zero"), plan.Items[1].TorrentHash)
}

// An *arr without act: true refuses the deletion, so its torrents must leave
// their place in the plan to ones that can really go.
func TestPlan_SkipsTorrentsOfNonActableArrs(t *testing.T) {
	src := &fakeSrc{
		disk: &triagearr.DiskUsage{TotalBytes: 100, FreePercent: 0},
		scores: []store.ScoreRow{
			{Hash: "movie", Score: 90}, {Hash: "both", Score: 80}, {Hash: "show", Score: 70}, {Hash: "bare", Score: 60},
		},
		torrents: []store.TorrentBasic{
			{Hash: "movie", SavePath: "/data", Size: 50}, {Hash: "both", SavePath: "/data", Size: 50},
			{Hash: "show", SavePath: "/data", Size: 50}, {Hash: "bare", SavePath: "/data", Size: 50},
		},
		arrImports: map[triagearr.Hash][]triagearr.ArrType{
			"movie": {triagearr.ArrTypeRadarr},
			"both":  {triagearr.ArrTypeSonarr, triagearr.ArrTypeRadarr},
			"show":  {triagearr.ArrTypeSonarr},
		},
	}
	d := decider.New(src)
	d.Actable = func(k triagearr.ArrType) bool { return k == triagearr.ArrTypeSonarr }
	plan, err := d.Plan(context.Background(), decider.Volume{Path: "/data", TargetFreePercent: 90})
	require.NoError(t, err)
	require.Len(t, plan.Items, 2)
	require.Equal(t, triagearr.Hash("show"), plan.Items[0].TorrentHash)
	require.Equal(t, triagearr.Hash("bare"), plan.Items[1].TorrentHash)
	require.Equal(t, 2, plan.FilteredNotActable)
}

// Deleting one of two torrents on the same path would empty the other, which the
// hardlink count (1) does not show.
func TestPlan_SkipsTorrentsOnASharedPath(t *testing.T) {
	const oneGiB = int64(1024 * 1024 * 1024)
	src := &fakeSrc{
		scores: []store.ScoreRow{{Hash: "a", Score: 100}, {Hash: "c", Score: 80}},
		torrents: []store.TorrentBasic{
			{Hash: "a", SavePath: "/data/x", Size: oneGiB},
			{Hash: "c", SavePath: "/data/x", Size: oneGiB},
		},
		disk:     &triagearr.DiskUsage{TotalBytes: 100 * uint64(oneGiB), FreePercent: 5},
		maxN:     map[triagearr.Hash]int64{"a": 1, "c": 1},
		samePath: map[triagearr.Hash]bool{"a": true},
	}
	plan, err := decider.New(src).Plan(context.Background(), decider.Volume{Path: "/data", TargetFreePercent: 6})
	require.NoError(t, err)
	require.Len(t, plan.Items, 1)
	require.Equal(t, triagearr.Hash("c"), plan.Items[0].TorrentHash)
	require.Equal(t, 1, plan.FilteredCrossSeed)
}
