# Opt-in dual-stack SmokePing comparison

The Go dashboard exposes an opt-in comparison view over two existing
SmokePing history archives. To enable it in native configuration, add
`dualstack_file = pairs.json` under `*** General ***`; this Go-only setting is
absent by default. The JSON file explicitly names existing IPv4 and IPv6 target
paths and their senders. See [the file format and limits](dual-stack-loader.md)
and the [optional loopback example](https://github.com/rpinz/ashtray/blob/main/examples/go_dualstack/smokeping.conf).
The presence of a JSON file alone never enables comparisons.

The application validates pairs after translating native targets and registers
them with `Dashboard.ConfigureSmokeDualStackComparisons` after configuring
history. The IPv4 and IPv6 members must
refer to distinct, already configured history identities (`Source` and
`Host`) and each must include its sender identity and destination address.
For local archives, `Sender` must be the reserved identity `local`
(`SmokeDualStackLocalSender`), not a caller-chosen machine label. Remote
archives require an exact, nonempty registered `RemoteSmokeTarget.SenderIdentity`
other than `local`. The separate `RemoteSmokeTarget.Sender` display label
cannot establish or override identity. Identities are checked at registration
and again before rendering.
The view fetches each archive independently and shows separate latency, loss,
and latest-state results. A history-fetch error, missing sample, or unknown
loss remains **unknown** for that family. Positive packet loss is displayed
as loss for that family. No family fills the other's gaps, and no combined
health value is calculated. Chart times use UTC and each family's latency
scale is independent; packet loss uses a 0–100% scale. Points mark archive
interval ends and loss bars cover the corresponding intervals.

## Address selection

The comparison API accepts only literal IP addresses and checks that each
address matches both its declared family and the registered measured archive
`Host` (equivalent IPv6 spellings are accepted; IPv4-mapped IPv6 is rejected).
Hostname-based archives are not accepted: an unrelated literal address cannot
be supplied as metadata to claim their family or measured destination.
This deliberately avoids the system
resolver's address ordering and avoids an implicit IPv4-then-IPv6 fallback.
Use the native typed SmokePing probes with their explicit family selection
(for example, FPing `protocol = 4` or `protocol = 6`) and keep the chosen
destination pinned for each family. If names are resolved before probing,
resolve and pin each family independently with the literal destination as
the measured archive host outside this comparison view; do not
silently reuse the other family's answer. The address shown by the view is
the configured destination, while `Source` and `Host` continue to identify
the archive. Existing RRD schemas and address-derived archive identities are
not changed.

Configured comparisons appear as dashboard overview cards with a **Compare
IPv4 / IPv6 history** link, including on the refreshing dashboard fragment.
The link opens the comparison in the dashboard history panel; without HTMX it
opens a standalone page with a dashboard return link. Comparisons are omitted
from navigation when the comparison or either member is hidden, including a
remote member whose local parent is hidden or outside the selected hierarchy.
Links retain the selected hierarchy. All routes use the existing dashboard
authentication wrapper; hiding a target remains a navigation policy, not an
additional access-control mechanism.

An unavailable IPv6 stack, missing IPv6 history, or failed IPv6 measurement
is not evidence of IPv4 health and is not converted into zero loss: IPv6 stays
unknown or shows its own measured loss. The same applies in reverse.

## Measurement boundary

Pairs select already configured independent **native FPing/FPing6** targets;
they never create probes, choose destination addresses, or alter schedules.
Each target must already have a fixed family-matching literal host, matching
measurement/archive settings, and either a local probe or an explicit configured
remote sender assignment. Other probe types reject rather than claiming that
their potentially different destination or vantage point is established.

The native main/dashboard loader reads the optional file; sender-only
configuration translation ignores it because senders can have only a subset
of a pair's targets and do not own the combined dashboard. Filtered dashboard
configurations must still contain every explicitly referenced member or loading
fails. There is no equivalent legacy Ashtray YAML setting and no DNS fallback.
