# Dashboard layout and reload

For Ashtray YAML/JSON configurations, the Go dashboard supports a bounded
subset of legacy layout settings. `examples/custom_layout/config.yaml` points
`apps.graphsrv.layout_config_file` at `examples/custom_layout/layouts.yaml`.
Review the example's targets before starting it, and run from the project
root because its layout path is relative:

```sh
./ashtray-go --home examples/custom_layout start --no-fork
```

See the [Ashtray compatibility matrix](ashtray-compatibility.md) for the
supported graph and layout subset. The Go dashboard does not require graphsrv.

## Reload

For a running Go `start`/`restart` using Ashtray YAML/JSON configuration, send
`SIGHUP` to the running process (the foreground process or the daemon PID).
The supported in-place changes are:

- The `interval` of built-in Ashtray `fping` probes, either on the probe or its
  named fping plugin. The normal probe override takes precedence over the
  plugin default. This also works without a dashboard.
- With a dashboard enabled, the vodka plugin's
  `apps.graphsrv.layout_config_file`, including removing it to restore the
  default layout. The surrounding `apps.graphsrv` configuration must already
  exist and remain unchanged.

The Go runtime parses the candidate configuration, checks for unsupported
changes, and validates the new layout before publication. Invalid configuration,
unsupported changes, or an unreadable or invalid replacement layout are
logged; none of that candidate's changes are published. Intervals are
published as one snapshot; individual probes adopt it after a cycle completes.
An in-progress measurement or already scheduled wait is not interrupted, so
probes need not switch simultaneously. No listeners, storage, probe processes,
or application process are replaced, so there is no bind/storage handover or
destructive rollback.
If shutdown is observed before publication, the reload is discarded; a reload
concurrent with shutdown may instead complete first. Signals may be coalesced.
Reload reads happen synchronously and may delay shutdown while the filesystem
is unresponsive. Use regular files and atomic file replacement for updates.

The existing layout-file watcher also applies valid changes to the currently
configured layout file on overview, detail and Live page/fragment requests,
independently of `SIGHUP` and even when the main configuration has unaccepted
edits. An invalid or missing layout file leaves the last working layout
visible; failures are logged, and subsequent requests retry. File-change
detection uses file identity, size, and modification time.

For standalone Ashtray YAML/JSON configurations consisting only of built-in
fping probes routed exclusively to a dashboard with the default layout,
`SIGHUP` also supports replacing the runtime to change targets, probe settings
and dashboard configuration. The listener address, dashboard output identity,
runtime directory, PID file, authentication, logging and plugin paths must
remain unchanged. Extra outputs, other probe types, maintenance, incident or
timing diagnostics, and custom layouts are not eligible for replacement.
Changes outside this scope are rejected; existing in-place interval and layout
reloads remain available for other configurations.

For Ashtray `start` and `restart`, `--dashboard-listen` overrides the file's
dashboard bind address and remains effective during replacement. Without that
override, changing the file's bind address requires a restart. The
`--dashboard-auth-file` override remains in effect and is revalidated; the
dashboard TLS certificate and key supplied on the command line are loaded
once at startup and are not reread by reload.

Replacement validates the parsed candidate, executable paths and dashboard
authentication while the old runtime runs. It retains the listening socket,
stops and waits for the old runtime, revalidates, then starts the candidate.
Dashboard and probing are briefly unavailable, and process-local history and
readiness state are reset. If startup or the reloaded runtime fails, the
previous in-memory configuration is restarted; failed rollback is logged and
retried every second until recovery or shutdown. Only the immediately previous
configuration is retained. Executable and authentication files are not
snapshotted and must remain available for rollback. Probe subprocess and
network side effects before failure cannot be undone. If HTTP shutdown times
out, the process exits with an error rather than risking simultaneous runtime
ownership. Translation
warnings are logged; options merely warned about remain unsupported.

Native standalone SmokePing has a separate, restricted
[restart-and-rollback reload](smokeping-compatibility.md#native-standalone-reload).
Sender/receiver, auto-configuration, and standalone `serve` do not support
`SIGHUP` main-configuration reload; they log a warning and require a restart.
Their existing automatic layout-file or sender refresh behavior is separate.
Quiet logging may suppress reload messages.

For the supplied systemd service or a named Docker container, respectively:

```sh
sudo systemctl kill --kill-whom=main --signal=HUP ashtray.service
docker kill --signal=HUP ashtray
```

These commands confirm signal delivery, not reload success. Check the service
or container logs for acceptance, rejection, or rollback; the supported
configuration and downtime limits above still apply.
