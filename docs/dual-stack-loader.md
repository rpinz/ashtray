# Native dual-stack pair loader

`app.LoadSmokeDualStackComparisons(filename, cfg)` reads an explicitly selected
JSON file against an already loaded native application `Config`. An empty
filename opts out. There is no implicit default filename, target discovery,
DNS lookup, probe execution, archive creation, or modification of `cfg`.

Native configuration enables this loader only with an explicit Go-only setting:

```text
*** General ***
datadir = /var/lib/ashtray
# Optional: omit this line to leave comparison behavior disabled.
dualstack_file = pairs.json
```

`General.dualstack_file` is resolved relative to the **main native configuration
file's directory**, including when the setting appears in an included file.
It is not resolved against `datadir`, the runtime home, or the working directory.
Only clean relative paths of at most 4,096 bytes and 32 components are accepted.
Components allow ASCII letters, digits, dot, underscore, and hyphen; absolute
paths, empty components, `.`/`..`, escapes, and symlink components reject.
Directory-relative file descriptors anchor traversal to the configuration
directory, and the final file is also opened without following symlinks.
Omitting the setting is the native opt-out; an explicitly empty setting rejects.

```json
{
  "pairs": [
    {
      "name": "edge",
      "ipv4": {"target": "Network/v4", "sender": "local"},
      "ipv6": {"target": "Network/v6", "sender": "agent6"}
    }
  ]
}
```

Paths are exact, slash-separated native target paths, not filesystem names or
web source IDs. Path components and pair/sender names accept only ASCII letters,
digits, `_`, and `-`. Sender selection is mandatory on both members. `local`
is the reserved local-measurement identity; remote selections use the actual
configured sender name, **never** its display label.

The file must be a regular, non-symlink file of at most 64 KiB, containing one
JSON object and 1–64 pairs. Unknown fields, duplicate object keys (including
case aliases), repeated pair names, repeated archive pairs, excessive nesting,
trailing JSON, traversal components, unknown paths, and unassigned senders
are errors. Pair/sender names are bounded to 128 bytes and native paths to
4,096 bytes. An explicit empty pair list is an error; use an empty filename
to disable the feature.

## What is validated

This initial adapter supports **native FPing/FPing6** measurements. Other probe
types explicitly reject: some can measure a URL, secondary destination, or
remote vantage point that a target's `Host` alone does not establish.

Each member must have:

- A matching `SmokeTargets` identity and a fixed literal host of the requested
  family, excluding IPv4-mapped IPv6. Names are never resolved.
- A matching `SmokeRRD` entry with matching ping count, positive step, fixed
  `.rrd` filename, and AVERAGE history. Dynamic target/address files reject.
- Matching `SmokeSenderConfigs` host, step, and compatible family settings.
- For `local`, a matching actual native local probe and its RRD output binding.
  An archive belonging to a `nomasterpoll` target does not establish a local
  measurement.
- For remote measurements, a configured native or receiver sender and an
  explicit assignment in `SmokeTargetSlaves` for that target.

Output members retain the native source ID, with `~sender` appended only for
remote archive selection. Their `Host` and `Address` come from the validated
configuration, not from caller-provided address claims. Sender names remain
actual identities even when a different display name is configured.

The loader never renames archives, changes RRD schemas, or adds target-tree
nodes. Hidden targets may be explicitly selected, but the web comparison
navigation still suppresses pairs containing hidden members or hidden remote
parents. Hiding remains navigation policy, not authorization.

On configuration reload, re-run the loader. Changed addresses must agree across
target, assignment settings, and (for local measurements) probe configuration.
The result is a fresh identity snapshot; previous results are not updated in
place. Existing archives and their historical contents remain untouched:
the RRD does not provide per-interval address provenance, so a current configured
address is not proof that all historical samples used that address.

## Application integration

The native main/dashboard loader reads the optional file **after** native target
translation and target filtering, storing results in
`Config.SmokeDualStackComparisons`. Invalid files or references are configuration
errors with `General.dualstack_file` context. Every selected member must survive
filtering. Sender-only translation does not read the file or create comparisons.

The runtime configures local and assigned-sender archive history, then registers
these comparisons on the dashboard. Normal dashboard navigation and its
authentication wrapper serve both the links and the comparison/history route.
No new listener, public endpoint, or bypass is introduced.

`configureHistory` derives `RemoteSmokeTarget.SenderIdentity` from the canonical
`localSource~actualSender` archive source, independently of
`remoteSmokeOutput.sender`. `RemoteSmokeTarget.Sender` retains the display label
for legacy views; the comparison validator checks only `SenderIdentity`.
Other callers registering remote history must explicitly set `SenderIdentity`;
display labels are never accepted as an identity fallback.

Changes to pair files require loading the native configuration again and
restarting the process; this work does not introduce live native configuration
reload. Removing the setting then restarting removes comparisons without
changing probes or archive contents. See the
[optional loopback example](https://github.com/rpinz/ashtray/blob/main/examples/go_dualstack/smokeping.conf), where the
setting is commented out by default.
