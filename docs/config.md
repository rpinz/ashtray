# Configuration

The Go preview accepts either Ashtray YAML/JSON or a supported native
SmokePing configuration. These formats are distinct.

## Ashtray YAML/JSON

Point `--home` at a directory containing exactly one of `config.yml`,
`config.yaml` or `config.json`:

```sh
./ashtray-go --home /path/to/config-and-runtime start --no-fork
```

The configuration defines probes, outputs and their routing. See
`examples/standalone_dns/config.yml` for an Ashtray configuration and the
[Ashtray compatibility matrix](ashtray-compatibility.md) for supported settings
and differences. The example targets public addresses; replace them with
authorized targets before starting. Its legacy-shaped dashboard settings
are interpreted by Go's bounded compatibility layer, not by Vodka or graphsrv.

## Native SmokePing configuration

Select a native configuration explicitly:

```sh
./ashtray-go --smokeping-config /path/to/smokeping.conf --check
./ashtray-go --home /path/to/runtime \
  --smokeping-config /path/to/smokeping.conf start --no-fork
```

Without `--home`, native mode uses `ASHTRAY_HOME` if set, otherwise the
configuration directory. `--check` is specific to native configuration and
does not run probes. See `examples/go_mvp/smokeping.conf` and the
[SmokePing compatibility matrix](smokeping-compatibility.md) for supported
directives, distributed configuration and explicit exclusions.

Configure storage paths and external probe programs for the environment in
which the service runs. Protect credentials and restrict dashboard and
metrics access; see [release and deployment](go-preview-release.md) and
[public status](public-status.md).
