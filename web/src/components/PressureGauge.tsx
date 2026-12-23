import { useRef, useState } from "react";
import type { ReactNode } from "react";
import type { VolumeViewT } from "@/api/schemas";
import { humanBytes, pct } from "@/lib/format";
import { useIsPhone } from "@/lib/useMediaQuery";
import { m } from "@/paraglide/messages";

// Shared marker label for the disk gauges: a colored dot centered on the mark at
// `pct`, with the text flowing right (or left past the midpoint) so it never
// overflows the bar near 0% or 100%.
function MarkLabel({ pct, color, side, bumpUp, children }: {
  pct: number;
  color: string;
  side: "above" | "below";
  bumpUp?: boolean;
  children: ReactNode;
}) {
  const p = Math.max(0, Math.min(100, pct));
  return (
    <div
      className={`mark-label ${side}`}
      style={{ left: `${p}%`, ...(bumpUp ? { bottom: "calc(100% + 28px)" } : null) }}
    >
      <span className="mark-label-dot" style={{ background: color }} />
      <span className={`mark-label-text ${p > 50 ? "left" : "right"}`}>{children}</span>
    </div>
  );
}

export function PressureGauge({
  volume,
  threshold: thresholdProp,
  target: targetProp,
  reclaimableBytes,
  targetReachable,
  previewPending,
}: {
  volume: VolumeViewT;
  threshold?: number;
  target?: number;
  // Preview-derived: how much a run would free right now, and whether that
  // reaches the target. Supplied by the dashboard only while below target.
  reclaimableBytes?: number;
  targetReachable?: boolean;
  previewPending?: boolean;
}) {
  const free    = volume.free_percent ?? 0;
  const threshold = thresholdProp ?? volume.threshold_free_percent ?? 0;
  const target    = targetProp    ?? volume.target_free_percent    ?? 0;
  const total = Number(volume.total_bytes ?? 0);
  const used  = Number(volume.used_bytes  ?? 0);
  const fillPct = total > 0 ? (used / total) * 100 : 0;

  // Bytes that must be freed to bring free% up to target — the gap the gauge's
  // percentage marks don't quantify. Mirrors decider.neededBytes.
  const needBytes = total > 0 && free < target ? (total * (target - free)) / 100 : 0;

  let badge: string;
  let badgeClass: string;
  if (threshold > 0 && free <= threshold) {
    badge = m.comp_gauge_below_threshold();
    badgeClass = "badge badge-danger";
  } else if (target > 0 && free < target) {
    badge = m.comp_gauge_above_target();
    badgeClass = "badge badge-warn";
  } else {
    badge = m.comp_gauge_healthy();
    badgeClass = "badge badge-success";
  }

  // used % positions for the marks
  const thresholdUsed = 100 - threshold;
  const targetUsed    = 100 - target;

  return (
    <div style={{ display: "flex", flexDirection: "column", gap: 12 }}>
      {/* Header row */}
      <div style={{ display: "flex", alignItems: "baseline", gap: 10 }}>
        <div style={{
          fontSize: 28, fontWeight: 600, letterSpacing: "-0.03em", lineHeight: 1,
          fontFamily: "'Geist Mono',ui-monospace,monospace",
          color: threshold > 0 && free <= threshold ? "var(--red-2)" : "var(--amber-2)",
        }}>
          {m.comp_gauge_pct_used({ pct: pct(100 - free) })}
        </div>
        <div style={{ marginLeft: "auto" }}>
          <span className={badgeClass}>{badge}</span>
        </div>
      </div>

      {/* Gauge bar */}
      <div style={{ position: "relative", marginTop: 18, marginBottom: 18 }}>
        <div className="gauge-bar-wrap">
          <div className="gauge-fill" style={{ width: `${Math.min(100, fillPct).toFixed(2)}%` }} />
        </div>
        {threshold > 0 && (
          <>
            <div className="gauge-mark threshold" style={{ left: `${thresholdUsed}%` }} />
            <MarkLabel pct={thresholdUsed} color="var(--red)" side="above">
              {m.comp_gauge_threshold_mark({ pct: threshold })}
            </MarkLabel>
          </>
        )}
        {target > 0 && (
          <>
            <div className="gauge-mark target" style={{ left: `${targetUsed}%` }} />
            <MarkLabel pct={targetUsed} color="var(--green)" side="below">
              {m.comp_gauge_target_mark({ pct: target })}
            </MarkLabel>
          </>
        )}
      </div>

      {/* Stats grid */}
      <div className="gauge-grid">
        <div>
          <div className="gauge-lbl">{m.comp_gauge_total()}</div>
          <div className="gauge-val">{humanBytes(total)}</div>
        </div>
        <div>
          <div className="gauge-lbl">{m.comp_gauge_used()}</div>
          <div className="gauge-val">{humanBytes(used)}</div>
        </div>
        <div>
          <div className="gauge-lbl">{m.comp_gauge_free()}</div>
          <div className="gauge-val" style={{ color: threshold > 0 && free <= threshold ? "var(--red-2)" : "var(--green-2)" }}>
            {humanBytes(Number(volume.free_bytes ?? 0))}
          </div>
        </div>
      </div>

      {/* Reclaim target: bytes to free + whether a run would actually reach it */}
      {needBytes > 0 && (
        <div style={{
          display: "flex", alignItems: "baseline", flexWrap: "wrap", gap: "2px 8px",
          paddingTop: 12, borderTop: "1px solid var(--border)", fontSize: 12,
        }}>
          <span style={{ color: "var(--fg-3)" }}>{m.comp_gauge_to_free_label()}</span>
          <span style={{ fontWeight: 600, fontFamily: "'Geist Mono',ui-monospace,monospace" }}>
            {humanBytes(needBytes)}
          </span>
          <span style={{ marginLeft: "auto" }}>
            {previewPending ? (
              <span style={{ color: "var(--fg-4)" }}>{m.comp_gauge_checking()}</span>
            ) : targetReachable === true ? (
              <span style={{ color: "var(--green-2)" }}>{m.comp_gauge_reachable()}</span>
            ) : targetReachable === false ? (
              <span style={{ color: "var(--amber-2)" }}>
                {m.comp_gauge_shortfall({ bytes: humanBytes(needBytes - (reclaimableBytes ?? 0)) })}
                {reclaimableBytes != null && (
                  <span style={{ color: "var(--fg-4)" }}>
                    {" · "}{humanBytes(reclaimableBytes)} {m.comp_gauge_reclaimable()}
                  </span>
                )}
              </span>
            ) : null}
          </span>
        </div>
      )}
    </div>
  );
}

// ── Full interactive editor (Settings page) ────────────────────────────────
export function DiskGaugeEditor({
  thresholdFree,
  targetFree,
  onThreshold,
  onTarget,
  usedPct = 0,
  totalBytes,
  usedBytes,
}: {
  thresholdFree: number;
  targetFree: number;
  onThreshold: (v: number) => void;
  onTarget: (v: number) => void;
  usedPct?: number;
  totalBytes?: number;
  usedBytes?: number;
}) {
  const barRef = useRef<HTMLDivElement>(null);
  const [dragging, setDragging] = useState<"threshold" | "target" | null>(null);
  const thresholdUsed = 100 - thresholdFree;
  const targetUsed    = 100 - targetFree;
  const isPhone = useIsPhone();
  const ticks = isPhone ? [0, 50, 100] : [0, 25, 50, 75, 100];

  const xToPctUsed = (clientX: number) => {
    const r = barRef.current?.getBoundingClientRect();
    if (!r) return 0;
    return Math.max(0, Math.min(100, ((clientX - r.left) / r.width) * 100));
  };

  function startDrag(which: "threshold" | "target", e: React.PointerEvent<HTMLButtonElement>) {
    setDragging(which);
    e.currentTarget.setPointerCapture(e.pointerId);
    const onMove = (ev: PointerEvent) => {
      const used = xToPctUsed(ev.clientX);
      const free = Math.round(100 - used);
      if (which === "threshold") {
        setThreshold(free);
      } else {
        setTarget(free);
      }
    };
    const onUp = () => {
      setDragging(null);
      document.removeEventListener("pointermove", onMove);
      document.removeEventListener("pointerup", onUp);
      document.removeEventListener("pointercancel", onUp);
    };
    document.addEventListener("pointermove", onMove);
    document.addEventListener("pointerup", onUp);
    document.addEventListener("pointercancel", onUp);
  }

  const setThreshold = (free: number) => onThreshold(Math.max(1, Math.min(targetFree - 1, free)));
  const setTarget = (free: number) => onTarget(Math.max(thresholdFree + 1, Math.min(80, free)));

  // Free space grows to the left, so the arrows follow the handle on screen.
  function onHandleKey(e: React.KeyboardEvent, value: number, set: (free: number) => void) {
    const step = { ArrowLeft: 1, ArrowUp: 1, PageUp: 5, ArrowRight: -1, ArrowDown: -1, PageDown: -5 }[e.key];
    if (!step) return;
    e.preventDefault();
    set(value + step);
  }

  const isCritical = usedPct >= thresholdUsed;

  return (
    <div className="disk-editor">
      {/* Header */}
      <div className="disk-editor-head">
        <div>
          <div className="disk-editor-current" style={{ color: isCritical ? "var(--red-2)" : "var(--amber-2)" }}>
            {usedPct.toFixed(1)}%
          </div>
          <div style={{ fontSize: 11, color: "var(--fg-3)", marginTop: 2 }}>
            {m.comp_gauge_currently_used()}
            {totalBytes && usedBytes
              ? m.comp_gauge_used_of_total({
                  used: Math.round(usedBytes / 1e12 * 10) / 10,
                  total: Math.round(totalBytes / 1e12 * 10) / 10,
                })
              : ""}
          </div>
        </div>
        <div style={{ marginLeft: "auto", display: "flex", gap: 20 }}>
          {[
            { label: m.comp_gauge_threshold_label(), value: thresholdFree, color: "var(--red-2)" },
            { label: m.comp_gauge_target_label(),    value: targetFree,    color: "var(--green-2)" },
          ].map(({ label, value, color }) => (
            <div key={label} style={{ textAlign: "right" }}>
              <div style={{ fontSize: 11, color: "var(--fg-3)" }}>{label}</div>
              <div style={{ fontSize: 22, fontWeight: 600, letterSpacing: "-0.02em", color, fontFamily: "'Geist Mono',ui-monospace,monospace" }}>
                {value}%
              </div>
            </div>
          ))}
        </div>
      </div>

      {/* Interactive bar */}
      <div className="disk-editor-bar-region">
        <div className="disk-editor-track" ref={barRef}>
          <div className="disk-editor-fill" style={{ width: `${usedPct}%` }} />
          {/* Idle zone: between target and threshold */}
          <div className="disk-editor-zone idle" style={{ left: `${targetUsed}%`, width: `${thresholdUsed - targetUsed}%` }} />
          {/* Armed zone: past threshold */}
          <div className="disk-editor-zone armed" style={{ left: `${thresholdUsed}%`, right: 0 }} />
        </div>

        {/* Handle layer — overlays track exactly via margin-top: -trackHeight */}
        <div className="disk-editor-handle-layer">
          <MarkLabel pct={thresholdUsed} color="var(--red)" side="above"
            bumpUp={Math.abs(thresholdUsed - targetUsed) < 18}>
            {isPhone
              ? <strong style={{ fontFamily: "'Geist Mono',ui-monospace,monospace" }}>{thresholdFree}%</strong>
              : <>{m.comp_gauge_trigger_when()} <strong style={{ fontFamily: "'Geist Mono',ui-monospace,monospace" }}>{thresholdFree}%</strong></>
            }
          </MarkLabel>
          <MarkLabel pct={targetUsed} color="var(--green)" side="above"
            bumpUp={isPhone && Math.abs(thresholdUsed - targetUsed) < 18}>
            {isPhone
              ? <strong style={{ fontFamily: "'Geist Mono',ui-monospace,monospace" }}>{targetFree}%</strong>
              : <>{m.comp_gauge_stop_when()} <strong style={{ fontFamily: "'Geist Mono',ui-monospace,monospace" }}>{targetFree}%</strong></>
            }
          </MarkLabel>

          {/* Threshold handle */}
          <button
            type="button"
            className={`disk-handle threshold${dragging === "threshold" ? " active" : ""}`}
            style={{ left: `${thresholdUsed}%`, touchAction: "none" }}
            role="slider"
            aria-label={m.settings_disk_threshold_label()}
            aria-valuemin={1}
            aria-valuemax={targetFree - 1}
            aria-valuenow={thresholdFree}
            onKeyDown={(e) => onHandleKey(e, thresholdFree, setThreshold)}
            onPointerDown={(e) => startDrag("threshold", e)}
          >
            <div className="disk-handle-line" />
            <div className="disk-handle-pip" />
          </button>

          {/* Target handle */}
          <button
            type="button"
            className={`disk-handle target${dragging === "target" ? " active" : ""}`}
            style={{ left: `${targetUsed}%`, touchAction: "none" }}
            role="slider"
            aria-label={m.settings_disk_target_label()}
            aria-valuemin={thresholdFree + 1}
            aria-valuemax={80}
            aria-valuenow={targetFree}
            onKeyDown={(e) => onHandleKey(e, targetFree, setTarget)}
            onPointerDown={(e) => startDrag("target", e)}
          >
            <div className="disk-handle-line" />
            <div className="disk-handle-pip" />
          </button>
        </div>

        {/* Tick labels — expressed as % free (right = empty = most free) */}
        <div style={{ position: "relative", marginTop: 6, height: 14 }}>
          {ticks.map((usedT) => (
            <span key={usedT} style={{
              position: "absolute",
              transform: usedT === 0 ? "none" : usedT === 100 ? "translateX(-100%)" : "translateX(-50%)",
              fontSize: 10.5, color: "var(--fg-4)",
              left: `${usedT}%`, fontFamily: "'Geist Mono',ui-monospace,monospace",
            }}>
              {isPhone ? `${100 - usedT}%` : m.comp_gauge_pct_free({ pct: 100 - usedT })}
            </span>
          ))}
        </div>
      </div>

    </div>
  );
}
