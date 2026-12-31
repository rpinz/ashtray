# Dashboard metrics

The optional dashboard metrics listener exports the latest in-memory
observations without running probes or querying RRDs during a scrape:

```sh
ashtray --smokeping-config examples/go_mvp/smokeping.conf \
  --metrics-listen 127.0.0.1:9099 start --no-fork
curl http://127.0.0.1:9099/metrics
```

The example's data and probe paths must be adapted for the host, as described
in the quick start. The listener also works with a Ashtray YAML dashboard and a
native receiver. It is disabled unless `--metrics-listen HOST:PORT` is given.
Sender-only and standalone `serve` modes are not supported. The listener
requires the dashboard and is independent of the dashboard listener.

Use `--metrics-auth-file` and, outside a trusted local connection,
`--metrics-tls-cert` and `--metrics-tls-key`. These protect metrics separately
from dashboard authentication and TLS. Metrics reveal target paths, hosts,
sender identities, log paths and MTR hops, **including hidden targets**.
Choose the bind address and access controls accordingly.

The new listener exposes:

| Metric | Meaning |
| --- | --- |
| `ashtray_dashboard_measurement_timestamp_seconds` | Observation timestamp, not scrape time. |
| `ashtray_dashboard_loss_ratio` | Last observed loss, from 0 to 1. |
| `ashtray_dashboard_latency_seconds` | Last-cycle `minimum`, `average`, `maximum`, `median`, `last` and population `reply_stddev` where available. |
| `ashtray_dashboard_attempts`, `ashtray_dashboard_successful_attempts` | Last-cycle attempt and timed-success counts where available; gauges, not counters. |
| `ashtray_dashboard_log_value`, `ashtray_dashboard_log_timestamp_seconds` | Latest numeric or boolean logparse field and its timestamp, in configured units. |
| `ashtray_runtime_status`, `ashtray_output_status`, `ashtray_receiver_persistence_status`, `ashtray_delivery_status` | One-hot runtime, output, receiver persistence and delivery observation states. Unknown delivery is not success. |
| `ashtray_maintenance_scheduled` | Whether an explicitly configured pause or suppression window is currently scheduled; not proof of target health or sender participation. |
| `ashtray_sender_measurement_freshness` | Existing per-assignment unknown/fresh/stale status when a receiver is configured. |

Measurement labels include `source`, `target`, `host`, `sender`, `route` and
`hop`; native `target` is the configured path, and `sender` is empty for local
observations. For non-native sources, `target` is the source name. MTR hops
use a one-based `hop` and the destination in `route`. Logparse adds `field`;
latency adds `statistic`. Missing values are omitted, not converted to zero;
total loss removes the last latency values. A newly missing log field or MTR
hop is omitted. No measurement appears until the dashboard receives one.
Series count grows with observed targets, senders, MTR hops and log fields;
restrict those inputs and size the Prometheus server accordingly.

Measurements are the last observation received, which can be old, including
after backlog replay. Use the timestamp (for example
`time() - ashtray_dashboard_measurement_timestamp_seconds`) or the separate
sender-freshness metric when evaluating freshness. Scrapes can miss cycles;
Prometheus stores only what it scrapes. RRD history, chart rankings and
configured comparisons are not exported or reconstructed. Certificate
watches, incident traceroute captures and on-demand connection timings do not
currently have dashboard metrics. Existing Ashtray `prometheus` outputs retain
their original routed metrics and exposure; they do not automatically expose
the wider dashboard snapshot.
