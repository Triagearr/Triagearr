# Roadmap

What Triagearr does today, what may come after 1.0, and what it will not do.
The detail of each release is in the [changelog](../CHANGELOG.md); the reasons
behind the design are in the [decision records](adr/).

## 1.0

- Observes qBittorrent, Sonarr, Radarr and Whisparr (v2, v3), and the free space of one volume.
- Scores every torrent, with a breakdown of each factor ([SCORING.md](SCORING.md)).
- Plans deletions when the disk runs low, or on demand. Dry-run by default.
- Deletes in an order that keeps hardlinks and cross-seeds safe, with a per-file audit trail ([HARDLINK_TOPOLOGY.md](HARDLINK_TOPOLOGY.md)).
- Dashboard, HTTP API and command line, behind an operator account.
- Notifications: Telegram, Discord, ntfy, email, Slack, webhook.

From 1.0 on, the database is upgraded in place by additive migrations.

## Ideas for later

Ordered by likelihood, not commitment:

1. **Lidarr**: the connection exists as a stub, without file listing or deletion.
2. **Maintainerr awareness**: read its collections, and optionally favour items it already marked for deletion.
3. **Prometheus metrics**: action counters, score distribution, poll durations.
4. **Transmission, Deluge and rTorrent**: if someone asks. The `TorrentClient` interface is ready for them ([ADR-0025](adr/0025-db-owned-torrent-client-connections.md)).
5. **Quality preference factor**: delete the lower-quality copy first when duplicates exist.
6. **"Leaving soon" collection**: show planned deletions in Plex itself.
7. **Protection with an expiry date**, on top of the permanent toggle.

## What will not be done

To keep the project focused:

- Native Plex, Jellyfin or Emby integration beyond what the *arrs already provide
- Download client management (categories, tags, scheduling): that is qbit_manage's job
- Malware detection: that is Cleanuparr's job
- Library cleanup driven by watch history: that is Maintainerr's job
- Distributed or high-availability deployment
- A mobile app
- Per-user policies: one instance, one operator
