# Ashtray

Ashtray is a Go monitoring application with native monitoring, persistence
and an HTMX dashboard. Optional SmokePing oracle fixtures are not included
in this checkout.

## Go preview

The Go preview supports Ashtray YAML/JSON and bounded native SmokePing
configuration, probe, alert, distributed-data and RRD contracts. It is not a
drop-in replacement for every legacy plugin, Perl probe or web framework.
CGI is excluded; arbitrary expressions and unsupported settings are not silently
executed or ignored.

From the project root, build and validate the native example:

```sh
go build -o ashtray-go ./cmd/ashtray
./ashtray-go --smokeping-config examples/go_mvp/smokeping.conf --check
```

Validation does not start probes or create data files. The [quick start](quickstart.md)
explains how to prepare the example before starting it. See
[configuration](config.md), [examples](examples.md) and [development](dev.md)
for Go-specific guidance.

Use the [capability ledger](parity.md) to distinguish verified behavior from
open compatibility rows. The [Ashtray matrix](ashtray-compatibility.md),
[native SmokePing matrix](smokeping-compatibility.md) and
[presentation matrix](native-presentation-compatibility.md) describe exact
contracts and differences.

[Release and deployment](go-preview-release.md) documents versioned artifacts,
matched Go plugins and acceptance gates.
[Migration and rollback](migration.md) covers stopped-writer backups and
persisted-data recovery. Production cutover remains gated; preserve both
baselines and do not share RRDs between concurrent writers.

Optional [dual-stack comparisons](dual-stack-comparison.md) and
[local incident traces](incident-trace.md) describe their configuration,
privacy and measurement limits. [Dashboard metrics](prometheus.md) describes
opt-in Prometheus export. [Maintenance windows](maintenance.md) can
pause eligible standalone measurements or suppress selected alert notifications.
The [public status page](public-status.md) publishes only selected aliases.
For on-demand DNS, TCP and TLS timing, see [connection timing](connection-timing.md).
The [container guide](container.md#measurement-fidelity) explains networking
and vantage-point considerations for Docker and systemd.

## Compatibility

Compatibility notes describe selected behavior inherited from earlier
implementations; they do not imply complete compatibility.
