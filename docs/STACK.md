# Technology Stack

This document captures every dependency Triagearr commits to, the version pin, and the reason it was chosen over its alternatives. Versions are valid as of **2026-05-17**.

## Runtime

| | Choice | Version | Why |
|---|---|---|---|
| Language | Go | **1.26.12** | Mature stdlib, `log/slog` mature, easy cross-compile, single static binary |

## CLI framework

| | Choice | Version | Alternatives considered |
|---|---|---|---|
| CLI | `github.com/urfave/cli/v3` | **v3.9.0** | `spf13/cobra` v1.10.2 |

**Why urfave/cli v3 over Cobra:** Cobra is the de-facto standard for tools with deep subcommand hierarchies (kubectl, gh, helm). Triagearr has a handful of top-level commands (`serve`, `inspect`, `score`, `migrate`, `version`). urfave/cli v3 has a more modern functional-options API, a much higher release cadence (monthly vs annual for Cobra), and a smaller dep footprint. See [ADR-0007](adr/0007-urfave-cli-v3.md).

## Configuration

| | Choice | Version | Alternatives considered |
|---|---|---|---|
| Layered config | `github.com/knadh/koanf/v2` | **v2.3.4** | `spf13/viper` v1.21.0 |
| YAML parser | `gopkg.in/yaml.v3` | latest | `goccy/go-yaml` |

**Why koanf:** lighter than Viper, fewer transitive deps, modular by design (only the providers you need: yaml, env, file). Native env-var overlay with prefix support.

## Storage

| | Choice | Version | Alternatives considered |
|---|---|---|---|
| Embedded SQL DB | `modernc.org/sqlite` | **v1.51.0** | `ncruces/go-sqlite3`, `mattn/go-sqlite3` (dormant since 2022), DuckDB, BadgerDB, bbolt |
| SQL ergonomics | `github.com/jmoiron/sqlx` | **v1.4.0** | std `database/sql` only |
| Migrations | `embedded /store/migrations/*.sql` + runner | n/a | `goose`, `migrate` |

**Why modernc/sqlite:** see [ADR-0002](adr/0002-sqlite-for-storage.md). Pure Go (no CGO), allowing `go install` to work universally and trivial cross-compile for QNAP. ncruces is a credible WASM-based alternative kept as fallback.

**Why SQLite over KV stores or DuckDB:** our workload is hybrid (time-series + relational + audit). KV stores would force us to reimplement SQL on top. DuckDB excels at analytics but requires CGO and its tooling is less universally available on user hosts. Our scale (50-700 MB/year) sits 3 orders of magnitude below SQLite's pain threshold.

## Logging

| | Choice | Version | Alternatives considered |
|---|---|---|---|
| Structured logging | `log/slog` (stdlib) | Go 1.26 native | `rs/zerolog`, `uber-go/zap`, `sirupsen/logrus` (deprecated) |

**Why slog:** part of the stdlib since 1.21, mature, structured (JSON + text handlers), no external dep. Sufficient for our throughput. Future-proof.

## HTTP

| | Choice | Version | Alternatives considered |
|---|---|---|---|
| Router | `net/http` `ServeMux` (stdlib) | Go 1.22+ | `go-chi/chi/v5`, `labstack/echo`, `gin-gonic/gin` |
| HTTP client | `net/http` (stdlib) | n/a | resty, hashicorp/go-cleanhttp |

**Why stdlib `ServeMux`:** since Go 1.22 the standard `http.ServeMux` supports method-aware patterns (`"POST /api/v1/runs"`) and path wildcards (`/torrents/{hash}`), which covers Triagearr's flat route surface without a third-party router. Middleware is plain handler-wrapping (`s.security(s.auth(h))`). Staying on the stdlib honours ADR-0001 (stdlib-first) and drops a dependency chi would otherwise pull in. Echo/Gin were rejected for the same reason plus their bespoke context type, which makes `slog`/`context.Context` integration awkward.

## Auth, secrets & system

| | Choice | Version | Why |
|---|---|---|---|
| Password hashing | `golang.org/x/crypto/bcrypt` | **v0.52.0** | Operator account (ADR-0019, ADR-0034) — bcrypt cost 10 for `auth_users` |
| Rate limiting | `golang.org/x/time/rate` | **v0.15.0** | Token-bucket limiter on `POST /api/v1/runs` (60/min by default) and auth-mutating endpoints (30/min), per IP |
| Disk stats | `golang.org/x/sys/unix` | **v0.45.0** | `Statfs_t` for the disk poller |
| TTY / password prompt | `golang.org/x/term` | **v0.43.0** | Non-echo password entry in the CLI |

These are all `golang.org/x` packages — stdlib-adjacent, maintained by the Go team, no third-party transitive surface. They satisfy ADR-0001's "justify every dep" bar by being feature-scoped (auth, rate limiting, syscalls).

## Notifications

| | Choice | Version | Alternatives considered |
|---|---|---|---|
| Multi-channel fan-out | `github.com/unraid/apprise-go` | **v0.2.8** | `containrrr/shoutrrr` (stale, Aug 2023), hand-written `net/http` per channel |
| Structured webhook | `net/http` (stdlib) | n/a | — |

**Why Apprise (ADR-0033):** human channels (Telegram, Discord, ntfy, email, Slack) are delivered through `unraid/apprise-go`, a maintained 1:1 Go port of the standard Apprise URL schema. It is **+1 direct dependency** (transitive tree: `gomarkdown/markdown` + `golang.org/x/crypto` + `golang.org/x/net`, no heavy SDKs) and exposes a semantic `NotifyType` that maps onto Triagearr's event severity, so each service renders priority/colour natively. This overrides ADR-0001's stdlib-first default for a scoped, high-leverage gain — hand-writing a `net/http` adapter per channel (the ADR-0021 Telegram bar) does not scale to five channels. `containrrr/shoutrrr` was the obvious Go pick but is ~2 years stale and lacks a semantic notification type. The native Telegram adapter from ADR-0021 is **removed** — Telegram now rides Apprise.

**Why apprise-go stays on 0.2.x:** 0.3 adds an AMQP client and 0.4 adds XMPP and OpenPGP (~80 extra packages compiled in) for channels Triagearr does not use; that breaks the "no heavy SDKs" bar above. Revisit only for a security fix.

**Why the webhook stays stdlib:** Apprise is a text sink and cannot emit arbitrary structured JSON. The native webhook (`internal/notify/webhook`, ~60 lines `net/http` + HMAC-SHA256) is the one provider that serialises the typed event for machine consumers (automation), realising ADR-0032's deferred "Option B" exactly where it pays off.

## Web UI

| | Choice | Version | Alternatives considered |
|---|---|---|---|
| Bundler | Vite | **8.4.x** | webpack, parcel |
| Runtime / pm | Bun | **1.3.x** | npm, pnpm, yarn |
| Framework | React | **19.3.1** | Svelte 5, Preact, Solid.js, HTMX + Templ |
| Language | TypeScript | **6.0.x** | plain JavaScript |
| Component library | shadcn/ui primitives (handcrafted equiv.) | **4.7.0** | Radix UI, Headless UI, Mantine |
| Icons | lucide-react | **1.64.x** | Heroicons, Phosphor |
| Routing | TanStack Router | **1.170.x** | React Router |
| Data fetching | TanStack Query | **5.105.x** | SWR, plain fetch |
| Styling | Tailwind CSS | **4.3.x** (Vite-native plugin) | vanilla CSS, CSS modules |
| Charts | Recharts | **3.10.x** | Tremor, visx, uPlot |
| Schema validation | zod | **4.6.x** | yup, valibot |
| Fonts | `@fontsource-variable/geist` + `geist-mono` | **5.3.x** | `geist` (pulls Next.js as a peer just to ship two woff2 files) |
| Embedding | `embed.FS` (stdlib) | n/a | http.FileSystem from disk |

**Why React 19 + shadcn:** ecosystem alignment (Sonarr, Radarr, Maintainerr, Bazarr are all React-based), the highest visual ceiling (shadcn produces "this looks professional" UIs with minimal effort), and the largest contributor pool. See [ADR-0008](adr/0008-react-shadcn-ui.md) and [ADR-0018](adr/0018-m6-frontend-stack.md) for the M6-era tightening.

**Why bundled inside the Go binary:** zero second deployment, no CORS, single image to ship. The Vite build outputs to `web/dist/`, which `embed.FS` slurps into the binary.

## Scheduling

| | Choice | Version | Alternatives considered |
|---|---|---|---|
| Cron scheduler | `github.com/robfig/cron/v3` | **v3.0.1** | hand-rolled 5-field parser, `time.Ticker` 24 h |

**Why robfig/cron/v3:** the downsampler (M2) and any future cron-driven jobs (M4 disk-pressure scan candidate) need time-of-day predictability. A 24 h `Ticker` drifts on every restart; a hand-rolled parser is ~200 LOC for a solved problem. robfig/cron/v3 is the de-facto Go cron lib (Caddy, Loki, k6). API is trivial, ship surface is small. See [ADR-0011](adr/0011-cron-library.md).

## Testing

| | Choice | Version |
|---|---|---|
| Assertions | `stretchr/testify` | latest |
| Integration (optional) | `testcontainers-go` | latest |
| HTTP mocking | `httptest` (stdlib) | n/a |

## Observability (V2)

| | Choice | Version |
|---|---|---|
| Metrics | `prometheus/client_golang` | latest |
| Tracing (optional) | OpenTelemetry SDK | latest |

## Build & release

| | Choice | Version |
|---|---|---|
| Cross-compile + release | `goreleaser` | v2.x |
| Container build | Docker buildx (multi-arch) | n/a |
| Container registry | GHCR (`ghcr.io/triagearr/triagearr`) | n/a |
| CI | GitHub Actions | n/a |

## Local dev tooling (aqua-managed)

CLI tools for the dev/build loop are pinned per-repo via [aqua](https://aquaproj.github.io/).
`aqua/aqua.yaml` imports one file per tool from `aqua/imports/*.yaml` so [Renovate](../renovate.json)
bumps each independently. These are **developer tools, not `go.mod` dependencies** — the
"new dep ⇒ ADR" rule (below) governs the compiled binary, not this toolchain.

| | Choice | Version | Why |
|---|---|---|---|
| Toolchain manager | `aquaproj/aqua` | repo-local config | Declarative, per-repo pins; Renovate-friendly |
| Go | `golang/go` | go1.26.12 | Build/test/run the daemon |
| Go linter | `golangci/golangci-lint` | v2.12.2 | `make lint` |
| JS runtime/pm | `oven-sh/bun` | 1.3.14 | `web/` install + Vite dev/build |
| Node.js | `nodejs/node` | v26.2.0 | Vite tooling + Playwright MCP (E2E) |
| Dev supervisor | `F1bonacc1/process-compose` | v1.110.0 | Drives the local stack (fakes + daemon + vite); see `process-compose.yaml` + `scripts/dev.sh` |
| File watcher | `watchexec/watchexec` | v2.5.1 | Build-gated rebuild + restart of the Go daemon on change |
| Supply-chain signing | `sigstore/cosign` | v3.0.6 | Local verify of release signatures/SBOM bundles; mirrors the keyless signing in `release.yml` |

The dev stack is **command-driven, not a foreground process** — `scripts/dev.sh
up|down|status|logs|restart|ready|attach` pokes a detached process-compose instance over
a pinned unix socket, so it's drivable by an agent. Auto-reload coverage: Vite HMR (front),
in-place engine swap (config, ADR-0028), watchexec build-gated restart (Go daemon).

## Versioning policy

- Triagearr follows **SemVer 2.0**.
- `v0.x.y` while in alpha (M0 → M5). Breaking changes allowed without major bump but documented in CHANGELOG.
- `v1.0.0` requires: full M8 completion, ≥70% test coverage on `scorer`/`linker`/`decider`/`actor`, two real-world users in production for ≥4 weeks.

## Dependency hygiene

- Every direct dependency must be justified in this document.
- Indirect deps reviewed quarterly with `go mod why` + `govulncheck`.
- Any new direct dep requires an ADR.
- Goal: < 30 direct deps total in `go.mod` (excluding test).
