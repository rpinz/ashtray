# Project tooling

- `ci/acceptance.sh` runs retained Go and Perl compatibility suites.
- `ci/verify-systemd-unit.sh` verifies the Go systemd unit.
- `maintenance/state-transfer.sh` backs up and restores stopped state; follow
  `docs/migration.md` before using it.
