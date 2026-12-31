# Native SmokePing compatibility

The Go runtime implements typed subsets of SmokePing behavior;
it does not execute Perl or replace the complete probe catalogue or CGI.
References to `SmokePing/` fixtures describe optional external test inputs
that are not included in this checkout.
[The capability ledger](parity.md) identifies each owning work package.
[Presentation](native-presentation-compatibility.md) and
[migration](migration.md) describe the HTTP and persisted-data boundaries.
An accepted configuration is not evidence that every Perl option is implemented.

## Native directive index

Unknown sections, directives, duplicate assignments and invalid values fail with
file/line diagnostics. Warning-only settings below are deliberately not used.
`--smokeping-config FILE --check` validates without executing probes, opening
syslog sockets, listening, or creating data files; executable availability is a
runtime check.

| Section / directive | Retained behavior and boundary |
| --- | --- |
| `@include PATH` | Relative to the including file; unquoted paths, at most 32 nested includes, cycle detection including symlinks. |
| `@define @NAME@ VALUE` | Literal substitution for subsequent lines; nested definition values reject. No Perl evaluation. |
| Comments, continuations, `+` hierarchy | Native comments and backslash continuations; safe names, no skipped hierarchy levels. Expanded input is bounded to 4 MiB; at most 1,000 target sections. |
| `General.datadir` | Required absolute directory for local/per-sender RRDs and raw logs. |
| `General.dyndir` | Dynamic registration snapshots; defaults to datadir. Unsupported dynamic combinations reject. |
| `General.offset` | `random` or an integer percentage, modulo 100; shared by targets using the same probe. |
| `General.concurrentprobes` | `yes`/default runs targets independently; `no` runs native measurements sequentially on one shared General step/phase. See scheduling below. |
| `General.syslogfacility`, `syslogpriority` | Validated native facility and fixed priority; default priority `info`. Priority without a facility warns unused. Runtime uses `/dev/log`; missing socket errors follow logging startup diagnostics. |
| `General.sendmail`, `mailhost`, `mailuser`, `mailpass` | Safe sendmail/SMTP notifications and ordered mail-host failover. SMTP PLAIN requires verified STARTTLS; other authentication methods reject. Credentials are not sent in assignments. |
| `General.alert_webhook_file` | Go-specific optional owner-only file with up to eight HTTPS webhook URLs, one per line. Relative paths resolve against the main configuration. URLs and credentials are not distributed to senders. |
| `General.sender_stale_after`, `sender_silence_alert` | Optional per-assignment freshness threshold in whole seconds (at least the effective sender interval, at most 30 days) and opt-in durable transition notifications using global alert recipients/webhooks. They do not change probe schedules or interpret silence as target recovery. |
| `General.dualstack_file` | Go-specific opt-in protected relative JSON file defining explicit FPing/FPing6 pairs and local or assigned sender identities. See [dual-stack loader](dual-stack-loader.md) for path restrictions and archive requirements. |
| `General.piddir` | Warning: Go uses its separate runtime-home `ashtray-go.pid`. |
| `General.owner`, `contact`, `imgcache`, `imgurl`, `cgiurl`, `pagedir` | Warning-only legacy dashboard settings. |
| `General.smokemail`, `tmail`, `display_name` | Warning-only legacy runtime/template settings. No Perl mail-template interpretation. |
| `General.changeprocessnames`, `changecgiprogramname`, `linkstyle` | Validated legacy values, unused with warnings. |
| `Database.step`, `pings` | Required positive step and 1-1,000 pings; probe-level counts have their own bounds. |
| Database archive rows | `AVERAGE`, `MIN`, `MAX`, `LAST` with numeric xff/steps/rows; existing schema checked before writes. Native history requires an AVERAGE archive. |
| `Presentation.literalsearch`, `charset`, `htmltitle`, `graphborders`, `template`, graph colors | Literal/RE2 search and UTF-8; HTML headings replace image titles. Borderless styling applies to native charts; Solarized views replace configured graph colors. The legacy template setting warns unused. |
| `Presentation + overview` | Bounded `width`, `height`, `range`, `max_rtt`, `median_color`, and a numeric subset of `strftime`. |
| `Presentation + detail` | Bounded `width`, `height`, quoted label/range rows, `unison_tolerance > 1`, `max_rtt`, `nodata_color`, `loss_background`, custom loss and uptime colors, and a numeric subset of `strftime`; see the presentation compatibility matrix for limits. |
| `Presentation + charts` | `menu`, `title`; chart subsections accept `menu`, `title`, `sorter`, `format`. Four bundled numeric sorters, at most 64 charts and 1,000 entries each; `entries=>0` means three. |
| `Presentation + hierarchies` | Named alternate trees with required titles; at most 64 hierarchies and 4,096 total virtual/link nodes. |
| Custom palettes and remaining colors/caption directives | Rejected, not silently rendered with different settings. Supported controls, including detail logarithmic scale, and differences are in the presentation matrix. |
| `Targets.probe`, `host` | Inherited supported probe; safe measured host or authenticated `DYNAMIC/hash` subset. Root host rejects. |
| `Targets.menu`, `title`, `remark`, `hide` | Primary target tree; inherited hiding. Remarks escaped as text. Hiding is not authorization. |
| `Targets.host = /path /path~sender` | Presentation-only median comparison; 1-32 unique references to measured targets and assigned senders. Unknown/nested references and measurement overrides reject. Creates no probe or RRD. |
| `Targets.slaves`, `nomasterpoll` | Inherited assigned senders and local-poll suppression. Archive history remains accessible without a receiver listener or local runner. |
| `Targets.alerts`, `alertee` | Inherited detector names and safe recipient override. |
| `Targets.certificate_watch`, `certificate_port`, `certificate_timeout`, `certificate_warn_days`, `certificate_interval` | Explicit opt-in verified TLS check using the configured target host as SNI/hostname and system roots; port defaults to 443, timeout to 5s (0.001-30s), warning threshold to 30 days (1-3650), and interval to 3600s (60-86400). Only plain DNS names and IP addresses are accepted; URLs, userinfo, control characters and embedded ports reject. No HTTP request is sent. |
| `Targets.rawlog` | Non-inherited numeric date format; local and receiver per-sender logs. Sender-only polling writes no local raw logs. |
| `Targets.pings`, `port` | Typed inherited overrides where supported by the selected family. FPing, FPing6, RemoteFPing and NFSping reject target-specific counts. |
| Family-specific target keys | Typed DNS, SSH, EchoPing, Curl, IRTT, SIP, proxy and traceroute settings; applying a key to an incompatible probe rejects. See the family index below and README option details. |
| `Targets.parents` / alternate hierarchies | Presentation-only `name:/path` links, with virtual branches, selection and search. Unknown names, ambiguous target collisions and excessive references reject. Links retain physical target and sender identity and create no probes or RRDs. |
| `Alerts.to`, `from`, `edgetrigger` | Retained notification defaults; safe command/email recipients. Webhook-only configurations may omit `to` and `from`; email recipients still require `from`. |
| Alert `type`, `pattern`, `comment`, `to`, `edgetrigger`, `priority` | Bounded loss/RTT patterns and bundled matchers, inheritance and raise/clear transitions; no arbitrary Perl matcher modules. |
| `Slaves.secrets` | Native secret-file path; runtime authentication checks file protection. An archive-only dashboard does not start an authenticated receiver. |
| Slave `display_name`, `location`, `color` | Presentation metadata; color is six hexadecimal digits. At most 64 named senders. |
| Slave `++ override Probes.NAME.binary`, `Probes.NAME.offset`, `Probes.NAME.step` | Validated absolute executable path remains sender-local; bounded offset (`random` or integer percentage) and step (`1..1073741823` seconds) apply to the named sender and are included in its authenticated Go assignment. Other override keys reject. |

The parser and family validators are authoritative:
`internal/smokeping/config.go`, `config_input.go`, `presentation.go`, and each
family's implementation. The index groups keys; it is not an assertion that
every combination or arbitrary Perl configuration works.

## Full bundled example

`SmokePing/etc/config.dist.in` now parses in its entirety after substituting
installation placeholders `@prefix@` and `@SENDMAIL@`. The parser retains
the James measurement, four chart sorters, two senders and the local/boomer
comparison, with explicit warnings for unused CGI/template/PID settings.
The commented alternate hierarchy declarations and `parents` syntax are supported within the bounds above.

`TestBundledNativeExample` checks the complete file, references, filtering,
sender-only selection and invalid settings. Comparison selection retains
measurement dependencies; sender filtering excludes presentation-only nodes.
Parsing does not establish live DNS reachability, SMTP credentials, executable
availability or readable existing data.

## Supported family index

All families integrate with native scheduling, typed output messages, RRD and
history. `step`, `pings`, `offset` apply where configured; serial mode ignores
probe-specific step/offset with an explicit warning. External tools must be
installed separately unless provided by the preview image.

| Family | Important retained settings / boundaries | Evidence |
| --- | --- | --- |
| FPing, FPing6 | Binary, intervals, timeout, process_timeout, packet size, protocol, source/interface/TOS/fwmark, blazemode/stdout; one process per target, not Perl's grouped invocation. Target counts reject. | `config_test.go`, `internal/fping/*_test.go`, dynamic and real-runtime tests. |
| RemoteFPing | Restricted local SSH binary and remote host/user/port/binary; intervals/counts/packet/protocol/deadline. Noninteractive auth and host-key checks remain local. | Remote probe, sender-local/bootstrap and real authenticated SSH/RRD fixtures. |
| NFSping | Binary, intervals, timeout, blazemode and TCP; target-specific counts reject. | NFS fixtures and real local RPC/RRD checks. |
| DNS | The default remains the local `dig` invocation. Opt-in `transport = dot` uses a sender-local `server`, optional `port` (default 853), and optional sender-local `tls_server_name`; `transport = doh` requires a sender-local absolute `https://` `endpoint` URL. Both use verified TLS/system roots, RFC 8484 `application/dns-message` wire packets, bounded/cancelable I/O and validated DNS responses. `recordtype` supports A, AAAA, CNAME, MX, NS, PTR, SOA, SRV and TXT; `require_noerror` and `require_answers` remain optional. Encrypted DNS endpoint, TLS name and query settings are loaded from sender-local targets, never sent in receiver assignments, and encrypted DNS is rejected for Perl sender assignments. | Local DoT/DoH wire fixtures, endpoint/config validation and sender-local bootstrap tests. |
| AnotherDNS | Native single-attempt DNS transport and typed authoritative/record/status options. No external binary. | `AnotherDNSAgainstPerl` and local UDP fixtures. |
| SSH, AnotherSSH | ssh-keyscan or native greeting timings; typed address/key/greeting options. SSH can perform a bounded sender-local `init_host` startup check; neither probe authenticates a server. | Perl/local-banner and real keyscan fixtures. |
| EchoPing and variants | Typed intervals/network/request options; HTTP/HTTPS/ICP/SMTP, generic plugin, DNS/LDAP/Whois variants. No free-form extraopts/pluginargs. EchoPing 6.0.2 accepts self-signed HTTPS certificates; tool behavior is not server authentication. | Perl oracle, fake executables and real HTTP/HTTPS/plugin checks. |
| Curl, AnotherCurl | Typed URL format, timeouts, interface/agent, response/TLS/redirect/timing controls; bounded output and process deadlines. Local URL credentials remain sensitive even when destination host is assigned. | Perl oracle, HTTP failure/multi-transfer and live-refresh tests. |
| WebProxyFilter | Typed deny regex, rotating hosts, user agent, response bound and spacing. Go RE2 replaces Perl regex. | Local HTTP/RRD fixtures. |
| Qstat | Binary, game, port, timeout, source address/port. mininterval warns ignored like the bundled probe. | Perl/fake/real local UDP fixtures. |
| IRTT | Six latency/IPDV metrics and typed DSCP/packet/local-address/fill options. | IRTT metrics/Perl oracle and real local client/server. |
| SipSak | SIP OPTIONS, typed user/port/keep-second/timeout. IPv6/free-form extra parameters reject. | Perl and real local SIP fixtures. |
| SendEmail | From/to/subject/body size and inherited SMTP port; each attempt really sends mail. No TLS/auth/MX lookup. | Local SMTP/cancellation/RRD fixtures. |
| TCPPing | Typed timeout and port, startup calibration and subprocess failure handling. | Perl/fake/local TCP fixtures. |
| TraceroutePing | Numeric IPv4, typed destination/TTL/wait options. DNS names and IPv6 reject. | Real local traceroute/RRD and parser fixtures. |

Additional catalogue modules remain deferred, not automatically required by
the presence of their Perl source. Full command-line option details and
deployment requirements are in README's native probe sections.

Encrypted DNS is opt-in per target and needs no `dig` binary:

```text
*** Probes ***
+ DNS
step = 60

*** Targets ***
probe = DNS
+ resolver
host = resolver.example
lookup = example.org
transport = dot
server = 192.0.2.53
tls_server_name = dns.example
```

For DoH, use `transport = doh` and a sender-local
`endpoint = https://resolver.example/dns-query` instead of `server` and
`tls_server_name`. `port` is a DoT-only target setting; its default is 853.
TLS certificate and hostname verification cannot be disabled.

## SmokeInfo reporting

Build the separate reporting utility with
`go build -o smokeinfo ./cmd/smokeinfo`, then run
`./smokeinfo /path/to/smokeping.conf --start end-24h --end now`.
It reads the supported Go SmokePing configuration and existing local and
per-sender RRDs without starting probes or modifying production packaging.
Filtering supports literal `plain` and `recursive` modes and Go RE2 `regexp`
(not Perl lookbehind or backreferences). The format must be one floating-point
conversion with width at most 128 and precision at most 15; `--rrdtool` selects
the local RRDtool executable. Run `--help` for the supported options.

The report uses RRDtool graph's AVERAGE, MIN and MAX selection and its LAST
semantics, including RRDtool's own fallback when an archive is absent.
Unknown values are `NaN`. For a failed RRD read the row contains `?`, the
error is reported on stderr and the command exits nonzero; Perl only warns.
Like Perl, `--no-head` leaves an initial blank line. The Perl differential test
also checks measured-parent ordering, sender-only targets and missing RRDs.

## Scheduling and lifecycle

| Mode | Startup and repeated execution |
| --- | --- |
| Go default / `concurrentprobes=yes` | Immediate startup without an offset; each target runs independently. This differs from Perl's random default and grouped per-probe work. |
| Explicit General/probe offset | Aligned recurring phase, with late-cycle immediate retry. Probe offset overrides General in concurrent mode. |
| `concurrentprobes=no` | One General step and phase; defaults to random phase, then runs target measurements sequentially. Probe-specific step/offset warn ignored like the bundled Perl single-process branch. |
| Restart | Existing local RRD/spool timestamps prevent duplicate seconds; future timestamps and non-increasing updates error. Single writer remains mandatory. |
| Cancellation/failure | Cancellation stops remaining work. An explicit skipped cycle skips only that target; other measurement/output errors surface and stop the runtime. |

The Go CLI retains its own start/stop/restart/check lifecycle, PID locking and
dashboard defaults. Runtime home is explicit `--home`, then `ASHTRAY_HOME`, then
configuration directory; dashboard defaults to loopback port 7021. Do not run
Perl and Go writers concurrently against the same data. Native local alert
history resets to `S` at startup, matching Perl `check_alerts`; remote detector
state and notifications are journaled durably with at-least-once delivery.

### Native standalone reload

On Go `start`/`restart` with `--smokeping-config`, send `SIGHUP` to the
foreground process or daemon PID to reload an eligible standalone native
configuration. The existing `--filter`, dashboard listener, TLS and auth
options remain in force. Adding/removing targets, presentation settings and
supported probe options can be reloaded. Existing targets must retain their
host and RRD filename, step, ping count and archive configuration; migrating
those requires a planned restart and appropriate RRD migration.

The candidate and its includes are parsed into an in-memory configuration,
then probe executables, dashboard auth and RRD configuration/existing RRD
metadata are checked before stopping the old runtime. Write configuration and
include files atomically and consistently: separate files are not read as a
single filesystem transaction. A rejected candidate leaves the old runtime
running. Translation warnings are logged as at startup; unsupported options
that the parser only warns about are not made supported by reload. During a
handover the supervisor retains the TCP listening socket,
stops and waits for the old generation, and only then starts the new one.
An unchanged translated configuration is a no-op; it does not refresh auth
files or restart probes.
There is **dashboard and probing downtime**; connections may wait in the
socket backlog or fail. Process-local dashboard history and readiness state are
reset; existing RRD history remains on disk.

If replacement startup fails, or the reloaded generation subsequently exits
with an error, the supervisor restarts the previous in-memory configuration
without rereading the edited configuration files. It retries failed rollback
every second and logs failures until recovery or shutdown. Only the immediately
previous configuration is retained. The parsed configuration is a snapshot,
not a snapshot of executable files, auth files or RRD contents: missing or
changed external dependencies can prevent recovery until repaired. Samples
already written, new RRDs created, and probe network activity before failure
are not undone. RRD writes remain single-owner within this process; never run
another writer concurrently. If HTTP shutdown times out, outstanding handlers
may still own resources: automatic replacement/rollback stops and the process
reports an error rather than risking concurrent owners.

The feature is deliberately limited to configurations without distributed
senders/receivers or slave assignments, alerts/webhooks, certificate watches,
SendEmail probes, raw logs, dynamic targets, maintenance, incident/timing
diagnostics, custom plugins or extra outputs/listeners. An ineligible running
configuration logs a warning on `SIGHUP`; an ineligible candidate is rejected.
Those modes, and CLI/security/listener changes, require a manual restart.
Automatic sender refresh is independent. Signals can coalesce; configuration
loading is synchronous and unresponsive filesystems can delay shutdown.
Quiet logging can suppress reload and recovery messages.

Certificate checks run immediately at startup and then at the configured
interval, with at most eight simultaneous handshakes. They are disabled unless
`certificate_watch = yes` is inherited by a target; setting any other
certificate option alone is an error. Each enabled target requires existing
`alerts` configuration. A warning or TLS/connectivity error raises the
independent `certificate` alert; only a subsequent verified healthy certificate
clears it. Unchanged states are deduplicated. Certificate state and queued
notifications use a separate hashed durable state file per local sender/target,
so they do not alter normal loss/RTT detector history. Restart resumes the
state and pending deliveries; delivery is at least once, so a crash after a
notification is sent but before its queue acknowledgement can repeat it.
Certificate webhook events identify the status in `comment` and do not contain
fabricated loss/RTT samples. In sender mode, the check uses that sender's local
target host; endpoint data and notification credentials are not copied from the
receiver configuration. The vantage point is explicit: every runtime checks
only watches in its own local configuration. A receiver does not suppress a
configured watch just because a sender is assigned; if both local configs opt
in, both run checks from their respective hosts. Use `certificate_watch = no`
in a runtime's local target inheritance to disable that vantage point. Target
filters and sender selection also filter the watch list.

## Distributed contracts

### Legacy transport security

Upgrades using dynamic targets or plaintext protocol-2 require operator action.
Configuration checks and startup reject `DYNAMIC/<MD5-base64-secret-hash>`
targets unless `--allow-legacy-dynamic-registration` is supplied. The flag
enables the original GET query-secret registration, which is outside dashboard
Basic Auth. Query secrets can appear in URLs and access logs. Use protected
transport, restrict access to trusted clients, avoid logging query strings,
and generate high-entropy secrets. MD5 does not harden passwords; the server
stores only a digest and cannot assess secret strength. The observed address
is the direct peer, not `X-Forwarded-For`: a TLS-terminating proxy will be
registered as the target unless the connection preserves the client address.

Go protocol-2 senders require HTTPS with a verified certificate by default.
Go receivers require `--receiver-tls-cert` and `--receiver-tls-key`; TLS must
reach the receiver itself. A TLS-terminating proxy must re-encrypt its backend
connection or use TLS passthrough: `X-Forwarded-Proto` is not trusted.
On an explicitly protected legacy network, `--allow-protocol2-http-sender`
permits plaintext sender URLs and `--allow-protocol2-http-receiver` permits
plaintext receiver traffic independently. These opt-ins do not relax TLS
requirements for Perl configuration export, Go assignments, or protocol 3
and its maintenance control. Protocol 2 is authenticated but has no nonce-based
replay protection; TLS and these opt-ins do not change that property. Perl
clients also need an appropriate HTTPS endpoint or the receiver opt-in.

Supply the relevant flags on each start or restart; distributed and dynamic
changes require a restart. `--check` validates dynamic opt-in and configuration,
but does not start the receiver or validate its TLS credentials. Review service
unit and proxy configuration before upgrading; do not expose a plaintext backend
to untrusted networks.

| Direction / feature | Retained contract |
| --- | --- |
| Go sender -> Perl master | Protocol-2 HMAC data, validated native records, durable retry spool; one record per request. |
| Perl sender -> Go receiver | Retained authenticated protocol-2 data and batches, per-sender RRDs, durable checkpoint/replay. Configuration export is separately opt-in and limited to the FPing/FPing6 subset described below. |
| Go sender -> Go receiver | Data protocol plus authenticated Go assignment/refresh API. |
| Old protocols / malformed records | Explicit rejection; no downgrade or fabricated acknowledgements. |
| Go assignment settings | Supported non-dynamic probe families; executable choices remain local. RemoteFPing remote-shell settings remain local. |
| Sender probe schedule overrides | Manual senders use their local named offset and step overrides; Go receiver assignments carry the receiver's named overrides. Automatic bootstrap uses the authenticated assignment. Serial mode ignores probe offsets and steps and reports configured overrides as unused. Receiver archives retain the receiver's configured step and heartbeat; slower sender intervals exceeding that heartbeat may become unknown and produce a configuration warning. |
| Curl / URL or plugin EchoPing assignments | Host/count/schedule only; same path/probe must exist locally, with all URL/transfer/plugin settings sender-local. Receiver is trusted to select destinations. |
| Full Perl configuration bootstrap/distribution | Outside the accepted bounded contract. Go does not interpret arbitrary Perl serialization/configuration or advertise this as full distribution. |
| Delivery / freshness | Spool/journal retries and remote notifications are at least once. Raw log records/notifications can repeat around crashes. Passive per-assignment freshness reflects accepted recent samples, not target health or notification delivery; silence alerts are explicitly enabled separately. |

`--auto-assign` refreshes the authenticated Go allowlist every minute. It uses
only target paths and ping counts; all probe and target settings remain local.
Changes are preflighted and rejected if queued records no longer match, then
retried on a later refresh. Invalid, empty or unavailable assignments retain
the current configuration. Changes only to local configuration take effect on
restart or when the allowlist changes; reordering or changes to receiver probe
settings alone do not restart this mode. Coordinated sender maintenance remains
incompatible with automatic assignment.

### Bundled Perl configuration wire contract

The bundled source identifies itself as SmokePing 2.6.0 (`$VERSION =
2.006000`); its master and sender use protocol `2`. This is a characterization
of that source, not a promise for other versions. Data interoperability above
does **not** imply configuration interoperability.

| Exchange | Bundled Perl behavior | Current Go boundary |
| --- | --- | --- |
| Bootstrap request | Multipart POST with `slave`, `key`, `protocol`, `data`, `config_time`; initial data is empty and time is `0`. `key` is lowercase HMAC-MD5 hex over the exact data bytes, including an empty body. | The Go receiver rejects empty data by default. A sender explicitly enabled for the restricted export below can bootstrap over TLS. |
| Refresh request | The same request includes queued/new newline-separated results and the accepted configuration's `__last`. Master accepts/saves updates **before** checking the generation. | Go submits one result with `9223372036854775807` as `config_time`, and polls separately for configuration using empty data and the accepted generation. |
| New configuration | If `config_time < __last`, the Perl master sends `application/smokeping-config`, headers `Protocol: 2` and `Key: <HMAC-MD5 of exact response body>`, followed by a `Data::Dumper` Perl expression. Hash order is not stable. The sender checks content type, protocol and MAC, evaluates the expression in Perl `Safe`, requires a hash, then replaces `General.piddir` with its local PID directory. | Opt-in `--perl-bootstrap` requests an initial configuration, authenticates it and parses a restricted typed subset without evaluation; supported families and per-field limits are listed below. During sample submissions Go still suppresses configuration responses and retains queued results if one arrives unexpectedly. |
| No change | Equal or newer `config_time` receives `text/plain` and `OK\n`, without a response MAC. | Go data submissions accept only `text/plain` with trimmed `OK`. |
| Rejection and retry | Unknown sender, bad protocol/signature or no assigned targets produce unsigned `text/plain` warning bodies. The master module emits CGI-style headers; outer HTTP status is determined by its hosting layer. The Perl sender caches on non-2xx, but treats a 2xx non-config response as delivered even when it contains a warning; a 2xx config with a bad MAC/protocol is also not cached. HTTP failure is retried using `Storable` cache. | Go rejects bad authentication/records with HTTP errors and persists failed data for retry. Do not copy the Perl sender's 2xx warning or invalid-config data-loss behavior. |

`__last` is the configuration file's modification time assigned by Perl's
`load_cfg`; equal timestamps are not new generations. `extract_config`
copies `General`, `Database`, and **all** `Probes`, plus a recursively
filtered `Targets` tree and `__last`; it does not send the `Slaves` section.
Configured sender `override` entries then replace arbitrary dot-separated
paths in the copied tree. Target scalar/array values and inherited fields
remain; hashes without an assigned host can appear as `undef`, dynamic and
multihost hosts are excluded, and `nomasterpoll` is rewritten to `no`.
Parsed native configurations also contain arrays such as database `_table`
and target `_varlist`, `_order` metadata, inherited probe fields and defaults;
initialized targets can contain alert arrays. The fixture verifies the
bundled parsed FPing example plus synthetic FPing/Curl and override cases,
not every probe module, arbitrary Perl object or every serialization shape.

This wire format can expose master `General` secrets and every probe's binary,
URL and transfer settings, including deferred modules, to a sender. It also
allows overrides of sender executables and other local controls. The request
MAC covers **data only**, not the sender name or `config_time`; the response
MAC covers only the body, without a nonce or generation binding. These MACs
do not encrypt traffic or establish replay resistance. Use verified TLS and
trusted peers; the existing Go assignment endpoint is a different,
nonce-bound HMAC-SHA256/JSON protocol over HTTPS.

The real Perl sender accepts a correctly signed configuration even when its
`__last` is older than its current generation. Its retry cache survives HTTP
failure but is discarded on successful HTTP responses with an invalid
configuration MAC or protocol. `TestPerlSenderResponseAndRetryContract`
checks these boundaries; they are not recommended receiver behavior.

The bundled Perl sender's `load_cfg_slave` loads every received probe and
initializes its targets; it replaces only `General.piddir` with a local value.
A real sender fixture confirms that FPing initialization executes the binary
named in the distributed configuration. The sender does not merge a local
probe configuration to override that path. Thus a Go receiver cannot offer
automatic Perl bootstrap while assuming Perl enforces Go's sender-local
executable policy. Export therefore requires an explicit per-sender trust and
deployment-specific executable provisioning decision; it is disabled by default.

The same isolated sender fixtures have also been run against the installed
SmokePing 2.8.2 package (`2.8.2+ds-1build1`, Perl module `2.008002`).
They confirm distributed FPing binary execution, signed older-generation
acceptance and the retry behavior described above. An actual sender bootstrap
against the Go receiver reaches authenticated data parsing, receives HTTP 400
and fails to obtain configuration. This checks only these fixtures, not full
2.8.2 compatibility. The direct rejection fixture exercises the default-disabled
receiver. To repeat them with another installed module directory,
set the Perl/RRD fixture environment used by `tests/native-oracles.sh` and run:

```sh
SMOKEPING_SENDER_ORACLE_LIB=/usr/share/perl5 go test ./internal/smokeping \
  -run '^TestPerlSender(BootstrapRunsDistributedBinary|BootstrapRejectedByGoReceiver|ResponseAndRetryContract)$' -count=1 -v
```

The strict native-oracle runner always uses the bundled source, regardless of
this optional override. Both fixture sets use temporary files and loopback.

### Opt-in Perl sender configuration export

The Go receiver can export a bounded FPing or FPing6 configuration to explicitly
selected Perl senders. It does not expose the receiver's full SmokePing configuration,
other probe executables, URLs, plugin settings, or credentials. Existing
authenticated measurement ingestion is unchanged when export is disabled.

Create an owner-private JSON file in a protected directory; its sender names
must be configured receiver peers and explicitly assigned in the native
`Slaves`/`Targets` configuration:

```json
{
  "senders": [
    {
      "name": "agent1",
      "generation": 1,
      "datadir": "/var/lib/smokeping",
      "binary": "/usr/bin/fping"
    }
  ]
}
```

Set `ASHTRAY_PERL_SENDER_EXPORT_CONFIG` to the file's clean absolute path and
start the native receiver with its own TLS certificate and key using
`--receiver-tls-cert` and `--receiver-tls-key`. The sender must verify that
certificate. Each export-enabled sender must have a protected shared secret
distinct from every other configured sender.
The file and containing directories must satisfy the owner-private schedule
file protections; a symlink or group/world-readable file is rejected. An
absent variable leaves export disabled. Unknown senders, duplicate fields,
unsupported assignments and invalid paths fail rather than broadening export.

`binary` and `datadir` are **sender-side** absolute paths. Provision the binary
and data directory independently on that sender, and protect the executable
and its parent directories from untrusted modification. Perl executes the
exported binary during startup, so the sender must trust the receiver and its
operators. The Go receiver does not verify the remote file. For FPing6,
provision an appropriate IPv6-capable binary at the configured path.
Unsupported probe families are rejected, not substituted with FPing.

This subset supports 1–1,000 static targets using a single FPing or FPing6
probe per sender, with distinct hosts, non-overlapping paths and identical ping
counts, schedules and supported probe settings. Mixed FPing and FPing6
assignments on one sender are rejected. IPv6 literals, including `::1`, are
accepted; scoped IPv6 addresses with zone identifiers are not. Equivalent IP
literal spellings are treated as duplicate hosts. Sender paths must be clean,
absolute, at most 1,024 bytes and use only ASCII letters, digits, `_`, `.`, `/`
and `-`. Settings Perl cannot
represent exactly, including some millisecond values, are rejected. An omitted
offset uses Perl's random phase; unlike Go's immediate concurrent startup,
Perl aligns polling to its phase and batches targets into one FPing process.
Omitted timeout, host interval and packet size use the sender binary's defaults;
FPing6 defaults to protocol 6, but some FPing versions may ignore the
requested protocol option.

An optional native `sourceaddress` is also exported: it selects the sender's
outbound source address, so it must exist on that sender and the receiver is
trusted to select it. FPing requires an IPv4 literal; FPing6 accepts an IPv4
or IPv6 literal. All targets assigned to that sender must use the same value.
Perl ignores this option if the sender binary does not advertise `-S`; verify
the binary and routing on the sender before migration.

An optional homogeneous `tos` sets the sender's outgoing ICMP type-of-service
value, which the receiver is trusted to select. Export accepts decimal or
`0x`-prefixed hexadecimal values from 0 to 255, at most 32 characters. Perl
passes settings other than the literal `0` to a binary advertising `-O`; it
omits the option for `0` and ignores it if the binary lacks `-O`. Verify the sender's
binary and network policy before relying on this setting. Interface and
firewall-mark settings remain unsupported.

`generation` is a positive, operator-managed integer. Increase it whenever
the exported settings or assignments change, and restart the receiver after
editing the file or native configuration. An already-running Perl sender asks
for an update with its current generation; accepted measurement data is
processed before a newer configuration is returned. The protocol is
at-least-once, and an HTTP response failure can lead to retries.
Protocol 2 authenticates but does not encrypt data or bind responses to
requests; TLS is required but cannot prevent replay of a previously signed
configuration. Protect keys and both hosts, and do not assume generation
rollback protection on Perl.

The Go code includes a data-only parser for a bounded `Data::Dumper` subset.
It accepts a `$VAR1 = ...;`
hash wrapper, quoted UTF-8 strings, finite decimal syntax as exact numeric
tokens, `undef`, arrays and hashes. Double-quoted strings support common
escaped controls and braced Unicode escapes; interpolation, unknown escapes,
aliases, objects, duplicate keys and additional statements are rejected.
Limits are 8 MiB input, 64 levels, 250,000 nodes (including hash keys),
1 MiB per decoded string and 128 bytes per numeric token. Other legitimate
Perl serialization forms and non-UTF-8 byte strings remain unsupported.
An isolated typed mapping handles the supported assigned probe families listed
in the policy table below, inherited probe selection, generation, archive
schemas, counts and schedules. It rejects
unknown target/FPing settings, unsupported assigned probes, empty or excessive
assignments and incompatible sender-local serial schedules. Executables, sender
binary overrides, FPing process deadlines and RemoteFPing shell settings come
only from the local configuration. Target-specific NFSping counts are
rejected. At most 100 archive rows are accepted.

`--perl-bootstrap` is an explicit sender mode using verified
HTTPS, a protected local shared-secret file, no redirects and a bounded response.
It authenticates the complete response before parsing, validates sender-local
settings and pending spool records, then stores the accepted generation and a
digest in the protected spool. Older generations and different assignments at
the same generation are rejected on restart. The Perl protocol does not bind
responses to a request or nonce, so an initial replay cannot be detected, and
the spool must be retained for later rollback detection. Running senders check
for updates every minute using a separate authenticated empty-data request.
An unsigned `OK` indicates no change only for that empty request; it never
acknowledges samples. Invalid responses leave the active configuration intact.
Failed sample delivery retains the existing spool; unsafe changes to queued
target contracts are rejected until the queue drains. Restart still requires the
master to return a valid configuration; the spool stores a generation/digest,
not an offline configuration snapshot.

Further refresh and family work must reject malformed or unauthenticated replacements,
preserve the last valid generation and queued data, and keep binary,
URL/transfer/plugin, remote-shell and secret controls sender-local. Conflicts
with Perl's broader behavior remain explicit compatibility decisions; FPing-family support is not full distribution.

#### Perl override policy for future mappings

The Perl master applies arbitrary dotted overrides **after** filtering targets.
The bundled-master fixture demonstrates replacement of target/probe/General
values, creation of new sections and even recreation of a previously filtered
target. The signature authenticates the resulting body, not the safety of any
field. The receiver is trusted to select probe destinations; the Go sender must
not assume the extracted tree is restricted to the original assignment list.

The table classifies the current bounded mappings and remaining exclusions.
FPing, FPing6, RemoteFPing, NFSping, DNS, AnotherDNS, AnotherSSH, SSH, TCPPing, TraceroutePing, Curl, AnotherCurl, Qstat, SipSak, IRTT, all supported EchoPing variants, WebProxyFilter and SendEmail are mapped today. For every other family, unrecognized
assigned probes or target settings currently fail rather than being ignored.
Candidate settings require family-specific Perl behavior and validation fixtures
before enabling them. Unknown or invalid measurement fields remain errors.
Perl's fork-based probes commonly include default probe-wide `forks` and
`timeout` fields. Authenticated Perl DNS, AnotherDNS, AnotherSSH, SSH, TCPPing
and TraceroutePing bootstrap accepts these controls on Linux, with 1–64 forks and a 0–86400 second probe
timeout. Qstat, SipSak, IRTT, WebProxyFilter, SendEmail and the four non-URL EchoPing variants also support fork scheduling; Qstat's probe timeout is restricted
to the native Qstat maximum of 300 seconds, and EchoPing timeouts to 300 seconds and nanosecond precision. Curl, AnotherCurl and URL/plugin EchoPing accept the bounded fork count but use only
sender-local target timeouts to calculate the family deadline; receiver timeout
values are validated and ignored. Fork scheduling requires a positive local
Curl or EchoPing timeout; an unlimited local timeout is rejected rather than silently shortened.
Bundled parser and master extractor fixtures cover their defaults and
bootstrap the resulting AnotherDNS, AnotherSSH, SSH, TCPPing, TraceroutePing, Curl, AnotherCurl, Qstat, SipSak, IRTT, WebProxyFilter, SendEmail and EchoPing configurations on Linux;
other fork-based families still reject the controls. Other family-specific
master-extraction fixtures use synthetic probe sections and do not establish
that arbitrary fully parsed configurations can bootstrap.
The bundled `basefork` default is five children per batch. For each probe
cycle it uses a batch timeout of one second plus the maximum target ping count
times the maximum of probe-wide and target timeouts, then terminates timed-out
child process groups. Go's supported Perl fork families run bounded batches with this
family-wide deadline, a barrier between batches and omission of timed-out
targets. AnotherDNS and AnotherSSH probe defaults are applied per target, with
inherited and explicit target values taking precedence. Serial mode completes
each family before the next, and refresh retains sender-local executables and
validates the existing spool. An in-flight
family is canceled on refresh; completed but not yet emitted results may be
discarded. DNS target order is deterministic in Go but Perl's is hash-dependent.
Go-only assignments and Perl configurations without fork controls retain the
existing independent scheduling. Other fork families remain unimplemented.
On Linux, the DNS, Curl, SSH, TCPPing, NFSping, EchoPing, Qstat, SipSak,
TraceroutePing, IRTT, FPing, RemoteFPing and Ashtray traceroute subprocess paths start an owned process
group and, on cancellation, send TERM followed by KILL before reaping the
leader, provided it is still being observed. DNS and Curl also cancel on
output overflow; SSH retains its existing bounded-stream handling.
Descendants left after a normally exited leader are not terminated by this
helper. Converted commands bound their output pipe drains after leader exit;
this does not terminate a surviving descendant. Other subprocess paths have
not yet been converted, and a process that deliberately leaves its group is
not covered.
Cleanup failures are reported and logged. Non-Linux builds retain direct-child cancellation.
An isolated real-Perl fixture also demonstrates the batch barrier: even when
one child completes early, the next pair of targets does not start until both
children in the previous pair finish. A second fixture verifies the
cross-target maximum ping count and timeout determine the batch deadline, and
that a timed-out child has no result. Its explicitly spawned descendant receives
the process-group termination signal and is reaped by the fixture. Real Perl
target enumeration uses hash order, so the fixture's reverse-pop ordering is not
a stable configuration order guarantee. In serial mode, a real Perl fixture
confirms that each probe family completes its batch before the next family
starts; family order is also hash-dependent.

| Fields or family | Policy |
| --- | --- |
| Generation, target path/host, Database step/pings/archives, General and probe step/offset, probe selection | Validate against typed native bounds and preserve scheduling/inheritance. Reject dynamic and multihost assignments and incompatible queued path/host/ping contracts. Initial FPing mapping implements this subset. |
| Target menu/title/remark/hide, slaves, alerts, ordering metadata | Presentation/receiver alert metadata only; do not execute or send notifications from sender configuration. Validate metadata shape. The initial mapper rejects unlisted `alertee`, `rawlog` and other target fields rather than silently dropping them. |
| Binary/executable paths, sender secrets, General mail credentials, RemoteFPing remote host/user/port/binary | Sender-local only. A remote FPing `binary` is ignored in favor of the local declaration or local sender override; remote shell controls and credentials must never be copied. |
| FPing / FPing6 | Validated `protocol`, `packetsize`, `timeout`, `mininterval`, `hostinterval`, `blazemode`, `usestdout`, `sourceaddress`, `interface`, `tos`, `fwmark` are implemented. Go-specific `process_timeout` is not a characterized Perl override. |
| RemoteFPing / NFSping | Validated `protocol`, `packetsize`, `timeout`, `mininterval`, `hostinterval`, `blazemode` where supported, and NFSping `tcp` are mapped. RemoteFPing `binary`, `rhost`, `rbinary`, `ruser`, `rport` and its process deadline remain local. Target-specific NFSping counts are rejected. |
| DNS | Validated inherited target `pings`, `lookup`, `server`, `timeout`, `require_noerror` and `require_answers` are mapped for legacy `dig`. Encrypted DNS transport/endpoint/TLS-name settings are rejected from Perl assignments; native assignments carry only the transport marker and the sender loads endpoint, TLS name and query controls from its matching local target. The dig binary remains sender-local. |
| AnotherDNS | Validated inherited target `pings`, `lookup`, `port`, `ipversion`, `protocol`, `mininterval`, `timeout`, `recordtype`, `authoritative`, `require_noerror`, `require_nxdomain` and `require_answers` are mapped; unsupported TCP and `expect_text` are rejected. |
| SSH / AnotherSSH | SSH maps inherited target `pings`, `keytype`, `port` and `ssh_af`. Its `init_host` startup check uses the sender-local value; a Perl master value must match it exactly, or `127.0.0.1` when unset locally. A mismatch rejects the configuration. AnotherSSH maps inherited target `pings`, `port`, `greeting`, `interval`, `mininterval` and `timeout`. Binaries remain local. |
| TCPPing / TraceroutePing | TCPPing maps inherited target `pings` and `port`; TraceroutePing maps `pings`, `desthost`, `minttl`, `maxttl` and `wait`. Binaries remain local. TraceroutePing remains restricted to numeric IPv4 addresses; master `binaryv6` is not used. |
| IRTT | Maps inherited `pings`, `interval`, `dscp`, `length`, `localaddr`, `ipversion`, `fill`, `serverfill`, `metric` and bounded fork controls; binary remains local. Reject result sharing (`readfrom`, `writeto`), HMAC, `extraargs` and non-default `tmpdir`/`readfrompollinterval`; the bundled defaults are accepted but unused. |
| Qstat / SipSak | Qstat maps probe `game`, `port`, `timeout`, `sourceaddress`, `sourceport`, bounded fork controls and target `pings`; its binary remains local. `mininterval` is validated but ignored, matching bundled Qstat. SipSak maps inherited target `pings`, `user`, `port`, `keep_second` and bounded `sipsak_timeout`, plus fork controls; its binary remains local and free-form `params` is rejected. |
| EchoPing / Chargen / Discard / Smtp | Map bounded `timeout`, `waittime`, `size`, `udp`, `fill`, `priority`, `tos`, `ipversion` only where supported by the selected variant, plus fork controls. Fractional timeouts have nanosecond precision; the executable remains local and free-form `extraopts` is rejected. |
| URL/plugin EchoPing variants, Curl, AnotherCurl | Require a matching local path/probe. Keep `url`, `urlformat`, `port`, `plugin`, DNS/LDAP/Whois requests, `timeout`, `agent`, `interface`, `expect`, TLS/redirect/response flags, `write_out`, and other transfer/request settings local. Perl Curl/AnotherCurl and EchoPing URL/plugin variants map host/count/schedule and bounded fork count; remote request and transfer settings are validated and ignored. The unused bundled HTTPS `prot = 443` default is accepted; other values are rejected. Reject free-form `extraopts`, `pluginargs` and `extraargs`; only the bundled `extrare = / /` default is accepted and ignored. A receiver-selected host can receive credentials or request data from the local URL/plugin: trust it accordingly. |
| WebProxyFilter | Maps `deny_re`, `more_hosts`, `timeout`, `min_interval`, `useragent`, `maxsize` and bounded fork controls, subject to existing RE2, destination and resource bounds. A trusted receiver may select the primary and additional HTTP destinations. Executable/plugin settings and Perl-only regular expressions are rejected. |
| SendEmail | Maps bounded `from`, `to`, `subject`, `bodysize`, target `port` and `pings`, plus fork controls. These settings cause real mail delivery: as with Go-to-Go automatic configuration, enable Perl bootstrap only for a receiver trusted to select SMTP servers, recipients and content. Alert/mail credentials are not distributed. |
| Unknown sections, extra probe or target settings, deferred families | Reject for assigned measurements unless a future per-field contract explicitly supports them. Do not treat successful serialization as validation. |

Evidence: `internal/smokeping/config_wire_perl_test.go` runs the bundled
master extractor and sender's actual submission method with local-only
fixtures. It checks multipart fields, generations, exact response MAC,
overrides, sender filtering, 2xx warnings, authentication/protocol errors,
HTTP failure and replay, override creation/filter interactions, and current Go
boundaries. The data parser is
compared with trusted Perl output, and a separate optional test parses the
bundled example with the real Perl grammar before extraction and comparison;
the fixture is not an exhaustive module/grammar audit.

## Data, raw logs and migration

Native RRDs retain uptime/loss/median/ranked ping data sources, loss as packet
count and latency in seconds. Go display converts seconds to milliseconds.
Existing version/step/ping-count/source/heartbeat bounds are checked before
updates. Unknown intervals remain unknown rather than becoming zero.

Never alter step or ping count in place. Preserve the old archive and create a
new schema under a new path; aggregation/rank/loss conversion is not guessed.
Stopped-writer backup/restore covers RRD/Whisper files, raw logs, durable
receiver journals and alert state. Restore to the same absolute root to retain
pending journal/rawlog identity; changed contracts correctly block replay.
`internal/app/smokeping_migration_test.go` rehearses actual persisted files,
interrupted receiver work, restored notification state and schema rejection.

Raw logs use sample-local numeric dates, including ISO week/year fields, and
preserve raw seconds and `U` values. New files default to 0640, subject to
umask; existing modes remain. FIFO/directory/blocked-parent errors are explicit.
Before appending, bounded unterminated tails are removed with a byte-count
warning; complete records remain. No repair of newline-ended corruption,
unbounded tails, concurrent writers or locale/timezone format names is promised.
Receiver logs sync before checkpoints; pending journals bind the log contract.

## Reproducing the native oracles

Install the baseline libraries in an isolated environment; do not modify an
unrelated host's Perl environment. The runner requires real fping/RRDtool,
Config::Grammar, Digest::HMAC_MD5, Net::DNS, Path::Tiny, LWP::UserAgent and a
compatible Perl RRDs module and native library:

```sh
REAL_FPING=/path/to/fping \
REAL_RRDTOOL=/path/to/rrdtool \
PERL_GRAMMAR_LIB=/isolated/config-grammar/lib \
PERL_HMAC_LIB=/isolated/digest-hmac/lib \
PERL_DNS_LIB=/isolated/net-dns/lib \
PERL_IRTT_LIB=/isolated/path-tiny/lib \
PERLRRD_PERL=/path/to/perl \
PERL5LIB=/isolated/rrds-perl/lib \
LD_LIBRARY_PATH=/isolated/rrdtool/lib \
tests/native-oracles.sh
```

Required skipped fixtures fail the runner. It checks grammar, filters,
patterns/matchers, supported probe measurements, both Perl/Go data directions,
the bundled protocol-2 configuration exchange and Go boundaries,
numeric rawlog dates/storage behavior, dynamic runtime, serial polling,
full-example parsing and stopped-data restore. Tests that need additional
optional tools remain separate acceptance gates, not assumed covered.
The required full Perl configuration
parser/extractor and sender-bootstrap fixtures also need `PERL_CGI_LIB`, `RRDS_PERL_LIB`
and `RRDTOOL_LIB_DIR` and run `go test ./internal/smokeping -run
'^Test(PerlParsedExampleConfigWire|PerlSenderBootstrapRunsDistributedBinary|PerlBaseforkBatchBarrier|PerlBaseforkBatchDeadline|PerlBaseforkSerialProbes)$'`;
the tests add these isolated paths themselves.
