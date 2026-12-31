# Go preview container

Build the container locally with `docker build -t ashtray-go .`. CI tests the
image but does not publish it. The image runs as UID 1000 and uses
`/ashtray` for configuration/runtime files. Mount durable data at the paths
configured by the service, and ensure the host directories are writable by
UID/GID 1000:

```sh
sudo install -d -o 1000 -g 1000 -m 0750 /srv/ashtray-data
docker run --rm -p 7021:7021 \
  --mount type=bind,src=/srv/ashtray-data,dst=/ashtray/data \
  ashtray-go
```

The bundled configuration measures public targets. Replace it with an
appropriate configuration before running where those probes are not authorized.
The dashboard has no built-in authentication unless configured; restrict
access to its listener and any published port.

See [Go preview releases](go-preview-release.md) for the platform/CGO and
plugin ABI contract, and [the migration runbook](migration.md) before copying
existing data or starting a staged cutover.

## nginx reverse proxy

`packaging/nginx/ashtray-dashboard.conf` is a root-path dashboard proxy
snippet for inclusion inside a dedicated HTTPS `server` block. Configure the
server name, certificate and key separately, and keep the Ashtray dashboard on
`127.0.0.1:7021` or another private upstream. If nginx runs in another
container, its loopback is not the Ashtray container: use a private reachable
upstream and do not publish the dashboard directly.

The snippet initially allows only localhost clients. Set an appropriate
network allowlist or authentication policy before allowing remote users; it
proxies the **entire private dashboard**, not just the public status page.
Do not allow direct access around the proxy. Use `nginx -t` before reloading
nginx. For a public-only `/status` proxy, use the separate
[public status configuration](public-status.md#exposure-and-reverse-proxy)
instead; do not combine it with this catch-all snippet.

`packaging/nginx/headers.conf` provides dashboard-compatible security headers.
Include it in the HTTPS server or proxy location, and do not hide Ashtray's
upstream Content-Security-Policy: public status and other restricted pages
send additional, stricter policies. If a location defines any `add_header`
directives of its own, include the header file there as well, since nginx
otherwise does not inherit the server-level headers.
The snippet suppresses upstream copies of Referrer-Policy and
X-Content-Type-Options, then sends one copy of each; it does not suppress
upstream CSP. Its `strict-origin-when-cross-origin` policy permits full
referrers on same-origin requests and the origin on cross-origin requests.
Review this privacy tradeoff and any location-specific overrides.

### Measurement fidelity

Docker's default bridge can add virtual switching, NAT and scheduling effects
to the probe path. The effect depends on the host, route and load; don't
assume a fixed overhead. The container also has its own network namespace,
routes and resolver, so an address or IPv6 route available on the host may
differ or be absent inside it. Check the actual route, address family, DNS,
probe permissions and load from the probe's environment before comparing
measurements.

On native Linux, `--network host` removes Docker's bridge and NAT from the
container's network path, but does not remove CPU quotas, host load, process
scheduling or kernel effects. Host networking shares the host's network
namespace: Docker `-p` publishing is ignored and services bind directly on
the host. The preview example binds the dashboard to `0.0.0.0`, so review
the bind address, firewall and dashboard authentication before enabling it.
On Docker Desktop for macOS or Windows, containers generally run inside a
VM; host networking support and behavior depend on the Docker Desktop
version and settings, and measurements remain subject to the VM's network
path. It is not equivalent to probing directly from the native host.

Docker remains useful where container operation is preferred. For comparison,
the native Linux [systemd service](go-preview-release.md) runs without the
container network layer; neither deployment guarantees lower latency or
identical results. Compare both under similar routes, DNS, permissions and
load, and identify the vantage point in reports. Optional one-shot DNS,
TCP and TLS diagnostics are described in [connection timing](connection-timing.md).
