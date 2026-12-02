# Contributing

Thanks for helping improve Onprest.

You need the Go version declared in `go.mod`. Integration tests also need Docker, and schema validation needs Node.js with npm.

## Build

```sh
make build        # dist/onprest-gateway, dist/onprest-agent
make build-cross  # dist/<os>-<arch>/ for every supported platform
```

Set `VERSION=x.y.z` to embed a version; otherwise the binaries report `dev`. Builds use `CGO_ENABLED=0`.

## Test

```sh
make check   # what pull-request CI runs for your change; needs Docker
```

Run `make check` before opening a pull request. It compares your branch, including uncommitted and untracked files, with `origin/main` and runs `go vet`, the unit tests, the PostgreSQL integration tests, the Quick Start smoke test, and each CI group below that your change triggers. `make check-all` runs every group that can run locally.

While iterating:

```sh
make test   # unit tests: go test -timeout 60m ./...
make vet
gofmt -w cmd internal
make test-it   # integration tests against PostgreSQL
```

Unit tests need no database or Docker.

Integration tests start real databases with Testcontainers. To target another database:

```sh
go test -tags=integration ./it/... -args -onprest-it-db=mysql   # postgres, mysql, sqlserver, oracle, or all
```

[`it/README.md`](it/README.md) describes each suite.

By default, container-backed tests are skipped when Docker is unavailable. Set `ONPREST_IT_REQUIRE_CONTAINERS=1` to make that a failure, as CI does. After an interrupted run, remove leftover containers listed by `docker ps -a --filter label=org.testcontainers=true`.

## Pull requests

Keep changes focused. The gateway must remain stateless, and SQL and database credentials must stay on the agent side. Do not add dashboard or managed-service-only code to the OSS core.

Include:

- What changed
- Security impact
- Test coverage or manual verification

## CI

| Event | Runs |
|---|---|
| Pull request | The required checks, plus each group whose files the change touches |
| Push to `main` | The required checks; `release-ready` records the result |
| Weekly schedule and manual runs | The required checks, every group, and `TestPostgresDBUnreachableDuringQuery` five times |

The required checks are `ci / *` (vet, unit, and SDK tests), `package-linux` (Linux amd64 and Quick Start archives), `integration-linux` (PostgreSQL integration tests and the Quick Start smoke test against those archives; unit and integration tests validate public schemas with the pinned Node/Ajv validator), and `docs` when `docs/` changes. `checks` requires every selected job to succeed. A pull request that changes only documentation runs only `docs`.

| Group | Runs | Triggered by changes to |
|---|---|---|
| `db_matrix` | MySQL, SQL Server, and Oracle integration tests | agent database, SQL, and executor code, `internal/sqlsyntax/`, `it/db_*`, `it/mutation_reconciliation*`, `it/transaction_*` |
| `db_tls` | Real-database TLS tests | `internal/agent/database*`, `internal/agent/capability.go`, `it/db_tls_*`, `it/db_containers*` |
| `docker` | Docker image and Compose tests | `Dockerfile`, `.dockerignore`, `docker-compose.yml`, `examples/*compose*`, `examples/gateway.env`, `it/docker_*` |
| `native` | `native-tests` on Linux arm64, macOS, and Windows | agent filesystem, artifact, provider, host-service, Wasm runtime, file, logging, code CLI, and validation code, `cmd/agent/`, OS-specific `*_windows.go`, `*_darwin.go`, `*_linux.go`, `*_unix.go`, `*_other.go` |
| `service` | `service-lifecycle` under systemd, launchd, and Windows Service | `internal/agent/service*`, `cmd/agent/`, `scripts/*service*` |
| `package_all` | `package-candidate`: all release archives, vulnerability scan, and verification | release scripts, `Makefile`, `release/`, `internal/releaseverify/`, `internal/buildinfo/`, and whenever `service` runs |

Changes to `go.mod`, `go.sum`, `.github/`, or `scripts/ci_*` run every group. [`scripts/ci_changes.py`](scripts/ci_changes.py) holds the exact patterns. A skipped test fails `integration-linux` and `native-tests`.

## Releases

Pushing a tag `vX.Y.Z` starts the release workflow. It proceeds only if `release-gate / release-ready` succeeded for the exact tagged commit. The workflow rebuilds the archives from the tag, reruns the Linux integration and service checks against those exact archives, attaches a GitHub artifact attestation to each asset, publishes `SHA256SUMS`, and creates the GitHub Release. It never overwrites an existing release.

Cross-builds do not prove that a binary runs on an older OS. Before a release, verify the candidate on the minimum version of each [supported platform](https://docs.onprest.viewlegacy.com/operations/deployment#supported-platforms).
