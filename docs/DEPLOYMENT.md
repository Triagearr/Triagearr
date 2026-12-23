# Deployment

Triagearr is shipped as a single Docker image: `ghcr.io/triagearr/triagearr`. Releases follow SemVer; `:latest` always points at the last stable release.

## Mount & UID contract — read this first

Triagearr **requires** the [TRaSH-guides shared-mount layout](https://trash-guides.info/File-and-Folder-Structure/How-to-set-up/Docker/) — the same layout that makes hardlinks and atomic moves work for the rest of your *arr stack. This is a hard requirement, formalised in [ADR-0023](adr/0023-trash-shared-mount-convention.md). A non-conforming deployment is detected at boot and **refuses to start** with a diagnostic.

Two rules:

1. **Same mount, same path.** The shared data root — your `data/torrents` + `data/media` tree, on a single filesystem — must be mounted into the Triagearr container at the **identical container path** qBittorrent and your *arrs use for it. The path itself is free (`/data` is the TRaSH canonical) but it must match. If qBit reports `save_path: /data/torrents/…`, Triagearr must see that exact path. Per-app mounts like `/tv`, `/movies`, `/downloads` are **not** supported — they break the layout for your whole stack, not just Triagearr.

2. **Same UID.** The image runs as `nonroot` (UID 65532). Override it with the compose `user:` directive to the **same PUID/PGID that owns your media** — the one Sonarr, Radarr and qBittorrent already run as. That is what lets Triagearr `stat()` the shared mount. The distroless image has no shell, so LinuxServer-style `PUID`/`PGID` env vars do **not** apply — only `user:` works.

Why: Triagearr matches qBittorrent's `save_path` against your configured `volume.path` to decide which torrents sit on the pressured disk, and `statfs()`-es the same path for disk usage. With an inconsistent mount those strings never line up. The convention removes the problem instead of translating around it.

> **Keep the DB off the shared mount.** The default `sqlite_path` is `/config/triagearr.db` — Triagearr's own private volume, deliberately *not* on the shared `/data` root. Leave it there (or any private path) so the database never lives next to your media tree. The examples below keep this default.

## Image variants

| Tag | Contents |
|---|---|
| `:X.Y.Z`, `:X.Y.Z-rcN` | Pinned release, no `v` prefix (recommended) |
| `:latest` | Most recent stable release |
| `:rc` | Most recent release candidate |

Until 1.0.0 is out, `:latest` is still 0.8.1: use `:rc` or a pinned `1.0.0-rcN`.

Architectures: `linux/amd64`, `linux/arm64`. ARM v7 is **not** supported.

## Minimal `docker run`

```bash
mkdir -p config
curl -fsSL -o config/config.yml \
  https://raw.githubusercontent.com/Triagearr/Triagearr/main/config.example.yml
# Edit config/config.yml: *arr and qBittorrent URLs, volume.path. Keep `mode: dry-run`.

docker run -d \
  --name triagearr \
  --restart unless-stopped \
  --user 1000:1000 \
  -p 127.0.0.1:9494:9494 \
  -v "$PWD/config:/config" \
  -v /mnt/user/data:/data:ro \
  -e TZ=Europe/Paris \
  -e SONARR_API_KEY=... \
  -e RADARR_API_KEY=... \
  ghcr.io/triagearr/triagearr:rc
```

`config.yml` must exist before the first start. It needs `http.bind: ":9494"` (the example has it): on the built-in default, `127.0.0.1:9494`, a published port reaches nothing.

> **Open the dashboard right after the first start and create the operator account.** Until then the API answers nothing without the key in `/config/api_key`, but whoever opens the page first creates the account. Behind a reverse proxy that already authenticates every request, set `http.external_auth: true` instead: see [below](#behind-traefik-and-a-forward-auth-proxy).

There is no `TRIAGEARR_API_KEY` to set: the HTTP API key is auto-generated to
`/config/api_key` (Sonarr-style, `0600`) on first boot. Only the *arr/qBit/Telegram
secrets your `config.yml` interpolates with `${VAR}` need to be passed in.

`--user 1000:1000` and the `/data` container path must match the rest of your
*arr stack — see the [Mount & UID contract](#mount--uid-contract--read-this-first)
above.

The container exposes:
- `9494/tcp` — HTTP API + UI

Volumes:
- `/config` — Triagearr's private state: `config.yml` plus the SQLite DB (when `sqlite_path` points here). Must be persistent.
- the shared data root — mounted **read-only** at the **same container path your *arr stack uses** (`/data` in the example). Triagearr reads it only to `stat()` paths for volume attribution and the boot-time layout check; every destructive op goes through *arr/qBit APIs.

## Compose example (full *arr stack)

```yaml
# docker-compose.yml
services:
  triagearr:
    image: ghcr.io/triagearr/triagearr:rc
    container_name: triagearr
    restart: unless-stopped
    stop_grace_period: 1m    # lets the torrent being deleted finish
    # Same PUID:PGID that owns your media — the one Sonarr/Radarr/qBit run as.
    # Overrides the image's `nonroot` (65532) user; required to stat the mount.
    user: "${PUID}:${PGID}"
    environment:
      TZ: ${TZ}
      SONARR_API_KEY: ${SONARR_API_KEY}
      RADARR_API_KEY: ${RADARR_API_KEY}
      TELEGRAM_CHAT_ID: ${TELEGRAM_CHAT_ID}
      TELEGRAM_BOT_TOKEN: ${TELEGRAM_BOT_TOKEN}
    volumes:
      - ./config:/config                  # config.yml + SQLite DB (sqlite_path: /config/triagearr.db)
      - /mnt/user/data:/data:ro           # shared root — SAME container path as qBit/*arr
    ports:
      - "127.0.0.1:9494:9494"
    networks:
      - arr-net
    depends_on:
      - sonarr
      - radarr
      - qbittorrent

networks:
  arr-net:
    external: true
```

> **Healthcheck:** the image is distroless (no shell, no `wget`/`curl`), and the
> binary has no `health` subcommand, so a Compose `healthcheck:` block can't probe
> from inside the container. Probe `GET http://<host>:9494/healthz` (200 = live)
> from your orchestrator or reverse proxy instead.

The `/data` container path and `${PUID}:${PGID}` here must be **identical** to
what `qbittorrent`, `sonarr` and `radarr` use in the same compose file — see the
[mount & UID contract](#mount--uid-contract--read-this-first).

## Behind Traefik and a forward-auth proxy

Add to the service above, with your own middleware name (tinyauth here), and drop `ports:`:

```yaml
    networks:
      - proxy
    labels:
      traefik.enable: "true"
      traefik.http.routers.triagearr.rule: "Host(`triagearr.example.com`)"
      traefik.http.routers.triagearr.entrypoints: "websecure"
      traefik.http.routers.triagearr.middlewares: "tinyauth@docker"
      traefik.http.services.triagearr.loadbalancer.server.port: "9494"
```

To skip Triagearr's own account, set `http.external_auth: true` in `config.yml` and restart: the API then trusts every request it receives. **Only do so if the proxy authenticates `/api/*` too** (no bypass such as tinyauth's `PATH_ALLOW=^/api/.*`) **and the port is not published elsewhere**: the API can change settings and start live runs that delete media. No bypass is needed for the UI: it calls the API on its own origin, so the proxy's session cookie is sent with every request.

## Filesystem permissions

Run the container as the PUID/PGID that owns your media — the `user:` directive of the [Mount & UID contract](#mount--uid-contract--read-this-first). With the UID aligned, permissions follow for free:

- **read + traverse** on the shared data root — granted, because the same UID created that tree through *arr and qBittorrent;
- **read + write** on `/config` — Triagearr's own private volume.

The shared root is mounted `:ro`, so Triagearr cannot write to it even by accident; every destructive op goes through *arr/qBit APIs.

If you genuinely cannot run as the media-owning UID (heterogeneous ownership across the library), add the container to a shared media group with `group_add:` rather than loosening file modes on the library.

On QNAP, inherited ACLs can block the container on its own `/config` folder: run `setfacl -bR <config folder>` once after creating it.

### SQLite file mode (host-side recommendation)

The daemon does **not** enforce a strict permission mode on `triagearr.db` —
Docker/UID mismatches across NAS setups (PUID, ACLs, share inheritance)
make a hard `chmod 0640` more disruptive than protective. The database is
written through the container UID and inherits the parent directory's
defaults.

If your host policy allows it, recommend:

```bash
chmod 600 /opt/triagearr/config/triagearr.db
chmod 600 /opt/triagearr/config/api_key
chmod 750 /opt/triagearr/config
```

after the first boot. `api_key` is auto-generated with `0600` already; the
SQLite database picks up the directory's umask.

## Secrets handling

Triagearr **never** reads secrets from the YAML file directly. Use environment variable substitution (`${VAR}` syntax in the YAML). Secrets come from:

- Docker Compose `environment:` block + a `.env` file (keep it out of version control)
- Docker secrets (if you swarm)
- Kubernetes secrets (if you K8s)
- A vault-style sidecar (out of scope for V1)

The config validator refuses to start if a referenced `${VAR}` is unset and has no default.

## First run

1. Write the config file (`config.yml`), starting with `mode: dry-run` and at most a few *arr instances with `act: false`.
2. Run the container. Watch logs: `docker logs -f triagearr`.
3. Hit `http://localhost:9494/healthz` to confirm liveness.
4. Open the UI: `http://localhost:9494/`. *arr / torrent-client connections seeded from YAML are managed from Settings thereafter (ADR-0022/0025).
5. Let it observe for at least 24-48 hours. The scoring table won't be useful until `snapshots_raw` has enough data.
6. Inspect the UI's "Would-have-deleted" list. Are the candidates sensible? Adjust scoring weights if not.
7. When confident: flip one *arr instance to `act: true` and set `mode: live`. Watch the next run.

## Updating

```bash
docker compose pull triagearr
docker compose up -d triagearr
```

Triagearr runs SQLite migrations automatically on startup. The DB is forward-compatible across minor versions; **major version bumps may include breaking schema changes** — always read the CHANGELOG before a major upgrade.

Triagearr does **not** back up the database before migrating: copy the `/config` folder first (container stopped).

Rollback: stop the container, restore that copy, pull the previous image, start.

## Backups

The only stateful artifact is the SQLite DB on the `/config` volume. Standard SQLite backup pattern:

```bash
# on the host: the image has no shell and no sqlite3
sqlite3 ./config/triagearr.db ".backup ./config/backup-$(date +%F).db"
```

Or use Litestream for continuous replication if you're paranoid.

## Resource budget

Triagearr is light:
- **Memory**: ~30-50 MB resident, even with thousands of torrents
- **CPU**: idle 99% of the time; ~10% of one core during a scoring run
- **Disk I/O**: a few KB/s during polls, brief bursts of MB/s during downsampling
- **Network**: a few API calls per poll cycle, dominated by *arr `?includeAll=true` responses

On a Raspberry Pi 4 or an entry-level NAS, you won't notice it running.

## Uninstalling

```bash
docker compose rm -sf triagearr
rm -rf ./config    # destroys config + DB: all snapshots & audit history
```

The host-mounted media is **never** modified by uninstalling Triagearr.
