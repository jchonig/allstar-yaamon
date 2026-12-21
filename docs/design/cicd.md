# CI/CD

YAAMon uses GitHub Actions for continuous integration, branch image
builds, and releases. All build steps run inside Docker — no Go
installation is required on the host.

## Workflows

### `ci.yml` — Continuous Integration

Runs on every pull request and every push to `main`.

- **`check`** always runs `make check` (whitespace, `go mod tidy`, docs
  index, golangci-lint and markdownlint), so docs-only changes are
  linted too.
- **`changes`** diffs the pull request (or push) and decides whether
  build-relevant files changed: `*.go`, `go.mod`, `go.sum`,
  `Dockerfile`, `Dockerfile.release`, `.trivyignore`, `.goreleaser.yml`,
  `Makefile`, and anything under `web/`, `scripts/`, `e2e/`,
  `integration_tests/`, `test/` or `.github/workflows/`. If the diff
  can't be computed, it assumes they did.
- When they did, the build and test jobs run:
  1. **Unit tests** (`test`) — `make test-unit` inside Docker
  2. **Security scans** (`scan`) — `make scan`; see
     [Security scanning](#security-scanning)
  3. **Docker image build** (`docker`) — multi-arch (amd64 + arm64)
  4. **Integration tests** (`integration`) — `make coverage-all`
  5. **PUID/PGID test** (`test-puid`) — the entrypoint uid/gid handling
  6. **Deb tests** (`test-deb`) — GoReleaser snapshot `.deb`, installed
     on Ubuntu 22.04 and run through the integration tests
  7. **End-to-end tests** (`e2e`) — `make e2e`, Playwright in desktop
     and mobile Chromium; on failure the Playwright report and traces
     are uploaded as the `playwright-report` artifact
  8. **Base-path tests** (`basepath`) — `make test-integration-basepath`
     and `make test-integration-basepath-fresh`
- **`gate`** runs last, always, and passes only if every other job
  passed or was skipped.

### Branch protection

`main` is protected by a repository ruleset named `main` (Settings →
Rules → Rulesets):

- The `gate` check must pass before a pull request can merge. It is
  the only required check, so skipped jobs never block a merge.
- The branch need not be up to date with `main` first, so Renovate
  pull requests don't need rebasing to merge.
- Force pushes and deleting `main` are blocked.
- Repository admins can bypass every rule, including force pushing,
  for emergencies. Other collaborators and apps such as Renovate
  cannot.

If a job is renamed or added, add it to the `gate` job's `needs` list;
a job missing from it is not enforced.

### `branch.yml` — Branch Image Builds

Triggers on pushes to any branch **except `main`**.

1. Builds multi-arch Docker images (amd64 + arm64)
2. Pushes to GHCR with the branch name as the tag:
   - `ghcr.io/jchonig/yaamon:<branch-name>`
   - `ghcr.io/jchonig/yaamon:<branch-name>-<sha7>` (pinned SHA for
     reproducibility)
3. No GitHub Release or `latest` tag update

Branch names become image tags; slashes are converted to dashes:

| Branch | Image tag |
| --- | --- |
| `feature/passkeys` | `ghcr.io/jchonig/yaamon:feature-passkeys` |
| `fix/auth-bug` | `ghcr.io/jchonig/yaamon:fix-auth-bug` |

**Testing a branch image in production**: temporarily change the image
tag in your `docker-compose.yml`:

```yaml
image: ghcr.io/jchonig/yaamon:feature-passkeys
```

Restart and test. Revert to `latest` when done.

### `release.yml` — Release

Triggers on `v*` tag pushes (e.g. `v1.2.3`).

1. Runs the same pre-release tests as CI
2. Executes GoReleaser:
   - Cross-compiles Linux binaries for amd64 + arm64
   - Builds `.deb` packages (with systemd unit, post/pre-install scripts)
   - Builds multi-arch Docker images
   - Creates tar.gz archives with binary, README, LICENSE, example config
3. Publishes to GitHub Releases (with `RELEASE_NOTES.md` as release notes)
4. Pushes Docker images to GHCR:
   - `ghcr.io/jchonig/yaamon:<version>` (e.g. `v1.2.3`)
   - `ghcr.io/jchonig/yaamon:latest` (multi-arch manifest, skipped for
     pre-releases)

### `scan.yml` — Weekly Security Scan

Runs every Monday at 07:00 UTC (and on demand from the Actions tab)
against `main`, so a vulnerability disclosed after a change merged is
still found. It runs the same scans as CI, uploads the Trivy results to
the repository's code scanning alerts (Security tab), and fails the run
if any scan finds something.

GitHub disables scheduled workflows after 60 days without repository
activity, so a `keepalive` job re-enables the workflow on each
scheduled run.

## Security scanning

`make scan` runs three scanners from pinned versions that Renovate
keeps current (`GOVULNCHECK_VERSION` and `TRIVY_IMAGE` in the
`Makefile`):

| Target | Tool | Fails on |
| --- | --- | --- |
| `make vulncheck` | govulncheck | a known Go vulnerability in code YAAMon calls |
| `make scan-config` | Trivy `fs` | a Dockerfile misconfiguration or a committed secret |
| `make scan-image` | Trivy `image` | a fixable HIGH or CRITICAL vulnerability in the image |

Findings accepted on purpose go in `.trivyignore`, each with a reason.

Dependency vulnerabilities are also fixed automatically: Renovate reads
the repository's Dependabot alerts and the OSV database and opens a
security pull request as soon as a fixed version exists (see below).

## Dependency updates

[Renovate](https://docs.renovatebot.com) (`renovate.json`) opens pull
requests for:

- Go modules in `go.mod`, with `go mod tidy` run on each update.
- The Go toolchain: the `go` directive, the `golang` images in the
  `Dockerfile` and `Makefile`, and `go-version` in the workflows,
  grouped into one pull request.
- `@playwright/test` in `e2e/package.json` and the matching
  `PLAYWRIGHT_IMAGE` in the `Makefile`, grouped into one pull request
  because the image's browsers must match the package version. The
  package is pinned to an exact version, not a `^` range: the e2e
  lockfile is not committed, so a range would let `npm install` pick
  up a newer release than the image's browsers support.
- The `alpine` base images in `Dockerfile` and `Dockerfile.release`.
- `golang.org/x/*` modules, grouped into one pull request.
- GitHub Actions versions, with minor and patch updates grouped into
  one pull request.

Docker images and Actions are pinned by digest. Each pull request runs
`ci.yml`. Renovate skips the `test/` directory, so the Ubuntu 22.04
image used by the deb integration tests is changed by hand.

Routine updates are opened on Monday mornings (UTC), together with a
weekly lock file refresh. Minor, patch and digest updates merge
themselves once CI passes, including Playwright, since CI runs the e2e
tests; major updates and the Go toolchain wait for a manual merge.
The [Dependency Dashboard](https://github.com/jchonig/allstar-yaamon/issues/48)
lists everything pending.

Security fixes skip the schedule. Renovate reads the repository's
Dependabot alerts and the [OSV](https://osv.dev) database, opens a pull
request labelled `security` as soon as a fixed version exists, and
merges it once CI passes.

## GoReleaser configuration

Configured in `.goreleaser.yml`:

- **builds**: cross-compile to `linux/amd64` and `linux/arm64`
- **nfpms**: Debian package — maintainer, license, config file,
  systemd service, post-install/pre-remove scripts
- **archives**: tar.gz with README, LICENSE, example config, systemd unit
- **dockers**: multi-arch manifest push to GHCR
- **changelog**: auto-generated from commit messages (excludes docs/test/chore
  commits). Commits whose subject starts with `BREAKING:` are grouped first
  under "⚠️ Breaking changes", which links to the
  [upgrade notes](../installation/upgrading.md).

### Marking a breaking change

A change that needs users to act when they upgrade (a new setting they must
set, a default that changed, a removed option):

1. Start the pull request title with `BREAKING:`. PRs are squash-merged, so
   the title becomes the commit subject that GoReleaser groups on.
2. In the same pull request, add an entry to
   [Upgrade notes](../installation/upgrading.md) that says who is affected
   and what to change.

## Deployment topology (reference)

The author's production deployment:

```text
Internet / Tailscale
        │
        ▼
  Caddy (macvlan IP, ports 80 + 443)
  ├── TLS termination (Let's Encrypt)
  ├── HTTP → HTTPS redirect
  ├── oauth2-proxy sidecar (forward auth, Kanidm OIDC)
  └── reverse proxy → yaamon:80 (bridge network, TLS disabled)
```

YAAMon is on the Docker bridge network and not directly reachable from
outside. All auth headers are injected by Caddy/oauth2-proxy.
