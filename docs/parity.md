# Go parity and acceptance ledger

This is the feature-level release contract, not a claim of literal legacy or
SmokePing compatibility. Predecessors and original packaging are behavioral
influences, not retained runtime dependencies.

**Covered** identifies source-specific regression or interoperability evidence.
**Partial** identifies implemented behavior with a narrower contract.
**Unverified** identifies characterization still required, not an absent feature.
**Different** identifies an intentional migration boundary. Deferred and excluded
features are not advertised as supported.

## P0: reproducible evidence

| Feature | Status | Owner and evidence |
| --- | --- | --- |
| Feature and directive contracts | Covered by this ledger and domain matrices | `parity-contracts`; [Ashtray matrix](ashtray-compatibility.md), [native matrix](smokeping-compatibility.md), [presentation matrix](native-presentation-compatibility.md). |
| Core CLI/config/probe/output behavior | Covered by compatibility characterizations | `baseline-oracles`; historical source evidence is retained outside this repository. |
| Perl grammar, patterns, matchers, probes, protocol, raw logs, and native dynamic runtime | Optional oracle runner | `baseline-oracles`; `tests/native-oracles.sh` requires external SmokePing fixtures and native dependencies. Requested checks fail on missing or skipped fixtures. |
| External Vodka/graphsrv | Partial characterization | `external-web-oracles`; historical RPC payload characterization used a process-local compatibility shim, not a production dependency. |

## P1: Ashtray

Each public option family is indexed in the Ashtray matrix. A passing baseline
suite alone does not close an untested route, option, or lifecycle contract.

| Feature | Status | Owner and regression evidence |
| --- | --- | --- |
| Start/stop/restart; home/environment/default discovery; foreground, debug, quiet, verbose, version | Partial; version text and added Go flags differ | `ashtray-cli-config`; `cmd/ashtray/main_test.go`. |
| YAML/JSON discovery; defaults; aliases; named plugins; nested merge; legacy groups; output routing | Partial, with explicit diagnostics | `ashtray-cli-config`; `internal/app/app_test.go`, `probe_output_config_test.go`. Probe-declared outputs do not inherit an alias's outputs; intentionally output-less probes still run. |
| Levels, hierarchy, propagation, stream/file/syslog handlers, common formatters | Partial dictConfig subset | `ashtray-logging`; `internal/logging/logging_test.go`. Unsupported filters, custom/rotating handlers and options fail parsing and produce fallback warnings. |
| Message precision, lifecycle, fan-out, cancellation, signals and output failures | Covered for retained runtime | `plugin-lifecycle-parity`; `internal/engine`, `internal/app`, `cmd/ashtray` tests. Unsupported message consumers error explicitly. |
| Dynamic Go probe/output extensions | Different ABI; covered Linux load/failure examples | `plugin-lifecycle-parity`; `internal/extensions`, `cmd/ashtray/plugin_test.go`. Rewrite legacy plugins; rebuild host and plugins with identical toolchain/shared dependencies/build settings. |
| fping/fping_mtr defaults, hosts/groups, rows, loss, hop discovery, deadlines and cancellation | Partial with fixture and real-tool evidence | `probe-parity-verification`; `internal/fping/*_test.go`. Opt-in process deadlines skip failed cycles instead of fabricating samples. |
| Command YAML mappings, host substitution, message timestamps and consumers | Partial; retained typed-message contract | `command-results-parity`; `internal/command/*_test.go`, `internal/app/app_test.go`. Dashboard latency rows must be fping-shaped; arbitrary result objects are not silently accepted. |
| File backlog/rotation/truncation, fields/types, filters, time parsing and aggregates | Partial; bounded expressions and RE2 | `logparse-parity`; `internal/logparse/*_test.go`. Arithmetic/boolean/time workarounds replace unrestricted eval. |
| Carbon plaintext and Graphite raw-render queries | Partial protocol subset | `output-config-parity`; `internal/graphite/output_test.go`. Local protocol fixtures, not an untested live-server claim. |
| Prometheus field names, values and exposition | Partial; private Go registry | `output-config-parity`; `internal/prometheus/output_test.go`. Legacy process-global registry collision behavior is intentionally not reproduced. |
| ZeroMQ JSON PUB bind/connect, precision and mixed runtimes | Covered retained one-frame contract | `output-config-parity`, `zeromq-distributed-parity`; `internal/zeromq/output_test.go`. PUB delivery is not durable or exactly once. |
| Whisper retention, aggregation, timestamps, missing values, fetch and cross-write/read | Covered tested schemas | `persistence-parity`; `internal/whisper/output_test.go`, `fetch_test.go`. |
| Single-field Ashtray RRD schemas, templates, updates and fetch | Partial, with real-tool/cross-runtime evidence | `persistence-parity`; `internal/rrd/output_test.go`. Incompatible schemas/future timestamps error; single writer required. |
| Standalone/custom-layout/distributed dashboard, stores/indexes, RPC and HTTP | Retained HTMX subset; remaining legacy differences accepted | `legacy-web-contracts`; `internal/web`, `internal/app` browser/API tests and external web characterization. The `/graph` adapter supports bounded container fitting rather than D3 sizing. Arbitrary legacy framework plugins/routes are not Go runtime features. |

## P1: SmokePing

The native matrix indexes General, Database, Presentation, Probes, Targets,
Alerts and Slaves settings and per-probe boundaries. All unknown directives
must fail explicitly; a warning-only CGI setting is not implemented CGI.

| Feature | Status | Owner and regression evidence |
| --- | --- | --- |
| Includes/defines/continuations/comments, hierarchy, inheritance, filters and identity | Partial bounded native syntax | `native-config-matrix`; `config_input_test.go`, `config_grammar_test.go`, `filter_perl_test.go`, `config_test.go` in `internal/smokeping`. |
| General/database/target expansion and bundled example diagnostics | Complete example parsing; typed schema subsets | `native-config-expansion`; native matrix and `TestBundledNativeExample`. The bundled example parses after path substitution, including its bounded alternate hierarchy declarations and references. |
| Startup phase, intervals, late cycles and restart timestamps | Partial; explicit compatibility choices | `native-scheduler-parity`; `internal/probe/timed_test.go`, `internal/app/smokeping_schedule_test.go`, `smokeping_serial*_test.go`. Default concurrent Go polling starts immediately; explicit offsets align cycles. `concurrentprobes=no` uses a shared phase and sequential target measurements, ignoring probe-specific step/offset with warnings like Perl. |
| Supported FPing, DNS, SSH, EchoPing, Curl, NFS, IRTT, Qstat, SIP, SMTP, TCP and traceroute families | Partial typed subsets, not full catalogue | `native-probe-options`; per-family native matrix and fake/Perl/real-tool tests. Excluded options are named, not accepted as no-ops. |
| Bounded loss/RTT patterns and bundled matchers, history, priorities and transitions | Partial safe detector contract | `native-alert-patterns`; `pattern_perl_test.go`, `matcher_perl_test.go`, ratio/median/ExpLoss fixtures. No arbitrary Perl matchers. |
| Command and email raise/clear notifications, sendmail and SMTP | Partial safe transports | `native-alert-notifications`; `alert_test.go`, `sendmail_test.go`, SMTP/TLS/auth tests. SMTP PLAIN requires verified STARTTLS; other auth/transports are unsupported. |
| Local detector restart and remote persisted state/queue/checkpoints | Different durability by mode | Ordinary local state resets to `S`; remote alerts and explicitly configured local maintenance suppression use durable, at-least-once queues. See [maintenance windows](maintenance.md) for baseline and migration requirements. |
| HTTPS webhook alert delivery | Opt-in native configuration | `General.alert_webhook_file` supplies protected HTTPS destinations for JSON POST notifications with verified TLS, no redirects and bounded timeouts. Remote delivery is durable; ordinary local delivery is synchronous, except for explicitly configured local maintenance suppression. Changing endpoints requires explicit state migration for durable queues. |
| Local incident diagnostics | Opt-in, bounded and best effort | [Local incident traces](incident-trace.md) describes authorized history, eligible local targets, capture limits and restart behavior. This is diagnostic evidence, not fault attribution or durable alert delivery. |
| Maintenance windows | Limited local pause and local/receiver notification suppression | [Maintenance windows](maintenance.md) describes supported target, detector, transport and restart restrictions. Sender-side pause and other alert combinations remain unsupported. |
| Authenticated dynamic FPing registration, snapshots, uptime and restart | Partial supported combinations | `native-dynamic-parity`; `dynamic_perl_test.go`, `internal/app/smokeping_dynamic*_test.go`. Real loopback fping/RRD fixture is required by native acceptance. SNMP and unsupported alert/sender/rawlog combinations reject. |
| Numeric date rotation, local/per-sender logs, remote-only targets and raw seconds/unknowns | Covered retained format and modes | `native-rawlog-parity`; rawlog/receiver tests, Perl strftime oracle. Sender-only polling does not write local logs. |
| SmokeInfo non-CGI statistics utility | Partial bounded CLI | `native-smokeinfo`; `cmd/smokeinfo/main_test.go`, real Perl/RRDtool comparisons. RE2 and bounded numeric formats replace arbitrary Perl regex/formatting; archive failures return nonzero. |
| Durable rawlog/checkpoint order, interrupted tails, permissions, storage errors and restore | Covered bounded recovery contract | `native-rawlog-parity`; `rawlog_operational_test.go`, `master_durable_test.go`, receiver restart tests. At least once; no concurrent writers or repair of newline-ended corruption. |
| Multi-DS RRD ranks/loss/upper median/seconds/uptime, archives and cross-runtime files | Partial with real Perl/RRDtool evidence | `native-rrd-migration`; `internal/rrd/smokeping*_test.go`. Changes to step/ping schema require offline migration, not in-place guessing. |
| Protocol 2 HMAC, ACLs, batches, acknowledgements, per-sender paths, spool/journal retry | Covered retained data protocol | `native-distributed-protocol`; `slave_perl_test.go`, `master_perl_test.go`, slave batch and durable master tests. Go submits one record per request; old protocol versions reject. |
| Authenticated Go assignment refresh, binary and probe-schedule overrides, and sender-local controls | Accepted bounded Go configuration contract | `native-distributed-config`; assignments/bootstrap/live refresh tests. Offset and step overrides apply per sender without changing receiver archives; binaries, Curl/EchoPing URL/plugin and RemoteFPing shell data stay local. Full Perl configuration distribution is not claimed. |
| Perl configuration bootstrap, refresh, serialization and trust boundaries | Accepted bounded contract | `config_wire_perl_test.go`, `perl_export_test.go` and the [wire contract](smokeping-compatibility.md#bundled-perl-configuration-wire-contract). Go senders use a data-only typed adapter; Go receivers reject bootstrap by default but can opt selected Perl senders into homogeneous FPing or FPing6 export over TLS, including a trusted sender source address and TOS. Full Perl distribution remains unsupported. |
| Target menus/titles/escaped remarks, hiding/search and overview/detail options | Partial HTMX presentation | `native-presentation-parity`; native/presentation matrix and browser tests. RE2 and escaped text deliberately replace arbitrary Perl regex/HTML. |
| Four chart sorters, persisted rankings and local/assigned-sender multihost targets | Covered retained non-CGI presentation | `native-presentation-parity`; chart/multihost web tests and `TestSmokePingArchivedPresentationWithoutReceiver`. Restore validated raw RRD samples into a separate chart-only cache; no fake live/receiver samples. Comparison targets create no probes/RRDs. |
| Smoke distributions, loss, median, axes/grids, archive windows and comparison | Covered retained graph semantics with bounded sampling | `graph-semantic-parity`; `internal/web` history/comparison/browser tests. Inspect at most 2,048 intervals; no pixel-identical CGI requirement. |
| Fetched-interval median/loss aggregates, median population deviation and ratio | Covered explicitly labeled AVERAGE interval statistics | `native-history-statistics`; `smoke_history_statistics_test.go`, native browser and archive-only app fixtures. Separate known counts; final unknowns remain unknown. MIN/MAX archive extrema remain a separate gap. |
| Overview reply deviation and graph-width consolidation | Bounded supported subset | `smoke_overview_archive_test.go` compares Perl/RRD graph statistics across widths and aligned and unaligned windows, and verifies the default end against a stale RRD; additional archive/resolution cases remain open. |

## P2: artifacts and promotion gates

| Feature | Status | Owner and evidence |
| --- | --- | --- |
| Linux binaries and matched plugins; versions/checksums/provenance | Draft release automation | `release-ci-parity`; Go release workflow, CI scripts and [release guide](go-preview-release.md). Exact ABI/toolchain compatibility is mandatory. Images are not published. |
| Ubuntu runtime, package updates, non-root volumes, PID 1, Docker/systemd, TLS/auth, readiness/shutdown and bounded resources | Covered retained deployment checks | `operational-hardening`; `Dockerfile`, `packaging/systemd/ashtray.service`, CI native lifecycle/volume checks, app transport/process tests and operational acceptance. Capacity beyond measured fixtures is not advertised. |
| Core/native/real-tool/browser/race/advisory/container acceptance | Separate checks, not inferred from unit tests | `end-to-end-parity`; `Ctl/ci/acceptance.sh`. Requested oracle checks fail when required fixtures are missing or skipped. |
| Consistent stopped-writer backup/restore, configuration/plugin/data migration and rollback | Real persisted-data rehearsal; production remains gated | `migration-cutover`; state-transfer helper, `TestSmokePingStoppedStateMigration`, `TestMaintenanceStateTransfer`, migration guide. Actual RRD/Whisper/rawlog/alert/journal restore/replay, maintenance checkpoint reopening, sender spool preservation and schema rejection are exercised. Preserve baselines and deployments until full retained-contract acceptance and rollback pass. |

## Explicit differences, deferrals and exclusions

- HTMX replaces Vodka/graphsrv framework rendering and SmokePing CGI; CGI is
  permanently excluded. Separate Go PID/dashboard defaults are intentional.
- Arithmetic-only eval and RE2 do not support arbitrary legacy expressions,
  lookbehind or backreferences.
- Go plugins are rewritten, versioned Go shared objects, not legacy modules.
- Typed probe/parser bounds, sender-local executable/URL/plugin controls,
  single-writer persistence, and at-least-once delivery are operational contracts.
- Additional SmokePing probes remain deferred: CiscoRTTMonDNS,
  CiscoRTTMonEchoICMP, CiscoRTTMonTcpConnect, DismanPing, FPingContinuous,
  FTPtransfer, IOSPing, LDAP, OpenSSHEOSPing, OpenSSHJunOSPing, Radius,
  TacacsPlus, TelnetIOSPing and TelnetJunOSPing.
- Full Perl configuration distribution is outside the accepted bounded contract.
  Arbitrary legacy Flask routes/options and uncharacterized external web
  behavior are outside the accepted Ashtray compatibility scope, not
  implemented features or claims of literal parity.

## Executed acceptance

`Ctl/ci/acceptance.sh --all` requires external SmokePing fixtures, native
libraries, optional probe executables and the EchoPing module. These are not
included in this checkout. CI runs the available Go and container checks and
adds the native oracle suite when its fixtures are available. See the
[release guide](go-preview-release.md) for the current gate and limitations.
