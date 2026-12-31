# Native SmokePing presentation compatibility

This compares the reference `SmokePing/lib/Smokeping.pm`,
`Smokeping/Graphs.pm`, `Smokeping/Info.pm` and `Smokeping/sorters/*.pm`
with the Go native parser, RRD fetcher and HTMX dashboard. It does not claim
CGI, SVG image, or optional Vodka/graphsrv route compatibility. SmokePing
reference fixtures are optional and are not included in this checkout.

Both layouts apply the selected Solarized theme to graphs, overriding configured
RGB colors in the rendered view. Configuration values remain in the markup;
thresholds, labels, graph data and borderless behavior are unchanged. Series
and threshold colors are assigned from the theme palette and can repeat.

## Presentation options

| Native option | Bundled meaning | Go behavior |
|---|---|---|
| `template` | CGI page template | Ignored with warning; HTMX templates replace it. |
| `charset` | Page character set | UTF-8 only; other values rejected. |
| `htmltitle` | Put graph title in page instead of image | HTML headings always used; `no` warns. |
| `graphborders` | RRD image border/background | `no` removes native chart SVG borders; with no color overrides it also makes SVG backgrounds transparent, matching Perl's color-option precedence. `yes` retains the Go chart frame. HTML/CSS framing is not pixel-identical to RRDtool. |
| `literalsearch` | Literal rather than regex menu search | Supported; regex uses Go RE2, not Perl regex. Search matches visible label/title. |
| `colortext`, `colorborder`, `colorbackground` | RRD font/frame/background colors | Lowercase six-digit RGB values are retained in native graph markup, but Solarized views supply the displayed text, frame and background colors. HTMX/CSS chart geometry and surrounding page styling do not reproduce the RRDtool image frame exactly. |
| `overview.width`, `height`, `range` | Overview image dimensions and age | Supported for eligible single-target RRD overviews. Dimensions are bounded; overview loads asynchronously and falls back to live data on error. |
| `overview.max_rtt` | Limit median values, in seconds | Supported for local, sender, and multihost RRD overviews and single-target live fallbacks: medians above the limit become gaps while statistics retain the original data. Deviation bands (or live ranked-reply bands) at those intervals are omitted. Zero disables the limit. |
| `overview.median_color` | Local median color as lowercase `rrggbb` | Supported for eligible single-target local overview history and its live fallback. Sender overview medians use the sender's configured color; multihost overviews use their separate palette. |
| `overview.strftime` | Local-time image caption | A bounded, numeric strftime subset renders a UTC HTML caption for eligible single-target overviews. This differs from earlier Go versions, which used local time. |
| `detail.width`, `height`, range table | Graph size and labeled ages | Supported, bounded; ranges are selectable individually or in a lazy-loaded comparison. Widths 10–4096 also control RRD interval consolidation; widths below RRDtool's 10-pixel graph minimum retain the Go fetch behavior. |
| `detail.unison_tolerance` | Exclude windows whose max median is outside the factor around the median of window maxima | Supported as a loaded-chart comparison approximation. Go uses numeric ordering, excludes unknown medians and includes ranked replies in graph scale; it does not reproduce Perl's RRD graph-width sampling, 1.2 headroom or cached/static scales. Shared scale is optional. |
| `detail.max_rtt` | Cap scale in seconds | Supported for detail history as a clipped scale; original interval statistics and inspection remain unchanged. The uncapped Go scale is based on ranked replies as well as medians and does not reproduce Perl's 1.2 headroom. Zero disables the cap. |
| `detail.logarithmic` | Logarithmic axis | `yes` enables a logarithmic scale with the bundled Perl 0.1/1 ms floor choice and RRDtool's adjustments when the upper limit is at or below the floor. Zero and sub-floor values render at the floor; unknowns remain gaps and statistics retain original values. Shared comparison scales use the same logarithmic mapping. `no` retains Go's zero-based linear default; Perl's graph code may choose a positive lower bound even for the literal `no`. Graph ticks and the uncapped upper scale remain approximations. |
| `detail.nodata_color` | Background color when loss is unknown | Accepted as lowercase `rrggbb` on detail latency and loss plots; themed views use their neutral missing-data color. Without it, latency background remains unchanged. |
| `detail.loss_background` | Color plot background by loss | Supported with bundled default or configured loss thresholds; themed views use Solarized shades. Unknown loss uses `nodata_color` when configured. Threshold zero has no background; if the first threshold is positive, it shades even zero loss. |
| `detail.strftime` | Local-time image caption format | The same subset renders a UTC HTML caption on detail graphs, using the requested end time when anchored. Earlier Go versions used local time. |
| `detail.loss_colors` | Loss thresholds and legend | Supported for detail median colors, legend and optional backgrounds, with up to 64 rows: unique nonnegative decimal thresholds at most 1e9, lowercase six-digit RGB and bounded labels. Thresholds above the ping count are ignored; unknown or unclassified loss retains the neutral median line without a palette color. The parser accepts a bounded subset of Perl's grammar. |
| `detail.uptime_colors` | Dynamic-address uptime backgrounds | Supported for local dynamic targets with a regular `.adr` file, using the default palette or up to 64 custom rows with unique nonnegative decimal thresholds at most 1e12, lowercase six-digit RGB and labels up to 120 bytes. Thresholds apply to RRD uptime in seconds; unknown and unclassified values are uncolored. Loss backgrounds suppress uptime backgrounds and `nodata_color` overlays them. Go colors width-bounded history intervals rather than Perl's graph sampling. Where detail width is at least 10, the latest uptime in days uses RRDtool graph `LAST`; narrower or unconfigured widths omit the readout. Dynamic sender assignments remain unsupported. |
| `multihost.colors` | Palette for multihost series | Supported as 1–32 space-separated lowercase hexadecimal RGB colors, cycling over local and sender members in configured order on overview and detail overlays. Go assigns colors even when a member's history is unavailable; Perl skips unreadable files before assigning colors. Go rejects Perl's non-hex letters and retains its previous palette when unset. |
| `hierarchies.<name>.title` and target `parents` | Alternate hierarchy selector and links | Named virtual trees link to physical targets without additional probes or RRDs. Selection persists across group navigation, HTMX refresh and search. Unknown hierarchies and ambiguous physical-link collisions reject; Perl's collision winner depends on hash traversal. Tree siblings sort by name rather than native `_order`. |
| `charts.menu`, `title`, chart `menu`, `title`, `sorter`, `format` | Sorted top-N graph pages | Supported for the four bundled sorters and bounded numeric formats; see below. |

`Targets.menu`, `title`, `remark` and inherited `hide` feed the Go tree;
remarks are escaped text. Sender display names are linked to separate live
and RRD history views. Explicit multihost comparisons overlay their medians.
Overview
groups are sorted by source and group name, not necessarily native `_order`.
Hiding controls presentation, not authorization.

Caption formats support `%%`, `%Y`, `%y`, `%C`, `%m`, `%d`, `%F`, `%H`,
`%I`, `%M`, `%S`, `%j`, `%u`, `%w`, `%U`, `%W`, `%G`, `%g` and `%V`, with
printable literal text. Formats are limited to 256 bytes, expanded captions
to 1,024 bytes, and unsupported directives are rejected. Captions are escaped
text, not HTML; they do not execute Perl.

## Graph values, intervals and limitations

* Native detail uses AVERAGE RRD median, loss and ranked ping data sources,
  draws paired rank bands when at least three pings are configured, and
  colors the median by loss. Go plots available rank pairs and median, with
  a separate loss plot; configured loss colors also apply to median lines.
  Without a configured palette, Go retains its existing default median color. Both use a
  zero lower bound in the ordinary linear case. Go uses the maximum of
  available median **and ranked ping** values, or a synthetic 1 ms scale
  when the maximum is zero or no latency is available.
* RRD overview and multihost plots show median lines and per-interval
  population-standard-deviation bands, with average reply deviation and the
  ratio of average median to average reply deviation. Like the bundled Perl
  graph's CDEF, unknown reply slots contribute zero. A missing median remains
  a gap, and `overview.max_rtt` masks display rather than statistics. Live
  fallback retains its ranked-reply visualization.
  Native detail prints average, maximum, minimum and last median and loss,
  standard deviation and ratios; overview prints average median, loss,
  standard deviation and ratio. Go detail, embedded range graphs and historical
  single-target overviews now expose average/minimum/maximum/final median and
  loss, population standard deviation of interval medians and average
  median divided by that deviation. Configured-width detail views also show
  RRDtool graph average/minimum/maximum/last median and loss, plus graph mean
  divided by separately fetched median deviation. Undefined deviation and
  ratios are shown as unknown rather than Perl's zero fallback. `Info.pm` separately
  uses MIN/MAX archives for its extrema; this is not a Go dashboard API.
  The web multihost model overlays available medians and deviation bands on a
  shared time/latency scale and links to individual loss/distribution histories.
* The statistics table summarizes **every fetched AVERAGE interval**, not
  the sampled inspection points. All fetched intervals have equal weight;
  unknown median and loss values are excluded independently, with each
  metric's known interval count shown. Latency and deviation use milliseconds;
  loss is a percentage, preserving zero and 100%. Minimum/maximum are extrema
  of those consolidated intervals, not original observations from MIN/MAX
  archives. Standard deviation matches the population calculation in
  `RRDhelpers::get_stddev`; it is not variability of individual replies.
  The ratio is dimensionless and undefined when deviation is zero or data
  is unavailable; unrepresentable ratios also remain unknown.
  Overview's average **per-interval reply** deviation and associated ratio
  are separate from the explicitly labeled median-interval variability table;
  configured-width overviews obtain these two figures from RRDtool graph
  statistics, whose end-boundary handling can differ from exported intervals.
  Configured-width overviews use RRDtool width-consolidated intervals; band
  geometry does not reproduce every RRDtool area-rendering detail.
* Go represents RRD unknowns with NaN, preserves zero and 100% loss, does not
  connect median lines over unknown intervals, and shows unknown loss
  separately from zero loss. Latest means the final returned interval, even
  when unknown, not the most recent earlier non-unknown value. Inspection
  exposes at most 2,048 evenly sampled intervals with timestamps, median and
  loss; it does not expose every interval in larger results.
* Detail history and overviews without a usable configured width use
  `rrdtool fetch ... AVERAGE`; configured-width detail graphs, comparisons and
  overviews use `rrdtool xport --maxrows` to select and consolidate intervals.
  Detail's original statistics retain the separately fetched AVERAGE intervals;
  the additional RRDtool graph statistics follow graph boundaries, which can
  differ from the plot and fetched intervals.
  The adapter validates regular
  timestamps, converts seconds to milliseconds and places timestamps at
  interval ends. One-row results retry with a longer window, up to ten years,
  so the displayed interval can exceed a requested zoom. A deterministic
  multi-archive Perl graph fixtures cover several widths, aligned and
  unaligned windows, older retained archives, and unknown reply slots. A
  second bounded RRDtool graph invocation computes the
  reply-deviation statistics using the same width and window; graph failures
  are reported through the overview's existing live-fallback notice.
  Complete cross-resolution parity is not established.
* Historical navigation supports configured ranges, bounded zoom and past end
  times, unlike the free-form native navigator. Comparison ranges share an
  anchor, but load separately; shared scale can change while loading. Direct
  history links work without JavaScript; comparison charts need JavaScript,
  with individual range links available as a fallback. Overview retains live
  samples if an RRD fetch fails. Neither loss/median labels nor sample times
  should be interpreted as sender health checks.
* SmokePing's detail code uses `last` as a sentinel for omitting RRDtool's
  `--end`; this defaults to the current time, not the RRD's last update.
  A stale-RRD graph fixture verifies that behavior. Go likewise ends default
  windows at the current clock time, or at the supplied past `until`; fetch
  alignment and the one-row retry can move the displayed boundaries.

## Latest-sample charts

The web model provides `SmokeChart{Menu, Title, Sorter, Format, Entries}` and
`Dashboard.ConfigureSmokeCharts`. `Dashboard.ConfigureSmokeChartHeading`
sets the section menu and title. The model accepts `StdDev`, `Max`, `Loss`,
and `Median`, with at most 1,000 entries per chart and 64 charts. Zero entries
uses the native default of three. Format is empty or one bounded floating
conversion (`%e`, `%E`, `%f`, `%F`, `%g`, `%G`, optionally one-digit width
and precision); literal percent signs must be `%%`. Other formats are
rejected rather than interpreted as arbitrary code. Timing values are in
seconds; loss is the number of missing replies.

The bundled sorters calculate population standard deviation of defined pings,
maximum defined ping, median and lost-packet count. Max, Median and Loss map
zero to rank -1; StdDev keeps zero. The dashboard preserves that ordering but
labels measured zero as zero. Unlike the native sorter's -1 sentinel, unknown
or absent measurements are listed separately, not ranked as measurements.
The dashboard can restore the last validated raw local and assigned-sender
RRD update into a separate chart-only cache at startup. The newest live or
persisted sample wins (live on ties); persisted entries are labeled and do not
become live dashboard or receiver samples. Unknown loss or invalid raw data
cannot be reconstructed and are not ranked. This is not Perl's sorter cache:
RRD updates need not coincide with Perl's cached sorter results. Sample
timestamps are shown and may be stale. Hidden targets are not shown; hiding
is not access control. The page links to existing targets instead of
generating CGI graphs.

Evidence: `internal/smokeping/config.go`, `internal/app/smokeping_config.go`,
`internal/app/history.go`, `internal/rrd/{output,smoke_history}.go`,
`internal/web/{smoke_history,smoke_overview,groups,search}.go`, and
`internal/web/templates/{smoke-history,overview-plot}.html`. Focused web
tests cover zero, unknown and 100% loss, small nonzero values, missing
intervals, overview fallback and non-JavaScript history links; they do not
establish pixel or all-archive equivalence.

Statistics evidence: `internal/web/smoke_history_statistics_test.go` compares
the bundled Perl helper and real RRD graph statistics with a multi-archive
fixture that distinguishes AVERAGE from MAX extrema. It covers independent
unknowns, constant/zero/large values and local/assigned-sender HTML.
`native_presentation_browser_test.go` checks the HTMX-loaded accessible table;
`internal/app/smokeping_archives_runtime_test.go` verifies actual local and
sender archives without a receiver or polling, preserving their contents.
The Perl statistics fixture is mandatory in `tests/native-oracles.sh`.
`smoke_overview_archive_test.go` additionally compares configured widths and
aligned and unaligned windows against the bundled Perl graph and its reply
deviation CDEF; `smoke_xport_test.go` checks real paths and unknown values.

## Multihost integration

After local hosts, assigned senders and RRD fetchers are configured, app wiring
calls `Dashboard.ConfigureSmokeComparisons` with
`[]web.SmokeComparisonTarget`, each containing `Source`, `Group`, `Label`,
and ordered `[]web.SmokeComparisonMember` entries (`Source`, `Host`, `Label`).
The method validates existing local or history-enabled assigned sender
identities and replaces the set atomically; it rejects unknown references,
duplicates and unavailable history. The app exposes the comparison's
source/group in the target tree without constructing new probes or RRDs.
The parser resolves `/path` and `/path~sender` references and rejects unknown
paths or assignments. Remote references still depend on the app registering
their RRD history.
