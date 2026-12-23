import { fmtScore } from "@/lib/format";

export type ScoreTier = "kept" | "med" | "high";

// The Decider never elects a negative score, so that is where "kept" starts.
// Above it, ~80 is an ordinary old torrent and 100+ stacks several bonuses
// (docs/SCORING.md).
export function scoreTier(score: number): ScoreTier {
  if (score < 0) return "kept";
  return score < 100 ? "med" : "high";
}

export const TIER_COLOR: Record<ScoreTier, string> = {
  kept: "var(--green-2)",
  med: "var(--amber-2)",
  high: "var(--red-2)",
};

// Score that fills the bar. Boosted torrents go far beyond and simply max out.
const BAR_MAX = 200;

export function ScoreCell({ score }: { score: number | null | undefined }) {
  if (score == null) return <span style={{ color: "var(--fg-4)" }}>—</span>;
  const width = Math.min(100, Math.max(0, (score / BAR_MAX) * 100));
  return (
    <span className={`score-cell ${scoreTier(score)}`}>
      <span className="score-bar"><i style={{ width: `${width}%` }} /></span>
      <span className="score-val">{fmtScore(score)}</span>
    </span>
  );
}
