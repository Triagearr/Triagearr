# Changelog

All notable changes to Triagearr will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.0.0] - 2026-12-24

First stable release. **Coming from a version older than 1.0.0-rc3, start with a new database**: the older ones are not upgraded. From 1.0.0 on, they will be.

### Fixed

- **A reinstalled or restored *arr is noticed.** Triagearr kept the old import history, waiting for IDs that would only come much later, and could take one episode of a season for another. It now reads the history again from the start.
- A file renamed in place is deleted only if its size is still one of the torrent's. The folder alone, which every episode of a season shares, no longer proves anything.
- **An empty save path is taken for a lost mount.** When the volume was mounted on the save path itself and went away, the files passed for already deleted, and the library copy could follow.

## [1.0.0-rc10] - 2026-12-23

### Fixed

- **Two torrents seeding the same files from the same path are both left alone.** With no extra hardlink to give it away, one could be deleted with its files, which emptied the other, protected or inside its hit-and-run window as it may be. They are no longer elected, and are reported as "Skipped (cross-seed)" if the second one appears after the plan.
- **The library is no longer deleted for a torrent that is then kept.** In a pack where only some episodes were imported and another is cross-seeded, or when the *arr made a copy instead of a hardlink, the library files went first and the cross-seed was noticed afterwards. It is now noticed before anything is deleted.
- **A reinstalled or restored *arr no longer loses unrelated titles.** It gives the same file IDs to other titles, which could then be deleted in place of the ones Triagearr remembered. A file that matches its import neither by name, folder nor size stops the deletion.
- Switching to dry-run stops a live run started from the dashboard or the API after the torrent in progress. It used to go on to the end of its plan.
- A torrent whose score turned negative (hit-and-run window, rare content) after the plan is skipped like an excluded one.

## [1.0.0-rc9] - 2026-12-23

**Coming from a version older than 1.0.0-rc3, start with a new database**: the older ones are not upgraded.

### Changed

- Web: sizes read KiB, MiB, GiB and TiB, which is what they always measured, and numbers follow the language. A torrent's score has the same colour everywhere: green when nothing may delete it, amber, then red for the first to go.
- Web: clearer on a phone, with larger touch targets, dialogs that always show their Close button, and the disk gauge and tracker list no longer cut off. Settings have readable names instead of configuration keys, and the light theme has more contrast.
- Web: the torrent panel names each file held by an *arr.

### Removed

- `maintainerr` and `polling.maintainerr_interval`, which were accepted but never did anything. A config file that still has them loads with a warning.
- Web: the tiles of applications that cannot be connected yet (Lidarr, Transmission, Deluge, rTorrent).

### Fixed

- **In live mode, torrents of an *arr with `act: false` no longer fill the plan.** They were elected, refused one by one, and elected again on the next run, so the disk could stay full while other torrents were deletable. Dry-run plans still show them.
- **On a torrent with several trackers, the highest `rare_threshold` applies**, as the strictest rule promises. The lowest one did, which could let content go that one of the trackers considered rare.
- Web: the notifications page says that lost and restored connections are notified too, and the dashboard no longer claims connections are polled every 30 seconds.
- Documentation matches the code again: no scheduled trigger, the full list of endpoints, the exclusions that exist, and a roadmap for users.

## [1.0.0-rc8] - 2026-12-23

### Security

- **An operator account is now required.** The dashboard asks you to create it on the first visit; until then the API answers 401 to anything but the `X-API-Key`. **After upgrading without an account:** create one, and add the key to scripts that call the API. If a reverse proxy already authenticates every request, `/api/*` included, set `http.external_auth: true` in `config.yml` to keep the previous behaviour ([ADR-0034](docs/adr/0034-mandatory-operator-account.md)).
- The account can no longer be removed from the dashboard, except with `http.external_auth`.
- Deployment guide: no longer recommends letting `/api/*` through the forward-auth proxy, which left the API open without an account. If you followed it, remove the bypass.
- Quick start and compose examples publish the port on loopback only.

### Changed

- Polling a library that has not changed writes almost nothing to disk any more: files are stored again only when they change (from 6.1 MiB per files poll and 5 MiB per *arr poll to 0 and 56 KiB, for 1,000 torrents of 10 files). `inspect media` shows when a file last changed.
- Web, keyboard and screen readers: table rows, sort headers and the disk thresholds work from the keyboard, dialogs keep the focus and close with Escape, form fields are tied to their labels, reduced motion is respected, and the advertised `/` shortcut exists.
- Web: the torrents page loads its chart library only when a torrent is opened (its own script goes from 413 to 30 kB, 117 to 9 kB gzipped).

### Removed

- `arrs.*.categories_only`, which was accepted but never applied. A config file that still has it loads with a warning; the connections API rejects it. To protect a qBittorrent category, use `category_exclude` on the torrent client.

### Fixed

- **Vetoed torrents are never deleted.** A run that ran out of candidates went on to delete torrents with a negative score: inside their hit-and-run window, or too rare to lose. `docs/SCORING.md` always said otherwise.
- **Each torrent is checked again right before its deletion.** One protected, tagged, categorised as excluded, moved or re-checked since the plan (up to a polling interval ago) was still deleted. It is now left alone and reported as "Skipped (excluded)", hardlinks are counted at its current save path, and a save path that has vanished (lost mount) stops the deletion.
- **`delete_with_files: false` is honoured.** The setting was ignored and files were deleted anyway. Live runs are now refused while it is off, since a deletion that keeps the files frees nothing. Left out of the YAML, it defaults to `true`, like in the web UI. **If you run live with it off, turn it on to keep freeing space.**
- A live run without a usable torrent client is refused with an explanation, and a pressure run in that case is recorded as a dry-run, not as a completed live run.
- A file renamed or removed inside a torrent kept its old hardlink count, which could keep the torrent off the candidate list forever.
- Stopping the daemon or pressing Ctrl-C on `run --live` no longer cuts a deletion half-way: the torrent in progress is finished first. After a crash, its action is marked "Interrupted" instead of staying "Running", and a run cut before its first deletion is noticed too.
- The disk is measured again when a run is planned. Two runs close together both planned against the same old sample and freed the same gap twice. A live HTTP run also takes the run lock before planning.
- Protecting a torrent during a scoring pass could be undone until the next pass.
- Cross-seeded torrents whose library file had since been upgraded were elected, then refused, on every run.
- `config.example.yml` starts as is: Telegram variables are optional, the API listens where a container can publish it, and the `triggers` block, which nothing read, is gone.
- Documentation says which settings are accepted but do nothing yet (`maintainerr`), and warns that an *arr recycle bin on the same filesystem keeps the space occupied.
- Documentation matches the code again: quick start, image tags, notification providers, contributor setup, and no more promise of an automatic database backup before a migration (there is none).

## [1.0.0-rc7] - 2026-12-23

### Fixed

- **Actor preflight.** The torrent's existence and its hardlink count are now checked *before* the *arr delete, not only after. A torrent gone from the client, or a cross-seed added since the last poll, no longer costs the library copy.
- Files and media removed or upgraded in an *arr are pruned from the store on each poll, and an *arr 404 on delete counts as "already gone". Torrents linked to a vanished file used to fail on every run.
- Torrents the client no longer lists, and unfinished downloads, are never candidates.
- The disk-pressure trigger ignores a disk measurement that stopped being refreshed.
- Run notifications name the deleted torrents instead of showing their hash.
- Live runs interrupted by a crash are marked `aborted` at startup instead of staying `running`.
- An expired qBittorrent session is renewed within the same call.
- A scoring weight set to `0` is honoured instead of reverting to its default.
- `run --live` without a usable torrent client no longer records a "completed" run.
- Web: unsaved settings survive a tab switch, a finished run no longer stays "running" on screen, and a failed preview says so.

### Security

- Cross-origin writes are rejected (`http.CrossOriginProtection`). With built-in auth off, any website open in the operator's browser could start a live run. A plain-HTTP reverse proxy must forward the original `Host`.
- `GET /api/v1/config` redacts every notification secret, not just the Telegram token.
- Changing the password revokes the other sessions; JSON request bodies are capped at 1 MiB.
- Pins patched `es-toolkit` and `semver`; Vite 8.4 fixes a critical dev-server advisory.

### Changed

- `disk_pressure` samples follow the daily snapshot retention instead of growing forever.
- Go and web dependencies refreshed, release built with Go 1.26.12. `apprise-go` stays at 0.2.8.

## [1.0.0-rc6] - 2026-10-29

### Changed

- Go dependencies refreshed (koanf 2.4.1, urfave/cli 3.14.0, modernc.org/sqlite 1.61.0, x/time 0.16.0, testify 1.12.1); `apprise-go` held at 0.2.8, newer releases compile in AMQP, XMPP and OpenPGP clients.
- Web dependencies refreshed (React 19.3, Vite 8.3, Vitest 5, TanStack, Recharts 3.10, zod 4.6, lucide 1.64).
- Geist fonts now come from `@fontsource-variable/geist`; the `geist` package dragged Next.js, sharp and Babel into the install tree.

### Security

- `bun audit` clean: drops Next.js from the web install tree and pins patched `postcss`, `nanoid`, `browserslist`, `baseline-browser-mapping` and `@babel/core` through `overrides`.
- `anchore/sbom-action` 0.24.3.

## [1.0.0-rc5] - 2026-10-29

### Added
- `GET /api/v1/torrents/{hash}`: each link now carries `media_id`, the
  Radarr movie / Sonarr series id owning the file, so API consumers can act on
  the media (tag it, open it) without matching on `title_slug`.

### Security
- Go 1.26.10 and `golang.org/x/net` 0.62.0: fixes the stdlib (`crypto/tls`,
  `crypto/x509`, `net/http`, `net/url`, ...) and x/net vulnerabilities reported
  by govulncheck since 1.0.0-rc4.

## [0.7.0 – 1.0.0-rc4] - 2026-08-09

Everything shipped between the last dated entry (0.6.1) and this cleanup
landed under a single accumulating `[Unreleased]` section instead of being
cut per-tag (`v0.7.0` through `v1.0.0-rc3` were all released without a
changelog update) — grouped here rather than reconstructed retroactively
per-tag. Also includes `1.0.0-rc4`: the go1.26.5 govulncheck fix and the
go-deps/web-deps/actions dependency bumps (#16-#19).

### Added
- Multi-channel notifications (ADR-0033). Beyond Telegram, notifications now
  fan out to Discord, ntfy, email (SMTP) and Slack via `unraid/apprise-go`, plus
  a native structured-JSON webhook (HMAC-signed) for automation. New event kinds
  — `run.partial`/`run.failed` (from action outcomes) and
  `health.degraded`/`health.recovered` (a new `HealthWatcher` watches configured
  *arr/torrent-client reachability). Events carry a fixed severity; each provider
  routes by a `min_severity` floor plus a per-kind `mute` list (default-on,
  opt-out). The Settings → Notifications view gains per-provider tiles, routing
  controls, an event catalogue, a recent-deliveries panel and a per-event test
  (`GET /api/v1/notifications/{catalogue,deliveries}`).
- Whisparr v2 and v3 are now functional *arr clients (previously stubs).
  `internal/clients/arr/whisparr_v2` mirrors the Sonarr client (series /
  episode files); `whisparr_v3` mirrors Radarr (movies / movie files). Both
  speak `/api/v3`, share `arrhistory` (eventType=3) for import mapping, and
  implement `FileLister`/`ImportLister`/`FileDeleter`, so they support polling
  and live deletion. Each ships an in-memory `fake/` server for tests.
- *arr connection management from the dashboard (ADR-0022). Sonarr/Radarr/etc.
  instances now live in the new `arr_connections` SQLite table (migration
  `0012`), the source of truth for the client registry. Settings → *arr
  connections supports full add/edit/delete plus a per-connection "Test
  connection" button (`registry.TestConnection`). HTTP surface:
  `GET/POST /api/v1/arr-connections`, `PUT/DELETE /api/v1/arr-connections/{id}`,
  `POST /api/v1/arr-connections/test`. A mutation triggers the daemon
  self-SIGHUP so the registry rebuilds without a manual restart.
- The YAML `arrs:` block is now a one-time seed: on first boot, when
  `arr_connections` is empty, its instances are imported. Existing configs
  migrate transparently.

### Changed
- **Notifications config is a clean cut** (alpha, no back-compat). The
  `notifications.telegram` block gains siblings `discord`/`ntfy`/`email`/`slack`/
  `webhook`, each with `min_severity` + `mute`. The hand-written Telegram adapter
  (`internal/notify/telegram`) is removed — Telegram now rides Apprise. The
  `Notifier` seam is `Send(ctx, Event)` + `Routing()` (was `Send(ctx, Message)`).
  New `polling.health_interval` (default 5m) drives the health watcher.

### Removed
- Readarr support (stub client + all wiring). Readarr was archived upstream by
  the Servarr team; see ADR-0006.

### Fixed
- `internal/notify`: gosec G115 lint failure on the disk-free-bytes
  `uint64 → int64` conversion in the notification message formatter.

## [0.6.1] - 2026-05-21

Patch release. Same-day fix for SQLite contention observed under prod load.

### Fixed
- `internal/store`: structural rewrite to the two-pool pattern (writer with `MaxOpenConns(1)`, reader with `MaxOpenConns(8)`, both backed by the same SQLite file via WAL). Eliminates the ~12 % failure rate observed on the tracker poller's `ReplaceTrackers` after v0.6.0 deploy:
  - `SQLITE_BUSY (5)` becomes structurally impossible (no second writer to compete for the lock).
  - `SQLITE_BUSY_SNAPSHOT (517)` becomes structurally impossible (no second writer to invalidate the snapshot between read and write).
  - HTTP API reads no longer wait behind poller writes — WAL pays for itself.
- `busy_timeout` bumped to 10 s (covers external `sqlite3` CLI hold cases only; not in the inner loop).
- `temp_store=MEMORY` added (opportunistic CPU win on the daily downsampler's GROUP BY).

### Added
- ADR-0017 — the two-pool decision and how it relates to ADR-0002.
- Stress tests `TestConcurrentWritesNoBusy` + `TestReadsConcurrentWithWrites` lock the new invariant in.

## [0.6.0] - 2026-05-21

M5 — Actor. The release where Triagearr actually deletes things. A run resolved
to `mode: live` now fans out per-file *arr DELETEs and then issues the
whole-torrent qBit DELETE, persisting a per-file audit trail. The daemon stays
`mode: dry-run` by default and the Actor refuses to act unless three gates
align (`mode: live`, per-*arr `act: true`, ADR-0015 trigger × opt-in).

### Added
- `internal/actor`: arr-first → qBit-second pipeline (ADR-0003, narrated in ADR-0016). Per-candidate state machine driven by `runs.mode` + `runs.triggered_by`; per-file fan-out audit so cases like "8 OK + 1 failed + 1 not-attempted" on a season pack are reconstructible from `audit_log` alone (HARDLINK_TOPOLOGY.md case 4).
- `internal/logging.RedactHandler`: slog middleware that scrubs `api_key`/`apikey`/`password`/`bot_token` attributes and known secret query parameters in URL-shaped string values. Installed by default via `logging.Setup`.
- `internal/store/migrations/0009_actions.sql`: `actions` (one row per executed candidate) + `audit_log` (one row per API call). FK cascades on `runs` deletion.
- `triagearr.ResolveRunMode(daemonLive, trigger, requestedLive)`: pure function applying ADR-0015. Wired into `POST /api/v1/runs` (accepts `"mode":"live"` in body), `triagearr run --live`, and the disk-pressure watcher.
- `triagearr.FileDeleter` optional interface implemented by Sonarr (`/api/v3/episodefile/{id}`) and Radarr (`/api/v3/moviefile/{id}`). Stub *arr types deliberately do not implement it — the actor's deleter resolver gates on that.
- `qbit.Delete(hash, deleteFiles=true)` → `POST /api/v2/torrents/delete`. 5xx and transport failures are wrapped with the new `triagearr.ErrTransient` sentinel so the actor's retry loop can distinguish them from hard 404/401.
- Config `action.{max_deletions_per_run, inter_action_delay, add_import_exclusion}` (defaults: 10, 2s, false).
- `store.MarkRunStatus(id, status)` so the actor can transition runs through running/completed.

### Changed
- `triagearr run`: `--live` now resolves through the gate. `--live` against a dry-run daemon fails fast with a clear error. `--dry-run` continues to be required for non-live invocations.
- `disk_watcher` carries `DaemonLive` + an optional `Actor`; pressure runs auto-execute when the daemon is live, otherwise they fall back to the M4 dry-run plan.
- ROADMAP: cross-seed safety net (T3.5 nlink stat + skip/warn_only/force_delete) **deferred to M8** — requires FS access, out of scope for a full-API release (ADR-0012). Smoke testcontainers also reclassed to M8; M5 ships in-process httptest fakes covering the same state machine.

### Removed
- `ArrInstance.DeleteMedia(MediaID)` and its stubs — the interface required a series/movie-level delete that Triagearr never wired and that has the wrong granularity for per-torrent decisions against per-file *arr DELETE.

## [0.5.0] - 2026-05-20

M4 — Triggers. The Decider turns scores into ordered run plans; disk pressure, HTTP, and CLI all fire dry-run runs that are persisted for audit. Still no destructive action — the Actor lands in M5.

### Added
- `internal/decider`: `Plan(ctx, volume)` selects candidates score-DESC, capped by `target_free_percent` (need_bytes from latest `disk_usage`) and `max_run_size_gb`. Volume attribution is a `save_path` prefix match (ADR-0014), refined per-file in M5.
- `internal/triggers/disk_watcher`: poller that fires on `threshold_free_percent` cross with a 1h re-fire grace, absorbing free% oscillation around the seuil.
- `internal/server`: stdlib `net/http` (1.22 patterns) with `POST/GET /api/v1/runs`, `GET /api/v1/runs/{id}`, `/healthz`. `X-API-Key` constant-time auth; config refuses non-loopback bind without `api_key`.
- `cmd/triagearr/run`: `triagearr run --now --dry-run [--volume X] [--json]`; `--live` rejected with "arrives in M5".
- `internal/store/migrations/0008_runs.sql`: `runs` (header) + `run_items` (per-rank candidate set). Reused by M5 Actor without schema change.
- `serveAction` learns SIGHUP: cancels Manager + HTTP, reloads config, respawns the daemon goroutine tree; failed reload keeps the running config (logged, daemon stays up).
- ADR-0014: Decider attributes torrents to volumes by `save_path` prefix — coarse for M4, refined in M5.
- ADR-0015: deletion gating contract — pressure auto, humans explicit, cron never. Constrains M5 Actor's allow-list.

### Changed
- `http.bind` default `127.0.0.1:9494` (was `:9494`). `disk_pressure.target_free_percent` must be strictly greater than `threshold_free_percent`.
- **HTTP API authentication is now always-on**, Sonarr/Radarr-style: the api_key is no longer a config field, it lives in `${data_dir}/api_key` (next to the SQLite DB), auto-generated on first boot with `0600` perms. Operators read the file once after first start. Removes the previous "open API on loopback" bypass and the bind↔api_key cross-validation.

### Migration
- Deployments that injected `api_key: "${TRIAGEARR_API_KEY}"` in config: drop the line, restart, read the new key from `${data_dir}/api_key`. The `TRIAGEARR_API_KEY` env var becomes orphan.

## [0.4.0] - 2026-05-20

M3 — Scoring engine. The daemon now computes a `DeleteScore` per torrent from passively-collected snapshots/trackers/imports, persists the per-factor breakdown, and exposes it via CLI. Still observation-only — no destructive actions.

### Added
- `internal/scorer`: 7-factor scorer implementing `docs/SCORING.md` (ratio obligation, upload velocity inverse, age, seeders-low guard, swarm health, HnR veto, tracker-dead bonus). Gates `private` and `any_tracker_alive` are recorded explicitly on every factor so the explain output names the reason rather than emitting silent zeros. HnR veto weight is hard-coded `-10000` (non-configurable per the safety contract).
- `internal/store/migrations/0005_scores.sql`: `scores(hash PK, score, private, any_tracker_alive, excluded, exclusion_reasons, factors_json, computed_at)` with a partial index on eligible rows for the upcoming M4 Decider.
- `internal/store/migrations/0006_snapshots_daily_uploaded.sql`: `snapshots_daily.uploaded_max` so Factor 2 honours the 30-day SCORING.md window by blending raw + daily across the downsample boundary.
- Scoring loop: periodic recompute (default `scoring.interval: 1h`) wired next to the existing pollers; two-pass design caches per-torrent snapshot stats to build the global velocity normaliser without a dedicated SQL aggregate.
- Exclusions evaluated up front (`qbit.{category,tags}_exclude`, `arrs.<type>.<name>.tags_exclude`) but torrents are scored anyway and flagged `excluded=true` with reasons — UI visibility now, Decider filters at M4.
- CLI: `triagearr score explain <hash> [--json|--recompute]`, `score recompute <hash>`, `score top [--limit N] [--include-excluded]`.
- `PruneStaleTorrents` extended to cascade `scores` alongside the existing dependents.

### Changed
- `internal/store/repos.go` `DownsampleRange` aggregates `MAX(uploaded)` into the new `uploaded_max` column.

## [0.2.0] - 2026-05-19

M1 — Observation only. The daemon now polls qBittorrent, *arr instances, and watched disks, persisting everything to SQLite. No destructive operations are possible at this stage.

### Added
- `internal/store`: SQLite (modernc, WAL) with embedded `0001_init.sql` migration and an idempotent runner; tables `arr_instances`, `torrents`, `snapshots_raw`, `media`, `disk_pressure`. Timestamps stored as RFC3339Nano so any sqlite tool can read them.
- `internal/clients/qbit`: qBittorrent WebUI v2 client (login + cookie session, `ListTorrents`, `TorrentFiles`).
- `internal/clients/sonarr`, `internal/clients/radarr`: minimal v3 clients with `HealthCheck` and `ListMedia` (tags resolved to labels).
- `internal/clients/{lidarr,readarr,whisparr_v2,whisparr_v3}`: stubs satisfying `ArrInstance`; `DeleteMedia` returns "not implemented in M1".
- `internal/clients/registry`: builds the live client set from config, exposes `All()` and `AllPolling()`.
- `internal/pollers`: manager + `QbitPoller`, `ArrPoller`, `DiskPoller` (Linux `unix.Statfs` with a non-Linux build-tagged stub).
- `internal/config`: koanf v2-based loader with `${VAR}` / `${VAR:-default}` expansion that respects YAML comments; typed structs for the M1 surface.
- `internal/logging`: slog setup, JSON when stderr is not a TTY, text otherwise; level via `TRIAGEARR_LOG_LEVEL`.
- CLI commands: `serve`, `migrate`, `inspect torrents`, `inspect arrs`.

### Initial scaffolding (M0)
- Repository structure, build pipeline, release tooling, docs and ADRs (released as `v0.1.0-rc.0`).
