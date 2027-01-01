# Go preview releases

The Go runtime is released as a preview. A `vX.Y.Z` tag can create a draft
GitHub release after the tagged commit passes CI on main. Releases do not
publish container images; publishing a draft remains a manual action.

## Artifacts and support contract

Each GitHub release contains `ashtray-vX.Y.Z-linux-amd64.tar.gz` and
`ashtray-vX.Y.Z-linux-arm64.tar.gz`, a `SHA256SUMS` file, and a GitHub build
provenance attestation. Each archive contains the versioned executable, the
matching example `sample.so` plugin, `BUILDINFO`, the Go toolchain version, and
the project license (the Unlicense). GitHub Actions artifact attestations must
also be available and enabled in the destination repository.

The supported binary platforms are Linux amd64 and arm64 with glibc 2.39 or
newer. The build uses Go 1.27.5 and `CGO_ENABLED=1`; the container uses Ubuntu
24.04. Musl/Alpine, macOS, Windows, and other architectures are not release
targets. Host installations must also provide the external probe programs
selected by their configuration (for example `fping`, `dig`, `curl`, `ssh`,
`traceroute`, or `rrdtool`).

Go plugins are native shared objects, not portable extensions. A plugin must
be rebuilt for the same OS, architecture, Go toolchain, source revision,
plugin API, and compatible build settings as its host executable. Treat the
sample plugin in an archive as a matched pair with that archive's executable;
do not reuse it with another Ashtray binary or Go release.

The release is a preview, not a production promotion. Verify release checksums and provenance before
deployment, and keep the previous executable/image and data backup available
for rollback.

The dashboard listener provides an unauthenticated `GET /healthz` liveness
endpoint. It remains `200 OK` after HTTP serving starts and does not report
probe or output health; it does not bypass authentication on other dashboard
routes. Docker and systemd checks should continue using `/healthz`.

`GET` or `HEAD /readyz` is a separate readiness view. It returns `503` while
the runtime is starting or shutting down, while any configured probe/output
route is unknown or has a currently observed `Emit()` failure, or while any
configured SmokePing master sender/target persistence attempt is unknown or
failed. It returns `200` only after successful observations for all configured
routes and receiver assignments. Receiver observations cover actual journaled
RRD, rawlog, durable alert and checkpoint processing, not active health probes;
a completed duplicate does not establish a new persistence observation.
Route status is tracked per probe and output, so
success for one target cannot clear another route's failure. `unknown`, `ok`,
and `error` refer only to the last observed processing attempt; the endpoint
does not run probes, write output data, test receiver connections, or verify
downstream storage between attempts.

Output errors continue to be returned to the probe runner: the first failing
output stops fan-out to later outputs, preserving existing behavior. If the
runtime remains active and that same route is called again successfully, its
status recovers; readiness does not retry outputs itself. Receiver delivery is
explicitly `unknown` for the SmokePing sender: output
success can mean the sample was durably spooled for retry. Receiver `unknown`
is not a claim of receiver health. These statuses are operational hints, not
external monitoring or data-integrity evidence. A sender-only run has no
dashboard listener and therefore exposes neither HTTP health endpoint; its
readiness callback is internal to the process. When dashboard basic
authentication is configured, `/readyz` requires the same authentication; it
uses the dashboard listener's TLS settings. Keep existing unauthenticated
liveness checks on `/healthz`.

The receiver's dashboard reports measurement freshness per assigned sender
and target. It starts as `unknown`, becomes `stale` by default after three configured
sender intervals without a recent sample, and becomes `fresh` when a recent,
authenticated sample is accepted. Old queued samples and future timestamps
cannot make it fresh. This is measurement age, not proof of sender or target
health; restart resets it to unknown, and manually configured senders must
use the receiver's expected schedule for the threshold to be meaningful.
Sender step overrides and serial mode are reflected in the expected interval.
On detail pages the target tree is outside the automatically refreshed
content; reload the page to refresh its freshness labels.

Configured Prometheus listeners also expose
`ashtray_sender_measurement_freshness` with sender, target and state labels
(`unknown`, `fresh`, or `stale`); exactly one state is 1 per target. These
labels identify monitored target paths, including hidden targets: restrict
access to the independent metrics listener appropriately.

An optional `General.sender_stale_after` overrides the threshold in whole
seconds (1-2592000); it must be at least the effective interval of every
assignment. It changes no polling schedule. `General.sender_silence_alert =
yes` enables separate per-sender/target transitions using the configured global
alert recipients and webhooks; it requires a receiver and at least one such
destination. No target loss or recovery is inferred. Unknown startup state
does not clear a prior alert; a recent accepted sample clears it. Commands
receive `sender-silence`, sender, target path, and `1` for raise or `0` for
clear. Notifications use a private durable queue with at-least-once delivery.
Changing destinations or thresholds requires draining and backing up the
per-assignment state before explicitly archiving it; disabling alerts while
state remains fails startup. Clock rollback or a state-write failure is
reported rather than silently discarding an edge.

For native target alerts, `General.alert_webhook_file` enables HTTPS webhook
delivery. The file must be a non-symlink regular file readable only by its
owner, with one URL per line and at most eight unique URLs. Relative paths
resolve against the main configuration file. Query strings may contain
credentials; protect the file and do not place secrets in the main
configuration. Endpoints are never distributed to senders; a sender may load
its own local file for explicitly configured certificate checks.

Webhooks receive JSON alert events with an `Idempotency-Key` header matching
the event's `id`. TLS certificates are verified, redirects are rejected, and
delivery has a ten-second timeout. Remote alerts retain their existing durable
at-least-once queue, so receivers should deduplicate retries by this ID; ordinary
local alerts remain synchronous, except when explicitly configured for durable
[maintenance suppression](maintenance.md). Changing webhook
destinations changes the remote alert-state fingerprint: drain pending
notifications and back up the state before explicitly archiving the old
state and restarting. Archiving resets that detector's history.

For optional local incident captures, see [local incident traces](incident-trace.md).
The history is best effort, process-local and available only through an
authenticated dashboard; protect dashboard traffic with TLS.

For a native Linux installation, install the preview binary at
`/usr/local/bin/ashtray` and create a dedicated `ashtray` system account. A
template unit is provided at `packaging/systemd/ashtray.service`; it uses
`/var/lib/ashtray` as its writable state directory, restarts on failure,
requests graceful SIGTERM shutdown and waits for `/healthz` during startup.
Review the `ExecStart` flags for a standalone, SmokePing or sender configuration
before enabling it; the template is for `--home /var/lib/ashtray start --no-fork`,
not an assumption that every deployment layout is identical.

```sh
sudo install -d -m 0755 /etc/systemd/system
sudo install -m 0644 packaging/systemd/ashtray.service \
  /etc/systemd/system/ashtray.service
sudo systemd-analyze verify /etc/systemd/system/ashtray.service
sudo systemctl daemon-reload
sudo systemctl enable --now ashtray.service
curl --fail http://127.0.0.1:7021/healthz
sudo systemctl status ashtray.service
```

## Operational readiness

Before a staged run, verify the artifact version and native dependencies:

```sh
./ashtray --version
file ./ashtray ./plugins/sample.so
ldd ./ashtray
```

For the container, confirm its non-root runtime identity and writable bind
mount before attaching production data:

```sh
docker run --rm --entrypoint /bin/sh ashtray-go \
  -c 'test "$(id -u)" = 1000'
sudo install -d -o 1000 -g 1000 -m 0750 /srv/ashtray-data
docker run --rm --mount type=bind,src=/srv/ashtray-data,dst=/ashtray/data \
  --entrypoint /bin/sh ashtray-go \
  -c 'test -w /ashtray/data && touch /ashtray/data/.write-check'
```

Remove `.write-check` after validating host ownership. Adapt the mount path to
the configured `datadir` and any other persistent
roots; the image's `/ashtray` home contains its default configuration.

Run a staged lifecycle check with a disposable data volume: wait for the
dashboard to answer, inspect logs and output files, allow a short soak long
enough to cross the configured probe/retention intervals, stop the container
gracefully with an adequate stop timeout, and restart it against the same
volume. Verify that history is readable and no state files are truncated or
recreated unexpectedly. Do not mount production data until these checks and
the migration rehearsal pass.

## CI safeguards

CI checks formatting, Go tests with the race detector, vet, module tidiness,
dependency vulnerabilities, real loopback fping, release packaging and the
local container lifecycle. Tests requiring an absent SmokePing tree skip
themselves; mixed Go tests retain their Go checks. CI checks out the pinned
upstream SmokePing revision and runs the native compatibility oracles.
The separate `legacy-interop` job checks RRD and PID locks
against Python clients. Neither the Go service nor `--native` requires Python.
Legacy baseline and container comparisons are not tested.

The release tag must point to a commit on main with a successful latest push CI
run for that exact commit. If CI has not completed, fails, or is missing, rerun
the release workflow against the tag after CI succeeds. Release jobs build and
smoke-test both archives, verify checksums, and require an artifact attestation
before creating the draft. GitHub-hosted arm64 runners and suitable Actions
permissions must be available. No deployment occurs.

## Acceptance before any readiness claim

The full retained-contract runner is `Ctl/ci/acceptance.sh`. With its default
options it requires native Perl/RRD oracles and the full Go race/vet suites;
the SmokePing fixture tree and additional native dependencies must be supplied.
The native acceptance gate also requires
`TestSmokePingStoppedStateMigration` with real RRDtool and its same-root
backup/restore, journal retry, raw-log, alert, and RRD checks.
Browser and container suites are opt-in and fail if their required tools are
missing:

```sh
./Ctl/ci/acceptance.sh
./Ctl/ci/acceptance.sh --browser --go-container
./Ctl/ci/acceptance.sh --go-container
```

`--go-container` exercises
the Go preview's non-root volume, persisted RRD, crash recovery, graceful
shutdown, restart, and bounded soak checks.

To test an existing local candidate without rebuilding or deleting it, supply
both its image reference and injected version:

```sh
ASHTRAY_ACCEPTANCE_GO_IMAGE=your-local-image \
ASHTRAY_ACCEPTANCE_GO_VERSION=your-version \
  ./Ctl/ci/acceptance.sh --go-container
```

The runner resolves the reference to an image ID and uses that ID for the
lifecycle checks. This mode limits the test container to 0.5 CPU, 256 MiB,
64 PIDs and 64 MiB of `/tmp` tmpfs; its persistent RRD volume is separate.
Scan and record the same image ID separately. The test target is loopback-only.

`tests/isolated-capacity.sh` runs a separate, deliberately small loopback
workload using a locally available `ashtray-go:latest` image (override with
`ASHTRAY_CAPACITY_IMAGE`). It compiles the current app test binary, disables
container networking, limits it to 0.5 CPU, 256 MiB, 64 PIDs and 64 MiB
tmpfs, and checks eight real fping targets, repeated RRD updates and restart
against the same files. The container runs as root with only `NET_RAW` for
loopback ICMP, a read-only root filesystem and no privilege escalation.
The same container also runs four concurrent Go sender outputs against one
receiver, verifies three queued offline and outage samples per sender are replayed, checks
at least four retained intervals per sender, and restarts the receiver without
replacing its RRDs. Per-second rawlog rotation checks that each submitted
interval is written once across replay and restart. In one run, the
eight-target workload took 11.238 seconds and 1.450 CPU seconds; the sender
workload took 3.070 seconds and 1.519 CPU seconds. The cgroup's peak across
both was 17,559,552 bytes. Senders share the test
process, not separate hosts. `tests/isolated-capacity.sh --soak` additionally
observes eight targets and four senders over two 60-second RRD retention cycles.
It checks nine dashboard responses, expired and retained samples, unchanged
archives, two sender receiver outages and ordered replay, and one rotated rawlog
entry for every sender sample. One run processed 133 intervals per sender;
the target and sender fixtures used 15.809 and 21.139 CPU seconds respectively,
with a 24,129,536-byte cgroup peak across both. These are bounded local
measurements, not a production capacity claim. Broader production-scale
testing is deferred; do not infer capacity beyond the measured envelope.
A repeat two-cycle run passed both isolated fixtures: eight targets were
observed for 135 seconds with nine dashboard checks and receiver restart,
using 15.213 target CPU seconds and a 19,746,816-byte cgroup peak. Four
senders completed 135 intervals across two retention cycles and two receiver
outages, replayed offline samples after restart, and used 18.569 sender CPU
seconds and a 20,209,664-byte cgroup peak. These values are local fixture
measurements, not a production envelope.
Another two-cycle run observed eight targets for 135 seconds and four senders
for 132 intervals, with target and sender CPU usage of 29.744 and 30.973
seconds and a 20,971,520-byte shared cgroup peak under the same 0.5 CPU,
256 MiB and 64 PID limits.

Local dependency and image checks found no Go-module vulnerabilities with
`govulncheck`; a Trivy scan found no HIGH/CRITICAL Ubuntu or Go-binary
findings. The report retains medium and low Ubuntu findings, including
OpenSSL, Perl, passwd/shadow-utils and RRDtool CVEs, as package-patch
advisories rather than claiming unavailable fixes or a clean image.
The amd64 preview image and a static arm64 cross-build passed local smoke
checks; arm64 container emulation also passed the UID and version smoke test.
`--all` additionally requires every optional real-tool integration (MTR,
mixed real probes, Qstat, IRTT, EchoPing, SipSak, and NFSping). If an explicit
suite's required test is skipped, the runner fails rather than treating it as
accepted.

The runner accepts isolated dependency paths without modifying system
installations. For interpreter and package setup, see the
`smokeping-compatibility` job in `.github/workflows/tests.yml`. Set `REAL_FPING`,
`REAL_RRDTOOL`, `TRACEROUTE`, `PERL_GRAMMAR_LIB`,
`PERL_HMAC_LIB`, `PERL_DNS_LIB`, `PERL_IRTT_LIB`, `RRDS_PERL_LIB`, and `RRDTOOL_LIB_DIR` to the
matching fixture paths when needed. The runner validates these dependencies
and forwards the same interpreters/library paths to the baseline and native
oracles.

`REAL_ECHOPING_RANDOM` is the absolute module basename without `.so`;
EchoPing appends the suffix itself. The runner verifies the readable `.so`
library, not an executable bit. Put extracted tool libraries on
`LD_LIBRARY_PATH` rather than modifying the host installation. Acceptance uses
a private temporary workspace under `TMPDIR` (default `/tmp`); filesystems
whose ACLs override requested owner-only modes correctly fail protection checks.

The release gate relies on the documented CI checks for the tagged commit.
Unavailable legacy and SmokePing comparisons, browser checks, and specialized
optional-tool integrations are not implied by a successful release.

Use the current retained-contract ledger in [`parity.md`](parity.md) to review
what each suite proves and what remains unsupported. A passing runner is
necessary evidence, not a declaration of full parity, production readiness,
or authorization to cut over.
