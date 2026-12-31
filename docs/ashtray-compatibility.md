# Ashtray compatibility in the Go preview

This note describes Ashtray's compatibility with its predecessor
runtime. “Covered” means the named behavior has focused tests; it does not
claim complete compatibility with every legacy plugin or configuration.

## CLI and configuration

| Area | Status | Contract and evidence |
|---|---|---|
| CLI lifecycle | Partial | The predecessor exposes `start`, `stop`, and `restart`, with `--home`, `--quiet`, `--verbose`, `--debug`, `--version`, and `start --no-fork`. The Go preview supports those core lifecycle operations and foreground options, and adds preview-specific `serve`, `--check`, and SmokePing flags. It is not a drop-in CLI: version text and option surface differ (`cmd/ashtray/main.go`; `cmd/ashtray/main_test.go`: `TestVersionDoesNotRequireConfig`, `TestDefaultHomeDiscovery`, `TestCLIFindsUserHomeConfig`, `TestQuietForeground`, `TestForegroundCommand`). |
| Config discovery | Partial | The predecessor codec loader selects the first matching registered format. Go accepts `config.yml`, `config.yaml`, or `config.json`, and requires exactly one (`internal/app/config.go:readConfig`). |
| Configuration keys | Partial | The predecessor schema uses legacy `home_dir`, `pidfile`, and `plugin_path` keys plus top-level `config_dir`. Ashtray implements these settings under `ashtray`; legacy configurations must be updated (`internal/app/config.go`). |
| Plugin loading | Different ABI | Go searches the configured and home `plugins` directories for Go shared-library plugins; legacy modules are not supported (`internal/extensions`; `cmd/ashtray/plugin_test.go:TestGoPluginRuntime`). |
| Probe/output association | Covered | A probe's own `output` declaration controls routing, even when its plugin settings are aliased. The Go parser now preserves this boundary (`internal/app/config.go`; `internal/app/probe_output_config_test.go:TestProbeOutputRoutingUsesProbeDeclaration`). Probes without outputs still run, matching the predecessor runtime loop (`internal/app/smokeping_serial_test.go:TestAshtrayProbeWithNoOutputsStillRuns`). |

## Probes and log parsing

| Area | Status | Contract and evidence |
|---|---|---|
| `fping` | Covered for tested behavior | Both implementations support `command`, `interval`, `count`, `period`, and grouped string or mapping hosts; Go uses the compatible verbose-result shape. Evidence: `internal/fping/fping_test.go` (`TestParseLine`, `TestSmokeModeArgumentsAndResults`, `TestProbeFailures`) and `internal/app/app_test.go` (`TestIntervals`). Live predecessor-suite fping behavior remains an external-network dependency. |
| `fping_mtr` | Partial | Both discover route hops and collect fping data. Go adds configurable executable/timeouts and has fixture, timeout, cancellation, and real-tool tests; the predecessor invokes `traceroute` directly (`internal/fping/mtr_test.go`). |
| `command` | Partial | Both substitute `{host}`, execute a command per host, and consume YAML output. Go requires exactly one YAML mapping per host and adds `type`/`source` to the message; the predecessor used a different message contract. Go also uses cancellable subprocess execution (`internal/command/command.go`, `internal/command/command_test.go`, `internal/app/app_test.go:TestForegroundCommandZeroMQ`). |
| `logparse` | Partial | Go supports `path`, `backlog`, `max_lines`, field regex/type parsing, include/exclude filters, time parsing, and sum/average aggregation. Its regex engine is Go RE2, and configured `eval` is arithmetic-only; legacy regular expressions and unrestricted `eval` are not fully compatible (`internal/logparse/logparse.go`, `internal/logparse/logparse_test.go`, `internal/app/app_test.go:TestForegroundLogparseDashboard`). Tests cover timestamp variants, filters, aggregation, and file truncation/backlog. |

## Logging

The `logging` mapping supports `version: 1`, logger hierarchy and
propagation, levels, `StreamHandler`, append-mode UTF-8 `FileHandler`, and a
subset of formatter fields (`message`, `name`, `levelname`, `asctime`).
`logging.handlers.SysLogHandler` is also supported for Unix socket paths and
`[host, port]` network addresses, with standard facility names or numeric
facility codes and datagram/stream socket types. The supported handler options
are `address`, `facility`, and `socktype`; `ident` and `append_nul` overrides
are not implemented. The default syslog address is `/dev/log`; tests use an
isolated project-local Unix datagram socket and do not probe the host syslog
service (`internal/logging/logging.go`, `internal/logging/logging_test.go`).

Unsupported logging options—including custom/rotating handlers, filters,
unsupported formatter fields, and `disable_existing_loggers`—are rejected;
the application warns and falls back to Go defaults instead of silently
accepting them (`internal/app/app_test.go:TestUnsupportedLoggingConfigurationWarns`,
`internal/logging/logging_test.go:TestRejectUnsupportedConfigurations`).
Configured Ashtray log records use the manager; unrelated Go standard-library
logs are not redirected through it.

**Native SmokePing integration note:** the native schema documents
`General.syslogfacility` values such as `local0`–`local7`; these map directly
to the supported SysLogHandler `facility` values. `NativeSyslogConfig` builds
a native configuration with a fixed syslog priority (empty priority defaults
to `info`) and validates without opening a socket. `Open` connects to
`/dev/log` only at runtime. The compatibility SysLogHandler uses
per-record severity. SmokePing's Perl source calls `openlog` with the facility
and configured priority (`SmokePing/lib/Smokeping.pm`, syslog schema and
`initialize_syslog`). Tests override the native address with an isolated
Unix datagram socket; no test or validation opens `/dev/log`.

## Outputs and persistence

| Output | Status | Contract and evidence |
|---|---|---|
| `graphite` | Partial | Supports filename templates, field selection, prefix, Carbon plaintext emission, and Graphite raw-render retrieval. Go validates numeric values and transport errors more strictly. Go implementation/tests are `internal/graphite/output.go` and `internal/graphite/output_test.go` (`TestEmitCarbonProtocol`, `TestGetGraphiteSeries`). No live Graphite server was used. |
| `prometheus` | Partial | Supports the Ashtray latency, packet-count, and loss metrics and the default port `9099`. Go uses a private registry and validates each message before recording it; the predecessor registers metrics in the process-global registry. The metric exposition is tested, but process-global registry collision behavior is not equivalent (`internal/prometheus/output.go`, `internal/prometheus/output_test.go:TestEmitAndScrape`). |
| `zeromq` | Covered for JSON PUB interop | Exactly one of `bind` or `connect` is required; one JSON frame is published per message. Interoperability tests require optional external dependencies. Other socket types and message formats are not covered. |
| `whisper` | Covered for tested storage behavior | Supports filename templates, retention, aggregation method, xFilesFactor, updates, and fetches (`internal/whisper/output_test.go`, `internal/whisper/fetch_test.go`). |
| `rrd` | Partial | Supports creation/update using `filename`, `field`, `step`, `data_sources`, `archives`, and configurable `rrdtool` command. Real RRD interoperability tests require the corresponding tools (`internal/rrd/output_test.go`, `internal/rrd/smokeping_perl_test.go`). |

## Vodka and graphsrv

The predecessor's `vodka` output delegates application and data configuration to Vodka,
then derives graphsrv groups from probe declarations. The Go preview has a
built-in dashboard for this output, but does not embed the arbitrary Vodka
plugin runtime. Its parser explicitly warns that graphs, layouts, and
routes are supported only in part; custom Flask routes and server options are
not yet supported (`internal/app/config.go`, `internal/app/graph.go`,
`internal/app/layout.go`, `internal/app/targets.go`, and corresponding tests).

The external example `examples/distributed_dns/vodka/config.yml` was
characterized with graphsrv 2.1.1 and Vodka 3.2.0. Its registered web contract
includes `/targets`, `/graph_data`, `/graph`, `/overview_read_file`, `/`, and
`/view/<layout>/<source>`; this characterization is not evidence that every
route is implemented identically in Go. Captured payloads required a
process-local compatibility shim. Treat complete Vodka/graphsrv route and RPC
parity as **unverified**.

The `/graph` adapter accepts bounded named multitarget, smokestack and MTR
configurations, including the example's `config=multitarget`,
`type=multitarget`, `targets=all` fixture and comma-separated selections.
It embeds a refreshing HTMX graph rather than graphsrv's D3 graph: `id`
identifies the iframe. `fit=yes` makes the iframe fill its containing block and
the plot respond to its height; the containing block needs an explicit height.
The plot has a 100 px minimum and labels or MTR tables may scroll, so this is
not pixel-identical D3 fitting. Omitted `fit` and `fit=no` retain the 250 px
iframe. The fit choice survives HTMX refreshes. Graphsrv's
`size` selects the refresh interval in milliseconds, not a dimension. For a
named graph, Go supports a `sizes_x` list of 1–16 integer intervals from 1,000
to 3,600,000 ms; an absent or unlisted `size` selects the first entry, matching
Graphsrv. Without `sizes_x`, the interval is 3,000 ms. Configured index graphs
and custom/default layout panels use their graph's first interval independently,
while the surrounding page continues refreshing every three seconds. Native RRD
history and comparison overviews retain their separate history refresh. The
dashboard uses HTMX snapshots rather than Graphsrv's D3 polling. Unsupported
names, types and options are rejected.

For indexed list storage, `/targets` and `/graph_data` retain the most recent
configured number of messages per source, including empty messages. Repeated
indices in one message use the last row, matching Vodka's index handler. The
dashboard itself retains per-target history, which may therefore include older
samples than the RPC view. Optional tests compare RPC results with installed
Vodka/graphsrv dependencies.

### Bounded legacy web contract

The required example scope is the standalone DNS, custom-layout, MTR, geth,
distributed DNS, and shared-graph examples under `examples/`. The table
distinguishes captured behavior from complete framework compatibility.

| Contract | Bundled/installed behavior | Go status and remaining boundary |
| --- | --- | --- |
| Indexed list storage | `IndexHandler` indexes by the configured field, replacing duplicate keys; `StorageHandler` retains the last `limit` messages per data ID, including empty messages. | RPC retention and `host`/`path` indexing are supported; per-target dashboard retention intentionally differs. Other index fields and dict storage reject. `rpc_retention_oracle_test.go` compares the installed implementations. |
| `/targets` | Returns observed non-underscore targets in a configured `data_id.group`; missing source is an RPC error. | Supported GET/POST JSON subset, ordered by observation; malformed or unknown sources return explicit RPC errors. `rpc_test.go` covers fping, MTR, and log data. Exact legacy error text is not promised. |
| `/graph_data` | GET/POST returns target-grouped original rows with `id`, millisecond `time`, `targets`, and per-target `ts_` filtering. | Supported for indexed examples, bounded request bodies, finite timestamps and source-wide retention. Captured reference payloads required a process-local compatibility shim. |
| `/graph` | Renders graph-specific D3 JavaScript using configured graph, type, targets, fit, size, ID and plot options. | The all-target or comma-separated target `multitarget`, `smokestack` and `mtr` shapes have refreshing HTMX iframe adapters, including bounded container fitting. Configured multitarget, smokestack and MTR graphs can be requested by name when their options and source types are supported, including non-default graphs and the bundled geth graph; multitarget fields and formatting are retained. Unsupported names, types and options return explicit errors. Selection is bounded to 128 distinct, nonempty targets; multitarget scales reflect only selected targets and unknown targets show no data. MTR and smokestack display one matching target (lexically first when several match). Smokestack retains at most 150 samples, plots reply frequencies and the baseline loss palette, and treats missing latency as a gap; invalid reply ranges return an error. MTR uses the Go route visualization rather than D3. Focused HTTP and optional browser fixtures cover the adapters. |
| `/overview_read_file` | Returns an empty response. | GET/HEAD/OPTIONS supported, other methods rejected; `legacy_graph_test.go`. |
| `/`, `/view/<layout>/<source>` | Renders configured index and named layouts; source and graph settings determine components. | HTMX index and bounded named/custom layouts support the examples' fitted all-target graphs, widths, heights, titles and safe graph options. Arbitrary template overrides, components and static JS/CSS routes are not implemented. `layout_test.go` and `layout_browser_test.go` exercise the retained shapes. |
| Distributed shared data | Multiple ZeroMQ receivers can select one `data_id` and contribute to one graph source. | Supported for bounded supported data types and endpoints; receiver interval/async options are ignored with warnings. Arbitrary Vodka plugin classes, transport/server options and custom Flask routes require explicit Go rewrites, not implicit execution. |

These are finite compatibility targets, not a promise of arbitrary Vodka,
Flask or graphsrv extensions. Shimmed captures describe intended payloads
rather than a working unmodified reference renderer.
