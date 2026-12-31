# Developing for the Go preview

Build and test from the project root:

```sh
go build ./cmd/ashtray
./Ctl/ci/test-go.sh
go vet ./...
```

Some integration tests require external tools or baseline dependencies. See
[release and acceptance](go-preview-release.md) for the supported toolchain,
test runner, required fixtures and explicit skips.

For the optional SmokePing oracle tests, check out the same pinned upstream
revision used by CI:

```sh
git clone https://github.com/oetiker/SmokePing.git SmokePing
git -C SmokePing checkout 54e23d2e48841e1579853dd45d0ed934965ef80a
```

Without that tree, fixture-dependent tests skip while Go-only checks still run.

## Go plugins

Legacy plugins must be rewritten. Go plugins implement the interfaces
in `pluginapi/`; `examples/go_plugin/main.go` provides a probe and an output.
For example:

```sh
CGO_ENABLED=1 go build -buildmode=plugin -o sample.so ./examples/go_plugin
```

Build the plugin and host for the same OS, architecture, Go toolchain, source
revision and compatible build settings. They do not have a stable cross-version
ABI. See [release and deployment](go-preview-release.md) for the complete
matching requirements and supported platforms.
