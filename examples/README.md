# Examples

Review targets and paths before running an example. Several configurations
send measurements to public hosts. Use only destinations you are authorized
to probe.

- `go_mvp/`: native SmokePing-style configuration, TCP probe helper and
  example public-status configuration.
- `go_dualstack/`: paired IPv4/IPv6 history configuration.
- `go_plugin/`: Go probe and output plugin.
- `standalone_dns/`, `custom_layout/`, `mtr/` and `geth/`: Ashtray-format
  configurations used by the Go dashboard and compatibility tests.
- `rrdtool/`: Ashtray YAML that writes average latency to one RRD per host.
  Requires `rrdtool` and a writable data directory.

See `docs/quickstart.md` and `docs/examples.md` for Go usage.
