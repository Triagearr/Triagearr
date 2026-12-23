package scorer

import (
	"math"
	"strings"
	"time"

	"github.com/Triagearr/Triagearr/internal/config"
	"github.com/Triagearr/Triagearr/internal/store"
	"github.com/Triagearr/Triagearr/internal/triagearr"
)

// trackerView is the minimal per-tracker shape the factors need. It hides the
// store row type from the factor functions so tests can synthesise inputs
// without round-tripping through SQLite.
type trackerView struct {
	Host          string
	Status        triagearr.TrackerStatus
	LastChecked   time.Time
	FirstSeenDead *time.Time
}

func trackerViewsFromRows(rows []store.TrackerRow) []trackerView {
	out := make([]trackerView, len(rows))
	for i, r := range rows {
		out[i] = trackerView{Host: r.Host, Status: r.Status, LastChecked: r.LastChecked, FirstSeenDead: r.FirstSeenDead}
	}
	return out
}

// anyTrackerAlive returns true if at least one tracker is not in not_working
// status. The mapping is intentional: status=0 (disabled) is treated as alive
// because disabled trackers are a user choice, not infrastructure death.
//
// When the torrent has zero trackers (DHT-only, fresh-from-magnet edge cases)
// the function returns true — without a tracker signal we cannot prove
// graveyard state, so we keep the conservative gates active.
func anyTrackerAlive(trackers []trackerView) bool {
	if len(trackers) == 0 {
		return true
	}
	for _, t := range trackers {
		if t.Status != triagearr.TrackerNotWorking {
			return true
		}
	}
	return false
}

// allTrackersDeadSustained returns true if every tracker has been not_working
// at least `grace` ago. Used by Factor 7 (the tracker_dead bonus) to avoid
// rewarding transient outages.
//
// "Sustained" is measured against first_seen_dead — the moment the tracker
// first reported not_working in a contiguous run. last_checked is rewritten
// every tracker tick (default 6h) and would never cross the grace window;
// first_seen_dead is preserved across polls until the tracker recovers.
func allTrackersDeadSustained(trackers []trackerView, now time.Time, grace time.Duration) bool {
	if len(trackers) == 0 {
		return false
	}
	cutoff := now.Add(-grace)
	for _, t := range trackers {
		if t.Status != triagearr.TrackerNotWorking {
			return false
		}
		if t.FirstSeenDead == nil || t.FirstSeenDead.After(cutoff) {
			return false
		}
	}
	return true
}

// effectivePolicy is the per-torrent resolved policy after defaults +
// per-tracker overrides have been merged. Always fully populated — callers
// never deal with nil RareThreshold.
type effectivePolicy struct {
	MinRatio      float64
	MinSeedDays   int
	RareThreshold int
}

// trackerPolicyFor returns the effective policy for a torrent's trackers.
// When the torrent has multiple trackers, the strictest policy wins:
// max(min_seed_days), max(min_ratio), min(rare_threshold). Missing or
// disabled tracker_policies rows fall back to the supplied defaults, so an
// unconfigured tracker does not silently auto-pass Factor 1 (ADR-0026).
func trackerPolicyFor(trackers []trackerView, defaults triagearr.ScoringDefaults, overrides map[string]triagearr.TrackerPolicy) effectivePolicy {
	if len(trackers) == 0 {
		return effectivePolicy{
			MinRatio:      defaults.MinRatio,
			MinSeedDays:   defaults.MinSeedDays,
			RareThreshold: defaults.RareThreshold,
		}
	}
	// Seed RareThreshold from the first tracker so the min-merge below starts
	// from a real value: 0 is a legitimate threshold, not an "unset" sentinel.
	out := effectivePolicy{RareThreshold: defaults.RareThreshold}
	for i, t := range trackers {
		var perTracker effectivePolicy
		if p, ok := overrides[t.Host]; ok && p.Enabled {
			perTracker.MinRatio = p.MinRatio
			perTracker.MinSeedDays = p.MinSeedDays
			if p.RareThreshold != nil {
				perTracker.RareThreshold = *p.RareThreshold
			} else {
				perTracker.RareThreshold = defaults.RareThreshold
			}
		} else {
			perTracker = effectivePolicy{
				MinRatio:      defaults.MinRatio,
				MinSeedDays:   defaults.MinSeedDays,
				RareThreshold: defaults.RareThreshold,
			}
		}
		if perTracker.MinSeedDays > out.MinSeedDays {
			out.MinSeedDays = perTracker.MinSeedDays
		}
		if perTracker.MinRatio > out.MinRatio {
			out.MinRatio = perTracker.MinRatio
		}
		if i == 0 || perTracker.RareThreshold < out.RareThreshold {
			out.RareThreshold = perTracker.RareThreshold
		}
	}
	return out
}

// seedStart returns CompletionOn when set, falling back to AddedOn. Used by
// both the HnR window and the velocity factor.
func seedStart(t store.ScoringTorrent) time.Time {
	if t.CompletionOn != nil && !t.CompletionOn.IsZero() {
		return *t.CompletionOn
	}
	return t.AddedOn
}

// evalFactors runs the seven factors in their canonical order. It is the single
// source of truth for which factors exist and how they are wired — both the
// live scorer (scoreWithPrefetched) and the config simulator (Simulate) go
// through here so the two can never drift.
func evalFactors(t store.ScoringTorrent, snaps store.SnapshotStats, globalAvg float64, trackers []trackerView, cfg config.ScoringConfig, policy effectivePolicy, alive bool, now time.Time) []Factor {
	w := cfg.Weights
	return []Factor{
		factorRatioObligation(t, snaps.LatestRatio, policy, alive, now, w.RatioObligationMet),
		factorVelocityInv(snaps.VelocityBytesPerDay, globalAvg, w.UploadVelocityInv),
		factorAge(t, now, w.AgeDays),
		factorSeedersGuard(snaps.SeedersAvg7d, policy.RareThreshold, alive, w.SeedersLowGuard),
		factorSwarmBonus(snaps.SeedersAvg7d, w.SwarmHealthBonus),
		factorHnRVeto(t, alive, cfg.HnRWindowDays, now),
		factorTrackerDead(trackers, now, cfg.TrackerDeadGrace, w.TrackerDeadBonus),
		factorCandidateBoost(t, CandidateBoostWeight),
	}
}

// -----------------------------------------------------------------------------
// Factor implementations — pure functions over already-fetched inputs.
// -----------------------------------------------------------------------------

// factorRatioObligation: gated on private=true AND any_tracker_alive.
// SCORING.md §Factor 1.
func factorRatioObligation(t store.ScoringTorrent, ratio float64, policy effectivePolicy, anyAlive bool, now time.Time, w float64) Factor {
	f := Factor{Name: FactorRatioObligation, Weight: w}
	if !t.Private {
		f.Gate = GatePublic
		return f
	}
	if !anyAlive {
		// Dead-tracker degradation: no live counterparty means the obligation
		// is moot — neither reward nor penalty applies. Symmetric with the HnR
		// veto's GateAllDead handling (Factor 6) and the seeders guard (Factor 4).
		f.Gate = GateAllDead
		return f
	}
	seedDays := now.Sub(seedStart(t)).Hours() / 24.0
	if ratio >= policy.MinRatio && seedDays >= float64(policy.MinSeedDays) {
		f.Value = 1.0
		f.Contribution = w
	}
	return f
}

// factorVelocityInv: lower velocity → higher delete-safety. SCORING.md §Factor 2.
//
// The window used is whatever snapshots_raw retention permits (default 7d,
// per storage.retention.snapshots_raw) — the store's VelocityBytesPerDay is
// computed over the available window. When the global baseline is 0 (cold
// library, no per-torrent samples ≥ 2) the factor is inert.
func factorVelocityInv(velocityBytesPerDay, globalAvg float64, w float64) Factor {
	f := Factor{Name: FactorVelocityInv, Weight: w}
	if globalAvg <= 0 {
		f.Gate = GateNoSwarmSignal
		return f
	}
	norm := velocityBytesPerDay / globalAvg
	v := 1.0 - norm
	if v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	f.Value = v
	f.Contribution = v * w
	return f
}

// factorAge: tiebreaker, low weight. SCORING.md §Factor 3.
func factorAge(t store.ScoringTorrent, now time.Time, w float64) Factor {
	days := now.Sub(t.AddedOn).Hours() / 24.0
	if days < 0 {
		days = 0
	}
	return Factor{Name: FactorAge, Value: days, Weight: w, Contribution: days * w}
}

// factorSeedersGuard: rare-content veto. SCORING.md §Factor 4. Gated on
// any_tracker_alive — dead infrastructure is not evidence of rarity.
func factorSeedersGuard(seedersAvg float64, threshold int, alive bool, w float64) Factor {
	f := Factor{Name: FactorSeedersGuard, Weight: w}
	if !alive {
		f.Gate = GateAllDead
		return f
	}
	if seedersAvg <= float64(threshold) {
		f.Value = 1.0
		f.Contribution = w
	}
	return f
}

// factorSwarmBonus: log-scaled seeders bonus. SCORING.md §Factor 5.
func factorSwarmBonus(seedersAvg float64, w float64) Factor {
	if seedersAvg < 0 {
		seedersAvg = 0
	}
	v := math.Log10(seedersAvg + 1)
	return Factor{Name: FactorSwarmBonus, Value: v, Weight: w, Contribution: v * w}
}

// factorHnRVeto: hard veto, weight non-configurable. SCORING.md §Factor 6.
// Two gates: public → inert, all_trackers_dead → veto degrades.
func factorHnRVeto(t store.ScoringTorrent, alive bool, windowDays int, now time.Time) Factor {
	f := Factor{Name: FactorHnRVeto, Weight: HnRVetoWeight}
	if !t.Private {
		f.Gate = GatePublic
		return f
	}
	inWindow := now.Sub(seedStart(t)).Hours()/24.0 < float64(windowDays)
	if !inWindow {
		return f
	}
	if !alive {
		f.Gate = GateAllDead
		return f
	}
	f.Value = 1.0
	f.Contribution = HnRVetoWeight
	return f
}

// factorTrackerDead: bubbles up graveyard torrents. SCORING.md §Factor 7.
func factorTrackerDead(trackers []trackerView, now time.Time, grace time.Duration, w float64) Factor {
	f := Factor{Name: FactorTrackerDead, Weight: w}
	if allTrackersDeadSustained(trackers, now, grace) {
		f.Value = 1.0
		f.Contribution = w
	}
	return f
}

// factorCandidateBoost: user-driven "prioritize deletion" override. SCORING.md
// §Factor 9. The +2000 weight overrides the rare-content guard but not the HnR
// veto (-10000), which stays absolute. Mirror image of the protected exclusion.
func factorCandidateBoost(t store.ScoringTorrent, w float64) Factor {
	f := Factor{Name: FactorCandidateBoost, Weight: w}
	if t.CandidateBoost {
		f.Value = 1.0
		f.Contribution = w
	}
	return f
}

// -----------------------------------------------------------------------------
// Exclusions (Factor 8 in SCORING.md — not a factor proper).
// -----------------------------------------------------------------------------

// evaluateExclusions tags a torrent with the reasons it should not be acted on.
// Per the user's decision, the scorer still computes all factors for excluded
// torrents (UI visibility); the Decider (M4) filters them out.
func evaluateExclusions(t store.ScoringTorrent, linkedMedia []store.LinkedMedia, qb config.TorrentClientInstanceConfig, arrs config.ArrsConfig) []string {
	// Pre-cap at the observed maximum (protected + category + per-tag + per-arr-tag),
	// so the common case of zero or one reason doesn't trigger reallocations.
	reasons := make([]string, 0, 4)

	if t.Protected {
		reasons = append(reasons, "triagearr_protected")
	}

	reasons = append(reasons, ClientExclusions(t.Category, t.Tags, qb)...)

	arrIndex := indexArrTagsExclude(arrs)
	for _, m := range linkedMedia {
		excl := arrIndex[m.ArrType]
		if len(excl) == 0 {
			continue
		}
		for _, mt := range splitTags(m.Tags) {
			if containsFold(excl, mt) {
				reasons = append(reasons, "arr_tag:"+m.ArrType+":"+mt)
			}
		}
	}

	return reasons
}

// ClientExclusions returns the reasons the torrent client's category and tag
// filters exclude a torrent. Exported so the Actor can apply them to the
// client's current answer rather than to the last poll.
func ClientExclusions(category, tags string, qb config.TorrentClientInstanceConfig) []string {
	var reasons []string
	if category != "" && containsFold(qb.CategoryExclude, category) {
		reasons = append(reasons, "qbit_category:"+category)
	}
	for _, tag := range splitTags(tags) {
		if containsFold(qb.TagsExclude, tag) {
			reasons = append(reasons, "qbit_tag:"+tag)
		}
	}
	return reasons
}

func splitTags(csv string) []string {
	if csv == "" {
		return nil
	}
	parts := strings.Split(csv, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func containsFold(list []string, want string) bool {
	for _, s := range list {
		if strings.EqualFold(s, want) {
			return true
		}
	}
	return false
}

func indexArrTagsExclude(arrs config.ArrsConfig) map[string][]string {
	out := map[string][]string{}
	add := func(typ string, inst config.ArrInstanceConfig) {
		if len(inst.TagsExclude) > 0 {
			out[typ] = inst.TagsExclude
		}
	}
	add(string(triagearr.ArrTypeSonarr), arrs.Sonarr)
	add(string(triagearr.ArrTypeRadarr), arrs.Radarr)
	add(string(triagearr.ArrTypeLidarr), arrs.Lidarr)
	add(string(triagearr.ArrTypeWhisparrV2), arrs.WhisparrV2)
	add(string(triagearr.ArrTypeWhisparrV3), arrs.WhisparrV3)
	return out
}
