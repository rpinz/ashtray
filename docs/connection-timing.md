# On-demand connection timing

The Go foreground runtime can optionally show a one-shot DNS, TCP and TLS
diagnostic in its authenticated dashboard. It is off by default, runs only
when the operator submits the form, and does not change probes, history,
alerts, or metrics. It runs from the dashboard process, not a remote sender,
so its network namespace, resolver, routing and load may differ from a probe.
It is not a decomposition of a stored measurement.

Enable dashboard authentication first (`--dashboard-auth-file`) and protect
it with HTTPS or a trusted local connection. Set the local process environment
variable `ASHTRAY_TIMING_DIAGNOSTICS_CONFIG` to the absolute path of a
non-symlink regular JSON file owned by the service user, with no group or
other permissions (mode `0600`). Startup fails if the file or authenticated
dashboard is unavailable. Restart to apply changes. This option is supported
by the foreground Go runtime, not the standalone distributed dashboard.

Example file:

```json
{
  "targets": [
    {"id": "resolver", "host": "192.0.2.10", "port": 853, "tls": true},
    {"id": "web", "host": "service.example.net", "port": 443, "tls": true,
     "addresses": ["192.0.2.11", "2001:db8::11"]}
  ]
}
```

IDs are unique and contain only letters, digits, `_` and `-` (64 characters
maximum). At most 64 targets and 16 allowed addresses per named target are
accepted. IP-literal hosts need no `addresses`; names require an explicit
allowlist of IP literals. Only a DNS answer matching that list is dialled;
there is no second lookup at connect time. Explicit private and loopback
addresses are allowed, while unspecified, multicast, scoped and link-local
addresses and the IPv4 limited broadcast address are rejected. Restrict
changes to this file to trusted operators:
the diagnostic can initiate connections to the destinations they authorize.
Changing DNS requires updating its address allowlist as appropriate.

After startup, select **Connection timing** on the dashboard. GET only
displays the form; POST requires the dashboard credentials and a form token.
Requests select a configured ID, not a host, port or URL. At most two run
concurrently, each with a five-second total deadline and request cancellation.
Results are not persisted. A literal skips DNS; a DNS failure or a lookup
with no allowed answer never starts TCP. A failed or unattempted phase has no
elapsed time.

DNS measures the system resolver lookup, which may use local or upstream
caches. TCP is application-observed connect time, including local scheduling,
not kernel packet RTT. `tls: true` explicitly requests an immediate TLS
handshake on the configured port, with system trust roots and normal hostname
verification (TLS 1.2 minimum); `false` skips it. No STARTTLS, HTTP request,
redirect, or certificate bypass is performed. Errors are deliberately broad and
do not establish the cause of an outage.

With systemd, set the environment variable in a service drop-in and keep the
file readable by the configured service user. With Docker, mount the private
file read-only and pass the variable with `-e`; the preview image runs as UID
1000, so ownership and permissions must match inside the container. See
[container measurement fidelity](container.md#measurement-fidelity) before
comparing timings across deployments.
