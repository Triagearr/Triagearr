# ADR-0034 — Operator account required by default

**Status:** Accepted (2026-12-23)
**Supersedes:** the open-by-default part of [ADR-0019](0019-opt-in-auth.md). Accounts, sessions and the API key work as described there.

## Context

ADR-0019 left the API open until the operator enabled authentication, relying on upstream protection. The API can change settings and start live runs that delete media, and a published container port is reachable by the whole network. Nothing in the product forced the operator to notice.

## Decision

- **No account, no access.** While `auth_users` is empty, gated handlers answer 401. The dashboard shows a form that creates the account and signs in.
- **`X-API-Key` works from the first boot.** Reading the key file already proves access to the data directory.
- **`http.external_auth: true` opts out**, for a reverse proxy that authenticates the whole host. It lives in the YAML file only: a request must not be able to open the API.
- The account cannot be removed from the dashboard unless `external_auth` is on. `triagearr auth disable` still removes it from the host, for lockout recovery; the dashboard then asks for a new one.
- The first account is inserted atomically, so two simultaneous requests cannot both create one.

## Alternatives considered

- **Generated password printed in the logs** (qBittorrent). Safer against someone else opening the page first, but one more step on platforms where logs are hard to reach.
- **Keep the open default with a louder warning.** Warnings were already in the README and in the deployment guide.

## Consequences

- Breaking for installs without an account: the dashboard asks for one after the upgrade, and scripts calling the API without a key get 401.
- Whoever opens a fresh instance first owns it. The documentation asks to create the account right after the first start, and the daemon logs a warning until then.
