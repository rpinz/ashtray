# Go migration backup and rehearsal

This runbook prepares a reversible, offline copy of persistent state. It does
not translate schemas, compare application output, switch traffic, or promote
the Go preview to production. Keep the existing runtime available until
the application-level parity and rollback gates have been approved.

The Ashtray rename changes configuration keys, environment variables, default
paths, metrics and persistent state names. Existing deployments must update
their configuration and explicitly migrate any old-named state while stopped;
the transfer helper copies files but does not rename them.

## What to preserve

Inventory every configured state root before stopping services. A snapshot of
the Ashtray home includes files beneath that directory, including its
configuration, Whisper `.wsp` files stored there, SmokePing receiver journals
(`ashtray-smokeping-master-*.journal`), sender spool
(`ashtray-smokeping-slave.spool`), and durable alert state under
`ashtray-smokeping-alerts/`. Preserve `ashtray-local-maintenance/`,
`ashtray-sender-maintenance/`, `ashtray-receiver-maintenance/`, and
`ashtray-public-status/` together with
their checkpoint and lock files whenever present. Coordinated sender and
receiver state must remain paired with their original schedules, identities,
credentials, sender spool, receiver journal, and data. Snapshot each additional configured root
separately, such as a sender cache, SmokePing `datadir`, raw-log directory, or Whisper
directory outside the home. A journal's pending batch must remain paired with
the RRD/raw-log files it names. Also back up any credentials or external
configuration required to reconnect to remote outputs using the site's
approved secret-handling process.

For an opt-in Perl sender export, separately inventory the file named by
`ASHTRAY_PERL_SENDER_EXPORT_CONFIG`, native sender assignments, distinct
sender secrets, receiver TLS material, and the sender-side binary and data
paths. The export file may live outside the home and is not included unless
its root is explicitly backed up. Protect these files and restore the export
file as an owner-private regular file; the transfer helper does not identify
or reassert permissions on an arbitrary externally named configuration file.
Only the documented homogeneous FPing or FPing6 export is supported; other
assignments require a supported local configuration or a separate migration
decision. See the [distributed contract](smokeping-compatibility.md#distributed-contracts)
before choosing a migration path.

The archive and checksum contain the selected root's full contents and may
include secrets; the helper creates them with owner-only permissions. Store
them on access-controlled storage, retain the checksum beside each archive,
and do not treat a checksum as proof of who created an archive. Only restore
archives from a trusted source.

## Stop writers and rehearse

Stop all existing and Go services, schedulers, and any other process that can
write to the inventoried roots. Check service status and process lists; the
script's PID-file check covers only `ashtray-go.pid` and `ashtray.pid` directly
inside the selected root, not arbitrary services or custom PID-file paths.
Do not continue while any writer is active. Set the required acknowledgement
only after this manual verification:

```sh
# Replace these example unit names with the actual units in your deployment.
sudo systemctl stop ashtray-legacy.service
sudo systemctl stop ashtray-go.service
sudo systemctl --no-pager status ashtray-legacy.service ashtray-go.service
```

Create a protected backup directory, then rehearse one root at a time. The
work directory must not already exist, and its parent must exist:

```sh
sudo install -d -m 0700 /var/backups/ashtray-rehearsal
sudo env ASHTRAY_STOPPED=1 ./Ctl/maintenance/state-transfer.sh \
  rehearse /var/lib/ashtray /var/backups/ashtray-rehearsal/home-run-1
```

The rehearsal leaves its archive, checksum, and restored copy in the chosen
work directory. It compares paths, symbolic links, and regular-file contents;
it does not start either application or validate database compatibility. Repeat
for every external state root. Review the retained artifacts, then remove
them using the site's retention process when they are no longer needed.

## Backup, restore, rollback

Use a unique archive name for each root and preserve both the archive and
`.sha256` sidecar:

```sh
sudo env ASHTRAY_STOPPED=1 ./Ctl/maintenance/state-transfer.sh \
  backup /var/lib/ashtray /var/backups/ashtray-home-2026-12-12.tar.gz
sudo env ASHTRAY_STOPPED=1 ./Ctl/maintenance/state-transfer.sh \
  restore /var/backups/ashtray-home-2026-12-12.tar.gz \
  /var/backups/ashtray-rehearsal/home-restore
```

Restore verifies the sidecar before extracting to a sibling staging directory.
It refuses an active PID recorded in a selected destination's known PID files.
When replacing an existing destination, it first moves that directory to a
timestamped `.rollback.*` sibling and retains it; it never deletes the old
copy. If the new directory cannot be installed, it attempts to put the old
directory back. Keep the original archive and rollback directory until the
application-level validation and rollback window are complete.

Extraction requests the archived modes but assigns files to the account
running the restore. Filesystem ACL defaults can alter those modes; the helper
reasserts owner-only permissions for receiver journals, sender spools, PID files, and durable
alert, maintenance, and public-status state, including checkpoint locks. It rejects symlinks
within those private state directories. Review the restored tree's ownership and permissions before
starting anything. Set host ownership to the container's runtime UID/GID (1000
in the preview image), keep alert/journal state owner-private, and mount every
required state root at the path expected by the tested configuration. Do not
mount two Ashtray instances against the same writable journal, RRD, Whisper, or
raw-log root.

### Rolling back an opt-in Perl sender export

Stop the receiver and affected senders before restoring their matched
configuration, journals and data. A restored export file can have an older
`generation` than one already received by a Perl sender. In that case the
receiver returns `OK` rather than the restored configuration, so the sender
may continue using its newer configuration and binary. Do not assume restoring
the file reconfigures or stops a sender.

Restore the matching native target and probe configuration too, including any
exported FPing `sourceaddress`. Confirm that the restored source is available
on the sender and routes through the intended network. Perl can ignore this
setting when its sender binary does not advertise `-S`; check the actual
sender binary rather than assuming the receiver can enforce it.

To distribute the restored settings, choose a generation greater than every
generation previously served to the affected sender, even across backups and
rollbacks. Record that high-water mark outside the rollback set; the protocol
does not enforce or recover it. Update the restored owner-private export file,
confirm that the restored binary and data paths exist on the sender and are
protected. Verify the signed configuration and intended targets using a
disposable receiver and sender on isolated copies; stop both before starting
the designated receiver and senders. Retain the replaced state and verify
journal and queue continuity before resuming normal operation. If the
high-water mark or sender state is unknown, keep the affected sender stopped
until it is reconciled. The Perl protocol does not prevent replay of a
previously signed configuration.

When rolling back the receiver binary, verify that the retained version
supports every exported probe family and sender setting. In particular, a
version predating FPing6, `sourceaddress`, or `tos` export cannot serve
assignments using those settings; raising the generation does not add those capabilities.
Keep affected senders stopped until a compatible receiver and matching
configuration have been rehearsed.

## Updated Go MVP target paths

The current `examples/go_mvp/smokeping.conf` groups formerly top-level
targets under `Pings/` and `DNS/`. On a stopped, backed-up copy of the
example's data directory, move the six ICMP RRDs (`cloudflare`, `google`,
`ronpinz`, `ronpi`, `beanops`, and `hi3`) into `Pings/`, and move
`cloudflare_dns.rrd` and `google_dns.rrd` into `DNS/`. Move the dated
`cloudflare.*.csv` raw logs into `Pings/` as well. Keep filenames unchanged,
preserve ownership and permissions, and do not overwrite existing destination
files. The `websites/`, `tcp_probe`, and `trace_probe` paths are unchanged.

Update public-status selections, filters, and other configuration references
to the new target paths. Public status starts unknown for the renamed streams
until new measurements reconfirm it. If the example was customized with
senders, alerts, or additional state, reconcile their identities and pending
journals separately before switching; do not assume renaming RRDs alone
migrates those features. Verify the moved archives and the new configuration
before restarting, and retain the original backup for rollback.

## Staged cutover gates

1. Verify the tagged binary/image, checksums, provenance, supported CPU/OS and
   glibc ABI, and matching plugin build contract in
   [Go preview releases](go-preview-release.md).
2. Keep all existing and Go writers stopped while taking final backups of every
   state root. Verify each archive checksum before restoring it to a new,
   isolated destination.
3. Run `./Ctl/ci/acceptance.sh` and the explicitly required browser/container
   and optional-tool suites for the deployment. These tests are evidence only;
   review the capability-by-capability retained-contract ledger in
   [`parity.md`](parity.md) and resolve every release gate separately.
4. Validate configuration, file ownership/modes, receiver-journal replay,
   alert-state compatibility, RRD/Whisper history, and raw-log continuity in a
   disposable environment. Compare dashboard/history and probe outputs over a
   soak period long enough to cover the configured intervals and retention
   rollups.
5. Define and rehearse the rollback owner, trigger, and exact restore commands.
   Never let both runtimes write to the same state concurrently.
6. Promote only after the project owner approves all parity and operational
   gates. This repository change does not perform that promotion.
