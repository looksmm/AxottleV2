# Standalone Horizon service

For the project editor integrated into Core from flow-114, see [Statuspage](../../docs/statuspage.md). This standalone mode has a separate configuration and history.

`cmd/axottle-status` serves the HideNet page and its JSON feed from one Go
binary. It is deployed independently of Core and the legacy Statuspage
provisioning screen. There are no admin routes, API credentials or node
addresses in the frontend.

## Dependencies

* Existing Axottle database, managed agents and a running Axottle Watch
  installation with `axottle_watch.managed` and `axottle_watch.snapshot`.
  The watchdog extension ships separately from the Core release. Check
  those objects before applying the view.
* A dedicated PostgreSQL login named `axottle_status`, with no memberships
  or application table grants. Use a private connection, set a connection
  limit of 3, `default_transaction_read_only=on` and a 5s statement timeout.
  As the database owner, run `psql -X -v ON_ERROR_STOP=1 -f packaging/statuspage/install.sql`.
  It creates a separate schema and grants the login access to the three
  columns of its reporting view. Verify effective grants, including PUBLIC,
  before using the login.
* A TLS reverse proxy on the same host. The server only binds to loopback.
  The Caddy example expects HTTP-01 challenges on port 80. Preserve all
  existing sites and validate the combined configuration before reloading.

## Installation

Build with `CGO_ENABLED=0 go build -trimpath -o axottle-status ./cmd/axottle-status`
for the target Linux architecture. Install the executable at
`/usr/local/bin/axottle-status` and the unit at
`/etc/systemd/system/axottle-status.service`. Create a root-owned mode 0600
`/etc/axottle-status.env` with these settings, supplying the real password
through a private channel.

```ini
STATUS_LISTEN=127.0.0.1:18084
STATUS_DB_URL=postgres://axottle_status:REPLACE_ME@127.0.0.1:5432/axottle?sslmode=disable
STATUS_COUNTRIES=NL,DE,PL,RU
STATUS_SUBSCRIPTION_PROBE=https://sub.example.org/health-204
```

Use the actual local database port. Use TLS with certificate verification
for a remote database. The optional probe must be a public HTTPS endpoint
without authentication or tracking that directly returns 204. This checks
only the domain response. It never requests a user's subscription.

Run `systemctl daemon-reload` and `systemctl enable --now axottle-status`.
Inspect `http://127.0.0.1:18084/api/status` before adding the public host.
Check the certificate, the public response and freshness after the reload.
Bypass CDN caching for `/` and `/api/status`. Leave the loopback port private.

## Interpreting the page

* The collector reads the reporting view once per minute, independently of
  browser requests. Country cards combine all managed nodes for that code.
  Up requires fresh monitoring data for every node, healthy services and
  recent listener checks. An unrelated queue warning alone is ignored.
  With Watch path checks, peer-only failures stay in Watch when a fresh
  panel HTTPS or Xray measurement confirms service. A confirmed failure of
  either primary check marks partial availability. Both must fail completely
  to mark the node down on path evidence alone. Reapply `install.sql` on
  upgrades to 1.1.22 and restart the updated standalone binary if used.
  Confirmed faults on a subset count as partial failures. A missing
  heartbeat or stale monitoring data alone yields unknown. These are
  infrastructure checks, not a complete VPN client connection test.
* Two consecutive failed subscription probes cause an incident. A missing
  reading cannot end an incident. Data older than three minutes or a failed
  fetch causes the browser to withdraw current availability claims.
  Browser alerts require permission and an open tab.
* Daily buckets use Moscow time. The percentage is the share of successful
  samples out of known results for the selected period, starting at 60
  known results. Dates before monitoring began are omitted. Grey marks the
  share of missing measurements. The archive retains
  90 daily buckets and up to 512 incidents, preserving open incidents.
  Keep `/var/lib/axottle-status/history.json` across upgrades.
* For updates, test with `go test -race ./cmd/axottle-status`, install the
  new binary atomically and restart only `axottle-status`. To withdraw
  the page, remove the dedicated host block, validate and gracefully
  reload the proxy, then disable the unit. Preserve the history file.
