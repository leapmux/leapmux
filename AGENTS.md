# LeapMux — Agent Instructions

**Read [CONTRIBUTING.md](CONTRIBUTING.md) before designing, editing, building, or testing.**
It is the single source of truth for repository architecture, setup, commands, constraints, coding conventions, UI rules, and testing guidelines:

- **Architecture & codebase map:** components, runtime modes, protocols, directory layout
- **Project constraints & contracts:** pre-release schema/protobuf numbering rules, `contracts/*.json`, JSON Schema validation, `versions.env`
- **Daily workflows:** `task` targets for generation, builds, linting (`task lint-desktop`), site media, Docker, and `NOTICE`
- **Backend conventions:** ASCII `sqlc` files, proto-enum ordinal columns, provider boundaries and file roles, best-effort failure and Git handling
- **Frontend conventions:** three-layer chat render pipeline, Warm Precision design language, `.css.ts` rules, direct imports, `.badge`/`.badge.compact`, `<Tooltip>`/`<ClippedText>`, `<PillGroup>`/`<DropdownMenu>`, and `~/lib/browserStorage`
- **Testing & CI:** Go (`t.Parallel()`, `-short`, `quartz.Clock`, `WriteExecutable`, `SQLContainer`), Vitest (titles, co-location, `happy-dom` vs `jsdom`), Playwright E2E authoring rules, and the feature matrix
- **Documentation:** what to update with a change, how to add a page, the rules for the text, and the checks

[MAINTAINING.md](MAINTAINING.md) covers the CI matrix, the build caches, and Renovate. [site/WRITING.md](site/WRITING.md) governs every text that a user reads: the pages of the site, the skills, and the output of `leapmux guide`.

The rules below govern how AI coding agents execute work in this repository.

## Pre-Release Posture

LeapMux is **pre-release**. Never raise backward compatibility, an upgrade path, wire compatibility, or migration hygiene, and never propose a shim. Edit `00001_initial.sql` in place across all three dialects, change public interfaces freely, and renumber protobuf fields cleanly with no `reserved` or holes. Keep the assigned numbers of the `AgentProvider` enum even when that leaves gaps (see [CONTRIBUTING.md](CONTRIBUTING.md#pre-release-schema-and-protobuf-rules)).

## Execution & Verification Policy

### Run one `task` pipeline at a time

Never run two `task` pipelines concurrently — including across background commands or subagents. Wait for each `task` command to finish before starting the next. `prepare-backend` replaces `backend/internal/hub/generated/frontend/public` non-atomically, so concurrent runs corrupt the embedded frontend and cause misleading CSP hash failures (`TestPolicy`, `TestResolveFrontend`) or resource exhaustion.

### Selective local lint

Run lint and type-check targets only for affected components during development (`task lint-backend`, `task lint-frontend`, `task lint-scripts`, `task lint-proto`, `task lint-desktop`, `task lint-computer`, `task lint-versions`, `task validate-json`), using file or package selectors where supported. Reuse checks that already cover the same source state, and let build or test targets run any lint checks they require.

Run full `task lint` before pushing or publishing. At other points, run it only when the user, an invoked skill, or the build tool explicitly requires it.

### Selective local tests

Run only the unit, integration, and E2E tests affected by the change. Apply this scope during development, wrap-up, plan verification, rebases, and reviews — **even when a plan or skill lists a full suite**:

1. Start with the regression test and every new or changed test.
2. Add existing tests that exercise the changed behavior and its callers.
3. For a shared helper, fixture, or contract, trace its consumers across packages and runners and run those tests too.

Use explicit package, file, or test filters (see [CONTRIBUTING.md](CONTRIBUTING.md#running-tests) for exact commands, including `task test-backend-fast -- -short <pkgs>` for fast local Go iteration). Run an unfiltered suite (`task test`, `task test-no-docker`, `task test-backend`, `task test-frontend`, `task test-e2e`) **only when the user explicitly requests that suite**. If a task cannot filter its suite, run the required preparation task and invoke the underlying runner with filters.

Always report the exact packages, files, or test cases you ran and their results.

### Local E2E verification

CI does not run Playwright E2E tests (`task test` and `task test-no-docker` both exclude `test-e2e`). Run the affected E2E specs locally before claiming an E2E change works.

## GitHub Issues and Pull Requests

Apply labels whenever you file an issue or open a pull request so triage stays consistent. Every issue and pull request should carry at least one **kind** label and one or more **`area:*`** labels (plus **`platform:*`** when OS- or form-factor-specific).

`.github/workflows/labeler.yaml` (via `.github/labeler.yaml`) auto-applies path-based `area:*`, `documentation`, `github_actions`, and `testing` labels on PRs from a branch of this repository (not from a fork), and `renovate.json` auto-applies dependency labels. Pass explicit `--label` flags when creating issues or PRs for kind labels (`bug`, `enhancement`, `performance`, `refactor`, `ux`, `breaking`, `security`, `research`) and `platform:*` labels (`platform:macos`, `platform:windows`, `platform:linux`, `platform:mobile`) that file paths cannot infer. See [CONTRIBUTING.md](CONTRIBUTING.md#github-issues-pull-requests--labels) for the full label taxonomy.
