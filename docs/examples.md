# Go preview examples

Examples are in the repository's `examples/` directory. Review targets and
paths before running them: some configurations contact public hosts.

- `go_mvp/smokeping.conf`: native SmokePing-style configuration with ICMP,
  DNS, HTTP, TCP and traceroute targets. See the [quick start](quickstart.md).
- `go_mvp/public-status.example.json`: opt-in public status configuration
  for the root native targets; see [public status](public-status.md).
- `standalone_dns/config.yml`: Ashtray YAML with an fping probe and dashboard.
  The Go implementation supports a bounded subset of the legacy web settings;
  see [Ashtray compatibility](ashtray-compatibility.md).
- `custom_layout/`: Ashtray YAML and dashboard layout; see
  [layout and reload](layout.md).
- `go_dualstack/`: paired IPv4/IPv6 history; see
  [dual-stack comparison](dual-stack-comparison.md).
- `go_plugin/`: a Go probe and output plugin; see [development](dev.md).
- `graphite/`, `rrdtool/` and `whisper/`: Ashtray-format output configurations
  for the corresponding Go outputs.
- `distributed_dns/` and `distributed_shared_graph/`: ZeroMQ and legacy web
  configurations; see [Ashtray compatibility](ashtray-compatibility.md).

For supported distributed modes and their trust boundaries, consult the
[SmokePing distributed contracts](smokeping-compatibility.md#distributed-contracts)
and [migration runbook](migration.md).
