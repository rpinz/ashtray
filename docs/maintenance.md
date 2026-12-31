# Maintenance windows

Maintenance is off by default. To pause selected native SmokePing targets,
set `ASHTRAY_MAINTENANCE_FILE` to the absolute path of a local JSON file:

```json
{
  "enabled": true,
  "windows": [{
    "id": "site-upgrade",
    "start": "2030-01-02T10:00:00Z",
    "end": "2030-01-02T11:00:00Z",
    "targets": ["site/router"],
    "action": "pause-measurements"
  }]
}
```

Use the exact native target paths. The file must be a regular file owned by the
Ashtray process user, with no group or other permissions (for example `chmod 600`).
Path components may not be symlinks. Directories must be owned by root or the
process user; group/other-writable directories must have the sticky bit.
Validate without running probes or doing DNS lookups:

```sh
ASHTRAY_MAINTENANCE_FILE=/etc/ashtray/maintenance.json \
  ashtray --smokeping-config /etc/smokeping/config --check
```

Set the same environment variable for `start` or `restart` (including a
service's environment). The file is read at startup, not automatically
reloaded. Restart after editing it; an active window remains active across a
restart when the same file is supplied. Windows are absolute RFC3339 timestamps with an explicit UTC offset;
they include the start and exclude the end, may overlap, and each lasts at
most 31 days. `enabled` defaults to false.

Standalone measurement pause supports local native probes and explicit
target paths. Selected targets with alert detectors or certificate watches,
and incident tracing cannot be combined with pause. Selected TCPPing and NFSping targets
perform startup calibration outside the gate; IRTT has a startup version
subprocess and SSH with `InitHost` performs an initialization probe. These
are rejected. Other unselected targets and their preflight activity continue.
Perl-fork scheduling is gated in the runner. Independent remote senders are not
controlled unless both Go endpoints explicitly configure the coordinated mode below.

## Coordinated Go sender pause

This narrow mode supports **one Go sender, one receiver and one target**, with
exactly one enabled `pause-measurements` window. Both endpoints must use the
same protected schedule, including one explicit sender:

```json
{"enabled":true,"windows":[{"id":"upgrade","start":"2030-01-02T10:00:00Z",
  "end":"2030-01-02T11:00:00Z","targets":["site/router"],
  "senders":["agent1"],"action":"pause-measurements"}]}
```

Set `ASHTRAY_MAINTENANCE_FILE` and
`ASHTRAY_COORDINATED_SENDER_MAINTENANCE=1` on the sender, and set
`ASHTRAY_MAINTENANCE_FILE` and `ASHTRAY_COORDINATED_RECEIVER_MAINTENANCE=1`
on the receiver. The receiver must use its native TLS listener
(`--receiver-tls-cert` and `--receiver-tls-key`); the sender URL must be HTTPS
and end in `/smokeping`. Both must configure the same sender name, target path, target host and
shared secret of at least 32 bytes. System CA roots are used by default. To use
a dedicated CA, set `ASHTRAY_COORDINATED_SENDER_CA_FILE` to an absolute path
to an owner-private PEM file, protected like the schedule; it replaces the
system roots for this sender.

The sender must run exactly one selected native probe without startup activity
and route it exclusively to the sender output. The receiver must have no local
probes or remote raw logs. Neither endpoint may have alert detectors,
certificate watches, sender-silence alerts or incident tracing. Existing
durable alert state must be explicitly resolved; it is not silently discarded.
Perl senders, `--perl-bootstrap`, `--auto-assign`, `--auto-config`, and multiple
senders, targets or windows are unsupported.

Before skipping a cycle the sender drains its durable spool and obtains
authenticated, persisted receiver barrier and acknowledgement responses. The
receiver serializes the barrier with its journal and writes unknown RRD markers
at both window boundaries. It reports freshness unknown from the start until a
valid new-generation observation arrives. Old-generation samples are rejected
and retained by the sender, not reclassified or silently discarded. Coordinated
sample requests and acknowledgements are HMAC-authenticated over TLS. After
expiry the sender authenticates receiver readiness and persists its new
generation before probing. Lost contact, an incomplete handshake, conflicting
timestamps or inconsistent checkpoints stop the sender rather than assuming
success. In-flight probes are not interrupted, and clock skew can therefore
cause fail-closed stoppage; synchronize clocks and allow operational margin.

Preserve both private `ashtray-sender-maintenance` and
`ashtray-receiver-maintenance` checkpoint directories and the receiver journal.
The checkpoints bind the window and identity; the receiver also binds the RRD
configuration and secret, and the sender binds the receiver URL, target,
secret and explicit CA file contents. Removing the schedule or changing these
bindings fails closed. Only one window is supported per retained checkpoint;
do not archive or replace state without stopping both endpoints and explicitly
resolving pending records, receiver state and downstream consumers.

## Standalone local notification suppression

A standalone instance can suppress local alert notifications instead of pausing
measurements. Use a protected schedule file as above, with no `senders`:

```json
{
  "enabled": true,
  "windows": [{
    "id": "local-upgrade",
    "start": "2030-01-02T10:00:00Z",
    "end": "2030-01-02T11:00:00Z",
    "targets": ["site/router"],
    "action": "suppress-notifications"
  }]
}
```

Each window selects exactly one native locally executing target with exactly
one local alert output. That alert must use one edge-triggered, priority-zero
numeric loss or RTT pattern and at least one supported destination:
command, email, or an HTTPS webhook. Bounded pattern gaps are supported;
matchers, unknown/startup/wildcard terms, non-edge detectors, priorities and
additional alert outputs are rejected.
Selected probe routes may contain only that alert output, the dashboard,
native RRD and raw log outputs. Certificate watches, sender-silence alerts and
incident tracing cannot be enabled concurrently; distributed modes and mixing
local pause and suppression windows are rejected.

Local alerts were previously ephemeral, so Ashtray cannot infer what a recipient
already considers active. Before first enabling local suppression, stop the old
instance, allow its in-flight deliveries to finish, settle all existing incidents
at every configured recipient and explicitly acknowledge that every selected
target starts cleared:

```sh
ASHTRAY_MAINTENANCE_FILE=/etc/ashtray/maintenance.json \
ASHTRAY_LOCAL_MAINTENANCE_BASELINE=cleared \
  ashtray --smokeping-config /etc/smokeping/config --check
```

Use the same variables when first starting the service. The baseline variable
is needed only when a target's checkpoint does not yet exist; an incorrect
acknowledgement can leave a pre-existing recipient incident unreconciled.
Remove it from the service environment after initialization. `--check` does
not create checkpoints or establish the baseline.

Local checkpoints are stored under the runtime directory in
`ashtray-local-maintenance/ashtray-smokeping-alerts/`, keyed by target path,
separately from receiver checkpoints. Preserve the checkpoint and `.lock`
file, keep the same runtime directory, and run only one instance for it.
Changing runtime directories cannot discover old checkpoints and requires an
explicit new baseline. A missing checkpoint
with an existing lock fails closed. Removing the schedule, a selected target,
or its alert while checkpoint files remain fails closed; settle incidents and
queued jobs, then explicitly archive both state and lock before disabling or
reinitializing. Changed detector, target identity, or recipient configuration
fails checkpoint validation. Archiving resets the baseline and requires a new
explicit acknowledgement.

Each local observation is committed with a persistent sequence rather than
deduplicated by timestamp; local webhook events include `sequence` and retain
the probe's fractional timestamp. This also distinguishes repeated transitions
with identical timestamps. An empty local result, such as a missing dynamic
address, is unknown rather than a recovery. The alert checkpoint is committed
before the other selected outputs. Local probe inputs have no replay journal:
a crash before that commit can lose the current observation, and a checkpoint
or queue error stops the probe runtime rather than silently reverting to
ephemeral alerts. The existing bounded queue and at-least-once delivery
limitations described below also apply locally. Without local suppression,
ordinary local alert behavior is unchanged.

## Receiver notification suppression

A receiver can instead suppress notifications for explicitly selected remote
sender/target pairs. This does not pause remote measurements or control the
sender. Example:

```json
{
  "enabled": true,
  "windows": [{
    "id": "remote-upgrade",
    "start": "2030-01-02T10:00:00Z",
    "end": "2030-01-02T11:00:00Z",
    "targets": ["site/router"],
    "senders": ["agent1"],
    "action": "suppress-notifications"
  }]
}
```

Each receiver window must select exactly one target and one or more explicitly
configured and assigned senders. Every selected target must have exactly one
edge-triggered, priority-zero numeric loss or RTT pattern (for example
`>0%,>0%` or `>100,>100`),
at least one supported destination, and no independent local alert for that
target. Configure the target with `nomasterpoll = yes`. Bounded pattern gaps
are supported. Patterns matching unknown or startup, matchers, priorities, and non-edge alerts are
unsupported.
Receiver schedules cannot contain measurement pauses. Incident tracing,
certificate watches and sender-silence alerts cannot be enabled concurrently
with receiver maintenance, even for an unselected target. Unsupported settings
are rejected rather than partially suppressed. A sender list coordinates only
the receiver's suppression schedule: each authenticated sender/target has its
own independent detector, checkpoint and queue. This does not instruct or pause
senders, establish that they share a schedule, or order effects across senders.
This mode cannot be combined with the coordinated Go sender pause described
above. Protocol-2 suppression alone does not authenticate a pause schedule or
distinguish a planned gap from a failed sender. Independently installed
schedule files therefore do not coordinate a safe pause. Do not treat receiver
suppression as permission to pause a sender.

For either mode, destinations are native SmokePing `to` command and email
recipients and optionally up to eight HTTPS webhooks from
`General.alert_webhook_file`. At most 100 recipients are allowed in each of
the global, target and alert scopes. Commands must use absolute executable
paths; a configured sendmail path must also be absolute. For example:

```text
*** General ***
sendmail = /usr/sbin/sendmail
alert_webhook_file = /etc/ashtray/alert-webhooks
*** Alerts ***
to = |/usr/local/bin/alert-handler,ops@example.org
from = alerts@example.org
edgetrigger = yes
+ loss
type = loss
pattern = >0%
```

Omit the webhook file when using only command or email destinations. Ashtray
fingerprints configured recipient paths, mail settings and webhook URLs, not
the contents of executables at those paths; operators must protect those
executables and their parent directories against replacement.

Validate the receiver schedule and native configuration without probing or DNS:

```sh
ASHTRAY_MAINTENANCE_FILE=/etc/ashtray/maintenance.json \
  ashtray --smokeping-config /etc/smokeping/config \
  --receiver-listen 127.0.0.1:8080 \
  --receiver-peer agent1=/etc/ashtray/agent1.secret --check
```

`--check` does not verify destination reachability, credentials, or existing
durable state compatibility. Supply the same receiver options and environment
on `start` and `restart`.
Starting a receiver requires TLS certificate and key flags, or an explicit
plaintext protocol-2 opt-in on a protected network. See
[legacy transport security](smokeping-compatibility.md#legacy-transport-security);
maintenance control and protocol 3 still require TLS.

The receiver keeps processing actual measurements, including unknown results.
Detector state, the recipients' shared last **queued** state, and ordered jobs are
committed in the existing alert checkpoint. Each transition appends a complete
fanout atomically before advancing that state. Attempts follow existing alert
order: command jobs in configured order, one grouped email job, then webhooks
in configured order. Each new job stores its transition metadata and payload;
older webhook-only maintenance checkpoints remain readable. Earlier
destinations can succeed while a later destination remains queued for retry.
Pre-window jobs remain queued and are not attempted while a matching window is
active. At expiry, the worker
wakes even without a new sample and queues at most the mismatch against a
known detector state. A receiver clear is queued only if the latest detector
sample's timestamp is not in the future and is strictly younger than the
receiver's configured sender-staleness threshold. The threshold is the
configured override, or three effective probe intervals, including per-sender
schedule overrides. Stale, future-dated, or missing timestamps defer the clear
until a sufficiently recent known sample arrives. This check also applies to
later reconciliation and after a receiver restart. A multi-sample detector is unknown until every sample
in the pattern's maximum history is known, including possible gap positions;
this conservative rule can delay reconciliation. RTT is unknown when the median
is missing, including during total loss. Unknown never generates a clear. Sender
journal replay does not enqueue the same sample twice. Attempts retain the existing
at-least-once behavior: a failed or uncertain attempt remains queued and can
be repeated, including command execution and email accepted before an
uncertain failure. Attempts already in flight cannot be recalled.
Sender silence by itself does **not** make the alert detector unknown. Raises
may still be reconciled from its last known state; stale clears are deferred.
The check uses the persisted sender sample timestamp and receiver wall clock,
not proof that the sender is live or that its clock is correct. A replay whose
timestamp is still within the threshold can count as fresh, and clock skew can
make a sample appear fresher than it is. Receiver restart does not reset that
persisted timestamp. This is not a sender pause acknowledgement. Existing
queued jobs, including clears queued before a window or while fresh, remain
ordered and deliverable even if they later become stale; in-flight or uncertain
attempts cannot be retracted. Operator-side recipient ordering and clock
synchronization remain necessary.
Unlike the dashboard's in-memory freshness tracker, which starts unknown after
a receiver restart, reconciliation uses the persisted sample timestamp; the
two views can temporarily differ. A direct Go caller that enables receiver
suppression without attaching an effective freshness threshold fails closed
for newly reconciled clears.
The existing checkpoint limits (1,024 jobs and 8 MiB) apply to the entire
fanout. If insufficient space remains, the transition is not partially
committed and retry must wait for queued jobs to drain. An individually
oversized fanout cannot drain; reduce event/configuration size and resolve
the incompatible checkpoint under an explicit operator migration.

Enabling receiver suppression on an existing nonempty legacy alert checkpoint
is rejected; settle existing incidents and explicitly archive that checkpoint
before enabling it. An empty legacy checkpoint can be adopted. Preserve the
checkpoint and its `.lock` file, and run only one process for the runtime
directory. The maintenance lock excludes other maintenance owners, but not
older or non-maintenance processes using the same alert state. Removing the schedule
after a maintenance checkpoint was created causes startup to fail closed;
restore the schedule or settle pending notifications and explicitly archive
the checkpoint and lock before returning to ordinary alert operation.
Changed recipients, mail settings, webhook destinations or detector
configurations also fail closed.
Window decisions use the receiver's wall clock, not sender sample timestamps.
Attempts are gated immediately before transport initiation; a window beginning
after that check cannot retract the attempt.

An ordered queue alone cannot order effects at an arbitrary recipient.
For example, an endpoint can accept a clear, return an error while continuing
work, then accept the retried clear and a later raise before applying the
original clear. The recipient finishes cleared even though the detector is
active. Webhook IDs are supplied; command and email recipients have no
Ashtray-provided idempotency key. Ashtray cannot enforce deduplication or ordered
application by recipients. Consumers requiring ordered effects must provide
their own deduplication and ordering guarantees.

The Go package contains a standalone durable reconciliation checkpoint for
other uses. It is **not used by receiver alert delivery or the dashboard**.
It preserves uncertain claims rather than discarding or automatically retrying
them, and requires authoritative proof to resolve them. Consequently it can
block indefinitely; it is not an at-least-once delivery implementation on its
own. Receiver suppression uses the existing alert checkpoint instead.

At each cycle start an active window skips the selected measurement without
emitting a fabricated sample. In-flight work is not interrupted; a window
starting between the check and probe launch cannot stop that cycle. No
recovery is inferred from the gap. After the end, the next scheduled cycle
resumes normally.

When configured and the dashboard is enabled, `/maintenance` shows current
schedule status for selected targets, not target health or proof a probe has
stopped. It uses dashboard authentication when configured. Protect the
dashboard and use TLS where appropriate; without dashboard authentication the
page is publicly accessible to dashboard clients.
