# Public status page

Public status is opt-in. It publishes only explicitly selected static native
SmokePing targets on `/status` of the existing dashboard listener. Each target
needs an operator-chosen public alias; internal target paths, addresses and
sender names are not used in the page. Select a local target by omitting
`sender`, or an assigned receiver target by supplying its sender name.

Set `ASHTRAY_PUBLIC_STATUS_CONFIG` to the absolute path of an owner-only JSON
file. For example:

```json
{
  "targets": [
    {
      "alias": "Example service",
      "target": "sites/example",
      "loss": {"warning": 5, "critical": 50},
      "latency_ms": {"warning": 100, "critical": 500},
      "entry_confirmations": 3,
      "recovery_confirmations": 3
    },
    {
      "alias": "Example service, second vantage",
      "target": "sites/example",
      "sender": "edge1",
      "loss": {"warning": 5, "critical": 50}
    }
  ]
}
```

Choose aliases that are safe to publish. The file, target selections and
thresholds are operator-controlled; use an owner-private regular file and
protected parent directories. The `--check` command validates the configuration
without opening the page or starting probes. Changes require a restart.
Dynamic and non-native targets are not supported.

`examples/go_mvp/public-status.example.json` selects all nine targets in
`examples/go_mvp/smokeping.conf`.
Its thresholds are illustrative, not recommendations: choose values
appropriate for your service and remove targets you do not want to publish,
including the loopback traceroute if it is not appropriate for your public
page. Copy it to an absolute path readable only by the Ashtray service user,
with mode `0600`; ensure the service user can traverse its protected parent
directories.

For a native systemd deployment, set the path in a service drop-in:

```ini
[Service]
Environment=ASHTRAY_PUBLIC_STATUS_CONFIG=/var/lib/ashtray/public-status.json
```

The service must already start with `--smokeping-config` and the matching
native configuration. Before restarting it, validate as the service user
with the same configuration, home, and environment:

```sh
sudo -u ashtray env ASHTRAY_PUBLIC_STATUS_CONFIG=/var/lib/ashtray/public-status.json \
  ashtray --home /var/lib/ashtray \
  --smokeping-config /path/to/smokeping.conf --check
```

Use the actual binary, paths and service account for your deployment. After
validation, reload the systemd configuration and restart the service during an
approved maintenance window. `/status` begins unknown until fresh observations
meet the confirmation thresholds.

Loss thresholds are required percentages; latency thresholds are optional
median milliseconds. Both thresholds are inclusive, and critical must exceed
warning. A measurement is classified by its most severe configured threshold.
The default confirmation count is three distinct consecutive qualifying
observations of the same severity; entry and recovery counts can independently
be set from 1 to 100. If loss is already critical, missing latency does not
hide the critical classification; otherwise missing required data is unknown.
Unknown, stale, future, duplicate or replayed measurements do not count as
recovery. Sender freshness uses its existing configured threshold or three
effective intervals; local freshness uses three intervals. After a restart,
status is unknown until new observations reconfirm it, even when prior state
was restored. A reported output or receiver persistence failure immediately
makes the affected status unknown until new observations reconfirm it.
A checkpoint or queue failure leaves the affected status unknown
until the process is restarted and the state issue resolved; monitoring and
alerts continue.

The aggregate order is critical, warning, unknown, healthy, then maintenance
when all selected targets are in maintenance. Active matching maintenance
overrides the displayed target status; it is a schedule, not proof that probes
stopped. After a window ends, stale data remains unknown. Charts show median
latency and loss for the last 24 hours with gaps for unknown values. If archive
history cannot be read, bounded live history is labeled partial; no history is
shown as unavailable. Chart time labels are UTC. Latency scales are independent
for each target; packet loss uses a fixed 0–100% scale.
On narrow screens, use the per-target chart links to expand or hide charts;
opening another target's charts closes the previous charts. The alias, status,
coverage and maintenance remain visible. Browsers without the required CSS
support show the charts expanded.

## Exposure and reverse proxy

**Enabling this feature does not protect the private dashboard.** If dashboard
authentication is disabled, every existing private route remains accessible
to anyone who can reach the listener. Bind the listener privately and use an
external proxy or network policy to expose only `/status`, or enable dashboard
authentication. Apply TLS at the proxy or listener as appropriate. Do not
permit clients to bypass the proxy and reach the listener directly.

For example, a public-only nginx virtual host can forward the exact route and
deny all others:

```nginx
location = /status {
    proxy_pass http://127.0.0.1:8080/status;
}
location / {
    return 404;
}
```

Replace the upstream with the actual private dashboard address and configure
TLS and listener/firewall policy separately. No public metrics, private history
APIs, incident history or availability summaries are provided. The public page
does not load a favicon because its restrictive CSP disallows images.
Public-status responses use
`strict-origin-when-cross-origin`: same-origin requests may include the full
referrer, while cross-origin requests may include the origin.

## State and recovery

Stopped-state backups must include the complete
`ashtray-public-status/` directory beneath the runtime directory, including
checkpoint and lock files. Restore with the rest of the same deployment's
state using the [migration runbook](migration.md); its restore helper checks
file types and restores private permissions. The runtime directory itself must
be owned by the service user and have mode `0700`. A corrupt, missing, locked or
incompatible checkpoint is not silently reset. Investigate it while writers are
stopped; the affected public status remains unknown until resolved.
For an intentional reset after a configuration change, stop all writers, back
up the state tree, and move `ashtray-public-status/` to a separate private
location before restarting. All public targets then start unknown and must
reconfirm; preserve the backup for rollback.
