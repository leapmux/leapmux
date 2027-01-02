# Maintaining LeapMux

This guide is for the people who run the CI, the caches, the dependency updates,
and the releases of the LeapMux repository. To build, test, or change the code,
read [CONTRIBUTING.md](CONTRIBUTING.md).

- [CI Matrix & Native Service Tests](#ci-matrix--native-service-tests)
- [Build Cache Snapshots](#build-cache-snapshots)
- [Dependency Updates with Renovate](#dependency-updates-with-renovate)
  - [Credentials](#credentials)
  - [Protection, Suspension & Recovery](#protection-suspension--recovery)
  - [Local Validation of Renovate Changes](#local-validation-of-renovate-changes)

## CI Matrix & Native Service Tests

Each job in the CI workflow has a 30-minute timeout, except the `macos (desktop)` and `windows (desktop)` shards, which have a 40-minute timeout (about 17 minutes with a warm cache, up to about 27 minutes with a cold cache after a `Cargo.lock` or Rust update). The 30-minute limit includes the jobs that build and publish a prerelease. The separate release workflow keeps its own limits.

- **Linux amd64** runs five jobs. The build job tests the desktop and the Computer Use companion, and checks the site and Renovate. The lint job runs full lint. The web job validates schemas and runs the script and frontend tests. One job tests the Hub store with Docker. Another runs the remaining backend tests.
- **Linux arm64** runs three jobs: the native build, `task test-native-linux`, and `task lint-native-linux`. The lint job runs the Go lint, the Go vet for each operating system, and Clippy.
- **macOS and Windows** split `task test-native` across three jobs. The core job runs `task test-native-core`. Only this job installs the test browser, and it runs the Go backend tests for `cmd/leapmux` and `internal/worker/browser`. The desktop job runs `task test-native-desktop`, the native build (which bundles the Computer Use companion), and the native service tests. The computer job runs `task test-native-computer` (the Computer Use companion tests and Clippy) in parallel beside the desktop job. A new Rust version or `Cargo.lock` change has no build cache before its first run on `main`, so combining these would exceed a single job's timeout.

On macOS and Windows, the numbered jobs split the tests of `internal/worker/service`, `internal/worker/gitutil`, `internal/worker/development`, and `internal/cli/control/cmd`. The backend job runs all remaining packages.

To reproduce a numbered job, run, for example, `LEAPMUX_BACKEND_TEST_SHARD=slow-1-of-3 task test-native-backend-shard`. Job I of N runs the top-level tests whose name length leaves remainder I − 1 when divided by N. All subtests stay with their parent. When a job approaches 30 minutes, use the JUnit reports to check the distribution before changing the matrix. Tests whose names have the same length share a job for every N, so a larger matrix does not separate them. Give a slow test a name of another length instead. Update the required checks in `scripts/check-renovate-protection.mjs` with the matrix.

`task test-native` runs:

- Go backend tests without Docker (`LEAPMUX_TEST_SKIP_DOCKER=1`)
- Go desktop sidecar tests
- Rust tests and Clippy of the desktop shell and of the Computer Use companion, for the host platform
- Frontend script and E2E helper tests (including native process and filesystem tests)
- Cache snapshot tests against the host's real toolchains (`task test-cache-native`)

**Native OS service tests (`task test-cli-services`):** Every PR update and push to `main` verifies `enable`, `status`, and repeated `disable` across Hub, Worker, Solo, and Dev using the built CLI, plus starting and stopping Solo through the OS service manager and verifying local control access restrictions. Boot cases run on every platform; login cases run on macOS (fails if the GUI domain is unavailable), Windows, and Linux with an active graphical session.

Ordinary `go test` runs skip native service installation unless a disposable-account fixture is provided (no Go build tag is needed). `task test-cli-services` requires that fixture so CI cannot silently skip verification if fixture setup fails. CI creates and removes a private disposable account (refusing workstation or self-hosted execution; on Windows it resets only the disposable runner account password in the session credential store).

**CI test-result archives:** Passing and failed runs upload a compressed `test-results-*.tar.gz` archive (retained 7 days under **Artifacts**) identified by job, OS, architecture, matrix index, and attempt. Commands record console logs, exit codes, and JUnit reports (Go, Vitest, Bun; console logs for Rust) under `.tmp/test-results/`, plus any Playwright reports, traces, attachments, and launcher logs.

## Build Cache Snapshots

CI caches restore through one policy registry in `scripts/cache-policy.mjs`. Every archive key embeds a snapshot generation so archives from an older retention policy never restore. Core invariants:

- A writer that misses its exact key starts from empty owned roots and never inherits a fallback snapshot.
- A reader may restore a fallback snapshot from the current generation, but cannot save the resulting directory.
- An unusable exact hit rebuilds locally without overwriting the occupied archive key or pruning older archives.
- Dependency archives populate an isolated empty directory from current declarations so obsolete dependencies cannot leak in.
- Compiled archives trim before publication (for example, the Rust rule retains per-profile dependency outputs and required metadata while dropping app binaries, bundles, and incremental data).
- Any earlier build or test failure and any trim or export failure blocks saving; a capacity skip reports `skipped-capacity`, saves nothing, and prunes nothing remotely.
- The Linux and Windows jobs save their compiled archives at the end. The macOS desktop job saves Go after `task test-native-desktop` and Rust after `task check-build-cache`, so a slow cold run still publishes its compiled caches before the native service check.
- The remote pruner deletes older archives only after verifying the replacement archive under the exact key and branch.

Local cache verification targets:

```bash
task test-cache-native  # Snapshot tests against this machine's real toolchains
task test-cache-linux   # APT selection against real installed-package metadata on Linux
task test-docker-cache  # Prove Docker cache export/restore avoids recompilation (needs Docker; writes logs to .tmp/docker-cache-check-reports/)
```

## Dependency Updates with Renovate

The Renovate workflow runs every Friday at **03:17 Asia/Seoul** (GitHub may delay scheduled runs by a few hours; output is identical at any hour). `renovate.json` defines update groups, and each pin in `versions.env` gets its own branch.

Update and security rules:

- **Routine major updates** wait for approval in the Dependency Dashboard.
- **Security fixes** (including majors) bypass dashboard approval once the patched version is at least two hours old. Within those two hours, artifact failures halt the run so immature fixes wait for the next run.
- **Minimum release age (7 days):** Routine updates require every added dependency version to have a release timestamp at least seven days old. The `dependency-age` check rejects any PR adding a younger version in lockfiles (wait until the version ages out, then rerun). Renovate enforces this age while writing Bun and Cargo branches (Cargo uses a filtered local crates.io index); `dependency-age` also catches younger Go modules added by `go mod tidy` after PR creation.
- **Security PR exceptions:** A security PR may add the advisory's patched version and exact pins it requires for a package reported by an open Dependabot alert in that lockfile (noted in PR comments). Workflow tag pins have no immutable publication timestamp, so inspect their release date manually before merging. A test ensures `versions.env` contains no pin matched by a Dependabot alert.
- **Never auto-merges:** Renovate never approves or merges PRs; the `main` ruleset governs reviews and checks.

**Dashboard, PR comments, and Dependabot alerts:**

- Skipped updates and alerts appear under **Skipped Dependencies** in the Dependency Dashboard with reasons.
- PR bodies hold the update table; warnings, advisories, and release notes go into bot-owned PR comments (`task publish-renovate-details -- --dry-run` previews comments from a publishing run; dry runs capture none).
- Keep the GitHub dependency graph and Dependabot alerts enabled (read by `dependency-age` via `vulnerability-alerts: read`), and keep Dependabot's automatic security-update PRs disabled. See [Renovate's vulnerabilityAlerts docs](https://docs.renovatebot.com/configuration-options/#vulnerabilityalerts).

**Pinned runtime:** `.github/renovate/` pins Renovate and its entire dependency tree. `task install-renovate` installs with `--frozen-lockfile --ignore-scripts` and compiles Renovate's RE2 native module on macOS and Linux (so `task lint`, `task test-scripts`, and `task test` require a C++ compiler and Python 3 for `node-gyp`). `.github/renovate/patches/` holds the Bun patches of that tree. The RE2 patch removes the macOS deployment target of 10.15 from RE2's `binding.gyp`, because the libc++ of the macOS SDK warns for each file that it compiles for a target below 11.0. RE2 then inherits the target from Node's `common.gypi`. When a patch key no longer matches the installed version, Bun only prints a warning and skips the patch, so `scripts/renovate-install.test.mjs` fails instead. Run Renovate targets with the Node.js and Bun versions from `versions.env`. Runs fail after 50 minutes or on unrecoverable errors and upload logs and timings as the `renovate-diagnostics` artifact.

### Credentials

A repository administrator manages the GitHub App under the `leapmux` organization (homepage = repository URL, webhooks disabled, "Only on this account", installed **only** on `leapmux/leapmux`):

| Permission | Access |
|---|---|
| Contents | Read and write |
| Pull requests | Read and write |
| Issues | Read and write |
| Workflows | Read and write |
| Commit statuses | Read and write |
| Checks | Read-only |
| Administration | Read-only |
| Metadata | Read-only |
| Dependabot alerts | Read-only |

Grant no organization permission and no merge-queue permission. Keeping Administration read-only prevents the App from modifying rulesets.

- `RENOVATE_APP_PRIVATE_KEY` (Actions secret) stores the App's private key.
- `RENOVATE_APP_CLIENT_ID` (repository variable) stores the App's Client ID.
- Never send private keys or tokens in chat or commit them. Dry runs use a read-only installation token; publishing runs read alerts with that token and then request a separate write token.

The release workflow pushes version commits and tags using `RELEASE_ADMIN_TOKEN` in the `release-admin` environment (fine-grained PAT: resource owner `leapmux`, repository `leapmux/leapmux` only, Contents read/write, 90-day expiration). The environment restricts execution to `main` and requires approval by `trustin`. Rotate the token before expiry, and never dispatch a release to test Renovate.

### Protection, Suspension & Recovery

The optional `Renovate review and CI` ruleset for `refs/heads/main` requires one review, dismisses stale approvals, requires approval of the latest push by another person, and requires the Linux, macOS, Windows, Docker, `dependency-age`, and `NOTICE` checks from GitHub Actions (app ID `15368`; list exact names with `task check-renovate-protection -- --print-ruleset`). Only repository administrators may bypass it.

Audit the active ruleset snapshot (required because GitHub hides bypass actors from App tokens):

```bash
mkdir -p .tmp
task snapshot-renovate-protection > .tmp/renovate-protection-snapshot.json
GH_TOKEN="$(gh auth token)" RENOVATE_PROTECTION_SNAPSHOT="$(cat .tmp/renovate-protection-snapshot.json)" task check-renovate-protection
```

Two repository variables control execution:

- `RENOVATE_ENABLED=true` — enables the Friday schedule (set `false` to suspend).
- `RENOVATE_PUBLISH_READY=true` — permits publishing (set `false` to block manual publishing during repairs).

To resume after a suspension:

1. Dispatch a dry run:

   ```bash
   gh workflow run renovate.yaml --ref main -f mode=dry-run
   ```

2. Inspect the `renovate-diagnostics` artifact. The queue (including measured rebases) must finish within 40 minutes. Rebase benchmarking runs only when a Go workspace update is proposed; if `.tmp/renovate-rebase-benchmark.json` reports `skipped`, repeat after a Go update appears.
3. Set `RENOVATE_PUBLISH_READY=true` and dispatch one publishing run (`-f mode=publish`).
4. Verify the dashboard, PRs, and CI, then set `RENOVATE_ENABLED=true`.

When an update fails, inspect the PR's artifact error and `renovate-diagnostics`, fix the dependency or generator, and rerun a dry run. For install patch failures, reuse `frontend/src/test-support/singletonInstalls.test.ts` for the frontend and `scripts/renovate-install.test.mjs` for Renovate's tree.

### Local Validation of Renovate Changes

```bash
task test-scripts
task test-backend -- ./cmd/leapmux-dependency-imports
task lint-renovate
task renovate-extract
```

`task renovate-extract` writes `.tmp/renovate-inventory.json` offline without credentials. Before merging Renovate script changes, run a local read-only dry run against the live repository:

```bash
GH_TOKEN="$(gh auth token)" task prepare-renovate
RENOVATE_TOKEN="$(gh auth token)" task renovate-dry-run
```

Always confirm `task test-scripts` passes when upgrading Renovate, because scripts rely on internals of the pinned CLI.
