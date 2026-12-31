# Local incident traces

Incident tracing is off by default. It runs only on the local dashboard process,
not on a sender or in response to remote sender alerts. Enable it by setting
both `ASHTRAY_INCIDENT_TRACE_CONFIG` to an absolute, owner-private JSON file and
`ASHTRAY_INCIDENT_TRACE_VANTAGE` to the same locally chosen identity in that
file. Configure dashboard authentication (for example with
`--dashboard-auth-file`); startup fails without it. Use TLS or a trusted
encrypted proxy, since dashboard basic authentication does not encrypt traffic.

Example (replace the binary, identity, and target paths):

```json
{
  "executable": "/usr/bin/traceroute",
  "vantage": "edge1",
  "targets": ["region/router"],
  "timeout": "30s",
  "dns_timeout": "5s",
  "cooldown": "5m",
  "concurrent": 1,
  "history": 64,
  "hops": 30
}
```

The executable path is operator-local and absolute; protect the binary and
its parent directories against unauthorized modification. The file accepts no
credentials or extra fields. Limits are 1–64 targets, 1–2 concurrent captures,
1–128 history entries, 1–30 hops, 1–30 seconds total timeout, 100 milliseconds
to 5 seconds DNS timeout (no longer than the total), and 1 minute to 24 hours
cooldown per target. Loading performs no lookup or capture.

Only explicitly selected, locally polled, static native FPing/FPing6 targets
with routed local alert detectors are eligible. RemoteFPing, dynamic targets,
sender processes, and probes with source/interface/mark/TOS routing options
are excluded. DNS answers and route selection can differ from the monitored
probe. Traces are observations, not fault attribution.

For each target, all configured detector match states are combined: a
transition from none active to any active requests an incident capture; a
transition from any active to none active requests a healthy capture. Repeated
samples, initial healthy samples, and changes while at least one detector
remains active do not request captures. A later incident is compared only to a
successfully captured prior healthy path to the same resolved address. A
healthy capture superseded by another transition cannot become the baseline.

Admission and history are bounded and best effort. A full transition queue,
busy capture slot, cooldown, cancellation, or error can discard a request or
comparison without changing alert delivery. History and baselines are private
process memory and are lost on restart; no startup baseline is fabricated.
Authenticated users can view `/incident-traces`. Restrict access to this page:
target names, addresses, timestamps, and network topology are sensitive.

To validate incident settings without DNS or execution, run
`ashtray --smokeping-config FILE --dashboard-auth-file FILE --check` with the
same two incident environment variables. Dropped admissions are logged by
category without target details, rate-limited to once per category per minute.
