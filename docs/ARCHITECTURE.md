# Architecture

## Overview

Triagearr is a single-binary Go daemon that orchestrates media deletion across a Plex + *arr + torrent-client stack (qBittorrent is the first — and currently only — supported client; the `TorrentClient` interface keeps the rest of the system client-agnostic, see ADR-0025). It is built as a collection of decoupled components communicating through Go interfaces, with SQLite as the source of truth for both relational data (torrents ↔ media ↔ actions) and time-series snapshots (ratio, seeders, velocity over time).

## Where Triagearr fits in the stack

Triagearr does not replace any part of a normal *arr setup — it plugs in alongside it, **observes everything read-only**, and is the **only** component allowed to delete. It writes to its own `/config` (SQLite) but never to the shared media mount; every destructive operation goes through the *arr and torrent-client APIs, never the filesystem.

```mermaid
flowchart TB
    user["👤 Operator"]
    plex["Plex / Jellyfin / Emby<br/>(streaming — not touched)"]
    notify["Notifier<br/>(Apprise + webhook)"]

    subgraph stack["Typical *arr stack"]
        tc["Torrent client<br/>(qBittorrent today)"]
        arrs["Sonarr · Radarr · Lidarr<br/>Whisparr v2/v3"]
    end

    subgraph mount["Shared /data mount — TRaSH layout, hardlinks"]
        tor["/data/torrents"]
        med["/data/media"]
        tor <-->|"one inode · nlink ≥ 2"| med
    end

    subgraph tri["TRIAGEARR — single Go daemon (:9494)"]
        store["Pollers → SQLite (/config)"]
        brain["Scorer + Decider"]
        actor["Actor (only destructive stage)"]
        ui["Dashboard + API"]
    end

    tc -->|writes| tor
    arrs -->|imports via hardlink| med
    plex -->|reads| med

    tc -.->|"READ: torrents, trackers, files"| store
    arrs -.->|"READ: history, media, files"| store
    mount -.->|"READ-ONLY: statfs + nlink"| store

    store --> brain --> actor

    actor ==>|"① DELETE file (*arr API)"| arrs
    actor ==>|"② DELETE torrent (client API)"| tc

    ui -->|sends| notify
    user -->|HTTPS| ui
```

### The critical interaction: ordered deletion (ADR-0003)

Because the torrent copy and the *arr library copy are the **same inode** (hardlink), the order of deletion is what makes space reclaim deterministic and seed-safe. The Actor always deletes the *arr-side file first, then re-checks `nlink` before touching the torrent client.

```mermaid
sequenceDiagram
    participant D as Decider
    participant A as Actor
    participant Arr as *arr API
    participant FS as /data (stat)
    participant T as Torrent client API

    D->>A: candidate (hash + arr_file_ids)
    A->>T: torrent + files (still there, not protected, tagged or busy?)
    A->>FS: preflight stat → nlink ≤ 2? otherwise skip, nothing deleted
    A->>Arr: DELETE episodeFile/movieFile (deleteFiles=true)
    Arr-->>A: ok — *arr hardlink removed
    A->>FS: stat save_path → nlink?
    alt nlink == 1 (only the client's copy remains)
        A->>T: delete torrent + files
    else nlink == 0 (file already gone)
        A->>T: delete torrent (metadata only)
    else nlink > 1 (cross-seed: a peer survives)
        A-->>A: SKIP client delete — don't break the peer
    end
    A->>A: persist actions + audit_log
```

The internal component breakdown below zooms *inside* the Triagearr box.

## High-level diagram

```
┌──────────────────────────────────────────────────────────────────┐
│                          TRIAGEARR                                │
│                                                                   │
│   ┌──────────┐    ┌──────────┐    ┌──────────┐                   │
│   │  Qbit    │    │  *arr    │    │  Disk    │                   │
│   │  Poller  │    │  Pollers │    │  Poller  │                   │
│   │          │    │ (Sonarr, │    │          │                   │
│   │          │    │  Radarr, │    │          │                   │
│   │          │    │ Whisparr │    │          │                   │
│   │          │    │  v2/v3)  │    │          │                   │
│   └────┬─────┘    └────┬─────┘    └────┬─────┘                   │
│        │               │               │                         │
│        ▼               ▼               ▼                         │
│   ┌──────────────────────────────────────────────────────────┐  │
│   │              Snapshot Store (SQLite, modernc)            │  │
│   │ snapshots_raw · snapshots_daily · torrents · media       │  │
│   │ actions · audit_log · arr_instances · disk_pressure      │  │
│   └─────────────────────────┬────────────────────────────────┘  │
│                             │                                    │
│                ┌────────────▼─────────────┐                      │
│                │         Linker           │                      │
│                │   torrent ↔ arr file     │   via *arr history  │
│                │   (ADR-0012, API-only)   │                      │
│                └────────────┬─────────────┘                      │
│                             │                                    │
│                ┌────────────▼─────────────┐  ┌───────────────┐  │
│                │         Scorer           │◄─┤  Config (YAML)│  │
│                │  DeleteScore = f(...)    │  │  per-tracker  │  │
│                │  + exclusions + guards   │  │  + weights    │  │
│                └────────────┬─────────────┘  └───────────────┘  │
│                             │                                    │
│                ┌────────────▼─────────────┐                      │
│                │        Decider           │                      │
│                │  Triggered by:           │                      │
│                │   - disk pressure        │                      │
│                │   - manual API call      │                      │
│                │  Selects top-K candidates│                      │
│                └────────────┬─────────────┘                      │
│                             │                                    │
│                ┌────────────▼─────────────┐  ┌───────────────┐  │
│                │         Actor            │─►│  *arr API     │  │
│                │  1. delete via *arr      │  │ (Sonarr,      │  │
│                │  2. check nlink on /tor  │  │  Radarr, …)   │  │
│                │  3. delete via qbit      │  └───────────────┘  │
│                │  4. persist audit log    │  ┌───────────────┐  │
│                │                          │─►│  qBittorrent  │  │
│                └────────────┬─────────────┘  │     API       │  │
│                             │                 └───────────────┘  │
│                ┌────────────▼─────────────┐  ┌───────────────┐  │
│                │  Notifier + Routing      │─►│ Apprise (TG/  │  │
│                │  (typed events, ADR-0033)│  │ Discord/ntfy/ │  │
│                │                          │  │ …) + webhook  │  │
│                └──────────────────────────┘  └───────────────┘  │
│                                                                  │
│   ┌──────────────────────────────────────────────────────────┐  │
│   │   HTTP Server (net/http ServeMux) — read + control plane │  │
│   │   /api/v1/...  +  embedded React UI (shadcn/ui)          │  │
│   └──────────────────────────────────────────────────────────┘  │
└──────────────────────────────────────────────────────────────────┘
```

## Data flow

### 1. Observation (always on)

Every poller runs on its own configurable interval. Each tick produces structured records appended to SQLite:

- **qBit poller** → `snapshots_raw` (one row per active torrent: ratio, uploaded, seeders, leechers, state, last_activity)
- **\*arr pollers** → `media` upsert (id, title, file paths, size, tags)
- **Disk poller** → `disk_pressure` (the watched volume: total, used, free, percent)

The pollers never block each other and never trigger actions. They are purely observational.

### 2. Downsampling (daily)

A background job once per day:
- Aggregates `snapshots_raw` from D-2 into `snapshots_daily` (avg/min/max per torrent per day)
- Deletes `snapshots_raw` older than `retention.snapshots_raw` (default 7d / `168h`)
- Keeps `snapshots_daily` for `retention.snapshots_daily` (default 1y / `8760h`)
- Runs `VACUUM` if space reclaim threshold crossed

This keeps the DB lean indefinitely (~50 MB steady state for a 500-torrent library).

### 3. Linking (API-only, ADR-0012)

The linker resolves the relationship between a qBittorrent torrent (by hash) and the *arr file(s) it produced — strictly via the *arr `history` endpoint, no filesystem stat. For each *arr instance the linker queries `GET /api/v3/history?eventType=downloadFolderImported` filtered by `downloadId == torrentHash`, then persists `(arr_type, file_id, download_id, imported_path, dropped_path)` rows in `arr_imports`.

Under the TRaSH-guides convention (ADR-0023) qBit and the *arrs see the same paths Triagearr sees — `imported_path` is directly usable.

The linker is event-driven: each *arr poll refreshes `arr_imports`; rows are kept until the source torrent is pruned (cascade).

### 4. Scoring (event-driven, cached)

The scorer reads from `snapshots_raw + snapshots_daily + media + arr_instances` and computes a `DeleteScore` per torrent. See [SCORING.md](SCORING.md) for the full formula. Output is persisted to the `scores` table with the contributing factors (auditability).

Scoring is **event-driven** (ADR-0020): a feeding poller (qbit, tracker, *arr) signals the scorer after every successful tick, and the scorer re-scores the whole library after a short debounce window. There is no fixed scoring interval — the pollers' own cadences pace the scorer, which means a fresh start scores as soon as the first poll lands instead of racing an empty store.

### 5. Decision (triggered)

The decider runs when any trigger fires:

- **Disk pressure**: when the watched volume's `free_percent < threshold`, the decider fires immediately
- **Manual**: from the dashboard, `POST /api/v1/runs` or `triagearr run --now`

The decider:
1. Loads the current scores
2. Leaves out excluded and protected torrents, those with a negative score (HnR window, rare content), cross-seeds, and, in live mode, those whose *arr has `act: false`
3. Sorts by score descending
4. Selects from the top until the target free space is reached
5. Hands the candidate list to the Actor, which stops at `max_deletions_per_run`

### 6. Action (the only destructive step)

For each candidate, the Actor performs an atomic sequence:

```
0. eligibility: the torrent is re-read from the client. Protected or excluded
   since the plan, or downloading / moving / checking → skipped_excluded
   preflight: the client still has the torrent and no file has more links than
   torrent + *arr import, or is seeded from the same path by another torrent;
   otherwise stop here, before anything is deleted
a. lookup arr_media_id → call *arr API: DELETE /api/v3/movie/{id}?deleteFiles=true
   (or equivalent for series/episode/album/...)
b. wait for *arr to confirm the file is gone
c. stat the torrent's save path → check current nlink (paths coincide per ADR-0023)
d. if nlink == 1 (only the torrent copy remains) → qbit delete with deleteFiles=true
   if nlink == 0 (file already gone, *arr removed both refs) → qbit delete metadata only
   if nlink > 1 (cross-seed: another torrent shares the inode) → skipped_cross_seed,
        the torrent stays in the client
e. persist actions + audit_log atomically in SQLite
f. for disk-pressure runs only, a post-action notification is dispatched (ADR-0021)
```

**Pre-flight safety check** before any of the above:
- Mode is `live` (else dry-run logs and exits)
- Per-instance `act: true` for the relevant *arr
- Rate limit not hit

If `mode: dry-run`, steps (a)–(d) are skipped; only (e) records a "would-have-done" entry.

### 7. Audit & observability

Every action emits:
- A `actions` row (structured: who, when, what, why, score breakdown, reversibility info)
- An `audit_log` row (free-form with full context dump)
- A notification — disk-pressure runs only, if configured (ADR-0021)

The dashboard renders these as a timeline.

## Key interfaces

All cross-component coupling goes through Go interfaces defined in `internal/triagearr/types.go`. Reading is mandatory; the destructive and per-file capabilities are **optional** interfaces a client type-asserts into — the Lidarr stub satisfies only the read contract:

```go
// ArrInstance is the read contract every *arr client implements.
// Exactly one instance per kind (sonarr, radarr, …) — the kind is the identity.
type ArrInstance interface {
    Name() string
    Type() ArrType        // sonarr | radarr | lidarr | whisparr_v2 | whisparr_v3
    Poll() bool           // is read-allowed
    Act()  bool           // is delete-allowed
    ListMedia(ctx context.Context) ([]MediaItem, error)
    HealthCheck(ctx context.Context) error
}

// FileDeleter is the OPTIONAL delete capability. The Actor consumes this,
// not ArrInstance — deletion is per library file (episodeFile/movieFile id),
// never per media item. Stub clients omit it.
type FileDeleter interface {
    DeleteMediaFile(ctx context.Context, fileID int64, opts DeleteOpts) error
}

// FileLister / ImportLister are the OPTIONAL read capabilities the arr poller
// type-asserts on to fan out per-file metadata (FileLister) and refresh the
// arr_imports link table from *arr history (ImportLister, ADR-0012).

// TorrentClient abstracts the download client (qBittorrent today; one instance
// per deployment). Was named QbitClient pre-ADR-0025.
type TorrentClient interface {
    ListTorrents(ctx context.Context) ([]Torrent, error)
    TorrentFiles(ctx context.Context, h Hash) ([]TorrentFile, error)
    ListTrackers(ctx context.Context, h Hash) ([]TrackerInfo, error)
    Delete(ctx context.Context, h Hash, opts DeleteOpts) error
}

// Notifier delivers one typed Event to a single provider, subject to its
// severity-threshold Routing. Defined in internal/notify; see ADR-0021/0033.
type Notifier interface {
    Send(ctx context.Context, ev notify.Event) error
    Name() string
    Routing() notify.Routing
}
```

Events are a typed union (`notify.Event{Kind, Severity, Text, Run|Alert|Health}`, ADR-0033): the `run.*`, `disk.target_unreachable`, `health.*` and `test` kinds carry a fixed severity. Apprise-backed providers (`internal/notify/apprisex`: Telegram, Discord, ntfy, email, Slack) read the plain-text fallback; the native `internal/notify/webhook` reads the typed payload and emits structured JSON. The `Dispatcher` applies each provider's `Routing` (min-severity floor + mute list) before delivery, best-effort, and records recent attempts in an in-memory ring. Health transitions are emitted by a dedicated `HealthWatcher` poller (`internal/triggers/health_watcher.go`) reading persisted instance health.

The scorer is not a single-method interface: `internal/scorer` reads the store directly and persists per-torrent `scores` + `score_factors` rows; per-tracker policy and the rare-content default come from the `tracker_policies` / `scoring_defaults` tables (ADR-0026), not from a `ScoringConfig` value.

Concrete implementations live under `internal/clients/arr/{sonarr,radarr,lidarr,whisparr_v2,whisparr_v3,stub}/`, `internal/clients/torrent/qbit/`, `internal/scorer/`, and the notification providers `internal/notify/{apprisex,webhook}/`. The two registries (`internal/clients/arr/registry`, `internal/clients/torrent/torrentregistry`) build the live client set from the DB-owned connection rows (ADR-0022, ADR-0025).

## Storage schema

The authoritative schema is the single embedded migration [`internal/store/migrations/0001_init.sql`](../internal/store/migrations/0001_init.sql) (release candidates share this baseline; from 1.0 on, every schema change is an additive migration applied at startup). Summary of the live tables:

| Table | Purpose | Estimated row count (500 torrents, 1y) |
|---|---|---|
| `torrents` | Current state of each qBit torrent (last seen); carries the sticky `protected` flag | ~500 |
| `torrent_files` | Per-file state incl. sampled `nlink` (cross-seed pre-filter) | ~thousands |
| `torrent_trackers` | Per-tracker status + `first_seen_dead` (ADR-0009/0013) | ~thousands |
| `snapshots_raw` | High-resolution qBit snapshots, raw-retention window | ~720k (after rotation) |
| `snapshots_daily` | Downsampled daily aggregates, 1y retention | ~180k |
| `media` / `media_files` | *arr media items + their on-disk files | ~thousands |
| `arr_imports` | torrent ↔ *arr file link, from import history (ADR-0012) | ~thousands |
| `arr_instances` | Observed *arr instances, last health check | up to 6 (one per kind) |
| `arr_connections` / `torrent_client_connections` | DB-owned connection config (source of truth, ADR-0022/0025) | ≤6 / ≤4 |
| `disk_pressure` | Disk usage snapshots for the watched volume | ~10k |
| `scoring_defaults` / `tracker_policies` | DB-owned scoring policy (ADR-0026), UI-edited | 1 / small |
| `scores` / `score_factors` | Latest computed score per torrent + per-factor breakdown | ~500 / ~3.5k |
| `runs` / `run_items` | Decider invocations + their ordered candidate plans | grows slowly |
| `actions` / `audit_log` | Every action taken (or would-have-been) + per-file audit trail | grows slowly |
| `auth_users` / `auth_sessions` | Operator account and its sessions (ADR-0019, ADR-0034) | tiny |
| `settings_overrides` | UI-managed config overrides (notifications, etc.) | small |

Tables use composite indexes for the time-range queries the dashboard issues.

## Process model

Single binary, single process, multiple goroutines:

- 1 goroutine per poller (configurable interval)
- 1 goroutine for the scorer loop (event-driven: re-scores on poller signals, debounced)
- 1 goroutine for the downsampler (daily tick)
- 1 goroutine for the disk-pressure watcher, which plans and executes its own runs
- 1 goroutine per live run started over HTTP; a run lock lets only one live run delete at a time, command line included
- N goroutines for the HTTP server

A central `context.Context` is propagated everywhere; `SIGTERM` triggers graceful shutdown that lets the actor finish its current decision before exiting.

### Config reload — in-place engine swap (ADR-0028)

The daemon splits into a **long-lived** half and a **reloadable** half. Long-lived: the store, the `http.Server` + listener, the API key, rate limiters, auth state. Reloadable: a `server.Engine` (scorer, decider, actor, volume, notifier, the parsed config) plus its poller set — everything derived from editable config.

When config changes — a `settings_overrides` write, an *arr/torrent-client connection edit, or a manual `kill -HUP` for a YAML edit — a reload controller in `serveAction` rebuilds **only** the reloadable half: it loads the fresh config, runs `buildEngine` (which re-runs the ADR-0023 preflight), drains the old pollers, starts the new ones, and `SwapEngine`s the new engine into the `Server`'s `atomic.Pointer`. The listener never restarts. HTTP handlers read the current engine via `s.engine()`, snapshotting once per request for consistency.

The HTTP reload path is **synchronous**: the settings/connection handlers block until the swap is live, then return `200 OK` (or `500` with the engine unchanged on a build/preflight failure). There is no `202` and no client-side settle delay — the frontend invalidates its queries the moment the save succeeds.

Consequence: infrastructure knobs read only at listener-build time — `http.bind`, `http.rate_limits`, the API key, `storage.sqlite_path` — are **restart-only**. They are YAML-only (outside the editable whitelist), so a real process restart is the expected way to change them.

## HTTP API

Served on `127.0.0.1:9494` by default, routed by the stdlib `net/http.ServeMux` (Go 1.22 method-aware patterns + `{hash}` wildcards), middleware applied by handler-wrapping: `s.security(s.auth(s.runRateLimit(h)))`.

**Authentication (ADR-0019, ADR-0034)** is a single operator account:

- While `auth_users` is empty, `auth`-gated handlers answer 401 unless the request carries the `X-API-Key`; the dashboard shows the account creation form. With `http.external_auth: true` they are open instead (an authenticating proxy covers the whole host).
- Once the account exists, every `auth`-gated handler requires **either** a session cookie (opaque, HttpOnly, SameSite=Lax, 7-day sliding TTL) **or** an `X-API-Key` header (constant-time-compared against the auto-generated key file). Programmatic clients keep using the header.
- `POST /api/v1/runs` is rate-limited 1/min/IP; auth-mutating endpoints 5/min/IP (both via `golang.org/x/time/rate`).

Endpoint surface (current):

```
GET    /healthz                                   unauthenticated liveness probe

# session + auth management (ADR-0019)
GET    /api/v1/session                            current session status
POST   /api/v1/session                            login            (5/min/IP)
DELETE /api/v1/session                            logout
POST   /api/v1/auth/enable                         create the account (5/min/IP); 409 if one exists
POST   /api/v1/auth/disable                        remove it (5/min/IP); 409 unless http.external_auth
POST   /api/v1/auth/password                       change password   (5/min/IP)

# observation
GET    /api/v1/summary                            dashboard aggregate
GET    /api/v1/version                            build metadata
GET    /api/v1/config                             effective config, secrets redacted
GET    /api/v1/volume                             configured volume + latest disk_pressure
GET    /api/v1/volume/history    ?since=24h        pressure time series
GET    /api/v1/arrs                               instance health
GET    /api/v1/torrents          ?sort=&q=&category=&private=&limit=&offset=
GET    /api/v1/torrents/categories                distinct categories
GET    /api/v1/torrents/{hash}                    detail (trackers, links, score)
GET    /api/v1/torrents/{hash}/snapshots ?since=720h
PUT    /api/v1/torrents/{hash}/protected          sticky per-torrent protect toggle
PUT    /api/v1/torrents/{hash}/candidate_boost    sticky "delete first" toggle (ADR-0030)
GET    /api/v1/scores            ?limit=&include_excluded=

# runs / actions
GET    /api/v1/runs/preview                       dry candidate preview (no run row)
POST   /api/v1/runs                               body: {mode:"live"|…}; 1/min/IP
GET    /api/v1/runs              ?limit=
GET    /api/v1/runs/{id}                          one run + items
POST   /api/v1/runs/{id}/stop                     stop a live run after the current torrent
GET    /api/v1/runs/{id}/actions                  actions for one run
GET    /api/v1/actions           ?limit=&offset=   global timeline
GET    /api/v1/actions/{id}                       one action + audit trail

# UI-managed config (ADR-0022, 0025, 0026)
GET    /api/v1/settings                           override map
PUT    /api/v1/settings
DELETE /api/v1/settings/{key}
GET|PUT  /api/v1/scoring/defaults                 scoring_defaults singleton
POST   /api/v1/scoring/simulate                   replay scorer over archetype fixtures
GET    /api/v1/scoring/tracker-policies
PUT|DELETE /api/v1/scoring/tracker-policies/{host}
GET    /api/v1/arr-connections
POST   /api/v1/arr-connections/test               check a connection without saving it
PUT|DELETE /api/v1/arr-connections/{kind}
GET    /api/v1/torrent-client-connections
POST   /api/v1/torrent-client-connections/test
PUT|DELETE /api/v1/torrent-client-connections/{kind}

# notifications (ADR-0033)
POST   /api/v1/notifications/test                 send a test message
GET    /api/v1/notifications/catalogue            event kinds and severities
GET    /api/v1/notifications/deliveries           recent attempts
```

Every response carries the security header set (`Content-Security-Policy`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, `Permissions-Policy: ()`).

The React UI is served from the same binary via `embed.FS` (`web/web.go`): asset paths serve directly from `web/dist/`, everything else falls back to `index.html` so the in-memory SPA router keeps working on full-page reloads. The Vite build outputs to `web/dist/`; `make build` runs `bun run build` inside `web/` before invoking `go build`.

## What lives outside the binary

- Configuration file (mounted from disk; YAML edits picked up by `SIGHUP` via an in-place engine swap — ADR-0028 — except restart-only infra knobs like `http.bind`)
- SQLite database file

That's it. No external state, no message queue, no Redis. Triagearr is intentionally a self-contained workhorse.

## Deployment topology

One container next to the *arr stack, sharing its data mount and UID. See [DEPLOYMENT.md](DEPLOYMENT.md) for the docker-compose snippet.

## Non-goals

Things Triagearr will not do, on purpose:

- **Download client management** (tags, categories, pausing) — that's `qbit_manage`'s job
- **Malware / stalled / blocked download removal** — that's `Cleanuparr`'s job
- **Rule-based library cleanup driven by watch history** — that's `Maintainerr`'s job
- **Orphan detection unrelated to Triagearr's own actions** — `qbit_manage` handles this
- **Distributed multi-node operation** — single homelab, single instance

By staying focused, Triagearr cohabits cleanly with the rest of the ecosystem instead of competing with it.
