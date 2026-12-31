# Ashtray Go preview

Ashtray is a Go monitoring application with a bounded, non-CGI
SmokePing-compatible subset. SmokePing oracle fixtures are optional and are
not present in this checkout.

## Start the Go preview

```sh
go build -o ashtray-go ./cmd/ashtray
./ashtray-go --smokeping-config examples/go_mvp/smokeping.conf --check
./ashtray-go --smokeping-config examples/go_mvp/smokeping.conf \
  --dashboard-listen 127.0.0.1:7021 start --no-fork
```

Open `http://127.0.0.1:7021`.

Use **View** to choose Modern or the SmokePing-inspired Legacy layout, and
**Theme** to select Solarized Dark or Light independently. Both choices are
saved in the browser and apply to the public status page as well. New visitors
default to Modern and Dark; existing Legacy users retain Light until they change it.
Without JavaScript, pages remain usable in Modern and Dark, but switching is unavailable.
Both themes apply their Solarized palette to graphs, including graphs with
configured SmokePing colors; the saved configuration is unchanged.
In Legacy, targets with recorded history open a graph-first comparison of
available ranges; use the adjacent **Live** link for target details. Expand
**Statistics and data details** to inspect the underlying statistics.

The dashboard navigation lists available targets and configured features.
Choose a target for its details or **History** for its recorded measurements;
the hierarchy selector switches views when alternatives are configured. On
narrow screens, open **Navigation and targets** to use the menu. The public
status page, when enabled, has its own alias-only index. Select **Live** for
paginated recent in-memory samples, which reset when the service restarts;
overview graphs and text/log cards remain on the dashboard.
Select an eligible overview graph to open its RRD history. In history, drag
across the latency graph to select a time window; zoom and time navigation
links remain available for keyboard and no-JavaScript use. When public status
is configured, the overview summarizes only the selected public targets, not
all monitored targets.

For opt-in probe pauses and notification suppression, see
[maintenance windows](docs/maintenance.md).
For optional authenticated DNS/TCP/TLS timing, see
[connection timing](docs/connection-timing.md).
For opt-in Prometheus dashboard measurements, see
[dashboard metrics](docs/prometheus.md).
For alias-only public pages, see [public status](docs/public-status.md).
The [documentation index](docs/index.md) links to the Go guides and
compatibility references.

The Docker preview starts with a bundled Ashtray YAML example:

```sh
docker build -f Dockerfile -t ashtray-go .
docker run --rm -p 127.0.0.1:7021:7021 \
  -v ashtray-go-data:/ashtray ashtray-go
```

For bridge and host-network measurement trade-offs, see
[container measurement fidelity](docs/container.md#measurement-fidelity).

For native Linux service management, use
`packaging/systemd/ashtray.service` and the steps in
[Go preview releases](docs/go-preview-release.md).

## Influences

Vaping and SmokePing influenced this project, including its legacy
configuration concepts and compatibility behavior. They are not retained
dependencies or part of the Go runtime.

## License

[The Unlicense](LICENSE).

## Compatibility

The preview has verified retained subsets and explicit exclusions. Use the
compatibility documentation before deployment:

- **Upgrade notice:** legacy dynamic registration and plaintext protocol-2
  transport now require explicit opt-ins. See the security and migration
  guidance in [SmokePing compatibility](docs/smokeping-compatibility.md#legacy-transport-security).
- Distributed configuration is bounded: Go-to-Go configuration, typed Perl
  master-to-Go bootstrap, and opt-in homogeneous FPing/FPing6 export to Perl
  senders are supported with the documented trust and field restrictions.
  Full Perl configuration distribution is not supported.
- [Capability ledger](docs/parity.md)
- [Ashtray compatibility](docs/ashtray-compatibility.md)
- [SmokePing compatibility](docs/smokeping-compatibility.md)
- [Presentation compatibility](docs/native-presentation-compatibility.md)
- [Release and deployment](docs/go-preview-release.md)
- [Migration and rollback](docs/migration.md)
