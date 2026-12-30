# portfolio-tracker

Self-hosted personal portfolio tracker — HTMX + Go (server-rendered) • SQLite • Chart.js

## Features

- **Multi-asset support**: Stocks, ETFs, Crypto, Gold, TR Funds, Cash
- **12 price providers**: Yahoo Finance, Alpha Vantage, Twelve Data, Finnhub, Pusula Portföy, Garanti BBVA, İZKO Gold, TradingView BIST/Crypto, CoinGecko, Frankfurter, Manual
- **Real-time prices** with caching, TTL, and circuit breaker (3 failures = open; retry after a 5-minute cooldown)
- **Hourly snapshots** with DB advisory lock leader election
- **History management**: delete individual snapshots or clear all history without deleting holdings
- **Responsive UI**: Desktop table + mobile cards, dark/light mode
- **Charts**: Portfolio value over time, allocation pies (by type/basket/location/currency)
- **HTMX-powered**: Server-rendered, minimal JavaScript, works on low-power devices
- **Privacy-first**: Self-hosted, no telemetry, single-user

## Run

```bash
make build
DB_PATH=./portfolio.db PORT=8080 ./dist/portfolio-tracker_$(go env GOOS)_$(go env GOARCH)/portfolio-tracker
```

`make run` builds for the native Go platform and uses `./portfolio.db` by default
(override with `DB_PATH=/path/to/portfolio.db make run`).

Then visit http://localhost:8080. Requires the Go version in `go.mod`. SQLite uses the pure-Go
[modernc driver](https://pkg.go.dev/modernc.org/sqlite), so builds need no C compiler. Run from the repository root so `./web` is available.

### Install and use offline

Open the tracker over HTTPS or on localhost and choose **Install app** or **Add to Home Screen** in your browser. Visit Overview and Holdings while connected to save the main valuation totals and holding names, tickers, quantities, prices and totals. When a network request fails, the app can open a read-only view with a saved time for each section. Use the retry link to return to the live portfolio.

The browser keeps the saved values in local site storage for this origin, including after you close the app. Clear All Data and Restore Backup discard earlier saved values in that browser. A live tab also discards older data when it detects a newer portfolio generation.

Offline access is shared by anyone using the same browser profile and origin. The app can discard saved values when a live tab detects a proxy denial or sign-in redirect. Proxy logout or session expiry can go undetected while the app is closed or disconnected. Clear the tracker's site data when signing out on a shared browser.

### Environment Variables

| Variable | Default | Description |
|----------|---------|-------------|
| `DB_PATH` | `/data/portfolio.db` | SQLite database path |
| `PORT` | `8080` | HTTP server port |
| `METRICS_ADDR` | `:9090` | Internal Prometheus listener address; set empty to disable |
| `BIND_ADDRESS` | `127.0.0.1` | Literal listener IP; use `::1` for IPv6 loopback. Wildcard `0.0.0.0` or `::` requires explicit opt-in and proxy-only networking. |
| `ALPHA_VANTAGE_KEY` | - | Alpha Vantage API key |
| `TWELVE_DATA_KEY` | - | Twelve Data API key |
| `FINNHUB_KEY` | - | Finnhub API key |
| `COINGECKO_KEY` | - | CoinGecko API key |

## Architecture

- **Stack**: Go (see `go.mod`) • net/http • HTMX • Chart.js • SQLite
- **Single binary**; templates and static assets are read from `./web` at runtime
- **In-app cron** (robfig/cron) for hourly snapshots
- **Leader election** via SQLite advisory lock
- **Price cache** with TTL per provider
- **Circuit breaker** after 3 consecutive failures

## Valuation and refresh behavior

Unsupported or missing quotes leave the affected holding visible but unvalued.
Dashboard totals and allocations are explicitly marked partial until every holding
can be valued; incomplete valuations are not saved as complete snapshots. Known
unreliable historical points are shown as gaps rather than apparent losses.

Provider requests reject all redirects, including same-host redirects, so upstream
responses cannot retarget requests or forward API credentials. Provider quotes
must be positive and at most 1e12 currency units per asset (Manual also permits
zero); USD/TRY and EUR/TRY FX rates must be between 1e-12 and 1e12. These generous
anomaly limits reject candidates rather than clamp them. Before promoting a quote,
the service also checks affected holding quantities for finite normalized totals
across that entire FX range, so a parallel FX refresh cannot invalidate the check.
A rejected refresh records a provider failure and serves the previous quote as
stale without changing its price, fetch time, or expiry. Existing downstream
valuation checks still protect manual holdings and later portfolio edits.

Network-provider prices are cached for 15 minutes, including FX rates.
Page and JSON GET requests serve cached quotes only, including FX. Expired
quotes retain stale status; missing quotes remain unavailable until Refresh Prices,
pull to refresh, or the hourly snapshot job populates the cache. Page visits never
initiate provider requests. Internal snapshot lookups and explicit refreshes share
in-flight work, with at
most four upstream requests globally and one per provider. Valuation uses four
workers and a shared 20-second budget. During the first 10 seconds of an hourly
snapshot, expired quotes can wait for an in-flight refresh. After that shared
window, pending refreshes leave the previous quotes marked stale. Only a fresh
EUR rate is recorded in EUR history. Pusula fund lists and Garanti shared
metadata use coalesced 15-minute caches. Explicit refresh bypasses quote-bearing
metadata caches and waits for results. It refreshes USD/TRY even for an empty
portfolio and EUR/TRY when holdings or the saved display currency require it.
`POST /api/sources/refresh?currency=EUR` also refreshes EUR/TRY for a temporary
euro view without changing the saved preference.
Instrument-specific failures are negatively cached for 30 seconds for ordinary
internal lookups, with bounded memory. Explicit refresh can retry immediately.
Provider-wide failures retain the circuit breaker policy.
Twelve Data quotes carry their actual currency. Alpha Vantage resolves exact-symbol
currency metadata and caches it for 24 hours to avoid repeated metadata API
credits; unknown or ambiguous currencies are rejected instead of assumed USD.
For TradingView Crypto, use `TUSD-USD` or `CRYPTO:TUSDUSD` for TrueUSD.
Bare concatenated pairs keep their existing meaning: `TUSD` means Threshold/USD.
FX freshness is shown alongside quote freshness, and each valuation uses one
consistent FX sample. Failure to persist a newly fetched price makes that lookup
unavailable rather than presenting it as successfully refreshed.

Shutdown cancels and joins background work before closing SQLite. Clear/restore
blocks new refreshes and drains the previous generation so old responses cannot
repopulate replaced data. Database generations also fence late quote writes from
other upgraded instances sharing the database.

## Deleting snapshot history

On **History**, use a snapshot row's **Delete** action to remove that snapshot,
or **Clear history** to remove every snapshot, including dates outside the current
filter. Both actions require confirmation. Download a backup first if you may
need to restore deleted history.

Deleting history leaves holdings, settings, and cached prices intact. Correct or
remove a mistaken holding separately: hourly snapshots continue automatically.
Clear history rejects snapshots already in progress when the clear operation
commits. Completed hourly schedule markers stay intact, so the next automatic
snapshot is normally at the next scheduled hour.

## Authentication

The application has no built-in authentication or authorization, by design.
Run it behind a reverse proxy that handles authentication (for example
OAuth2 Proxy, Authelia, or HTTP basic auth over TLS) and only expose the
proxy. The API includes destructive endpoints (clearing all data and
restoring from a backup), so the server must not be reachable without the
proxy in front of it.

The backend defaults to IPv4 loopback. Set `BIND_ADDRESS=::1` for IPv6 loopback.
Container/service networks must explicitly set `BIND_ADDRESS=0.0.0.0` or `::`.
Before using a non-loopback address, allow backend access only from the authenticated
proxy: publish Docker ports on host loopback or use an isolated service network
with network policy allowing only the proxy. Wildcard binding adds no authentication.

Deployment acceptance requires verifying from outside the proxy network that the
backend port cannot be reached, and that unauthenticated proxy access is rejected.
These checks depend on operator-owned routing, firewall, and authentication policy;
local tests cannot establish them. No live network or trust configuration is changed.

### Backup and provider actions

Backup generation uses `POST /api/settings/backup`; GET and HEAD never generate a
backup. Backup, `POST /api/sources/refresh`, and `POST /api/sources/test` require
`X-Portfolio-Action: 1`, alongside the Origin/Sec-Fetch-Site checks. The browser
sends this header automatically; authenticated non-browser clients must send it
too. It is an anti-CSRF requirement, not an authentication secret. Explicit refresh
also requires the portfolio generation header described below.

```bash
curl -X POST https://portfolio.example/api/settings/backup \
  -H 'X-Portfolio-Action: 1' --output portfolio-backup.db
```

Only one backup download runs at a time per process. Concurrent requests receive
429 and Retry-After. For multiple replicas or repeated intentional actions, review
proxy-level request throttling and provider quotas separately. Keep CORS restrictive;
proxy trust, authentication, and request limits remain operator decisions.

## API write preconditions

Reads return `X-Portfolio-Generation`, captured before reading the displayed data.
Every holdings write (including creation, prices, and provider mapping), snapshot
deletion/history clear, settings write, full clear, restore, and explicit price
refresh must send that value in the `X-Portfolio-Generation` request header.
Missing headers return **428 Precondition Required**, malformed headers return
**400**, and a generation changed by restore/clear returns **409 Conflict** without
applying the stale mutation. Normal API clients first GET the relevant data, retain
its response header, and send that same header with their intended write:

```bash
curl -sS -D read.headers https://portfolio.example/api/holdings/1 > holding.json
# After reviewing holding.json, use its X-Portfolio-Generation value, e.g. 7:
curl -X PATCH https://portfolio.example/api/holdings/1 \
  -H 'Content-Type: application/json' -H 'X-Portfolio-Generation: 7' \
  --data '{"quantity":12}'
```

These examples assume the reverse proxy's usual authentication is supplied.
On 409/428, fetch and review the replacement data before rebuilding the intended
write. Do not merely fetch a new token and automatically replay an old ID-based
write: that ID may now identify a different holding or snapshot. Generation is a
data-replacement fence, not per-row optimistic locking between ordinary edits.
The browser retains its initially rendered token; it never adopts tokens from
background GETs. Successful clear/restore actions reload the whole page. Other
open tabs must reload before their next write, including after clearing history.

### Retrying holding creation

`POST /api/holdings` optionally accepts one `Idempotency-Key` header containing
1–128 ASCII letters, digits, hyphens, or underscores. Retain that key and the
original payload when retrying a lost response. Within the same portfolio
generation, the same key and persisted fields return the original **201** response
without another insert, even if that holding was subsequently edited or deleted.
Reusing a committed key with changed fields returns **422**; review the created
holding before submitting another Add. Distinct keys allow intentionally identical
holdings. Requests without a key remain non-idempotent for API compatibility.

The browser generates one key per Add/Duplicate form and retains it across failed
submissions. Keys survive server restarts. Generation checks still run before
replaying a result; restore/clear discard local receipts and never import them
from backups. This does not relax the generation preconditions above.

Existing-holding forms use `PATCH` with only changed fields, so untouched values
from an older form cannot undo an inline edit. Explicitly changed fields use the
usual last-write behavior; the generation token is not a per-holding revision.

## Currencies

TRY, USD, and EUR are supported for display and holding base currencies. Select
Euro in the currency menu or Settings, or use `?currency=EUR` on pages and
valuation APIs. Manual cash holdings use a unit price of 1 in their base currency.
Frankfurter supplies USD/TRY and EUR/TRY rates; conversions between dollars and
euros use those rates through TRY.

New snapshots record EUR values when a fresh EUR exchange rate is available.
Older snapshots without a recorded EUR rate appear as gaps in EUR charts and as
unavailable in history, rather than being converted using today’s exchange rate.
Missing EUR exchange rates do not prevent TRY/USD valuations unless the holding
itself needs EUR conversion.

## Deployment

### Upgrading snapshot-lock ownership

The database migration adds ownership tokens to snapshot locks while preserving
existing locks until their normal expiry. Stop all older application instances
before starting this version against a shared database. Mixed old/new instances
are not safe: older code can unconditionally delete a newer instance's lock.

### Upgrading snapshot consistency (schema v10)

Stop all older replicas before upgrading instances that share a database. Schema
v10 adds a local portfolio generation and durable UTC hourly snapshot claims;
older binaries do not participate in these safeguards. A snapshot started before
clear/restore is rejected rather than being inserted into the replacement data.
Successful scheduled hours remain recorded so delayed replicas cannot duplicate
them; failed attempts release their claim for a retry.

Backups from schema v9 remain restorable because their user-data tables have the
same layout. Restore validates row types and values before replacing live data.
Operational generation/claim state belongs to the destination database and is
not copied from a backup. Invalid backups leave existing data unchanged.

### Upgrading create retries (schema v11)

Schema v11 adds a durable holding-creation receipt ledger. Stop older replicas
before upgrading a shared database. Backups from schemas v9, v10, and v11 remain
restorable; operational receipts are local to the destination and are not restored.
Older binaries reject schema v11 databases. Keep a pre-upgrade backup if rollback
is needed, and restore it using the corresponding older binary instead of lowering
`user_version` on an upgraded database.

### Upgrading EUR support (schema v12)

Download a backup before upgrading, and stop older replicas before starting this
version against a shared database. Schema v12 adds nullable EUR snapshot values
and exchange rates. Existing snapshots retain their original TRY/USD history;
missing historical EUR rates are not backfilled with current rates.

Backups from schemas v9–v11 remain restorable. Older binaries reject schema v12
databases. To roll back, restore a pre-upgrade backup using the corresponding
older binary; do not lower `user_version` on an upgraded database.

### Restore resource budgets

Uploaded SQLite databases are untrusted, even when submitted by the portfolio
owner behind the authenticating proxy. Restore validation runs in a child of
the current executable before acquiring the live SQLite connection. The child
receives a private copy of the upload, no provider credentials, and no server
configuration. It opens the copy read-only and writes a new database using only
application migrations and validated user data. Only this clean database reaches
the live connection; cancellation or rejection leaves live data unchanged.

Restores have a 20-second wall-clock deadline, one validation worker per server,
and a 5-second worker CPU budget. Linux additionally enforces a 256 MiB additional data
allocation limit and 2 GiB additional virtual-address limit, measured before any
upload is opened; Windows uses a 256 MiB process
memory limit and CPU limit through a Job Object. macOS enforces CPU/file limits,
but does not provide the same hard process-memory bound: it uses the common
SQLite 64 MiB hard heap limit, bounded Go values, and a 128 MiB Go memory target.
The Go target is advisory. These limits are local to the worker.

The private input and clean output are each capped at 256 MiB (512 MiB combined).
SQLite scratch storage stays in memory; the clean output uses a fixed page budget
and no rollback journal or WAL. Validation accepts only approved table/index DDL
for schema v9–v12, with no additional schema objects. Restore data is limited to
100,000 total rows, 64 MiB cumulative snapshot JSON, 1 MiB per snapshot JSON value,
4 KiB per other stored value or JSON string, 4,096 holdings per snapshot, 64 KiB
per holding object, and the 11 exact supported holding keys. Unknown, duplicate,
and nested holding fields are rejected. Backups exceeding these limits require
an offline migration reviewed separately; increasing the HTTP upload limit alone
does not increase validation budgets.

### Docker

```bash
make build/docker
docker build -t portfolio-tracker .
docker run --rm -e BIND_ADDRESS=0.0.0.0 -p 127.0.0.1:8080:8080 -v portfolio-data:/data portfolio-tracker
```

GoReleaser builds the Linux binaries before Docker runs. The Dockerfile selects
the prebuilt binary for the target architecture and includes the `web/` assets.

## Development

Install [golangci-lint](https://golangci-lint.run/) v2.15.0 and
[GoReleaser](https://goreleaser.com/) v2.20.2 to match CI. Node.js 24.22.1 runs the dependency-free browser-logic tests.

```sh
make fmt tidy         # format source and tidy modules
make lint             # format, apply lint fixes, and check source
make test             # run browser-logic tests plus Go tests with the race detector
make test/web         # run only dependency-free JavaScript checks
make build            # build dist/portfolio-tracker
make audit            # verify modules, vet, staticcheck, vulnerability scan, and tests
make release-check    # validate GoReleaser configuration
make container-test   # build and smoke-test the container with networking disabled
```

Lint follows YouAud's configuration: all linters enabled by default, its shared
rule settings and formatter suite. Only JSON naming exceptions needed for the
existing API and upstream providers remain. `make lint` formats and applies fixes
before checking; CI rejects uncommitted changes produced by those steps.
`make test/cover` writes `coverage.out`; use `go tool cover -html=coverage.out` to view it.

## Releases

PR checks run on Ubuntu (workflow policy, lint, Go and JavaScript tests, release
configuration check, and a single-target GoReleaser build) and are reused by the
release workflows. Container smoke checks and release cross-compilation run only
before publication, on the captured source commit. Stable `vX.Y.Z` tags must
match `VERSION` and pass checks before publishing releases. Pushes to `main` do
not publish; the Publish workflow runs nightly or manually on `main` to update
the multi-architecture `edge` image. GoReleaser cross-compiles Linux, macOS, and
Windows binaries for amd64 and arm64
with `CGO_ENABLED=0`, plus a universal macOS binary. Releases contain tar.gz
archives (zip on Windows) and `checksums.txt`. Archives include `web/`; extract
the entire archive and run from that directory.

The publish workflow publishes Linux amd64 and arm64 images to
`ghcr.io/zekihan/portfolio-tracker` and `docker.io/zekihan/portfolio-tracker`.
Nightly/manual runs on `main` update `edge`; matching release tags publish
immutable versioned images and move `latest` forward. CI builds the appropriate
development or release binary before Docker copies it from `dist/`. The final image uses
`zekihan/distroless`, runs as UID 25110, and stores its database in `/data`.
Bind mounts must be writable by that UID. The image has no shell; container
smoke tests use a separate BusyBox container sharing its isolated network.

Builds embed version, commit timestamp, commit hash, and working-tree state.
The server reports them in its startup log. Releases use grouped changelogs
and Docker pull commands in the release notes.

`VERSION` starts at `0.1.0`. Use `make new_version/patch`,
`make new_version/minor`, `make new_version/major`, or
`make new_version VERSION=0.2.0` to create a local version commit and signed tag.
These helpers require a strictly increasing stable version without leading
zeroes, a clean checkout, passing lint/tests, and configured Git signing. They never push; publication requires a separate explicit push.

Repository secrets `DOCKER_USERNAME` and `DOCKER_PASSWORD` are required for
Docker Hub publication and README updates. GHCR and GitHub releases use the
workflow's `GITHUB_TOKEN`. README changes on `main` update the Docker Hub description.
`make release` prepares local release assets only (`--skip=publish,announce`);
publication uses the tagged Publish workflow.

## License

[GNU Affero General Public License v3.0](LICENSE).

Publishing and manual recovery: [Publishing](docs/publishing.md).
