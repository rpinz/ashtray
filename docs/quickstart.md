# Go preview quick start

From the project root, build the Go preview with the toolchain specified in
`go.mod`:

```sh
go build -o ashtray-go ./cmd/ashtray
./ashtray-go --smokeping-config examples/go_mvp/smokeping.conf --check
```

`--check` validates the native configuration without starting probes or
creating data. The example contains public targets and will send measurements
to them when started. Before starting it, choose authorized targets, install
the configured tools and set a writable `General.datadir` in a copy of the
configuration. The example's `/ashtray/data` and `/opt/ashtray/tcpping` paths
are intended for the preview container. Create a writable runtime directory
for `--home` as well.

Start your edited configuration in the foreground:

```sh
./ashtray-go --home /path/to/runtime \
  --smokeping-config /path/to/smokeping.conf \
  --dashboard-listen 127.0.0.1:7021 start --no-fork
```

Open <http://127.0.0.1:7021>. Press Ctrl-C to stop the foreground process.
Use **View** to choose the Modern dashboard or SmokePing-inspired Legacy layout,
and **Theme** to choose Solarized Dark or Light independently. The browser
remembers both choices across pages, including public status. New visitors
default to Modern and Dark; existing Legacy users retain Light until they change it.
Without browser storage, selections last only for the current page; without
JavaScript, Modern and Dark are used and switching is unavailable.
In Legacy, targets with history open a multi-range graph view; the adjacent
**Live** link opens target details, and statistics can be expanded as needed.
See [configuration](config.md) for the Ashtray YAML/JSON alternative and
[containers](container.md) for the image. Consult
[migration and rollback](migration.md) before using existing data.
