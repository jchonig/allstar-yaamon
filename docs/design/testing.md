# Testing

YAAMon has three layers of automated tests, all runnable via `make`.

## Unit tests

```bash
make test-unit
# or directly:
go test ./...
```

Run inside a Docker container (Go not required on the host). Cover:

- Database operations (`internal/db/`)
- Authentication logic (`internal/auth/`)
- HTTP handlers (`internal/server/`) — using `httptest.NewRecorder` and a real
  in-memory SQLite DB
- Configuration loading (`internal/config/`)
- Backup/restore (`internal/backup/`)
- State management (`internal/state/`)

Handler tests use real database instances (via `t.TempDir()`) rather than mocks,
so SQL, migrations, and business logic are all exercised together.

```bash
go test ./internal/db/...      # database tests
go test ./internal/server/...  # handler tests
go test ./...                  # all packages
go test -run TestHandleAPI...  # specific test
make coverage                  # unit coverage report (coverage.html)
```

## Integration tests

```bash
make test-integration
```

Starts a real YAAMon Docker container (SUT), then runs Go tests in
`integration/` against it over HTTP. Tests exercise:

- First-run setup flow
- Login / logout
- Node creation and AMI connection
- Backup and restore
- Proxy auth header handling
- PUID/PGID entrypoint behaviour

```bash
make test-puid   # verify uid/gid entrypoint handling in isolation
make test-integration-basepath        # server under base_path /yaamon
make test-integration-basepath-fresh  # same, empty database (setup flow)
make test-deb    # build .deb, install on Ubuntu 22.04, run integration tests
```

## End-to-end tests (Playwright)

```bash
make e2e
```

Full browser-based tests using [Playwright](https://playwright.dev/) in the
`e2e/` directory. Cover:

- Login and navigation
- Dashboard live updates
- Favorite management (add, reorder, connect)
- Admin user management
- Profile editing
- Theme switching

`make e2e` starts the server on an empty database in `test/data-e2e/`
(wiped on every run) seeded from `test/config/state.yaml`: the `admin`
and `viewer` users and one node, Test Node (99999). There is no AMI
server, so commands fail and the tests expect that. Tests that add
nodes delete them again, and tests that need a node's dashboard open
Test Node's directly (`goToTestNodeDashboard` in `e2e/tests/fixtures.ts`),
since `/dashboard` shows a summary page when several nodes exist.

CI runs `make e2e` on every pull request that changes code, with one
retry per test; a test that passes only on retry is reported as flaky.
When a test fails, the Playwright report and traces are uploaded as the
`playwright-report` artifact.

```bash
make e2e-dev    # run Playwright against an already-running dev server (faster iteration)
```

## Pre-commit checks

```bash
make check
```

Runs:

1. Whitespace check — trailing whitespace in staged files
2. `go mod tidy` verification — ensures `go.mod` and `go.sum` are up to date
3. Docs index check — `docs/` index pages match the files in `docs/`
4. `make lint` — golangci-lint on all Go code, including the integration
   tests (`.golangci.yml`), and markdownlint-cli2 on every Markdown file
   (`.markdownlint-cli2.yaml`)

Both linters run from pinned Docker images (`GOLANGCI_LINT_IMAGE`,
`MARKDOWNLINT_IMAGE` in the `Makefile`), which Renovate keeps current.

Install as a git hook:

```bash
make install-hooks
```

## Security scans

```bash
make scan          # all three below
make vulncheck     # govulncheck: known Go vulnerabilities in called code
make scan-config   # Trivy: Dockerfile misconfigurations and secrets
make scan-image    # Trivy: fixable HIGH/CRITICAL vulnerabilities in the image
```

These need network access for the vulnerability databases, so they are
not part of `make check`. CI runs `make scan` on every pull request;
see [CI/CD](cicd.md#security-scanning).

## Test coverage

```bash
make coverage       # unit tests only
make coverage-all   # unit + integration tests
```

Both count statements in every package, including calls made from
another package's tests, and write `coverage.out` and `coverage.html`.

`make coverage-all` also builds a coverage-instrumented image
(`yaamon:cover`, Docker build arg `GO_COVER=1`) and runs the
integration suite against it with `GOCOVERDIR` mounted and a fresh
database (not `test/data`, so the result matches CI), then merges
the unit and integration data with `scripts/coverage-report.sh`. It
fails when the total is below `COVERAGE_MIN` in the Makefile; CI runs
it in the `integration` job and uploads the report as an artifact.
Raise `COVERAGE_MIN` whenever a change increases coverage.
