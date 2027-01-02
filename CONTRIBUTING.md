# Contributing to LeapMux

This guide covers building, developing, testing, and maintaining LeapMux from source.

> **Contribution policy:** LeapMux does not accept external code contributions yet. The project uses the Functional Source License (`FSL-1.1-ALv2`), which converts to Apache 2.0 two years after each release. That conversion requires the maintainers to hold the rights to every line of code. Until a Contributor License Agreement (CLA) is in place, please [open an issue](https://github.com/leapmux/leapmux/issues) instead of a pull request — include a plan from a frontier model if possible.
>
> **AI coding agents:** Read [AGENTS.md](AGENTS.md) alongside this guide for agent-specific verification and workflow rules.
>
> **Maintainers:** [MAINTAINING.md](MAINTAINING.md) covers the CI matrix, the build caches, Renovate, and the release credentials.

## Table of Contents

- [Getting Started](#getting-started)
  - [Prerequisites](#prerequisites)
  - [Platform Setup](#platform-setup)
  - [Quick Start](#quick-start)
- [Architecture & Codebase Map](#architecture--codebase-map)
  - [Components & Runtime Modes](#components--runtime-modes)
  - [Protocols & Cryptography](#protocols--cryptography)
  - [Project Structure](#project-structure)
  - [Technology Stack](#technology-stack)
- [Project Constraints & Cross-Language Contracts](#project-constraints--cross-language-contracts)
  - [Pre-Release Schema and Protobuf Rules](#pre-release-schema-and-protobuf-rules)
  - [Cross-Language Contracts](#cross-language-contracts)
  - [JSON Schema Validation](#json-schema-validation)
  - [Tool Versions](#tool-versions)
- [Daily Workflows](#daily-workflows)
  - [Running Task Pipelines](#running-task-pipelines)
  - [Code Generation & Preparation](#code-generation--preparation)
  - [Text Recognition Models](#text-recognition-models)
  - [Model Catalog](#model-catalog)
  - [Building & Cleaning](#building--cleaning)
  - [Linting](#linting)
  - [Documentation Site](#documentation-site)
  - [Docker Images](#docker-images)
  - [Third-Party License Notice](#third-party-license-notice)
- [Backend Conventions (Go & SQL)](#backend-conventions-go--sql)
  - [Database & `sqlc` Rules](#database--sqlc-rules)
  - [Enum Columns Store Proto Enum Ordinals](#enum-columns-store-proto-enum-ordinals)
  - [Add a Hub Service or a Scope](#add-a-hub-service-or-a-scope)
  - [Agent Providers](#agent-providers)
  - [Backend Provider Package Roles](#backend-provider-package-roles)
  - [Failure Handling & Git Operations](#failure-handling--git-operations)
- [Frontend Conventions (SolidJS, CSS & UI)](#frontend-conventions-solidjs-css--ui)
  - [Three-Layer Chat Render Pipeline](#three-layer-chat-render-pipeline)
  - [Design Language (Warm Precision)](#design-language-warm-precision)
  - [Styling with vanilla-extract (`.css.ts`)](#styling-with-vanilla-extract-cssts)
  - [Component & Code Patterns](#component--code-patterns)
- [Testing](#testing)
  - [Running Tests](#running-tests)
  - [Go Testing Conventions](#go-testing-conventions)
  - [Frontend Testing Conventions (Vitest)](#frontend-testing-conventions-vitest)
  - [End-to-End Testing (Playwright)](#end-to-end-testing-playwright)
  - [Coding Agent Feature Matrix](#coding-agent-feature-matrix)
  - [Measuring the Texts for Agents](#measuring-the-texts-for-agents)
- [Documentation](#documentation)
  - [What to Update with a Change](#what-to-update-with-a-change)
  - [Add or Change a Page](#add-or-change-a-page)
  - [Rules for the Text](#rules-for-the-text)
  - [Check the Documentation](#check-the-documentation)
- [GitHub Issues, Pull Requests & Labels](#github-issues-pull-requests--labels)

---

## Getting Started

### Prerequisites

Install the following toolchains before building from source:

- **Go** 1.27.5 or later
- **Node.js** 26 or later
- **Bun** 1.5.0 or later - JavaScript runtime and package manager
- **Task** — Task runner (`Taskfile.yaml`, replaces Make)
- **buf** CLI — Protocol Buffer code generation ([authentication](https://buf.build/docs/bsr/authentication/) is recommended to avoid rate-limit errors)
- **protobuf** (`protoc`) — Protocol Buffer compiler (required by Tauri's `prost-build`)
- **SQLite** — Usually pre-installed on most systems
- **Docker** — Required for Docker image builds and Postgres/MySQL store tests (on macOS, [Rancher Desktop](https://rancherdesktop.io/) is recommended; Docker Desktop and OrbStack work as well)
- **dekit** — Multi-process runner (required for `task dev`, `task dev-solo`, and `task dev-desktop`; follow the [official installation instructions](https://github.com/pvolok/dekit#install))
- **Rust toolchain** — Required for the Tauri v2 desktop app (built by `task build`)
- **Tauri desktop prerequisites** — Platform WebView and native libraries (see [Platform Setup](#platform-setup) and [Tauri v2 prerequisites](https://v2.tauri.app/start/prerequisites/))

You do **not** need to install `sqlc`, `golangci-lint`, or `gotestsum` manually. Each lives as a `tool` dependency in its own Go module under `tools/`, outside `go.work`. Task invokes them through `scripts/run-go-tool.mjs`, which builds each tool with its own dependency graph and runs it in the caller's directory without altering the application workspace.

### Platform Setup

#### macOS

1. Install Xcode Command Line Tools (supplies system WebKit and native toolchains for Tauri).
2. Install [Bun](https://bun.sh/).
3. Install the remaining dependencies with [Homebrew](https://brew.sh/):

   ```bash
   brew install buf go go-task node protobuf rust
   ```

4. Install [Rancher Desktop](https://rancherdesktop.io/) (or Docker Desktop / OrbStack) if you need Docker image builds or Postgres/MySQL store tests.

#### Arch Linux

1. Install the official repository packages with [pacman](https://wiki.archlinux.org/title/Pacman):

   ```bash
   sudo pacman -S buf bun go go-task nodejs protobuf rust
   ```

2. Arch installs `go-task` as `go-task`. Add an alias to `~/.bashrc` or `~/.zshrc`:

   ```bash
   alias task=go-task
   ```

3. For desktop app builds, install the [Tauri Linux prerequisites](https://v2.tauri.app/start/prerequisites/#linux), GStreamer (included in the AppImage by `bundleMediaFramework`), and `dpkg` (whose `dpkg-deb` command builds the `.deb` bundle):

   ```bash
   sudo pacman -S webkit2gtk-4.1 libayatana-appindicator librsvg patchelf dpkg \
     gstreamer gst-plugins-base gst-plugins-good gst-plugins-bad-libs gst-libav
   ```

On other Linux distributions, install Rust plus the WebKitGTK/Tauri native packages and GStreamer packages for your distribution.

#### Windows

1. Install dependencies with [winget](https://learn.microsoft.com/en-us/windows/package-manager/winget/):

   ```powershell
   winget install --id Microsoft.PowerShell --source winget
   winget install --id GoLang.Go --source winget
   winget install --id OpenJS.NodeJS.LTS --source winget  # or OpenJS.NodeJS for the current (non-LTS) release
   winget install --id Oven-sh.Bun --source winget
   winget install --id Task.Task --source winget
   winget install --id bufbuild.buf --source winget
   winget install --id SUSE.RancherDesktop --source winget  # or Docker.DockerDesktop / Podman.Podman
   winget install --id Rustlang.Rust.MSVC --source winget
   winget install --id Google.Protobuf --source winget
   winget install --id Microsoft.VisualStudio.BuildTools --source winget  # or Microsoft.VisualStudio.2022.Community
   ```

2. Open the Visual Studio Installer and enable the **"Desktop development with C++"** workload. Winget installs only the bootstrapper and selects no workload automatically.
3. Verify the remaining [Tauri Windows prerequisites](https://v2.tauri.app/start/prerequisites/#windows) (WebView2, Rust MSVC toolchain).

### Quick Start

```bash
# 1. Clone the repository
git clone https://github.com/leapmux/leapmux.git
cd leapmux

# 2. Generate code and download assets (protobuf, contracts, sqlc, spinner JSON — gitignored)
task generate

# 3. Start the backend and frontend dev servers (requires dekit)
task dev
```

Open `http://localhost:4327` once all services start.

Each `dev` target runs code generation and builds prerequisites before starting its processes via `dekit mprocs`:

| Command | Processes | Description |
|---|---|---|
| `task dev` | Go backend (`leapmux daemon dev run`) + Bun frontend dev server | Full-featured dev mode on all interfaces; login required |
| `task dev-solo` | Go backend (`leapmux daemon solo run`) + Bun frontend dev server | Localhost-only, single-user; browser sets the first `solo` password |
| `task dev-desktop` | Bun frontend dev server + Tauri desktop app | Desktop app development (builds Go sidecar first) |

---

## Architecture & Codebase Map

### Components & Runtime Modes

LeapMux ships one Go binary (`leapmux`), a SolidJS web app, and a Tauri desktop shell organized into three runtime components:

- **Frontend** — SolidJS web app (also embedded in the Tauri desktop app) rendering the tiling layout, coding agents, terminals, and file browser.
- **Hub** — Go service managing authentication, workspaces, worker registration, and an authenticated **relay** for encrypted Frontend↔Worker traffic. Storage supports SQLite (default), PostgreSQL, MySQL, CockroachDB, YugabyteDB, and TiDB.
- **Worker** — Go process with its own SQLite database that connects **outbound** to the Hub (so it works behind NAT) and runs agents, PTYs, file browsing, and Git operations.

The `leapmux` binary supports these modes:

| Command | Description |
|---|---|
| `leapmux up` / `leapmux down` | Start or stop the local solo daemon (`daemon solo start` / `stop`) |
| `leapmux daemon solo` | Hub + Worker, single-user; local IPC needs no credential and TCP starts with password setup |
| `leapmux daemon hub` | Central service only (auth, relay, database) |
| `leapmux daemon worker` | Connects to a remote Hub |
| `leapmux daemon dev` | Hub + Worker on all interfaces; login required |
| `leapmux <noun>` (`lmx`) | Control CLI for workspaces, agents, terminals, files, git, layouts, and `admin` |
| `leapmux recover` | Offline break-glass CLI: first-admin bootstrap, password reset, encryption keys, database |

Each daemon mode takes a lifecycle subcommand:

- `start` / `stop` — Start as an OS service (waiting until ready) or stop it.
- `restart` / `status` / `logs` — Operate on a running instance.
- `enable` / `disable` — Configure automatic startup without starting, or remove it from a stopped instance.
- `run` — Run in the foreground (used by container images and `task dev`).

Register a standalone Worker before starting it. The first command prints a code to approve in the browser:

```sh
leapmux daemon worker register --hub https://hub.example.com
leapmux daemon worker start
```

`solo` and `dev` register their embedded Worker automatically. A fresh `dev` instance reports `ready_for_setup` until an administrator completes `/setup`.

**Single active Hub per database:** The Hub holds a runtime lease in the database and refuses to serve while another live Hub owns that lease. A replacement takes over after release or expiry. Administrative CLI commands can still access the database while the Hub runs.

### Protocols & Cryptography

- **Frontend↔Hub:** ConnectRPC (`LayoutService`, `WorkspaceService`, `SectionService`, `UserService`, `WorkerManagementService`) and `/ws/userevents` (`UserSyncBootstrap` / `UserSyncDelta` backed by normalized Hub SQL layout tables).
- **Frontend↔Worker:** Signed hybrid `Noise_NK` handshake over an end-to-end encrypted WebSocket relayed by the Hub. The Hub routes traffic and cannot read Frontend↔Worker content. Worker private state (tab titles, attention, controls, git status, notifications, and `AccountStoreLevel` signals) flows over `WatchWorkerPrivateEvents`, workspace titles and shared memory are fetched via account-store RPCs (`ListWorkspaceInfo`, `ListMemory`), and `WatchEvents` carries full content streams.
- **Worker↔Hub:** ConnectRPC for registration and one WebSocket for the Worker stream. The account store also uses these calls: each Worker of a user holds the workspace titles and the shared memory, and the Hub only orders the sealed changes and passes them on (`backend/internal/worker/accountstore`, `backend/internal/seal`).

The Worker's `--encryption-mode` defaults to `post-quantum`, the only supported mode:

- The handshake combines P-521 ECDH with ML-KEM-1024.
- The Worker's SLH-DSA-SHAKE-256f signature authenticates the transcript, including the selected `EncryptionMode` ID.
- The client requests an in-band rekey after one hour or at the soft nonce limit to rotate transport keys without dropping the channel.

Wire formats live in [`proto/leapmux/v1/`](proto/leapmux/v1/). Shared cross-language constants live once in [`contracts/`](contracts/) and generate into Go, TypeScript, and Rust. For the full deployment architecture and threat model, see [How LeapMux Works](https://leapmux.dev/docs/getting-started/how-it-works/), [Trust Model](https://leapmux.dev/docs/security/trust-model/), and [Cryptography](https://leapmux.dev/docs/security/cryptography/).

### Project Structure

```text
leapmux/
├── backend/             # Go backend: unified `leapmux` binary (hub + worker)
│   ├── cmd/leapmux/     # Entry point, subcommand routing, recover + control trees
│   └── internal/
│       ├── hub/         # Hub: auth, channel relay, pluggable store, keystore, OAuth
│       └── worker/      # Worker: agents, terminals, file browser, git, E2EE channel
│           └── agent/   # Neutral agent API + one package per provider in providers/
├── computer/rust/       # Computer Use companion: the `leapmux-computer-use` binary of the Worker
├── contracts/           # Cross-language constant contracts (JSON + sibling JSON Schema)
├── desktop/             # Tauri v2 desktop app (Rust shell + Go sidecar)
├── docker/              # Dockerfile and s6-overlay service definitions
├── frontend/            # SolidJS web app
│   └── src/components/  # UI: chat (with provider plugins), terminal, files, shell
├── icons/               # App and agent-provider SVG icons
├── proto/leapmux/v1/    # Protocol Buffer service and message definitions
├── scripts/             # Build, generation, schema validation, NOTICE, icon, and CI scripts
├── site/                # Hugo + Hextra documentation site (leapmux.dev)
│   └── content/docs/    # User manual
├── testdata/            # Cross-language conformance corpora (JSON + JSON Schema)
├── tools/               # Isolated Go tool modules (sqlc, golangci-lint, gotestsum)
├── go.work              # Go workspace (backend + desktop/go)
├── Taskfile.yaml        # Build orchestration (go-task.dev)
└── versions.env         # Single source of truth for version string and tool/image pins
```

### Technology Stack

- **Frontend:** [SolidJS](https://www.solidjs.com/), [SolidStart](https://start.solidjs.com/), [Vite](https://vite.dev/), [Nitro](https://nitro.build/), [Bun](https://bun.sh/), [ConnectRPC](https://connectrpc.com/), [Noble](https://paulmillr.com/noble/) (P-521, ML-KEM-1024, SLH-DSA, ChaCha20-Poly1305, BLAKE2b), [Oat](https://oat.ink/), [Vanilla Extract](https://vanilla-extract.style/), [Lucide](https://lucide.dev/), [Milkdown](https://milkdown.dev/), [Pierre Diffs & Highlights](https://diffs.com/), [Solid DnD](https://solid-dnd.com/), [xterm.js](https://xtermjs.org/), [Vitest](https://vitest.dev/), [Playwright](https://playwright.dev/)
- **Hub:** [Go](https://go.dev/), [ConnectRPC](https://connectrpc.com/), [coder/websocket](https://github.com/coder/websocket), [Protocol Buffers](https://protobuf.dev/), [Goose](https://pressly.github.io/goose/), [sqlc](https://sqlc.dev/) (SQLite, PostgreSQL, MySQL), [koanf](https://github.com/knadh/koanf)
- **Worker:** [Go](https://go.dev/), [CIRCL](https://github.com/cloudflare/circl) (SLH-DSA), [coder/websocket](https://github.com/coder/websocket), [SQLite](https://sqlite.org/), [Git](https://git-scm.com/)
- **Desktop:** [Tauri v2](https://v2.tauri.app/) (Rust + native WebView + Go sidecar)
- **Computer Use companion:** Rust, with an Objective-C bridge on macOS
- **Documentation site:** [Hugo](https://gohugo.io/) + [Hextra](https://imfing.github.io/hextra/)
- **Build & lint tools:** [Task](https://taskfile.dev/), [dekit](https://github.com/pvolok/dekit), [buf](https://buf.build/), [golangci-lint](https://golangci-lint.run/), [oxlint](https://oxc.rs/docs/guide/usage/linter)

---

## Project Constraints & Cross-Language Contracts

### Pre-Release Schema and Protobuf Rules

LeapMux is **pre-release**. Do not add backward-compatibility shims, upgrade paths, wire-compatibility layers, or incremental migration files:

- **Database schemas:** Edit `00001_initial.sql` in place across all three dialects (SQLite, PostgreSQL, MySQL). Never add a second migration file.
- **Public interfaces:** Change a public interface whenever a better design requires it.
- **Protobuf numbering:** Renumber, regroup, replace, or remove fields freely with **no `reserved` declarations and no numbering holes**. Delete a field and shift every later field down by one. `backend/internal/protonumbering` checks every `leapmux` message and enum.
  - Keep the assigned numbers of `AgentProvider` when the roster changes. Only this enum permits gaps. Its Worker columns use `CHECK ... IN (...)` with every assigned number except zero.
  - When renumbering other stored enums, update the column `CHECK` constraints to a contiguous `BETWEEN 1 AND <last>`. `enum_column_numbering_test.go` checks each range or list.
  - Deliberate exception (not a hole): a header starting at `1` (sometimes `1, 2`) followed by a single payload `oneof` starting at `10`, as used in `frame.proto`, `worker.proto`, and `worker_private.proto`.

### Cross-Language Contracts

Any constant shared across a language boundary (Go Hub/CLI/Worker, TypeScript browser client, or Rust desktop shell) lives once in `contracts/<name>.json`.

`task generate-contracts` validates each contract against its sibling `<name>.schema.json`, runs semantic cross-checks (derived arithmetic, proto enum coverage via `buf build` descriptors, graph acyclicity), and emits:

- Go: `backend/generated/contracts/`
- TypeScript: `frontend/src/generated/contracts/`
- Rust: `desktop/rust/src/generated/contracts.rs` (from `contracts/desktop.json`, included from `main.rs`; `prepare-desktop` depends on `generate-contracts`)

Generated directories are gitignored; CI generates them before building.

Rules for working with contracts:

- Read each contract's own `_readme` field to see what it owns and why. Do not maintain a duplicate catalog in docs.
- Import generated constants directly: `generated/contracts` in Go (one spelling per constant, such as `contracts.MaxMessageSize` or `contracts.WSRouteChannel`) and `~/generated/contracts/*` in the frontend. Never add re-export shims. `channelwire` holds only Go-only limits (`WSReadLimit`, `UserEventsReadLimit`, `WorkerStreamReadLimit`), the Worker stream route/subprotocol/close reasons, and wire helpers — never aliases of generated constants.
- After editing `contracts/<name>.json`, run `task generate`. Adding a proto enum value fails `generate-contracts` until its contract entry exists.
- Keep single-side values (Go-only limits in `wire.go`, frontend-only retry policies) out of `contracts/`. Keep dual-implemented algorithms differential via conformance vectors (`testdata/*_conformance.json` and `noise_handshake_vectors.json`, `noise_rekey_pq_vectors.json`, `noise_rekey_vectors.json`).
- Contracts do not decide enum numbering; single-side database enums still use proto enum ordinals (see [Enum Columns Store Proto Enum Ordinals](#enum-columns-store-proto-enum-ordinals)).

### JSON Schema Validation

Every project-written JSON file validates against a JSON Schema via `task validate-json` (which `task lint`, `task test`, and `task test-no-docker` all run).

`scripts/validate-json.mjs` enforces the scope:

- `contracts/` and `testdata/` (root and package fixtures) resolve a sibling `<name>.schema.json`.
- Vendored syntax themes and license-override metadata use the shared schemas declared in `scripts/validate-json.mjs`.
- Any in-scope JSON file without a schema fails hard.
- Tool-owned JSON (`package.json`, `tsconfig.json`, Tauri configs, lockfiles) is intentionally excluded.

### Tool Versions

`versions.env` at the repository root is the single source of truth for every toolchain and base-image version. JavaScript tools are pinned in lockfiles instead (`frontend/bun.lock` pins `node-gyp`; `site/bun.lock` pins `wrangler`).

Direct consumers read `versions.env` automatically:

- `Taskfile.yaml` loads it through `dotenv:`.
- GitHub Actions workflows export it into `$GITHUB_ENV`.
- `docker/Dockerfile` reads it as build arguments.

Files that cannot source variables (`CONTRIBUTING.md`, `site/` docs, `go` directives in `go.mod` / `go.work`, and workflow `runs-on` labels) are updated and checked by script:

```bash
task sync-versions   # Rewrite version copies from versions.env
task lint-versions   # Fail if any copy disagrees with versions.env (also runs in task lint)
```

After editing `versions.env`, run `task sync-versions`. When adding a new version claim in prose or config, register it in `CLAIMS` inside `scripts/sync-versions.mjs`. A claim whose pattern matches nothing fails the build so reworded lines cannot silently drift.

---

## Daily Workflows

### Running Task Pipelines

Always use `task` (`Taskfile.yaml`) targets instead of invoking underlying tools directly, and use `bun` (`bun.lock`) as the JavaScript package manager.

**Warning: Run only one `task` pipeline at a time.** Any pipeline that runs `prepare-backend` copies `frontend/.output/public` into `backend/internal/hub/generated/frontend/public` file by file, and removes each file that has no source. The copy is not atomic. Running a second pipeline concurrently tests a half-copied tree and produces ~17 misleading failures in `TestPolicy`, `TestResolveFrontend`, and siblings (`does not contain "'sha256-"`), because `hub` and `internal/hub/frontend` derive CSP hashes from the inline `<script>` tags of the embedded `index.html`. Concurrent pipelines can also exhaust CPU/RAM and make tests appear to hang.

### Code Generation & Preparation

Regenerate all generated code and downloaded assets:

```bash
task generate
```

Or run individual generators:

```bash
task generate-proto      # Protocol Buffer code (Go and TypeScript) from proto/leapmux/v1/
task generate-contracts  # Go/TS/Rust constants from contracts/*.json
task generate-sqlc       # Type-safe SQL code from backend/internal/hub/store/*/db/queries/ and backend/internal/worker/db/queries/
task generate-spinners   # Download spinner verb JSON files from awesome-claude-spinners
task generate-model-catalog  # Merge the model data of five projects (see Model Catalog)
task fetch-recognition-models  # Download the models that the Computer Use companion contains (see Text Recognition Models)
```

Task caches generator checksums and skips unchanged inputs; run `task --force generate` to force regeneration.

Preparation targets chain code generation, dependency installation, asset generation, and frontend embedding:

```bash
task prepare           # Prepare every module
task prepare-frontend  # Generate proto/contracts/spinners, bun install, icons, copy NOTICE.html
task prepare-backend   # Generate proto/contracts/sqlc, build frontend, embed frontend into backend
task prepare-desktop   # Generate proto/contracts, build frontend, prepare backend, desktop icons
```

Build targets invoke their required preparation targets automatically, so `task build` needs no separate `task prepare`.

**Git hygiene:** Never commit generated files. `generated/` outputs (proto stubs, contracts, sqlc, embedded frontend) are gitignored; keep them excluded when staging.

### Text Recognition Models

`leapmux-computer-use` contains the models of its text recognition, 37 MB, so a user downloads nothing. [`computer/rust/models.sha256`](computer/rust/models.sha256) pins each file with its digest and with its URL on two hosts. Git ignores the files themselves.

- **Each `task` target that compiles the companion fetches them.** A download stays in `~/.cache/leapmux-recognition-models`, so another worktree only copies it. In the CI, a cache snapshot holds the same directory.
- **Before a direct call of `cargo`, run `task prepare-computer`.** It fetches the pinned models and, on Windows, generates the icon resource. When you cross-compile for Windows, also run `task generate-desktop-icons` on the build host.
- **Measure each language again before you change a pin.** The tests in [`computer/rust/src/recognition/tests.rs`](computer/rust/src/recognition/tests.rs) require 98% correct characters in each language of the documentation.

### Model Catalog

The model catalog holds what LeapMux knows about each model of each provider: its prices over time, its context window, and its other names. `task generate-model-catalog` merges it from LiteLLM, models.dev, Catwalk, genai-prices, and Portkey Models. [`scripts/model-catalog.schema.json`](scripts/model-catalog.schema.json) describes it.

A Worker takes the newer one of two catalogs:

- **The embedded one.** The build writes `backend/internal/worker/modelcatalog/generated/model_catalog.json.gz`. It serves the first start and a Worker without a connection.
- **The published one.** [`publish-site.yaml`](.github/workflows/publish-site.yaml) writes `https://leapmux.dev/models/model-catalog.json.gz` once a day, and each Worker downloads it once a day. `model-catalog-full.json.gz` beside it also holds the original records of the sources.

The published catalog is the only record of earlier prices. Each run of `task publish-model-catalog` downloads it and continues its history, so a turn keeps the price of its own day.

An agent reports many spellings of a model name, such as `gpt-5-6-terra-medium`. [`match.go`](backend/internal/worker/modelcatalog/match.go) holds the rules that find the model. Set `ModelCatalogProvider` in the registration of an agent that buys all of its models from one provider, such as GitHub Copilot.

The sources vote on each price. A price with more than half of the votes wins. Otherwise the first source of `tieBreakOrder` decides. Edit [`scripts/model-catalog-rules.json`](scripts/model-catalog-rules.json) in these cases:

- **A price is wrong, although most sources agree.** Read the price on the page of the provider, and add it to `verifiedPrices` with the address of the page. Add `until` when the provider announces an end, such as for an introductory price, and `from` for a price that starts later. The vote decides on every other day.
- **A source uses another name for a provider.** Add the pair to `providerAliases`. Compare the model IDs and the prices of both lists first: the same name can mean another service.
- **An agent reports a model name that `match.go` cannot match.** Add it to `aliases`. A family name, such as `opus`, belongs in `familyAliases`, which follows the newest model.

The downloads stay in `~/.cache/leapmux-model-catalog`, and CI downloads them once a week. Run `task refresh-model-catalog` to download them again.

### Building & Cleaning

```bash
task build              # Build backend, frontend, and desktop bundles
task build-backend      # Build the Go `leapmux` binary
task build-frontend     # Build frontend assets
task build-computer     # Build the Computer Use companion, `leapmux-computer-use`
task build-desktop      # Build Tauri v2 desktop bundles for the current platform
task build-desktop-dev  # Fast unbundled debug desktop build for local iteration
task run-desktop-dev    # Launch the unbundled debug desktop build
```

`task build-backend` writes the `leapmux` binary to the repository root. On Linux, the binary is static (`CGO_ENABLED=0`), so it runs on distributions that are older than the build host. The desktop app still needs a glibc that is as new as the one of the build host. Tauri writes bundles under `desktop/rust/target/` and copies final artifacts to the repository root:

- macOS: `.dmg`
- Linux: `.AppImage` and `.deb`
- Windows: `.msi`

A build contains the test hooks of the terminal only with `LEAPMUX_TEST_HOOKS=true`. `task test-e2e` and `task generate-site-media` set the variable for their own builds. A switch between such a build and another one repeats the frontend build, which takes about a minute. To avoid that while you work on E2E tests, export the variable in your shell. Do not give a build with the hooks to a user: a script in its page can read and type in each terminal.

Clean build outputs and generated directories:

```bash
task clean          # Clean all modules
task clean-backend  # Remove leapmux binaries and generated/ directories
task clean-frontend # Remove .output, dist, node_modules, and generated/ directories
task clean-desktop  # Remove desktop binaries, bundles, generated contracts, and Rust target/
task clean-computer # Remove the leapmux-computer-use binary, its Rust target/, and its models
```

### Linting

```bash
task lint             # Run all linters
task lint-versions    # Check documented tool versions against versions.env
task validate-json    # Validate every project-written JSON file against its schema
task lint-proto       # Lint Protocol Buffer definitions
task lint-backend     # Lint Go code (hub + worker)
task lint-frontend    # TypeScript type check (bun check) + oxlint
task lint-scripts     # oxlint on the JavaScript outside frontend/
task lint-desktop     # Lint desktop Go sidecar (golangci-lint) + Tauri Rust shell (clippy + rustfmt)
task lint-computer    # Lint the Computer Use companion (clippy + rustfmt)
```

Auto-fix lint issues:

```bash
task lint-fix           # Fix Go, frontend, scripts, desktop, and the companion
task lint-fix-backend   # golangci-lint --fix
task lint-fix-frontend  # oxlint --fix in frontend/
task lint-fix-scripts   # oxlint --fix on the JavaScript outside frontend/
task lint-fix-desktop   # Desktop Go + Rust (clippy --fix + cargo fmt)
task lint-fix-computer  # Computer Use companion (clippy --fix + cargo fmt)
```

#### JavaScript and TypeScript

[oxlint](https://oxc.rs/docs/guide/usage/linter) checks the format and the code of every JavaScript and TypeScript file. During development, lint only the files that you changed:

```bash
cd frontend && bun run lint src/lib/jsonPick.ts        # One file or directory
cd frontend && bun run lint --fix src/components/chat  # Apply the safe fixes
cd frontend && bun run typecheck                       # Both TypeScript projects
```

One configuration covers the repository:

| File | Contents |
|---|---|
| [`oxlint.config.ts`](oxlint.config.ts) | The entry, and the overrides for the scripts outside `frontend/` |
| [`frontend/oxlint/shared.ts`](frontend/oxlint/shared.ts) | The rules that every file obeys, and the reason for each rejected rule |
| [`frontend/oxlint/webApp.ts`](frontend/oxlint/webApp.ts) | The overrides for the web app and its tests |
| [`frontend/oxlint/leapmuxPlugin.ts`](frontend/oxlint/leapmuxPlugin.ts) | The rules of this project, such as the ban on a DOM `title` |
| [`frontend/oxlint/jsdocPlugin.ts`](frontend/oxlint/jsdocPlugin.ts) | The loader for three rules of `eslint-plugin-jsdoc`, whose own entry requires `eslint` |
| [`frontend/oxlint/chatPipelinePlugin.ts`](frontend/oxlint/chatPipelinePlugin.ts) | The rules of the [chat render pipeline](#three-layer-chat-render-pipeline), which read types |

Rules for working with the linter:

- **Every rule is an error.** The run fails for a warning also.
- **Suppress a finding on its line, with a reason:** `// oxlint-disable-next-line <rule> -- <reason>`. A comment that suppresses nothing fails the lint, and an `eslint-disable` comment has no effect.
- **Give each new ban its own rule** in `leapmuxPlugin.ts`. An override replaces the options of a rule and never merges them, so a ban in a shared option list can disappear from a tree without a message.
- **Add a probe for each project rule** to `frontend/src/test-support/lintRulesCoverTheirTrees.test.ts`. The suite lints small files through the real configuration, so it fails when a pattern no longer matches its tree.
- **Read the diff after `--fix`.** Fixes are safe for each file, but no fix knows your intention.
- **Keep each TypeScript file in a `tsconfig.json`.** The type-aware rules see `any` for each import of a file that no project includes. `frontend/tests/e2e/` has its own project for that reason.
- **Keep `eslint` out of the lockfile.** Some plugins of oxlint declare it as a peer, and Bun installs a peer. `packageExtensions` in `frontend/package.json` makes each of those peers optional. Add an entry there when you add such a plugin.

#### Go

[`.golangci.yml`](.golangci.yml) enables each linter by name, with the reason for each option.

- **Suppress a finding on its line, with a reason:** `//nolint:<linter> // <reason>`. `nolintlint` rejects a suppression without a reason, and one that suppresses nothing.
- **Read each change of `task lint-fix-backend`.** `errorlint` replaces `err == ErrX` with `errors.Is(err, ErrX)`, which is wrong where a bare value and a wrapped value mean different things. It also breaks a function that walks an error tree one level at a time. Keep the comparison there, and state the reason.
- **Check `rows.Err()` after each loop over `rows.Next()`.** The loop ends in the same way at the last row and at a failed read.

#### Rust

The repository has two Rust workspaces: the desktop shell in `desktop/rust/` and the Computer Use companion in `computer/rust/`. `[lints]` in [`desktop/rust/Cargo.toml`](desktop/rust/Cargo.toml) enables the `pedantic` group of Clippy and chosen lints of the other groups, with the reason for each exception. [`computer/rust/Cargo.toml`](computer/rust/Cargo.toml) has its own `[lints]`.

- **State why each `unsafe` block is sound**, in a `// SAFETY:` comment directly above it.
- **Suppress a finding with a reason:** `#[expect(clippy::<lint>, reason = "...")]`. Use `allow` only where one platform has the finding and another one does not.
- **Log through `shell_log!` in the desktop shell.** A print reaches no log file.
- **Remember the other platforms.** Clippy reads only the code of the platform that it runs on. CI runs it on macOS, Linux, and Windows.

Always lint the desktop shell through `task lint-desktop`, never `cargo clippy` directly: the task first builds the Go sidecar that Tauri's bundle resources expect (`../go/bin/*`), and also runs `cargo fmt --check`. Without the sidecar, `cargo clippy` fails with a misleading build error.

### Documentation Site

The documentation site at [leapmux.dev](https://leapmux.dev) uses [Hugo](https://gohugo.io/) and [Hextra](https://imfing.github.io/hextra/) under `site/`. Hugo is pinned as a `go tool` dependency in `site/go.mod`, so no separate installation is required.

```bash
task site                                         # Build static site into site/public/
task dev-site                                     # Live-reload dev server at http://localhost:1313
task generate-site-media                          # Regenerate all light/dark docs PNGs and MP4 clips
task generate-site-media -- transcript-navigation # Regenerate specific screenshot(s) or clip(s)
task generate-site-media -- --list                # List all selectable media targets
task test-site                                    # Compare the translations with the English pages
```

See [site/README.md](site/README.md) for the full site structure, media rules, and verification checks. [Documentation](#documentation) states what to update with a change and the rules for the text.

### Docker Images

Build multi-stage Docker images (buf, Bun, Go; versions pinned in `versions.env`):

```bash
task docker-build                 # Build Alpine and Ubuntu variants, without and with browser
task docker-build-alpine          # Alpine only
task docker-build-ubuntu          # Ubuntu only
task docker-build-alpine-browser  # Alpine with browser for Browser tabs
task docker-build-ubuntu-browser  # Ubuntu with browser for Browser tabs
```

Override the default platforms (`linux/amd64`, `linux/arm64`) and tag:

```bash
task docker-build-alpine PLATFORM=linux/amd64 TAG=leapmux:dev
```

Browser images run `leapmux daemon worker browser check --stray-traffic` as their final build step, so any browser that fails to start or emits unsolicited network traffic fails the image build. See the [Browser Tabs guide](https://leapmux.dev/docs/workspace/browser/) for usage.

After publishing every image variant, GitHub Actions deletes untagged versions from `ghcr.io/leapmux/leapmux` last updated more than seven days ago, preserving tagged versions and every manifest required by a tagged or recent version (up to 300 deletions per run, oldest first, stopping early if the GitHub API budget is reached).

### Third-Party License Notice

Regenerate `NOTICE.md` and `NOTICE.html` whenever dependencies change:

```bash
task generate-notice
```

Regular build targets do not run this task. It fails if any dependency lacks a license file or if a vendored override's license identifier differs from the upstream package.

---

## Backend Conventions (Go & SQL)

### Database & `sqlc` Rules

- **Edit `00001_initial.sql` in place:** the three files of the Hub (SQLite, PostgreSQL, and MySQL), and the one of the Worker (see [Pre-Release Schema and Protobuf Rules](#pre-release-schema-and-protobuf-rules)).
- **Keep every `sqlc` input strictly ASCII.** Both `queries/*.sql` and `migrations/*.sql` under `backend/internal/hub/store/{sqlite,postgres,mysql}/db/` and `backend/internal/worker/db/` must contain only ASCII bytes. A non-ASCII character (such as an em dash `—` or smart quote inside a comment) makes `sqlc` fail with a misleading `mismatched input 'SELECr'` error at the wrong line. Use `--` and ASCII punctuation. `TestSQLCInputsAreASCII` in `backend/internal/hub/store` checks the files of the Hub and of the Worker.

### Enum Columns Store Proto Enum Ordinals

Any database column whose values form a closed set takes its numbering from a protobuf enum and stores the integer ordinal, never a string name. Internal Hub or Worker vocabularies that do not appear in RPC messages go in `proto/leapmux/v1/storage.proto`.

Why: otherwise Go and three SQL dialects each maintain separate string lists, and a rename leaves SQL predicates stale or turns drift into a silent fallback value.

Follow these five rules:

1. **`CHECK` the range starting at `1`.** For `AgentProvider`, list the assigned numbers explicitly. Proto3 fixes `UNSPECIFIED` at `0` and an unset Go field is `0`, so starting at `1` rejects forgotten writes. Two documented exceptions exist: `agents.goal_status` (`0` means "no goal") and `control_response_payloads.follow_up_kind` (`0` means "no follow-up input", tied by a `CHECK` to an empty `follow_up`).
2. **Admit less than the enum declares** when a value is derived or owned by another table (for example, `AGENT_GOAL_STATUS_DORMANT` and the two `ControlResponseState` values representing a request without an answer row). Document the reason at the column.
3. **Bind the ordinal as a query parameter** from the Go constant so renumbering propagates automatically. Write a numeric literal only where a bound parameter cannot work: in schema definitions or SQLite partial-index predicates (SQLite matches those syntactically, making a bound `?` ineligible for the index). Pin every such literal in `enum_column_numbering_test.go` (`hub/store` and `worker/db`) and cite the guard in a schema comment.
4. **Define a Go domain type over the proto enum** (`type Status leapmuxv1.BackgroundTaskStatus`) — not an `iota`, not a type alias — so ordinals stay unified, conversions are casts, and the domain type keeps its own methods.
5. **Keep wire payload vocabularies separate from storage.** Notification and RPC string formatters (`bgtask.StatusWire`, `agent.GoalStatusWire`, `oauth.ProviderTypeWire`, `store.AppRegistrationSourceWire`) state that they are not the storage format. Add an inverse parser only when a caller reads those strings inward.

### Add a Hub Service or a Scope

The compiler finds few of these places. Tests find most of the others.

A new service or method of the Hub:

| Place | What it needs |
| --- | --- |
| `proto/leapmux/v1/<service>.proto` | The method with its access options (`access.proto`): the scope, or that it is public |
| `backend/hub/server.go` | The registration of the handler |
| `backend/internal/hubrpc/methods.go` | An entry in `Registry` when the CLI or a tab calls the method |
| `backend/internal/hub/auth/delegation_procedures_test.go` | The reason when a tab of a Worker may call the method |
| `backend/internal/hub/captcha/protected_procedures_test.go` | The reason when a public method needs no captcha |
| `backend/internal/audit/identity.go` | For a call of a Worker: how the handler checks its owner |
| `backend/internal/rpcaccess/rpcaccess.go` | `MetadataOnlyLogging`, when a request or an answer can hold private text. A test finds a missing entry for a new call only in these features: the side chats, the shared memory, the Automations, the notification channels, and the search. |
| `frontend/src/api/clients.ts` | The client, when the app calls the service |

A new scope:

| Place | What it needs |
| --- | --- |
| `proto/leapmux/v1/scope.proto` | The value of `Scope` |
| `contracts/scopes.json` | The token, the two texts, one category, and the scopes that it includes |
| `backend/internal/authscope/authscope.go` | `delegationCeiling`, when a tab of a Worker gets the scope. `ScopeSet` has room for the numbers up to 63. |
| `backend/internal/hub/oauthapp/builtin.go` | `ControlCLIScopes`, when the `leapmux` command asks for it |
| `site/content/docs/self-hosting/app-authorization.md` | Its row in the table of the permissions. `scripts/scope-docs.test.mjs` compares the table with the contract. |

### Agent Providers

Each backend provider lives in its own Go package under `backend/internal/worker/agent/providers/`, paired with a frontend plugin folder under `frontend/src/components/chat/providers/`.

**Protocol families:**

- **Native protocols (13):** `claude`, `codex`, `copilot`, `pi`, `zcode`, `ohmypi`, `commandcode`, `deepseekharness`, `qoder`, `muse`, `antigravity`, `opencode`, `hermes`.
- **ACP on shared `providers/acp` (`acp.Start`) (2):** `grok`, `devin`.

Protocol decisions to preserve:

- `opencode` drives OpenCode v2's native HTTP server and reads SSE.
- `copilot` is **not** ACP (`providers/copilot/connection_test.go` and `session_lifecycle_test.go` assert no `--acp` argument).
- `ohmypi` shares no code with `pi` (divergent RPC events, commands, and session files).
- `muse` speaks native Muse Session Protocol (MSP) via `muse serve` for controls absent from Muse's ACP adapter.
- `antigravity` hosts its language server via `agy acp` and speaks the LS protocol because ACP emits nothing between prompts and `agy --hub` ignores approval config.
- `devin` runs `devin acp` and also reads Devin's session database, read-only, because ACP omits the pictures of tool results, the text of most tool results, and the path of a long output.
- `hermes` speaks `hermes-gateway-v1`, the WebSocket protocol of the user's own Hermes gateway, instead of `hermes acp`, which drops the subagent events, the goals, the compaction status, the rate limits, and the questions. The viewer finds or starts the gateway through `hermes gateway attach --start`. Normal reconnects leave the shared service and its configuration alone.
  - Only the direct Worker owner can review and restart a verified Hermes user service. A tab needs a live connection to a served profile of that gateway instance. The registered Worker menu also supports a local review without an attached tab. Every route in **All Workers** needs a verified viewer.
  - The Worker discloses all served profiles and any shared cleanup. Group aliases by the opaque instance key within one review. Confirm once per selected gateway through the reviewed Worker and channel. The single-use review expires after 60 seconds. Recheck the owner, service, process, profiles, cleanup and activity before signaling. Never change the service definition or retry after an uncertain result.
  - Use the isolated socket and supervisor fixtures for unit tests. For the browser cases use the tagged setup binary and the marker-only suite environment. Only private fixture Workers receive the loopback URL, token and synthetic instance. Never run a restart test against an installed gateway.

**Strict provider boundary:** Anything that depends on one provider's wire format or message shapes **must** live in that provider's package — never in package `agent`, `providers/internal/providerkit`, a shared `default*` helper, or a `switch` on provider.

- **Backend:** Add a method to `Provider` in `backend/internal/worker/agent/provider.go` (for example, `IsSelfDisplayingControlTool`), implement it in each provider package, and dispatch through `Manager.Registry().Plugin(provider)`. `providers.Registrations()` lists every provider explicitly; `bootstrap` builds the single `Registry` from it.
- **Compiler & test enforcement:** Providers import `agent` (so `agent` cannot import providers), and only `providers/**` can import `providers/internal/*`. `providers/imports_test.go` allows Grok, Devin and OpenCode to import the shared ACP package. OpenCode uses its static option groups. OpenCode and ZCode share a test fixture for session queries. `TestShippedBinaryLinksNoTestSupport` (`cmd/leapmux`) ensures test-support packages (`agenttest`, `acptest`, `claudetest`, …) never link into the shipped binary.
- **Diagnostics:** Each provider `Registration` declares `InspectInstallation` (executables, version, and shell-callable detection), `CheckSignIn` (non-interactive sign-in state without a session, when supported outside the catalog probe), and `CredentialVariables` (environment variable names checked for presence and redaction).
- **Conformance testing:** Test each provider in its own package using shared suites from `agent/agenttest` and `acp/acptest`. `providers/conformance_coverage_test.go` declares the required suites per provider.
- **Frontend:** Add provider capabilities to `ProviderPlugin` (`frontend/src/components/chat/providers/capabilities.ts`: `transcript`, `session`, or `configuration`) and implement them per plugin. Permission presets live in Go's `Registration` (`PermissionPresets`) and arrive via `AgentInfo.permission_presets`. `registry.ts` only registers and looks up plugins. Neutral shapes (`{content}`, `{controlResponse}`) may share a `default*` helper; provider-specific parsing stays in its plugin.
- **Icon:** Add the icon to `icons/agents/` and to the README. Then run `task generate-provider-dark-icons`, which writes a version for dark pages to `icons/agents/dark/` when the icon is black or nearly black. The README and the site show both, and `scripts/provider-dark-icons.test.mjs` finds a missing one.

### Backend Provider Package Roles

Use consistent filenames across concrete provider packages, creating a file only when the provider owns that role:

| File | Role |
|---|---|
| `agent.go` | Concrete agent type, state, and core runtime methods |
| `start.go` | `Start` and startup setup (include `var _ agent.StartFunc = Start`) |
| `registration.go` | `Registration`, binary locator, and static provider metadata |
| `catalog.go` | Model and option catalog data, discovery, and conversion |
| `settings.go` | Live option methods, settings snapshots, and shared axis tables |
| `control.go` | Control requests and replies |
| `control_prompt.go` | `ReadControlRequest` and `AnswerControlRequest` (neutral prompts and answers) |
| `output.go` | Conversation output handlers and live output state |
| `events.go` | Protocol event decoding and dispatch when they form one unit |
| `rpc.go` | Request/reply transport and response routing |
| `session.go` | Session state and refresh logic when separate from core lifecycle |
| `session_wire.go` | Session wire types when separate from lifecycle code |
| `session_lifecycle.go` | Session open, reset, and restore operations |
| `stop.go` | Stop lifecycle and stop-window logic when separate from core lifecycle |
| `subagent.go` | Child-agent state and transcript handling |
| `connection.go` | Process connection ownership and setup |
| `family.go` | Startup shared by providers in one protocol family |
| `family_base.go` | Base behavior shared by one protocol family |
| `model_names.go` | Model ID normalization |
| `launch_env.go` | Launch environment detection |
| `sign_in.go` | `CheckSignIn`: reads the sign-in state without a session |
| `reply_text.go` | `ReplyText`: reply text of a stored row matching browser transcript extraction |
| `search_text.go` | `SearchText`: typed searchable parts of a stored row matching browser transcript extraction |

Additional package conventions:

- Keep the locator and static fallback groups in `Registration()`. Read them at startup via `providerkit.ResolveLaunch` or a shared family start; never duplicate the locator in startup code.
- When one axis table supplies both live settings and static defaults, derive both from that single table.
- A transport may keep `HandleOutput` in `rpc.go` when RPC replies must be routed ahead of conversation events; keep event interpretation in `output.go` or `events.go`.
- Protocol families may share startup and base behavior, but every concrete provider keeps its own `agent.go`, `start.go`, and `registration.go`.
- Match test filenames to the roles they test. Do not add a redundant `native_` prefix when a package has only one transport.

### Failure Handling & Git Operations

Keep failure handling as simple as the workflow allows. Use transactional coordination where it protects a required invariant or prevents serious data loss.

In LeapMux code that interacts with Git, treat Git operations as best effort:

- Prefer existing Git commands and their built-in safety checks.
- If a command fails, report to the user what completed and what failed or remains uncertain, and continue independent work.
- Add stronger safeguards only when a concrete failure could cause serious data loss, such as deleting uncommitted files or an unrelated checkout.

### Logging

LeapMux Desktop copies each record at `INFO` and above to its log file (`desktop/go/desktop_log.go`), and users attach that file to public bug reports.

- Never log a password, a token, a key, a URL with its query, or the text of a message at `INFO` or above. A debug record never reaches the file.
- Pass text that another program wrote and that can quote a conversation, such as the standard error of an agent, as `logging.ConsoleOnly`. The file then holds only its length.
- In the Rust shell, log through `shell_log!`. It writes to the same file.

---

## Frontend Conventions (SolidJS, CSS & UI)

### Three-Layer Chat Render Pipeline

The chat UI is split into three strict layers (each layer's `README.md` holds the complete reference):

1. **Extraction (`frontend/src/components/chat/providers/`):** Each plugin reads **one** agent's wire format, owns its tool names, method names, and envelope tokens, and returns provider-neutral model values. It renders nothing (no JSX, DOM, or Solid signals). The single entry point is `extractChatRow` (`rowExtraction.ts`) via `prepareChatRow`.
2. **Neutral model (`frontend/src/components/chat/model/`):** Owns the `ChatRow` union, `ToolCall`, and one file per `ToolKind` in `model/tools/`. Knows no provider and draws nothing (no `.tsx`, no presentation types — model-owned unions such as `ReminderSeverity` and `ToolIconHint` express intent for layer 3 to map). Imports only `~/lib/*`, `~/generated/*`, `~/models/*`, its own tree, and the three pure diff modules (including `import type`).
3. **Rendering (`frontend/src/components/chat/results/`):** Renders markup from the neutral model and design tokens. `renderRowContent` (`rowRenderers.tsx`) is the single exhaustive `switch` (`assertNever`) mapping row kinds to markup. Layer 3 never imports `../providers/`, parses provider bytes, or branches on `AgentProvider`, a tool name, or a wire token.

Control requests follow the same split: the Worker translates each provider request into a neutral prompt (`Provider.ReadControlRequest`), shared components in `components/chat/controls/` draw it, and the neutral decision returns via `Provider.AnswerControlRequest`.

**Automated enforcement (`frontend/oxlint/chatPipelinePlugin.ts` & `frontend/oxlint/leapmuxPlugin.ts`):**

- `layer-imports` — enforces import boundaries in both directions.
- `no-provider-decision` — rejects provider comparisons, switches, keyed lookups, provider-deciding helpers, and bare wire tokens (derived automatically from `PROVIDER_PROTOCOLS` contracts in `scripts/generate-contracts.mjs`).
- `no-forbidden-assertion` and `plugin-registration-only` (`plugin.ts` registers and imports hooks only).
- `no-provider-markup` bans JSX under `providers/` outside tests and the two `testUtils.tsx` helpers.
- `src/test-support/chatLayerStructure.test.ts` and `src/test-support/lintRulesCoverTheirTrees.test.ts` guard the directory structure and the lint configuration.

**Frontend owns message extraction:** Extracting previews, summaries, or plaintext is layer 1's responsibility in the browser, never the Go backend's. Two stated exceptions exist in Go, both pinned to layer 1 by cross-language conformance fixtures: `Provider.ReplyText` (needed by `leapmux agent send --wait`, where no browser runs; pinned by `testdata/reply_text_conformance.json` and `replyTextConformance.test.ts`) and `Provider.SearchText` (needed by Worker-local full-text indexing across transcripts, and by side chats to leave out a step without text and to read the error of a notice; pinned by `testdata/search_text_conformance.json` and `searchTextConformance.test.ts`). A third exception has no fixture: `Provider.TurnEndText` reads the final text or the error of a turn end for a side chat. Keep it equal to the `resultDivider.ts` of the provider. `TestTurnEndTextReadsTheErrorOfAFailedTurn` covers a failed frame of each implementation.

### Design Language (Warm Precision)

The frontend app, desktop launcher, server-rendered OAuth pages, bundled `NOTICE.html`, and Hugo site (`site/`) share one Warm Precision design system defined in two contracts:

- `contracts/theme-default.json` — warm paper/stone light and dark palettes, WCAG AA light `--primary` (`#0f766e`), and light/dark `--muted-foreground`.
- `contracts/design-tokens.json` — radii (including inset pill and floating overlay radii), typography (font stacks, CoreText font smoothing, `13px` chrome and `11px` section-header sizes, optical tracking), frosted overlay blur/opacity/border/sheen/inset tokens, code tint percents, scrollbar geometry/alphas, derived OKLab `color-mix` percents, light/dark shadows, focus halo, and motion.

Design rules:

- **Read from contracts; never duplicate literals.** Edit the contract JSON and run `task generate-contracts` (plus `task generate-notice` when `NOTICE.html` changes). Frontend modules import `~/generated/contracts/design-tokens`; Go OAuth pages splice `contracts.OAuthPagePaletteCSS` and `contracts.OAuthPageDesignTokensCSS`; `site/assets/css/theme-tokens.css` reads both contracts mounted by `site/hugo.yaml`.
- **Radius ladder:** `--radius-small` (`2px`: inline code, checkboxes, tight tags), `--radius-medium` (`4px`: inputs, buttons, tabs, toolbars, code blocks, alerts), `--radius-pill` (`5px`: inset pill rows in menus, pickers, sidebars, trees, and nav lists), `--radius-large` (`8px`: cards, dialogs, floating windows), `--radius-overlay` (`10px`: frosted floating overlay shells), `--radius-full` (`9999px`: status dots, pills). Reserve `--lm-radius-showcase` (`12px`) for website showcase frames only.
- **Flat controls, frosted overlays, and elevation hierarchy:** Keep buttons flat (no 3-sided bevel, no `:active` translate shift) and in-flow cards (`.card:not([popover])`) shadow-free (`1px` border only). Give all floating overlay surfaces — menus (`popoverMenuClamp`), floating cards (`popoverCard`, `floatingCardSurface`), tooltips (`Tooltip`), chat outline/rail lens, selection quote popover, and toasts — the shared frosted translucent surface (`--overlay-surface`, `--overlay-backdrop`, `--overlay-border`, `--overlay-shadow`, `--radius-overlay`) so every overlay adapts across all 31 theme variants. Keep modal `<dialog>` panels, sidebars, and main panes opaque. Reserve `--shadow-medium` and `--shadow-large` for floating surfaces, using warm `--foreground`-tinted shadows in light mode and black shadows in dark mode. Text inputs use a `2px` focus halo (`--ring` / `--danger`).
- **Grouped sections and cards (no bordered `<fieldset>`/`<legend>`):** Never draw a Windows-style notched group box by putting a visible border on `<fieldset>` with a `<legend>` label sitting on the top border. Group related items in dialogs and panels with either:
  - an in-flow flat card (`1px solid var(--border)`, `var(--card)` surface, `var(--radius-large)` or `var(--radius-medium)` radius, shadow-free) with an internal header row (`cardHeader` pattern, as in `WorkerSetupPanel.css.ts`) and `role="group"` + `aria-labelledby` when a group accessible name is needed; or
  - a plain `<section>` headed by an `overlineProperties` (`~/styles/shared.css`) label above the content.
  Reserve `<fieldset>` for borderless form-control grouping where native `disabled` inheritance is wanted, with no notched legend border.
- **Badges (`badge` / `badge compact`):** Render passive status, metadata, count, language, and category badges with Oat UI's `<span class="badge" data-variant="...">` or `<span class="badge compact" data-variant="...">` (for dense rows, headers, cards, and popovers). Never hand-roll badge geometry (`backgroundColor`, `borderRadius`, `padding`, `fontSize`) in `.css.ts`; add a local class only for layout or typography modifiers such as `maxWidth`, `marginBottom`, or `fontVariantNumeric: 'tabular-nums'`.
  - Always set `data-variant="secondary"` for neutral metadata. Never leave bare `class="badge"` or `class="badge compact"` without `data-variant` (or `.outline`), because bare `.badge` applies Oat's solid `--primary` fill and breaks teal restraint. Use `data-variant="success" | "warning" | "danger"` for semantic states.
  - Write badge copy in sentence case (`Window-local`, `Closed chat`, `Earlier attempt`) and preserve proper casing for languages, acronyms, and proper names (`Go`, `TypeScript`, `JSON`, `SSH`) — never raw lowercase identifiers (`go`, `user`).
  - Use `<IconButton icon={Maximize2} size="sm" ... />` for panel or sidebar pop-out and expand actions (matching `Artifacts`, `Usage`, and `DockedSearchPanel`) instead of text `outline` buttons.
- **Right-align all sidebar badges.** Keep pins, check marks, and other label icons beside the label with the same gap whether or not the row has actions. Group badges at the right edge with `var(--space-1)` between them. Use `rowBadges` from `~/components/tree/sharedTree.css` for a group in a tree row. Reserve space for persistent controls and notification dots. Float hover and focus controls over the badges. Keep both positions fixed and the badges at full opacity. Let long labels truncate before they displace a badge.
- **Color, contrast, and teal restraint:**
  - Use `IconButton` for neutral icon controls. Custom controls can reuse `iconButtonHover` from `~/styles/tokens`. It tints the background with `--hover-veil` and keeps the glyph and focus ring at full opacity. When actions float over text, use `floatingActionSurface` with the underlying row color so the text stays distinct from the icons.
  - Reserve `--primary` / `--lm-theme-primary` for primary actions, active navigation, focus rings, links, and transient menu/picker hover highlights. Keep passive metadata (date pills, step numbers, pre-release badges, secondary tags) neutral on `--muted` or `--card` with `--muted-foreground`.
  - Plain `<button>` inherits Oat's solid `--primary` fill. Never leave a Cancel button, secondary action, or dropdown trigger unstyled: give Cancel and secondary buttons `class="outline"` (plus `data-variant="danger"` when opening a destructive confirmation), and compose `fieldTrigger` (plus `fieldTriggerChevron` from `~/styles/shared.css`) on form-field dropdown triggers.
  - **Order of buttons.** Right-align a row of actions with `actionsFooter`. Put the main action last among the direct actions. An independent action such as **Snooze** can stand at the left end of a row with **Deny** and **Allow**.
  - **Put More (⋯) last in its group.** In a toolbar, card, list row, or footer, put the three-dot menu after all direct actions for the same item. For example, use **Deny**, **Allow**, then **⋯**. This keeps frequent actions easy to find and gives extra commands a consistent location. Keep this order when the group wraps or collapses. Use the same order in the DOM so `Tab` follows the visible buttons. A menu for a particular field or a collapsed breadcrumb stays with that item.
  - **Toast actions (`Toast.tsx`):** Render toast action buttons as `class="outline small"` inside a full-width, right-aligned `.toast-actions` footer row (matching `actionsFooter`). Keep toast buttons neutral (`outline`) rather than solid `--primary` so peripheral notifications do not pull focus from the active pane or clash with `danger` toast accents. Truncate long action labels to one line with an ellipsis inside the toast card and pair them with `<Tooltip showWhen="clipped">` so the full label remains readable on hover or focus.
  - **No one-side borders; prefer inset rounded pill rows.** Never mark a row, a tab, a block, or a box with a bar on one side: not a selected, active, or highlighted one, and not an alert, a callout, a notice, or a toast. This holds for a border (`border-left`, `border-inline-start`, `border-bottom`), for an inset shadow (`box-shadow: inset Npx 0 0 …`), and for a bar that a `::before` or an `::after` draws. Use a fill and a text color. The one marker that stays is the change bar of a diff, at the start of an added or a removed line. Every other line on one side stays only where it marks nothing: a divider between two areas, a blockquote, the lines that connect the steps of a chat, the grid of a table, and the text cursor. Give menu, picker, sidebar, tree, and nav rows `5px` inset rounded pill geometry (`--radius-pill`, `--overlay-inset` horizontal clearance). Transient menus and pickers invert hovered/focused/highlighted items to `--primary` / `--primary-foreground` (and `--danger` / `--danger-foreground` on danger items); persistent navigation uses neutral fills. Sidebar and tree rows use the opaque surfaces from `sidebarPalette.ts`. Contrast against `--card` increases from `--sidebar-hover` to `--sidebar-selected` to `--sidebar-selected-hover`. Keep the keyboard focus outline independent of selection. In the workspace list, align workspace and checkout chevrons and indent each tab level by 16 CSS px.
  - Use derived OKLab tokens (`--primary-hover`, `--warning-text`, `--success-text`, `--danger-text`) for hover fills and semantic text; raw `--warning` / `--success` / `--danger` fail light-mode text contrast. Never use a surface token (`--background`, `--card`, `--muted`, `--accent`, `--secondary`, `--faint`) as a text `color`.
  - Style alerts (`[role="alert"]`, `.lm-callout`, `.hextra-alert`) with the same `1px` neutral border on each side, a subtle semantic surface, and WCAG AA semantic text/icon tokens. Oat gives alerts and toasts a bar at the start, and `global.css.ts` removes it.
  - Intentional exceptions: brand mark artwork (`BootSplashIcon`, favicon, app icon) keeps `#0D9488`, and website `.lm-phone-frame` mockups keep device chassis colors.
- **Typography, font smoothing, copy, and icons:** Keep Oat's `-webkit-font-smoothing: antialiased` on the app's `body`. The Hugo site and `NOTICE.html` use the design token for font smoothing (`auto`). Use `--text-chrome` (`13px`) with `--tracking-chrome` (`-0.006em`) for menus (`23px` compact rows, `1.25` line-height; `36px` / `--text-6` on coarse pointers), pickers, and sidebar/tree rows, and keep trailing menu shortcuts at `--text-chrome` (inverting with the row on hover). Use `overlineProperties` (`~/styles/shared.css`) for non-uppercase semibold section labels (`--text-section-header` = `11px`, `0em` tracking, `--muted-foreground`). See [Capitalization and ellipses](#capitalization-and-ellipses) for UI text examples. Keep settings row headings (`SettingRow`) at `--text-6` (`16px`), and use `lucide-solid` icons instead of raw emoji in UI controls.
- **Website (`site/`) conventions:** Use `--lm-theme-*`, `--lm-radius-*`, `--lm-shadow-*`, and `--lm-duration-*` in page stylesheets, `mermaid-card.css`, and `panzoom-dialog.css` instead of hardcoded hexes or cool Tailwind slate grays. Keep Hextra's `.dark` gray ramp mapped to warm stone tokens (`50–950`, including `500`), keep `site/layouts/_shortcodes/callout.html` free of Tailwind `hx:bg-*-100` classes, and match or exceed Hextra's unlayered selector specificity when overriding `.hextra-code-block`, `.hextra-alert[data-alert]`, or `.hextra-scrollbar` in `site/assets/css/custom.css`. After visible UI changes, regenerate affected docs media serially with `task generate-site-media` (or `task generate-site-media -- <targets>`), then run `task site`.
- **Guards:**
  - `frontend/src/test-support/badgesUseOatClass.test.ts` (hand-rolled passive badge/tag CSS classes and bare `.badge` elements missing `data-variant` or `.outline`)
  - `frontend/src/test-support/noOneSidedBorders.test.ts` (a border, an inset shadow, or a drawn bar of 2px or more on one side, and Oat's bars on alerts and toasts)
  - `frontend/src/test-support/noUndefinedCssVars.test.ts` (undefined `var(--*)` reads and surface-as-text `color`)
  - `frontend/src/styles/themes/themes.test.ts` (OKLab derived contrast across all 31 variants, Default card-surface AA, scrollbar alpha parity)
  - `backend/internal/hub/service/oauth_page_css_internal_test.go` (OAuth token resolution)
  - `scripts/verify-site.mjs` (`verify-site-theme.mjs`: site palette, design tokens, `.dark` gray ramp, zero Tailwind callout classes, and tabs with a fill and without a bar on one side)

#### Capitalization and ellipses

Choose the capitalization of English UI text by its role. The name of an action is in title case everywhere, so each place shows the same words: the **Restart Worker…** menu item opens the **Restart Worker** dialog, and its confirmation button reads **Restart Worker**. Everything else is in sentence case.

| UI element | Style | Examples |
|---|---|---|
| Menu item, button, command, and toast action | Title case | **Restart Worker…**, **Delete Branch…**, **Stop Work and Restart**, **Sign In** |
| Icon button: its tooltip and its accessible name | Title case | **Close Tab**, **Zoom In**, **More Options** |
| Choice or switch that names an action | Title case | **Keep Worktree**, **Create New Worktree**, **Keep Draft** |
| Tab, section of Preferences, and accessible name of a menu | Title case | **New Tab**, **Developer Tools**, **Viewport Size** |
| Heading inside a menu | Title case | **Sort By**, **Saved SSH Hosts** |
| Title of a dialog or a page that states an action, or that repeats the label of the control that opens it | Title case, no trailing ellipsis | **Restart Worker**, **Verify Your Identity**, **Preferences** |
| Any other title: a question, a statement, or a thing | Sentence case | **Reset SSH Worker registration?**, **Worker public key changed**, **Session goal** |
| Heading inside a page, a panel, or a dialog | Sentence case | **Tabs to close**, **Pending launches**, **To start again** |
| Field label, name of a setting, table header, value of a choice, badge, status, and placeholder | Sentence case | **Display name**, **Terminal font size**, **This device**, Loading Workers… |
| Sentence: a description, a hint, an error, and the reason why a control is disabled | Sentence case | The installed binary stays in place until shutdown. |

Follow the Apple Human Interface Guidelines for [buttons](https://developer.apple.com/design/human-interface-guidelines/buttons) and [menus](https://developer.apple.com/design/human-interface-guidelines/menus). In title case, capitalize the first and last words and all principal words, also after a hyphen (**Side-by-Side View**). Lowercase internal articles, coordinating conjunctions, and short prepositions, as in **Open in Browser**. Capitalize particles in verb phrases, as in **Sign In with Passkey**.

Use the Unicode ellipsis `…` (`U+2026`, never `...`) when a command requires more input before it can run, and in the text of a running action (**Saving…**). Omit it from the button that performs the action. Keep the question mark when the dialog title is a question.

**Hub** and **Worker** always have a capital letter. Preserve the spelling of other proper names and acronyms, as in **Claude Code restart results**. Leave titles supplied by users, files, agents, and web pages unchanged.

Write for the person who uses the app, with the words of [site/WRITING.md](site/WRITING.md#words). Say "agent" and not "provider", "version" of an artifact and not "revision", and never show the name of an RPC, a payload, or a process of LeapMux.

`scripts/ui-labels.test.mjs` fails when two strings of the app differ only in letter case, when a string ends in three dots, and when a button, an icon button, a menu, or the title of a dialog is not in title case. Its two lists hold the exceptions, each with its reason. A changed label also changes the documentation, the E2E specs, and the screenshots.

### Styling with vanilla-extract (`.css.ts`)

- **Never write a bare `*.css.ts` basename inside a `.css.ts` file, even in a comment.** Write `~/styles/global.css.ts` or `./widgets/SpanLines.css.ts`, never `global.css.ts`. A bare basename breaks vanilla-extract's file scope with `Styles were unable to be assigned to a file` at an unrelated line, causing every importing test to fail to load.
- **Use `@knadh/oat` tokens, never guessed Tailwind names.** Prefer `var(--space-N)` (`--space-1` = `4px`, `--space-2` = `8px`, `--space-3` = `12px`, …) over pixel literals for `gap`, `margin*`, and `padding*`, and use the `--radius-*` ladder for `borderRadius`. Reserve pixel literals for fixed dimensions (resizers, scrollbars) or absolute offsets. Oat defines `--text-1`..`--text-8` (`--text-6` / `--text-regular` = `1rem`, `--text-7` = `0.875rem`, `--text-8` = `0.75rem`), `--leading-normal` (`1.5`), and `--font-normal` / `--font-medium` / `--font-semibold` / `--font-bold`. Undefined tokens like `--text-sm` or `--radius-sm` pass TypeScript and oxlint and silently fall back to browser defaults — run `task test-frontend -- src/test-support/noUndefinedCssVars.test.ts` after editing `.css.ts` files.
- **Align controls and indicators with the first line.** Vertically center checkboxes, radio buttons, icons, status dots, and similar elements on the first line of the adjacent text, even when the label wraps or has a description. Use CSS Grid with a separate first row for a single-line label. For a label that can wrap, center the control in a `1lh` wrapper at the start of the text, using the label’s line height. Avoid pixel offsets and estimates based on font size.
- **Pin CSS Grid tracks to `minmax(0, 1fr)` around truncating rows.** Without an explicit track, CSS Grid defaults to `minmax(auto, 1fr)` (`min-content` floor), blocking inner flex labels from shrinking and causing clipping instead of ellipsis. Set `grid-template-columns: minmax(0, 1fr)` on the grid wrapper and `min-width: 0` on its child.

### Component & Code Patterns

- **Direct imports:** Prefer direct imports over re-export aliases (`export { foo as bar } from '...'`). Import canonical exports directly, and rename a canonical export if it is too generic. Leave existing aliases untouched unless you are already editing that file.
- **Dialog scrolling:** Use `<Dialog>` from `~/components/common/Dialog`. Put the content in one `<section>` and the actions in a sibling `<footer class={actionsFooter}>`. For a submit action, wrap both in the same `<form>`. The section scrolls and the footer stays visible. Let the shared component handle height and overflow. A viewer or split pane may scroll its own panels. Never clip content or put the only way to submit inside a scrolling list. Test long content in short desktop and phone viewports. Scroll to the last item and check that the footer buttons stay visible and clickable.
- **Tooltips (`<Tooltip>`):** Hover text on an interactive element uses `<Tooltip>` (`~/components/common/Tooltip`), never a bare DOM `title` attribute. Pass `ariaLabel` when the control has no visible text so the tooltip also serves as its accessible name:

  ```tsx
  <Tooltip text="Remove Link, Keeping the Text" ariaLabel>
    <button onClick={remove}><Icon icon={Trash2} size="xs" /></button>
  </Tooltip>
  ```

  `title` on any lowercase DOM element is a lint error (`leapmux/no-dom-title`), including on disabled controls (`Tooltip.tsx` documents disabled-control handling). Components that spread props onto a DOM node must omit `title` from their prop type (as `IconButton` and `ConfirmButton` do), because the linter cannot inspect spreads.
- **Potentially truncated labels (`<ClippedText>`):** Use `<ClippedText>` (`~/components/common/ClippedText`) for single-line text that can truncate with an ellipsis. It pairs `clippedText` (`~/styles/shared.css`) with `<Tooltip showWhen="clipped">` so truncated text always reveals its full label on hover, supports `detail` for an explanation shown below the label, and supports `focusWhenClipped` for non-focusable truncated labels that keyboard users need to inspect. Pass decoration classes only — never compose `clippedText` onto a class passed to `<ClippedText>`. Take `clippedText` directly only in the documented exceptions in `~/styles/shared.css.ts` — including when an interactive control (`<button>` or `<a>`) wraps a single-line truncating label and `<Tooltip showWhen="clipped">` wraps the whole control so hover and keyboard focus on the control itself open the tooltip.
- **Dropdowns and one-of-N choices:** Never render a native `<select>` (it opens unthemed OS pickers, cannot render swatches/icons/subtitles, and holds mutable DOM selection state that can drift from props):
  - Use `<PillGroup>` (`~/components/common/PillGroup`) for up to four fixed options on one row (provides `role="radiogroup"`, roving tabindex, and arrow-key navigation).
  - Use `<SelectMenu>` (`~/components/common/SelectMenu`) for all other one-of-N pickers (`variant="field" | "chip"`). It supplies the Warm Precision frosted popover surface (`13px` inset pill rows, `--primary` / `--primary-foreground` hover, `--secondary` selected row with a trailing teal `Check`, and non-uppercase semibold section headers), lazy-mounts rows on first open, and automatically adds a sticky top search header with `ArrowDown`/`ArrowUp`/`Enter`/`Escape` keyboard navigation when options exceed seven (or when `filter` is set explicitly).
  - Use `<DropdownMenu>` (`~/components/common/DropdownMenu`) directly only for action/context menus and custom structured pickers (such as `LauncherModelPicker` and `ArtifactVersionMenu`). Compose structured panels with `as="div" structured`, `DropdownMenuHeader`, `DropdownMenuList`, `DropdownMenuSectionHeader`, `DropdownMenuDivider`, `DropdownMenuEmpty`, `DropdownMenuFooter`, and `DropdownMenuCheckableItem`.
  - **Disabled menu items (`<DisabledReasonMenuItem>`):** Explain why a menu item is disabled through `<DisabledReasonMenuItem>` (`~/components/common/DisabledReasonMenuItem`), which attaches the explanation via `<Tooltip placement="right">` and `aria-describedby` on the disabled `role="menuitem"` button. The explanation opens beside the menu, because above the item it hides the other items. Never insert inline status or explanation rows between menu items; non-action rows in a menu are reserved for section headers (`menuSectionHeader`), top copy-to-clipboard info blocks (`MenuInfoButton`), and empty-list placeholders (`DropdownMenuEmpty`).
- **Browser storage:** Never call `localStorage`, `sessionStorage`, or `indexedDB` directly. Route all reads, writes, and deletes through `~/lib/browserStorage`, and open databases through `~/lib/idb` (`createIdbConnection`). Pass a logical name (such as `'key-pins'` or `'worker-info:w-1'`); the module composes the physical key. Reset stores in tests via `localStorageClearForTests` / `sessionStorageClearForTests` / `resetBrowserStorageForTests`, not `.clear()`. Modules that mirror an account-scoped key in memory must subscribe to `onStorageAccountChange`. A cache in memory that holds text of the account beyond the end of a session must subscribe to `onAccountDataDeleted`, because Log Out can delete the data of the account.

  To add a browser storage key:
  1. Add the `KEY_*` constant or `PREFIX_*` prefix in `browserStorage.ts`.
  2. Register it in `LOCAL_KEY_SPECS` (IndexedDB) or `SESSION_KEY_SPECS` (sessionStorage). For local keys, choose `access` (`'sync'` only when callers cannot `await`, such as a `createSignal` initializer, `createMemo`, or constructor; `'async'` for everything else and any unbounded key family) and `scope` (`'account'` for user-owned state; `'device'` only for origin-wide state shared across accounts).
  3. Use the matching tier's helpers (`SyncLocalKey` / `AsyncLocalKey` reject mismatches at compile time; unregistered names throw).
  4. Leave out `survivesDataDeletion`, so that a deletion at Log Out takes the key. Set it only for a setting of the device or a decision about trust.

  Guards: `no-restricted-globals`, `no-restricted-properties` and `no-restricted-imports` in `frontend/oxlint/webApp.ts` reject raw storage globals and direct `dexie` imports outside `~/lib/idb`; `src/test-support/storageKeysAreRegistered.test.ts` fails on any unregistered or double-registered key constant.

---

## Testing

### Running Tests

Run all non-E2E suites:

```bash
task test
```

Run individual suites or selective subsets by passing runner flags after `--`:

```bash
# Go backend (with embedded frontend)
task test-backend
task test-backend -- -run '^TestMyFunction$' ./internal/hub/...

# Go backend fast path (skips frontend build/embed; use -short to skip Docker/Chromium/multi-shell/SSH E2E)
task test-backend-fast -- -run '^TestMyFunction$' ./internal/worker/...
task test-backend-fast -- -short ./cmd/leapmux ./internal/hub/service

# Go race detector
task test-backend-race -- -short ./internal/hub/service

# Frontend unit & component tests (Vitest)
task test-frontend
task test-frontend -- src/lib/validate.test.ts
task test-frontend -- src/lib/validate.test.ts -t "rejects empty input"

# Desktop Go sidecar + Tauri Rust shell
task test-desktop

# Computer Use companion (Rust)
task test-computer
task test-computer -- flow::tests

# Repository script tests (Bun)
task test-scripts
task test-scripts -- scripts/sync-versions.test.mjs

# Playwright E2E tests
task test-e2e -- tests/e2e/040-chat-message-rendering.spec.ts
task test-e2e -- tests/e2e/pi/text-attachments.spec.ts
task test-e2e -- --grep "repaints the app"

# Built Docker image smoke test
task test-docker IMAGE=leapmux:latest
```

Passing explicit selectors to `test-frontend`, `test-backend`, `test-desktop`, `test-computer`, or `test-e2e` automatically skips the full-repo lint prerequisite; unfiltered runs run lint first. Use `test-*-run` to invoke a runner directly without lint.

### Go Testing Conventions

- **Assertions:** Use `testify/assert` and `testify/require`.
- **Call `t.Parallel()` by default** on every top-level test (and table-driven subtest that builds its own harness or database) that does not mutate process-wide state. Keep a test serial when it calls `t.Setenv`, `t.Chdir`, swaps `os.Stdout`/`os.Stderr`, captures global logs (`slog.SetDefault`, `testutil.CaptureDefaultLogger`), mutates package-level variables, or calls `testutil.RequireDocker` (which calls `t.Setenv("DOCKER_HOST", ...)`).
- **Avoid process-global state in new tests.** Inject dependencies via structs (for example, `modeDependencies` in `cmd/leapmux`) and pass subprocess env overrides via `cmd.Env` rather than `t.Setenv` so new tests can run in parallel.
- **Keep a test out of the home directory of the developer.** In a package whose tests start or inspect an instance, end `TestMain` with `os.Exit(accountpathstest.Run(m))`, which gives the tests a private state root. Give each test that uses the developer tools an account of its own through `SetupAccount` or `devtools.Config.Account`. Two guards enforce this: `accountpaths.StateDirForDataDir` panics in a test binary that selects the state root of the real account, and `devtools` refuses the real account there. `HOME` alone does not isolate `devtools`, because the account record holds the home directory.
- **Call `testutil.ProtectDefaultHTTPPool` from `TestMain`** in a package whose parallel tests close an `httptest.Server` and also send plain HTTP requests through a client without its own `Transport` (`http.Get`, `http.DefaultClient`, `&http.Client{}`), directly or in the code under test. `httptest.Server.Close` closes the idle connections of `http.DefaultTransport`, and without this call it can fail the request of another test with `http: CloseIdleConnections called`.
- **Support `testing.Short()` for slow external-process suites.** Real Chromium (`browsertest.Executable` / `testBrowserExecutable`), multi-shell matrices (`internal/util/shellwrap`), Docker containers (`testutil.RequireDocker`), and real SSH bootstrap E2E (`cmd/leapmux`) skip under `go test -short` unless forced by CI environment variables (`LEAPMUX_TEST_REQUIRE_BROWSER=1`, `LEAPMUX_REQUIRE_PROFILE_SHELLS`, `LEAPMUX_TEST_SKIP_DOCKER=0`). Default `go test` and CI run everything; local iteration can use `task test-backend-fast -- -short <pkgs>`. The test of the Worker against the real Computer Use companion skips without a current debug build of it. Run it with `task test-companion-protocol`, which builds the companion first and uses its simulated desktop. The Linux tests of the companion skip when a program of a private desktop or a codec is absent. The CI sets `LEAPMUX_TEST_REQUIRE_LINUX_DESKTOP=1` and `LEAPMUX_TEST_REQUIRE_LINUX_CODECS=1`, so such a test fails there. `LEAPMUX_OPENH264_PATH` gives the OpenH264 library to these tests: `cd backend && go run ./internal/worker/computer/cmd/openh264 <directory>` installs the pinned one and prints its path.
- **Inject what ends a transient state; never size a window with a sleep.** Real sleeps flake under load (for example, Windows rounds timer sleeps up to ~15.6 ms, and loaded macOS runners overrun 5 ms backoffs). Inject a `quartz.Clock` (`quartz.NewReal()` in production) controlled through `internal/util/testutil` (`NewQuartzMock`, `DeadlineContext`, `WaitForTimer`), or use an explicit synchronization gate. For unasserted waits on real external work (such as starting a process or shell), use `testutil.WallClockContext` (30 s), never `DeadlineContext` (10 s, which guards only against deadlocks).
- **Write test executables through `testutil.WriteExecutable`**, never plain `os.WriteFile`: a fork in a parallel test inherits the open file descriptor and causes random `text file busy` errors. `TestEveryExecutableGoesThroughWriteExecutable` enforces this.
- **Dial `testutil.RefusedAddr` when a test needs a refused connection.** Never close a listener and dial its port, because the system can give the port to a parallel test first.
- **Do not assume `exec.Cmd.Start` makes `/proc/<pid>/cmdline` readable immediately.** Wait for the child process to emit a readiness line.
- **Pin Git repo config in tests that run `git init`.** Set `core.fsmonitor false`, `gc.auto 0`, and `maintenance.auto false` in the repository's local config (not via `-c`), because a global `core.fsmonitor=true` spawns a background daemon that writes into `.git/` and races `t.TempDir` cleanup. `testutil.NewGitRepo` sets these; any new helper must too.
- **Postgres and MySQL store tests require Docker.** Run affected subtests with:

  ```bash
  task test-backend -- -run '^Test(PostgresStore|MySQLStore)$/^<subtest>$' ./internal/hub/store/postgres ./internal/hub/store/mysql
  ```

  SQLite alone misses MySQL locking/REPEATABLE-READ semantics and Postgres null-time behavior covered by `store/storetest/`. Set `LEAPMUX_TEST_SKIP_DOCKER=1` to skip Docker tests.
- **Start every container through `storetest.SQLContainer`.** `task test-no-docker` and native CI jobs set `LEAPMUX_TEST_SKIP_DOCKER=1`, which `SQLContainer` honors. `depguard` rejects `testcontainers-go` in any other file so macOS and Windows runners cannot fail on stray container calls.

### Frontend Testing Conventions (Vitest)

- **Test titles:**
  - `describe` spells the symbol under test in its exact casing (`describe('DirectoryTree')`, `describe('MESSAGE_UI_DEFAULTS')`, `describe('createStableContext')`, `describe('ChannelManager openChannel')`). A `describe` with no single symbol opens lowercase (`describe('parses empty input')`).
  - `it` / `test` is a lowercase sentence continuing "it", opening with a verb (`it('returns null for an empty payload')`), never with the symbol under test. Put the symbol in the enclosing `describe` or later in the sentence.
  - Never start a title with a capitalized identifier (`--fix` lowercases only the first letter, producing mangled names like `dEFAULT_MONO_FONT_FAMILY`), and never flatten internal capitals (`mcptoolcalldisplayname`). `src/test-support/noMangledTestTitles.test.ts` enforces all three rules.
- **Co-location and runner selection:**
  - Co-locate unit tests beside their module (`foo.ts` → `foo.test.ts`), including under `tests/e2e/helpers/` (`helpers/mail.ts` → `helpers/mail.test.ts`). Do not create a `tests/unit/` mirror (`src/test-support/noMirroredUnitTests.test.ts`). Put shared helpers in `src/test-support/` (`~/test-support/...`).
  - Test provider-specific logic in that provider's test file (for example, `providers/claude/plugin.test.ts`).
  - **The file extension selects the runner everywhere:** `.test.ts` runs in Vitest; `.spec.ts` runs in Playwright. `vitest.config.ts` excludes only `tests/e2e/**/*.spec.ts` (never widen it to `tests/e2e/**`), and `playwright.config.ts` sets `testMatch: '**/*.spec.ts'`. `src/test-support/testFileNaming.test.ts` guards both configs.
- **Choosing the Vitest project and DOM engine (`frontend/vitest.config.ts`, `frontend/vitest.node.ts`):**
  - **No DOM needed → Node (`node` or `node-isolated`).** Add stateless pure-logic tests to `NODE_SHARED_TEST_FILES` (`isolate: false`), or to `NODE_ISOLATED_TEST_FILES` (`isolate: true`) when they use `vi.mock`, `vi.resetModules`, or mutate globals/env/module singletons.
  - **DOM / SolidJS component tests → `happy-dom` by default (`dom-shared` or `dom`).** Both DOM projects run on `happy-dom`. Add stateless DOM tests (no `vi.mock`, no `vi.resetModules`, no mutation of a module singleton that outlives the test, such as `__resetProviderRegistryForTest`, no `HTMLElement.prototype` or `document.head` mutation, and no leaked fake timers) to `DOM_SHARED_TEST_FILES` (`isolate: false`); leave stateful or module-mocking DOM tests in the default `dom` project (`isolate: true`). A test may change module state that a `registerTestResetHook` hook of the module (`src/lib/testResetHooks.ts`) or its own `afterEach` restores. Only the two DOM projects run these hooks. Verify every `DOM_SHARED_TEST_FILES` addition with:

    ```bash
    task test-frontend-run -- --project dom-shared --sequence.shuffle.files
    ```

  - **Opt in to `jsdom` only for browser-spec edges.** Add `// @vitest-environment jsdom` at line 1 (and keep the file **out** of `DOM_SHARED_TEST_FILES`, which forces `happy-dom`) only when a test depends on browser-spec behavior where `happy-dom` diverges: CSS selector escaping, custom-property inheritance, or computed-color normalization; `CompositionEvent` or `WheelEvent` dispatch; XML `<parsererror>` parsing; HTML5 `<pre>` leading-newline stripping; Shadow DOM `Selection`; `isContentEditable` invalid-value handling; `window` `error` event dispatch; loopback `fetch` without CORS inside a DOM test; or `jsdom.reconfigure`.
- **Timeouts:** `vitest.config.ts` sets a single 30 s test timeout globally; do not pass per-test timeout arguments.

### End-to-End Testing (Playwright)

> **CI does not run Playwright E2E tests** (neither `task test` nor `task test-no-docker` invokes `test-e2e`). Always run affected E2E specs locally before claiming an E2E change works.

#### Layout & Execution

- Put provider-specific browser specs under `frontend/tests/e2e/<provider-name>/`.
- Put generic browser specs (and browser tests of shared helpers) directly under `frontend/tests/e2e/`.
- Put shared helpers and their Vitest unit tests under `frontend/tests/e2e/helpers/`.

The E2E launcher (`task test-e2e`) builds the backend binary once, then splits selected spec files across isolated Playwright worker processes (default: `min(4, CPU capacity)`, capped by the number of selected files). Every process runs with `--workers=1`, `fullyParallel: false`, and zero retries, and owns:

- A private copy of the built binary, a `leapmux daemon dev` instance, and a mock model server (no E2E test contacts a real model)
- One browser context and shared tab
- Private provider config, databases, child-process records, reports, and artifacts

Control concurrency with `--workers`:

```bash
task test-e2e -- --workers=2
task test-e2e -- --workers=50% tests/e2e/pi/
task test-e2e -- --workers=1 tests/e2e/pi/
```

The launcher rejects `--fully-parallel` because specs within one shard share mutable fixtures. Interactive modes, custom configs, manual `--shard`, invocation-wide deadlines/failure limits, and snapshot/source updates automatically run serially.

#### Reruns, Shard Balancing & Reports

- **Artifacts & reports:** Runs save console logs, traces, attachments, and reports under `frontend/test-results/runs/<run-id>/` (or `<dir>/runs/<run-id>/` with `--output=<dir>`). Parallel runs merge Playwright blob reports, verify every selected case (preserving project and repeat counts), respect `--reporter`, and print the combined JSON report path (customizable via `PLAYWRIGHT_JSON_OUTPUT_FILE`, or `PLAYWRIGHT_JSON_OUTPUT_DIR` + `PLAYWRIGHT_JSON_OUTPUT_NAME`). Failed runs keep all artifacts after shutdown.
- **`--last-failed`:** Reruns failed cases in parallel from `.last-run.json` (each shard reads a private copy via `--last-failed-file`; only the merged result updates the parent file). The launcher refuses an absent or malformed state file so a failed-only rerun never turns into a full run. Use `--last-failed-file` or `PLAYWRIGHT_LAST_RUN_OUTPUT_FILE` to override the state path, and pass the same `--output` if the prior run used one.
- **`--failed-files`:** Reruns every complete file that had any non-passing test in `.last-run-report.json` (or `--failed-files-from=<report.json>`, resolved relative to `frontend/`). Use this for complete-file acceptance of feature-matrix cells. Only parallel runs write `.last-run-report.json`, and the launcher refuses a report older than `.last-run.json`. Do not combine `--failed-files` with `--last-failed`, `--test-list`, `--test-list-invert`, `--only-changed`, `--grep`, `--grep-invert`, `--shard`, or positional file filters.
- **Duration balancing:** Each parallel run records file durations in `.file-durations.json` and assigns future shards longest-first. Pass `--balance=off` to fall back to Playwright's built-in `--shard=i/N` split.
- **`--pass-with-no-tests`:** Accepts an empty rerun selection; without it, an empty selection fails before building. A parallel run that selects zero tests leaves `.last-run.json` unchanged.

#### Writing E2E Specs

- **Never start your own Hub.** `startSuiteServer` (`helpers/suiteServer.ts`) owns it, and the `leapmuxServer` fixture provides its URL, tokens, and worker ID. Create a fresh workspace per test. A spec that must spawn an extra process (restart, deregistration, second worker) must pass `hubSpawnEnv()` merged with `leapmuxServer.agentEnv` so agents still reach the mock; `helpers/server.test.ts` fails spawns that leak raw `process.env`.
- **Keep ancestor instruction files out of agents.** The launcher puts the run root under `/tmp` (resolved real path) with sentinel `AGENTS.md` / `CLAUDE.md` files (`helpers/ancestorInstructions.ts`), and the mock rejects any request containing the sentinel. Providers that walk upward must receive `gitRepositoryWorkingDir` or a flag/setting disabling ancestor context files (such as Claude Code's `claudeMdExcludes` or `pi`'s `--no-context-files`).
- **Undo page state in `resetSharedPage`, not in the spec.** `resetSharedPage` (`fixtures.ts`) resets listeners, routes, cookies, permissions, storage, viewport, device metrics, and every media-emulation key (`Required<...>` makes new Playwright media keys a compile error until handled; guarded by `203-shared-tab-isolation.spec.ts`). Spec-local cleanup does not run on failure and would poison later specs.
- **Isolate context-level settings explicitly.** Register specs needing their own context in `ISOLATED_CONTEXT_SPECS`; `isMobile`, `hasTouch`, and non-default `deviceScaleFactor` isolate automatically.
- **Script every model turn with `modelScript`:** Use `queue` (ordered turn), `rule` (unordered turn such as a subagent), `fallback` (provider-initiated turns), `prompt` (marks this test's prompt), `waitForSteps` (synchronizes), and `allowUnconsumed` (intentionally interrupted turn). Any unscripted content turn fails and records the request.
- **Use `helpers/providerToolCalls.ts`** for provider tool shapes (`satisfies` enforces coverage for new providers). Never hand-roll wire shapes.
- **Never seed rows directly into the database** (messages or control requests); always script the provider turn instead.
- **Never `test.skip()` around model behavior.** Script the turn. `requireRegistryRow` fails instead of skipping and takes no `test` parameter.
- **No per-call or per-test timeout overrides.** `playwright.config.ts` budgets every spec (120 s test, 30 s `expect`, 15 s action). The sole exception is `claude-code/shell-tool-execution.spec.ts`, which waits on the Claude CLI's fixed 30-second `setInterval` through a documented named constant.
- **Scope chat and sidebar locators to `:visible`.** `ChatView` keeps a hidden premeasure copy of unmeasured rows with duplicate test IDs and text; use `helpers/ui.ts` (`assistantBubbles`, `userBubbles`, `messageBubbles`, `messageContents`, `visibleOnly`) on the outermost locator (`src/test-support/visibleChatLocators.test.ts` rejects unscoped test-id and `text=` locators). The shell also mounts desktop and mobile sidebars simultaneously; use `workspaceRow` / `treeRow` / `branchGroupRow` and `sidebarLeafLabels` / `sidebarLeafIds` (scoped to `:visible` + `.first()`), never raw `querySelector`. Scope agent info card rows to their popover.
- **Wait for Worker lifecycle verdicts.** Hub `ListTabs` (`listAgentsViaAPI`) can reflect local tombstones before `CloseTab` finishes tearing down the process, and canonical publication can precede startup. Poll `inspectLastTabCloseViaAPI` for close verdicts and `waitForAgentStartupViaAPI` for startup completion (returns once status leaves `STARTING`, including failed startup). Because the Worker decides "last tab on branch" from its own rows, closing two tabs back-to-back without waiting races the first teardown.

### Coding Agent Feature Matrix

Provider feature coverage lives in two JSON files under `frontend/tests/e2e/feature-matrix/`:

- [`features.json`](frontend/tests/e2e/feature-matrix/features.json) — stable kebab-case feature IDs (matching spec filenames, such as `text-attachments` → `frontend/tests/e2e/pi/text-attachments.spec.ts`), descriptions, display labels, ordered feature groups, and website publication flags.
- [`checklist.json`](frontend/tests/e2e/feature-matrix/checklist.json) — every provider × feature cell with its distinct spec path, support state, source-verification status, browser result, user note (one short paragraph with no implementation detail or raw HTML, plus `https://` upstream issue links), and maintainer detail note. The website displays only the user note.

Support states:

- `supported` — LeapMux delivers the feature with this agent.
- `agent-limit` — the tested agent version's native protocol cannot carry the feature.
- `leapmux-limit` — the native protocol carries the feature, and LeapMux does not use it yet.

Rules:

- Every limited cell requires a detail note; a limited cell for a published feature also requires a user note. Hidden features have no user note.
- `task validate-json` requires every cell to specify its own spec and mark that spec passed.
- Mark a browser entry passed only after its complete spec passes; unsupported features still require native refusal or limitation assertions.
- Run `task test-scripts` to verify matrix scripts and `task site` to regenerate the published feature matrix.
- Run `task test-provider-upgrades` after a provider upgrade. Pass provider IDs after `--` to check selected installations. The task compares each installed version with the dated evidence and runs the affected browser specs. Review the mechanism and negative case before recording the new version and date. A short native retry of an HTTP 429 does not prove a scheduled continuation at the quota reset.

### Measuring the Texts for Agents

The shared memory tells each agent when to save a fact and when to look for one (`backend/internal/memory/text.go`). After a change of these texts, run `task measure-memory-texts`. It gives the invented situations of `testdata/memory_text_situations.json` to real agent programs, with a stand-in for `leapmux`, and prints how many results are right. Without `--yes`, it only shows the number of the sessions and the estimated cost. All runs together stop after 250 sessions or 5 USD. Change this with `-- --max-sessions <number> --max-cost <usd>`. The same command with a higher limit continues the run. To start again, delete the folder that the tool prints. It costs money and quota, so no CI job and no other task runs it.

---

## Documentation

The documentation is part of each change that a user can notice. It has these parts:

- the site under `site/`
- the skills under `skills/` (`leapmux guide` prints the `leapmux` skill)
- the help texts of the CLI
- `README.md` and `SECURITY.md`

[site/WRITING.md](site/WRITING.md) holds the complete rules for the text, and it decides when this section and that guide differ. [site/README.md](site/README.md) explains how the site builds.

### What to Update with a Change

| You change | Update |
| --- | --- |
| A command, a flag, or a help text | The help text in the Go code. Then run `cd backend && go test ./cmd/leapmux -run TestControlReference_IsCurrent -update-golden`, which writes `site/content/docs/reference/commands/`. Never edit these pages by hand. |
| How an agent must use a command | `skills/leapmux/SKILL.md` or a file in its `references/` |
| An option or a setting of the Hub or the Worker | `self-hosting/configuration-reference.md`. The `TestConfigReference…` test of the package that defines it fails until the page has the same names and defaults. No test reads the descriptions and the allowed values. |
| A user setting | `preferences/settings.md` |
| A default shortcut | `preferences/keyboard-shortcuts.md` |
| What an agent can do in LeapMux | `frontend/tests/e2e/feature-matrix/checklist.json`, or `site/data/agent_notes.yaml` for a fact that belongs to no feature. See [Coding Agent Feature Matrix](#coding-agent-feature-matrix). |
| A label, a menu, or a dialog | Each page that shows the label, and its screenshots: `task generate-site-media -- <targets>` |
| An error message or a new way to fail | The page of `troubleshooting/` for that part of LeapMux |
| Any page of the site, or a text in `site/data/` or `site/layouts/` | Nothing at once. `task test-site` lists the translations that the change made stale, and the skill `translate-site` updates them. Neither blocks a pull request. |
| What the Hub can see, or what a permission allows | `security/trust-model.md` or `security/authentication.md` |

Paths without a directory of the repository are below `site/content/docs/`. For every other fact, find its page in [One fact, one owner](site/WRITING.md#one-fact-one-owner). Then search the other pages and the skills for the old behavior with `rg`, because a sentence that was true before the change is now wrong.

### Add or Change a Page

1. Find the page that owns the fact, and change it there. Other pages state at most one sentence and link to it.
2. Add a page only for a job that no page has. Choose its section by the reader, as the [table of readers](site/WRITING.md#who-reads-the-docs) shows, and not by the component.
3. Give the page a `title`, a `description` of at most 160 characters, `type: docs`, and a `weight`. Add a card to the `_index.md` of the section, and add a new fact to the table of owners.
4. Prove each statement in the code or in the running app. Run each command of a guide in the given order.
5. When you move or rename a page or a heading, update every link to it. The project is pre-release, so an old address gets no redirect.

### Rules for the Text

These rules prevent the most frequent mistakes:

- **Write for a person who does not know LeapMux.** Explain a term where a new reader meets it first, and give one thing one name. See [Words](site/WRITING.md#words).
- **Start with the main path.** Put options after it, and put rare cases and failures last.
- **Put the prerequisites before the first step**, and say what the reader sees when a step worked.
- **Explain a value that the reader can question.** Say why a command sets a variable, or why a later step uses a different address or port.
- **Write short sentences with one meaning.** Say who acts. Use no idiom and no metaphor.
- **Copy a UI label from the app**, and write it in bold.
- **Let the build supply a value that it knows**, such as an install command, an image tag, a time limit, or the number of agents. [One fact, one owner](site/WRITING.md#one-fact-one-owner) lists the shortcodes.
- **Describe the product as it is now**, with its limits. Never write what changed.

### Check the Documentation

```bash
# Words, UI labels, screenshots, and install commands
task test-scripts -- scripts/ui-labels.test.mjs scripts/site-prose.test.mjs scripts/site-media-files.test.mjs scripts/site-install-script.test.mjs

# Every leapmux command and flag in the pages and the skills, and the generated pages
task test-backend-fast -- -run 'TestSitePages|TestAgentGuides|TestBundledSkills|TestControlReference' ./cmd/leapmux

# Every option and setting of the Hub and the Worker in the configuration reference
task test-backend-fast -- -run TestConfigReference ./internal/hub/... ./internal/worker/config ./solo

# The build, every internal link and anchor, and the Markdown export
task site

# The translations against the English pages and texts (add `-- ko` for one language)
task test-site
```

Run the two Go commands through `task`. Go caches the result of a test and does not notice a change in a file outside `backend/`. `task` gives Go a checksum of the pages, the skills, and the other shared files, so a change runs the tests again. A plain `go test` has no such checksum and can show an old `ok (cached)`. Add `-count=1` to it.

Then read the page once in `task dev-site`, from start to end, on a wide and on a narrow window. No check finds a missing step or a sentence that a new reader cannot understand.

---

## GitHub Issues, Pull Requests & Labels

Every issue and pull request should carry at least one **kind** label and one or more **`area:*`** labels (plus **`platform:*`** when OS- or form-factor-specific).

- **Kind labels:**
  - `bug` — broken behavior or regression
  - `enhancement` — new feature or capability
  - `performance` — latency, memory, throughput, or rendering performance
  - `refactor` — internal cleanup or tech debt with no behavior change
  - `documentation` — docs, site, or reference updates
  - `testing` — test infrastructure, E2E suites, conformance harnesses, or flakes
  - `ux` — visual design, interaction ergonomics, or UX polish
  - `security` — security hardening, vulnerabilities, E2EE, or trust boundaries
  - `breaking` — breaking CLI, config, storage, or protocol change (matches conventional `!:` titles)
  - `research` — investigation, spike, or design evaluation before implementation
  - `dependencies` / `github_actions` — dependency or workflow updates (applied automatically by Renovate)
- **Area labels (`area:*`):**
  - `area:providers` — agent provider adapters, native protocols, and ACP
  - `area:chat` — chat transcript, composer, input queue, Markdown, and Outline
  - `area:agents` — provider-agnostic agent lifecycle, sessions, subagents, goals, and automation
  - `area:terminal` — terminal tabs, PTY lifecycle, xterm rendering, and Quake panel
  - `area:browser` — built-in Browser tabs, Playwright/CDP automation, and video/recording
  - `area:artifacts` — Artifact Library, previews, viewers, and exports
  - `area:files-git` — file viewer/browser, diff rendering, Git operations, and worktrees
  - `area:shell` — workspace shell, sidebar, tabs, tiles, shortcuts, and frontend persistence
  - `area:worker` — Worker daemon, supervisor, SSH hosts, tunnels, Computer Use, and Worker diagnostics
  - `area:hub` — Hub server, SQL state sync, database stores, channels, relay, and E2EE
  - `area:desktop` — Tauri desktop app, Solo mode, local Worker, and installers
  - `area:cli` — Control CLI (`leapmux`), shell completion, and headless workflows
  - `area:devtools-skills` — built-in Agent Skills, Developer tools setup/repair UI, and onboarding
  - `area:auth` — authentication, OAuth/OIDC, passkeys, sessions, RBAC, and TOFU key pinning
  - `area:ci-build` — CI workflows, Taskfile build system, Docker/Homebrew packaging, and linting
- **Platform labels (`platform:*`):** `platform:macos`, `platform:windows`, `platform:linux`, `platform:mobile`.

**Automation:** `.github/workflows/labeler.yaml` (configured by `.github/labeler.yaml`) auto-applies path-based `area:*`, `documentation`, `github_actions`, and `testing` labels on PRs from a branch of this repository, and `renovate.json` auto-applies `dependencies`, `github_actions`, `area:ci-build`, and `security`. The labeler skips a PR from a fork, because its token is read-only, so a maintainer applies those labels by hand. Apply kind labels (`bug`, `enhancement`, `performance`, `refactor`, `ux`, `breaking`, `security`, `research`) and `platform:*` labels explicitly when creating issues or PRs, because file paths cannot infer them.
