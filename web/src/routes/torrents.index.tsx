import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { ArrowDown, ArrowUp, Flame, Lock, Search, Unlock } from "lucide-react";
import { memo, useCallback, useDeferredValue, useEffect, useRef, useState } from "react";
import { useTorrentCategories, useTorrents } from "@/api/hooks";
import type { TorrentListItemT } from "@/api/schemas";
import { ScoreCell } from "@/components/ScoreCell";
import { TorrentCard } from "@/components/TorrentCard";
import { TorrentDrawer } from "@/components/TorrentDrawer";
import { humanBytes, relativeTime } from "@/lib/format";
import { useIsPhone } from "@/lib/useMediaQuery";
import { m } from "@/paraglide/messages";

type TorrentsSearch = { detail?: string };
type Order = "asc" | "desc";

function defaultOrder(field: string): Order {
  return field === "name" ? "asc" : "desc";
}

function SortIcon({ active, order }: { active: boolean; order: Order }) {
  if (!active) return null;
  return order === "asc" ? <ArrowUp size={10} /> : <ArrowDown size={10} />;
}

function SortTh({
  field,
  label,
  sort,
  order,
  onSort,
  style,
}: {
  field: string;
  label: string;
  sort: string;
  order: Order;
  onSort: (field: string) => void;
  style?: React.CSSProperties;
}) {
  return (
    <th
      className="sortable"
      style={style}
      aria-sort={sort !== field ? undefined : order === "asc" ? "ascending" : "descending"}
      onClick={() => onSort(field)}
    >
      <button type="button">
        {label} <SortIcon active={sort === field} order={order} />
      </button>
    </th>
  );
}

type RowProps = {
  t: TorrentListItemT;
  selected: boolean;
  onSelect: (hash: string) => void;
};

const TorrentRow = memo(function TorrentRow({ t, selected, onSelect }: RowProps) {
  return (
    <tr
      className={`clickable ${selected ? "row-selected" : ""}`}
      onClick={() => onSelect(t.hash)}
    >
      <td className="name-cell">
        {/* The click bubbles to the row; the button makes it reachable by keyboard. */}
        <button type="button" className="name-text">{t.name}</button>
        <div className="name-meta">
          {t.private
            ? <span className="badge"><Lock size={9} /> {m.torrents_badge_private()}</span>
            : <span className="badge"><Unlock size={9} /> {m.torrents_badge_public()}</span>
          }
          {t.excluded && <span className="badge badge-warn">{m.torrents_badge_excluded()}</span>}
          {t.any_tracker_alive === false && (
            <span className="badge badge-danger">{m.torrents_badge_tracker_dead()}</span>
          )}
          {t.candidate_boost && (
            <span className="badge badge-danger"><Flame size={9} /> {m.torrents_badge_prioritized()}</span>
          )}
        </div>
      </td>
      <td style={{ fontSize: 12, color: "var(--fg-2)" }}>
        <span style={{ fontFamily: "'Geist Mono',ui-monospace,monospace", fontSize: 11.5 }}>
          {t.category || "—"}
        </span>
      </td>
      <td className="num">{humanBytes(t.size)}</td>
      <td className="num">{t.ratio != null ? t.ratio.toFixed(3) : "—"}</td>
      <td className="num">{t.seeders ?? "—"}</td>
      <td style={{ textAlign: "right", paddingRight: 12 }}>
        <ScoreCell score={t.score} />
      </td>
      <td>
        {t.state
          ? <span className="badge" style={{ fontFamily: "'Geist Mono',ui-monospace,monospace", fontSize: 10.5 }}>{t.state}</span>
          : <span style={{ color: "var(--fg-4)" }}>—</span>
        }
      </td>
      <td style={{ color: "var(--fg-3)", fontSize: 11.5, fontVariantNumeric: "tabular-nums" }}>
        {relativeTime(t.last_seen)}
      </td>
    </tr>
  );
});

const PhoneCard = memo(function PhoneCard({ t, selected, onSelect }: RowProps) {
  return (
    <TorrentCard
      torrent={t}
      selected={selected}
      onClick={() => onSelect(t.hash)}
    />
  );
});

function TorrentsPage() {
  const navigate = useNavigate();
  const { detail } = Route.useSearch();
  const [q, setQ] = useState("");
  const deferredQ = useDeferredValue(q);
  const [sort, setSort] = useState("score");
  const [order, setOrder] = useState<Order>("desc");
  const [category, setCategory] = useState("");
  const [privateOnly, setPrivateOnly] = useState(false);
  const [excludedOnly, setExcludedOnly] = useState(false);
  const [offset, setOffset] = useState(0);
  const limit = 50;

  const list = useTorrents({ q: deferredQ, sort, order, category, privateOnly, excludedOnly, limit, offset });
  const cats = useTorrentCategories();
  const isPhone = useIsPhone();

  const onSort = useCallback((field: string) => {
    if (sort === field) {
      setOrder((o) => (o === "asc" ? "desc" : "asc"));
    } else {
      setSort(field);
      setOrder(defaultOrder(field));
    }
    setOffset(0);
  }, [sort]);

  const openDetail = useCallback(
    (hash: string) => navigate({ to: "/torrents", search: { detail: hash } }),
    [navigate],
  );
  const closeDetail = useCallback(
    () => navigate({ to: "/torrents", search: {} }),
    [navigate],
  );

  const searchRef = useRef<HTMLInputElement>(null);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const el = e.target as HTMLElement;
      if (e.key !== "/" || e.ctrlKey || e.metaKey || detail || /^(INPUT|SELECT|TEXTAREA)$/.test(el.tagName)) return;
      e.preventDefault();
      searchRef.current?.focus();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [detail]);

  const total = list.data?.total ?? 0;
  const shown = list.data?.torrents.length ?? 0;
  const page = Math.floor(offset / limit) + 1;
  const totalPages = Math.max(1, Math.ceil(total / limit));

  return (
    <div style={{ display: "contents" }}>
      {/* Topbar */}
      <div className="topbar">
        <div className="topbar-title">{m.torrents_title()}</div>
        <div className="topbar-sub">
          {list.data ? m.torrents_total_showing({ total: total.toLocaleString(), shown }) : m.common_loading()}
        </div>
      </div>

      {/* Page (no padding — table goes edge-to-edge) */}
      <div className="page no-pad" style={{ display: "flex", flexDirection: "column" }}>
        {/* Filters bar */}
        <div className="filters-bar">
          <div className="input-wrap" style={{ flex: "0 1 280px" }}>
            <Search size={13} />
            <input
              className="ds-input"
              style={{ paddingLeft: 28, fontSize: 12 }}
              ref={searchRef}
              type="search"
              aria-label={m.torrents_search_placeholder()}
              placeholder={m.torrents_search_placeholder()}
              value={q}
              onChange={(e) => { setQ(e.target.value); setOffset(0); }}
            />
          </div>
          <select
            className="ds-select"
            aria-label={m.torrents_th_category()}
            style={{ width: 170 }}
            value={category}
            onChange={(e) => { setCategory(e.target.value); setOffset(0); }}
          >
            <option value="">{m.torrents_all_categories()}</option>
            {cats.data?.categories.map((c) => (
              <option key={c} value={c}>{c}</option>
            ))}
          </select>
          <label className="filter-checkbox">
            <input type="checkbox" checked={privateOnly} onChange={(e) => { setPrivateOnly(e.target.checked); setOffset(0); }} />
            {m.torrents_private_only()}
          </label>
          <label className="filter-checkbox">
            <input type="checkbox" checked={excludedOnly} onChange={(e) => { setExcludedOnly(e.target.checked); setOffset(0); }} />
            {m.torrents_excluded_only()}
          </label>
          <span className="kbd-hint" style={{ marginLeft: "auto", fontSize: 11.5, color: "var(--fg-3)" }}>
            <kbd>/</kbd> {m.torrents_kbd_search()} · <kbd>↵</kbd> {m.torrents_kbd_open()}
          </span>
        </div>

        {/* Phone: card list */}
        {isPhone ? (
          <div style={{ flex: 1, overflow: "auto", padding: 10, display: "flex", flexDirection: "column", gap: 8 }}>
            {list.data?.torrents.map((t) => (
              <PhoneCard key={t.hash} t={t} selected={detail === t.hash} onSelect={openDetail} />
            ))}
            {list.data?.torrents.length === 0 && (
              <div style={{ textAlign: "center", padding: 24, color: "var(--fg-3)", fontSize: 12 }}>
                {m.torrents_empty()}
              </div>
            )}
          </div>
        ) : (
        <div style={{ flex: 1, overflow: "auto" }}>
          <table className="tbl">
            <thead>
              <tr>
                <th style={{ minWidth: 260 }}>{m.torrents_th_name()}</th>
                <SortTh field="category" label={m.torrents_th_category()} sort={sort} order={order} onSort={onSort} style={{ width: 130 }} />
                <SortTh field="size" label={m.torrents_th_size()} sort={sort} order={order} onSort={onSort} style={{ width: 90, textAlign: "right" }} />
                <SortTh field="ratio" label={m.torrents_th_ratio()} sort={sort} order={order} onSort={onSort} style={{ width: 70, textAlign: "right" }} />
                <SortTh field="seeders" label={m.torrents_th_seeders()} sort={sort} order={order} onSort={onSort} style={{ width: 70, textAlign: "right" }} />
                <SortTh field="score" label={m.torrents_th_reap_score()} sort={sort} order={order} onSort={onSort} style={{ width: 120, textAlign: "right" }} />
                <th style={{ width: 100 }}>{m.torrents_th_state()}</th>
                <SortTh field="last_seen" label={m.torrents_th_last_seen()} sort={sort} order={order} onSort={onSort} style={{ width: 90 }} />
              </tr>
            </thead>
            <tbody>
              {list.data?.torrents.map((t) => (
                <TorrentRow key={t.hash} t={t} selected={detail === t.hash} onSelect={openDetail} />
              ))}
              {list.data?.torrents.length === 0 && (
                <tr>
                  <td colSpan={8} style={{ textAlign: "center", padding: 32, color: "var(--fg-3)" }}>
                    {m.torrents_empty()}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
        )}

        {/* Pagination */}
        <div className="pagination">
          <span style={{ fontFamily: "'Geist Mono',ui-monospace,monospace" }}>
            {Math.min(offset + 1, total).toLocaleString()}–{Math.min(offset + limit, total).toLocaleString()}
          </span>
          <span style={{ color: "var(--fg-4)" }}>/</span>
          <span style={{ fontFamily: "'Geist Mono',ui-monospace,monospace" }}>{total.toLocaleString()}</span>
          <div style={{ flex: 1 }} />
          <button className="btn btn-sm" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - limit))}>
            ← {m.torrents_prev()}
          </button>
          <span style={{ fontFamily: "'Geist Mono',ui-monospace,monospace", minWidth: 60, textAlign: "center", fontSize: 11.5 }}>
            {page} / {totalPages}
          </span>
          <button className="btn btn-sm" disabled={!list.data || offset + limit >= total} onClick={() => setOffset(offset + limit)}>
            {m.torrents_next()} →
          </button>
        </div>
      </div>

      <TorrentDrawer hash={detail ?? null} onClose={closeDetail} />
    </div>
  );
}

export const Route = createFileRoute("/torrents/")({
  component: TorrentsPage,
  validateSearch: (search: Record<string, unknown>): TorrentsSearch => ({
    detail: typeof search.detail === "string" ? search.detail : undefined,
  }),
});
