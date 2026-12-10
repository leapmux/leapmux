# LeapMux

Multi-agent coding assistant platform for thirty-one agent providers.

- Backend: Go
- Frontend: SolidJS with vanilla-extract CSS (`.css.ts` files)
- E2E: Playwright
- Desktop: Tauri (Rust + Go sidecar)

## Project constraints

LeapMux is **pre-release**. Never raise backward compatibility, an upgrade
path, wire compatibility or migration hygiene, and never propose a shim.

- Edit `00001_initial.sql` in all three dialects in place; never add a
  migration file.
- Change a public interface whenever a better design wants it.
- Renumber, regroup, replace or remove protobuf fields freely, leaving **no
  `reserved` and no hole**: delete the field and move every later field down
  one. A reservation protects a number still meaningful on some wire or in some
  database, and nothing here is. `backend/internal/protonumbering` fails a hole
  or a reservation in any leapmux message or enum.
  - Renumbering an enum is a **data change** where a column stores its
    ordinals (see **Enum columns store proto enum ordinals**): move the column
    `CHECK`s to a plain `BETWEEN 1 AND <last>`, no carve-out.
    `enum_column_numbering_test.go` states the range and asserts contiguity.
  - Not a hole: a header at `1` (sometimes `2`) and a payload `oneof` from
    `10`, as `frame.proto`, `user_ops.proto` and `worker.proto` do on purpose.

## Build system

Use `task` (`Taskfile.yaml`) targets, not the underlying tools. Package manager:
`bun` (`bun.lock`). Generators: `buf generate` (`task generate-proto`),
`scripts/generate-contracts.mjs` (`task generate-contracts`), `sqlc generate`
(`task generate-sqlc`).

**Run one `task` pipeline at a time.** Each runs `prepare-backend`, which
deletes `backend/internal/hub/generated/frontend/public` and copies
`frontend/.output/public` into it non-atomically, so a concurrent pipeline tests
a half-copied tree. It surfaces as about seventeen failures in `TestPolicy`,
`TestResolveFrontend` and siblings reading `does not contain "'sha256-"`,
because `hub` and `internal/hub/frontend` derive the Content Security Policy
from the inline `<script>` tags of the EMBEDDED `index.html`. Run each selected
test or lint command after the previous command finishes. Concurrent
pipelines can also exhaust resources and make a test appear to hang.

### Contracts: one source of truth across languages

A value used on BOTH sides of a language boundary (Go hub/CLI/worker and the TS
browser client) lives once, in `contracts/<name>.json`.
`task generate-contracts` validates it against its sibling `<name>.schema.json`,
runs the semantic cross-checks (derived arithmetic, enum coverage via
`buf build` descriptors, graph acyclicity), and emits Go to
`backend/generated/contracts/` and TS to `frontend/src/generated/contracts/`
(gitignored; CI generates before building).

- Each contract states what it holds and why in its own `_readme`. Read that,
  not a list here: a list here is a second copy, and the last one described 13
  of 31 contracts.
- `desktop.json` also emits a RUST module
  (`desktop/rust/src/generated/contracts.rs`, include!d from main.rs), so
  `prepare-desktop` depends on `generate-contracts`.
- Import generated code directly: Go `generated/contracts`, one spelling per
  constant (`contracts.MaxMessageSize`, `contracts.WSRouteChannel`); frontend
  `~/generated/contracts/*`. No re-export shims. `channelwire` keeps only
  Go-owned limits no contract holds (`WSReadLimit`, `UserEventsReadLimit`,
  `WorkerStreamReadLimit`), the Worker stream's route, subprotocol and close
  reasons, plus wire helpers. It aliases no generated constant.
- Change a value by editing `contracts/<name>.json` and running
  `task generate`. A new proto enum value fails `generate-contracts` until its
  contract entry exists.
- Out of scope: values one side consumes (Go-only limits in `wire.go`, FE-only
  retry policies in the frontend) and dual-implemented ALGORITHMS, which stay
  differential — `testdata/*_conformance.json` and the three
  `noise_handshake_vectors.json`, `noise_rekey_pq_vectors.json`, and
  `noise_rekey_vectors.json` files are the executable spec both suites replay.
- Contracts do not decide numbering: a single-side enum still takes a proto
  enum's numbering (see **Enum columns store proto enum ordinals**).

### JSON Schema validation

Every project-written JSON file validates against a JSON Schema via
`task validate-json`, which `task lint`, `task test` and `task test-no-docker`
run, so every CI OS job enforces it. `scripts/validate-json.mjs` sets scope:
`contracts/` and `testdata/` (root and package fixtures) resolve a SIBLING
`<name>.schema.json`; vendored syntax themes and license-override metadata use
the shared schemas stated on their rule. An in-scope file with no schema fails
hard. Tool-owned JSON (package.json, tsconfig, tauri configs, lockfiles) is out
of scope on purpose.

### vanilla-extract `.css.ts` files

Never write a bare `*.css.ts` basename inside a `.css.ts` file, even in a
comment: write `~/styles/global.css.ts` or `./widgets/SpanLines.css.ts`, never
`global.css.ts`. A bare basename fails the whole module with
`Styles were unable to be assigned to a file` at an unrelated line, and every
importing test then fails to load — which reads as a broken component, not a
broken comment.

### sqlc files

`backend/internal/hub/store/{sqlite,postgres,mysql}/db/queries/*.sql` and every
sqlc query file MUST be ASCII-only. A non-ASCII byte, usually in a comment,
fails the parser with a misleading `mismatched input 'SELECr'`-style error at
the wrong line. Use `--` and ASCII punctuation, never `—` or smart quotes.

## Common commands

- `task generate` — proto + sqlc generation
- `task build` — full build (backend + frontend)
- `task build-desktop-dev` / `task run-desktop-dev` — unbundled debug desktop build for fast local iteration
- [Selective local lint](#selective-local-lint)
- [Selective local tests](#selective-local-tests)

### Selective local lint

Run the lint and type-check targets for affected components. Use
`task lint-backend`, `task lint-frontend`, `task lint-proto`, or
`task lint-desktop` as appropriate. Use file or package selectors where
available and reuse checks that cover the same source state. Let build
and test targets run any lint checks they require.

Run full `task lint` before pushing or publishing. At other points,
run it only when the user, an invoked skill, or the build tool
explicitly requires it.

Lint Rust/desktop with `task lint-desktop`, never `cargo clippy` directly: the
task first builds the Go sidecar that Tauri's bundle resources point at
(`../go/bin/*`), and without it clippy fails with a misleading build error.
It also runs `cargo fmt --check`, because nothing else checks the Rust format.
`task lint-fix-desktop` fixes both, on a tree with changes too.

### Selective local tests

Run only the unit, integration, and E2E tests affected by the change. Apply
this scope during development, wrap-up, plan verification, rebases, and
reviews. Start with the regression and each new or changed test. Select existing tests
that exercise the changed behavior and its callers. For a shared helper,
fixture, or contract, trace its consumers across packages and test runners
and add the tests that exercise those paths. Apply this rule when a plan
or skill lists a full suite.

Use explicit package, file, or test filters. Run an unfiltered test suite,
including `task test`, `task test-no-docker`, `task test-backend`,
`task test-frontend`, or `task test-e2e`, only when the user requests that
suite. If a task cannot filter its suite, run the required preparation tasks
and select the tests with the runner.

- Select Go packages and test names with
  `task test-backend -- -run '^TestName$' ./path/to/package`.
  Use `task test-backend-fast` with the same selectors for packages that do not
  need the embedded frontend bundle (skips building/embedding the frontend),
  pass `-short` (`task test-backend-fast -- -short ./...`) to skip heavy
  Docker, real-Chromium, multi-shell, and SSH E2E suites during local
  iteration, and use `task test-backend-race` for race checks.
- Select Vitest files with `task test-frontend -- src/path/to/file.test.ts`.
  Use `-t` for a specific test name when appropriate.
- Select Playwright specs with `task test-e2e -- tests/e2e/path/to/file.spec.ts`.
  Use `--grep` for specific scenarios, and pass `--workers=1` for serial
  execution.
- Select script tests with `task test-scripts -- <test-files>`.

Passing explicit selectors to `test-frontend`, `test-backend`, `test-desktop`,
or `test-e2e` automatically skips the full-repo lint prerequisite; unfiltered
runs still run the lint check first (use `test-*-run` to invoke the runner
directly).

Report the packages, files, or cases you ran and their results.

## Coding conventions

### Best-effort operations

Keep failure handling as simple as the workflow allows. Use transactional
coordination where it protects a required invariant or prevents serious data
loss.

Treat Git operations as best effort. Prefer the existing Git commands and their
safety checks. If a command fails, tell the user what completed and what failed
or remains uncertain. Continue independent work. Add stronger safeguards when
a concrete failure could cause serious data loss, such as deleting uncommitted
files or an unrelated checkout.

### Enum columns store proto enum ordinals

A column whose values are a closed set is an enum: it takes its numbering from a
proto enum and stores the ordinal as an integer, never the name — even for a
vocabulary internal to the hub or the worker, which goes in
`proto/leapmux/v1/storage.proto` (no message or RPC) if it has no enum yet.

- **CHECK the range, starting at 1.** Proto3 fixes UNSPECIFIED at 0 and an unset
  Go field holds 0, so a forgotten write fails instead of storing a value nobody
  chose. Two exceptions, each with its reason at the column: `agents.goal_status`,
  where 0 means "no goal", and `control_response_payloads.follow_up_kind`, where 0
  means "no follow-up input" and a CHECK ties 0 to an empty `follow_up`, so a
  forgotten kind write still fails.
- **Admit less than the enum declares** for a derived value or one another table
  owns — `AGENT_GOAL_STATUS_DORMANT` and the two `ControlResponseState` values
  for a request with no answer row, each with its reason at the column.
- **Bind the ordinal as a query parameter** from the Go constant, so a renumber
  propagates. Spell a literal only where a parameter cannot reach: a migration,
  or a partial-index predicate (SQLite matches those syntactically, so a bound
  `?` makes the index ineligible). `enum_column_numbering_test.go` in
  `hub/store` and `worker/db` pins each such literal, and a schema comment
  identifies its guard.
- **The Go domain type is a DEFINED type over the proto enum**
  (`type Status leapmuxv1.BackgroundTaskStatus`) — not an iota, not an alias —
  so the ordinals are one numbering, each conversion is a cast, and the type
  keeps its own methods.
- **A payload vocabulary is separate from storage.** Words sent in a
  notification payload or an RPC field keep their functions
  (`bgtask.StatusWire`, `agent.GoalStatusWire`, `oauth.ProviderTypeWire`,
  `store.AppRegistrationSourceWire`), each stating it is not the storage format.
  Add the inverse only for a caller that reads those words inward.

Why: otherwise Go and three SQL dialects each spell one vocabulary, and nothing
keeps them in step — a renamed constant left a
`status IN ('completed','failed',…)` list stale, and a `FromWire` falling
through to a default turned the drift into a plausible wrong value.

### Provider-specific logic belongs in the provider

Each provider is a Go package under `backend/internal/worker/agent/providers/`,
as each frontend plugin is a folder under `frontend/src/components/chat/providers/`.
These providers read their own native protocol: `claude`, `codex`, `copilot`,
`pi`, `zcode`, `codewhale`, `kimi`, `mimo`, `ohmypi`, `amp`, `cline`, `codebuddy`,
`commandcode`, `deepseekharness`, `droid`, `letta`, `qoder`, `muse`, `antigravity`, `opencode`.
These speak the Agent Client Protocol on the shared base in `providers/acp` (`acp.Start`):
`cursor`, `kilo`, `goose`, `reasonix`, `qwen`, `grok`, `kiro`, `dirac`,
`fastagent`, `gemini`, `junie`.
The `opencode` adapter drives OpenCode v2's native HTTP server and reads
server-sent events. Kilo keeps ACP and the shared OpenCode v1 family base.
Copilot is NOT ACP — `providers/copilot/connection_test.go` and
`session_lifecycle_test.go` assert its arguments hold no `--acp`. MiMo Code is
a fork of OpenCode and is NOT ACP either: `mimo` drives MiMo's own HTTP server,
because MiMo's ACP adapter mixes a subagent's output into its parent's stream
and hides errors that only the event stream states. Oh My Pi (`ohmypi`) began
as a fork of Pi, but its RPC protocol differs from Pi's in its events, its
commands and its session files, so it shares no code with `pi`. Amp (`amp`)
streams JSON that resembles Claude Code's stream but is a protocol of its own,
so it shares no code with `claude`. Cline (`cline`) also offers an ACP mode, but
`cline` drives Cline's hub WebSocket protocol instead: only the hub carries
questions, plan approval, steering, the session list, images and reasoning
effort. Muse (`muse`) speaks its native Muse Session Protocol (MSP) through
`muse serve`, which exposes more required controls than Muse's ACP adapter.
Antigravity CLI (`antigravity`) hosts its language server through `agy acp` and
speaks the LS protocol, because ACP delivers nothing between prompts and
`agy --hub` ignores the approval config.

Anything depending on **one provider's wire format or message shapes** MUST live
in that provider's package, never in shared code (package `agent`,
`providers/internal/providerkit`, a shared `default*` function, a `switch` on
provider). One provider's shape in shared code breaks or half-serves the rest
and becomes a second source of truth.

- **Backend:** add a method to the `Provider` interface in
  `backend/internal/worker/agent/provider.go` (e.g.
  `IsSelfDisplayingControlTool`), implement it in each provider package, and
  dispatch through `Manager.Registry().Plugin(provider)`. `providers.Registrations()`
  lists every provider explicitly, and `bootstrap` builds the one `Registry`
  from that list.
- **The compiler enforces the boundary.** A provider imports `agent`, so `agent`
  cannot import a provider, and only `providers/**` can import
  `providers/internal/*`. `providers/imports_test.go` states the only edges
  between providers: the ACP family imports `acp`, Kilo builds on `opencode`,
  and OpenCode, Kilo, ZCode and MiMo Code read `opencode/opencodestore`.
  `TestShippedBinaryLinksNoTestSupport` (`cmd/leapmux`) keeps the test-support
  packages (`agenttest`, `acptest`, `claudetest`, …) out of the shipped binary.
- **Test a provider in its own package.** The shared suites live in
  `agent/agenttest` (with `acp/acptest` and `opencode/opencodetest`), and
  `providers/conformance_coverage_test.go` states which suites each provider
  package must run.
- **Frontend:** add a member to the capability of `ProviderPlugin` that owns it
  (`frontend/src/components/chat/providers/capabilities.ts`: `transcript`,
  `session` or `configuration`; e.g. `configuration.effortGroupKey` beside
  `triggerModeGroupKey`) and implement it per plugin. A provider's permission
  presets live in its Go `Registration` (`PermissionPresets`), and the browser
  reads them from `AgentInfo.permission_presets`. `registry.ts` only
  registers and looks up plugins. A genuinely neutral shape (`{content}`,
  `{controlResponse}`) may share a `default*` helper; Anthropic/Codex/Pi/ACP
  parsing stays in its plugin.

### Backend provider package roles

Each concrete provider package uses these file names for the same roles.
Add a file only when the provider owns that role.

| File | Role |
|---|---|
| `agent.go` | The concrete agent type, state, and core runtime methods. |
| `start.go` | `Start` and startup setup. Include `var _ agent.StartFunc = Start`. |
| `registration.go` | `Registration`, the locator, and static provider metadata. |
| `catalog.go` | Model and option catalog data, discovery and conversion when they need a separate file. |
| `settings.go` | Live option methods, settings snapshots, and any shared axis table. |
| `control.go` | Control requests and replies. |
| `control_prompt.go` | `ReadControlRequest` and `AnswerControlRequest`: the neutral prompt of a control request, and the provider's answer to a neutral decision. |
| `output.go` | Conversation output handlers and live output state. |
| `events.go` | Protocol event decoding and dispatch when these form one unit. |
| `rpc.go` | Request and reply transport, including response routing. |
| `session.go` | Session state and refresh logic when separate from core lifecycle. |
| `session_wire.go` | Session wire data when it differs from lifecycle code. |
| `session_lifecycle.go` | Session open, reset, and restore operations. |
| `stop.go` | Stop lifecycle and stop-window logic when separate from core lifecycle. |
| `subagent.go` | Child-agent state and transcript handling. |
| `connection.go` | Process connection ownership and setup. |
| `family.go` | Startup shared by providers in one protocol family. |
| `family_base.go` | Base behavior shared by that family. |
| `model_names.go` | Model ID normalization. |
| `launch_env.go` | Launch environment detection. |
| `reply_text.go` | `ReplyText`: the reply text of a stored row, as the browser's transcript shows it. |

Keep the locator and static fallback groups in `Registration()`.
The startup path reads that registration through `providerkit.ResolveLaunch`
or a shared protocol start. Do not copy the locator into startup code.
When one axis table supplies live settings and static defaults, derive both
from that table.

A transport may keep `HandleOutput` in `rpc.go` when replies must precede
conversation events. Keep event interpretation in `output.go` or `events.go`
according to the unit that owns dispatch. A protocol family may share startup
and base behavior, but each concrete provider keeps its own agent, start, and
registration files.

Give tests file names that match the roles they exercise. Do not add a
redundant `native_` prefix to a file name when the package has one transport.

### The three-layer chat render pipeline

A change that crosses a layer is almost always misplaced. Each layer's
`README.md` holds the long form.

1. **`components/chat/providers/` — extraction.** A plugin reads ONE agent's
   wire format, owns its tool names, method names and envelope tokens, and
   returns provider-neutral model. It draws nothing (no JSX, DOM or Solid
   signal). The one entry is `extractChatRow` (`rowExtraction.ts`), via
   `prepareChatRow`.
2. **`components/chat/model/` — the neutral model:** the `ChatRow` union,
   `ToolCall`, one file per `ToolKind` in `model/tools/`. It knows no provider
   and draws nothing: no `.tsx`, no presentation type — a model-owned union
   (`ReminderSeverity`, `ToolIconHint`) states intent and layer 3 maps it. It
   imports only `~/lib/*`, `~/generated/*`, `~/models/*`, its own tree and the
   three pure diff modules, **type imports included**.
3. **`components/chat/results/` — rendering** from the model and design tokens.
   `renderRowContent` (`rowRenderers.tsx`) is the one place a row kind becomes
   markup; its `switch` is exhaustive through `assertNever`, so a new kind is a
   compile error. Layer 3 never imports `../providers/`, parses provider bytes,
   or branches on `AgentProvider`, a tool name or a wire token.

No module in `providers/` draws, control requests included: the Worker reads
each request into a neutral prompt (`Provider.ReadControlRequest`), the shared
controls in `components/chat/controls/` draw it, and the answer goes back as a
neutral decision (`Provider.AnswerControlRequest`).

Enforcement, from `eslint/chatPipelinePlugin.ts`:

- `layer-imports` — every import form, both directions.
- `no-provider-decision` — a provider comparison, switch or keyed lookup, a
  helper that decides for you, or a bare wire token as a string literal. The
  wire tokens come from each contract table that states `frameKind` in
  `PROVIDER_PROTOCOLS` (`scripts/generate-contracts.mjs`), so a frame kind that
  a contract gains joins the lint with no edit to the rule.
- `no-forbidden-assertion`.
- `plugin-registration-only` — a `plugin.ts` holds the registration and imports
  each hook.

A `no-restricted-syntax` block in `eslint.config.ts` bans JSX under `providers/`
outside test files and the two `testUtils.tsx` helpers.
`src/test-support/chatLayerStructure.test.ts` guards the structure the rules
assume; `src/test-support/restrictedSyntaxKeepsBaseRules.test.ts` runs the real
linter over probe files so a scoped config block cannot silently un-guard a
tree.

Extracting a preview, summary or plaintext is layer 1's job in the browser,
never the Go backend's (the `frontend-owns-message-extraction` principle):
layer 1 is where raw shapes are known.

One exception: `Provider.ReplyText` reads the reply text of a stored agent row
in Go, because `leapmux agent send --wait` prints it and a CLI cannot
run the browser's plugins. `testdata/reply_text_conformance.json` pins each
provider's reader to layer 1's extraction: the Worker's provider packages and
`replyTextConformance.test.ts` replay the same cases.

### Tests


- Backend: `testify/assert`, `testify/require`. Frontend: `vitest`.
- **Titles.** A `describe` spells its symbol exactly, whatever the case —
  `describe('DirectoryTree')`, `describe('MESSAGE_UI_DEFAULTS')`,
  `describe('createStableContext')`, `describe('ChannelManager openChannel')` —
  which `test/prefer-lowercase-title` allows via `ignore: ['describe']`. A
  `describe` with no single symbol opens lowercase
  (`describe('parses empty input')`). An `it`/`test` title is a lowercase
  sentence continuing "it" (`it('returns null for an empty payload')`), so it
  opens with a verb and never with the symbol under test: the `describe` spells
  the symbol (`describe('createWorkspace')` with `it('preserves a set root')`),
  or the sentence states it later. Since `--fix` lowercases only the first
  letter, never open a title with a capitalized name
  (`dEFAULT_MONO_FONT_FAMILY`). Never flatten a name's capitals
  (`describe('mcptoolcalldisplayname')` for `mcpToolCallDisplayName`).
  `src/test-support/noMangledTestTitles.test.ts` fails all three.
- **Co-locate:** `foo.ts` → `foo.test.ts` beside it, `tests/e2e/` included
  (`helpers/mail.ts` → `helpers/mail.test.ts`). No `tests/unit/` mirror
  (`src/test-support/noMirroredUnitTests.test.ts`). Shared helpers live in
  `src/test-support/` (`~/test-support/…`).
- **The extension picks the runner**, everywhere: `.spec.ts` is Playwright,
  `.test.ts` is Vitest, so select a `.test.ts` in `tests/e2e/helpers/` with
  `task test-frontend -- <file>`. `vitest.config.ts` excludes
  `tests/e2e/**/*.spec.ts` by name; `playwright.config.ts` pins
  `testMatch: '**/*.spec.ts'`, because Playwright's default `testMatch` also
  takes `*.test.ts` and would run it in a browser worker without vitest's API.
  `src/test-support/testFileNaming.test.ts` enforces both halves. Widening the
  vitest exclude back to `tests/e2e/**` would leave a co-located test under
  **neither** runner.
- Test provider-specific logic in that provider's test file (e.g. Claude's
  `previewText` in `providers/claude/plugin.test.ts`).
- **Choose the right Vitest project and DOM engine** (`frontend/vitest.config.ts`,
  `frontend/vitest.node.ts`):
  - **No DOM needed → Node (`node` or `node-isolated`).** Add stateless pure-logic
    tests to `NODE_SHARED_TEST_FILES` (`isolate: false`), or to
    `NODE_ISOLATED_TEST_FILES` (`isolate: true`) when they use `vi.mock`,
    `vi.resetModules`, or mutate globals/env/module singletons.
  - **DOM / SolidJS component tests → `happy-dom` by default (`dom-shared` or
    `dom`).** Both DOM projects run on `happy-dom`. Add stateless DOM tests
    (no `vi.mock`, no `vi.resetModules`, no module-singleton mutation such as
    `__resetProviderRegistryForTest`, no `HTMLElement.prototype` or
    `document.head` mutation, and no leaked fake timers) to
    `DOM_SHARED_TEST_FILES` (`isolate: false`); leave tests that mock modules or
    mutate shared DOM/global state in the default `dom` project (`isolate: true`).
    Verify any `DOM_SHARED_TEST_FILES` addition with
    `task test-frontend-run -- --project dom-shared --sequence.shuffle.files`.
  - **Opt in to `jsdom` only for browser-spec edges.** Add
    `// @vitest-environment jsdom` at line 1 (and keep the file OUT of
    `DOM_SHARED_TEST_FILES`, which forces `happy-dom`) ONLY when the test relies
    on browser-spec details where `happy-dom` diverges: CSS selector escaping,
    custom-property inheritance, or computed-color normalization;
    `CompositionEvent` or `WheelEvent` dispatch; XML `<parsererror>` parsing;
    HTML5 `<pre>` leading-newline stripping; Shadow DOM `Selection`;
    `isContentEditable` invalid-value handling; `window` `error` event dispatch;
    loopback `fetch` without CORS inside a DOM test; or `jsdom.reconfigure`.
- **Choose the right Go test path and keep Go tests parallel:**
  - **Call `t.Parallel()` by default** on every top-level test (and table-driven
    subtest that builds its own harness or database) that does not mutate
    process-wide state. Keep a test serial when it calls `t.Setenv`, `t.Chdir`,
    replaces `os.Stdout`/`os.Stderr`, captures global logs
    (`slog.SetDefault`, `testutil.CaptureDefaultLogger`), reads/writes global
    Prometheus metrics counters, mutates package-level vars, or calls
    `testutil.RequireDocker` (which sets `DOCKER_HOST`).
  - **Avoid introducing new process-global state in Go tests.** Inject
    dependencies via structs (e.g., `modeDependencies` in `cmd/leapmux`) and
    pass subprocess overrides via `cmd.Env` instead of `t.Setenv` whenever
    possible so new tests can run with `t.Parallel()`.
  - **Gate slow external-process / daemon tests behind `testing.Short()`.**
    Real Chromium (`browsertest.Executable` / `testBrowserExecutable`),
    multi-shell matrices (`internal/util/shellwrap`), Docker containers
    (`testutil.RequireDocker`), and real SSH bootstrap E2E (`cmd/leapmux`) skip
    under `go test -short` unless explicitly forced by CI env vars
    (`LEAPMUX_TEST_REQUIRE_BROWSER=1`, `LEAPMUX_REQUIRE_PROFILE_SHELLS`,
    `LEAPMUX_TEST_SKIP_DOCKER=0`). Default `go test` and CI run everything;
    local iteration can use `task test-backend-fast -- -short <pkgs>`.
- **Inject what ends a transient state; never size a window with a sleep.**
  Four CI flakes had that shape: a 5ms sleep in a 10ms backoff overran on loaded
  macOS; an `interval/2` sleep passed the tick as Windows rounds up to ~15.6ms;
  a multi-megabyte write meant to block returned through Windows loopback. Take
  a `quartz.Clock` (`quartz.NewReal()` in production) driven via
  `internal/util/testutil` (`NewQuartzMock`, `DeadlineContext`,
  `WaitForTimer`), or a gate the test releases. Keep an unasserted deadline
  generous: a wait on real work, such as a process start, takes
  `testutil.WallClockContext` (30s), never `DeadlineContext`, whose 10s window
  only guards against a deadlock. A real PowerShell start on a loaded runner
  outlasted 10s.
- **A test writes a program through `testutil.WriteExecutable`**, never a plain
  `os.WriteFile`: a fork in a parallel test inherits the open descriptor, and the
  next start fails at random with `text file busy`. Through a shell, that reads
  as a program that never ran, or as an empty result from a reader that treats a
  failure as nothing found. `TestEveryExecutableGoesThroughWriteExecutable` fails
  a plain write.
- **A process's start time does not prove that its arguments are readable.**
  `exec.Cmd.Start` can return before the kernel finishes loading the new program,
  and `/proc/<pid>/cmdline` then reads as empty. Wait for a line from the program
  itself, as `orphanRuntime` and `startStandInDaemon` do.
- **A Go test that runs `git init` pins `core.fsmonitor false`, `gc.auto 0` and
  `maintenance.auto false` in the repo's config**, not via `-c`: a global
  `core.fsmonitor=true` spawns a daemon that outlives the command and writes
  under `.git/`, racing `t.TempDir` cleanup
  (`TempDir RemoveAll cleanup: ... directory not empty`, blamed on the test).
  `testutil.NewGitRepo` does this; a new helper must too.
- **Postgres and MySQL store tests need Docker.** Select the affected
  subtests with `task test-backend -- -run '^Test(PostgresStore|MySQLStore)$/^<subtest>$' ./internal/hub/store/postgres ./internal/hub/store/mysql`.
  `LEAPMUX_TEST_SKIP_DOCKER=1` skips them. SQLite tests alone miss MySQL
  locking and REPEATABLE-READ behavior and Postgres null-time behavior
  that the shared `store/storetest/` suite exercises.
- **Start every container through `storetest.SQLContainer`.** `task test-no-docker`
  and the native CI jobs set `LEAPMUX_TEST_SKIP_DOCKER=1`, and `SQLContainer`
  then skips each test that starts a container. depguard rejects
  testcontainers-go in any other file, because a container that starts
  elsewhere fails on the macOS and Windows runners.

### E2E tests

The launcher starts isolated Playwright processes for the selected files.
The default count is the smaller of four and the available CPU capacity.
Use `task test-e2e -- --workers=N <files>` to select the count.
Use `--workers=1` for serial execution.

Each process owns one `leapmux daemon dev` process and one mock model server.
Each process owns one browser context and a shared tab also.
Thus each process retains `workers: 1` and `fullyParallel: false`.
Every test uses the mock model server.
The launcher builds once and gives each process a private copy of that binary.

Rerun selection and shard balancing:

- **`--last-failed` runs in parallel.** Each shard reads a private copy of the
  last-run state through `--last-failed-file`, so the shards share the parent's
  `.last-run.json` without writing it; only the merge replaces the caller's
  state. The launcher refuses an absent or malformed state, because a rerun of
  the failures must never become a complete run.
- **`--failed-files` reruns every file that holds a test without a complete
  clean result** in the last combined report (`.last-run-report.json` under the
  output root, or an explicit report from `--failed-files-from=<report.json>`).
  Use it for complete-file acceptance of a matrix cell. It selects its own
  files, so it excludes `--last-failed`, `--test-list`, `--only-changed` and
  positional file filters. It reruns every test of a file, so it excludes
  `--grep`, `--grep-invert`, `--test-list-invert` and `--shard` also. Only a
  parallel run saves the report, so the launcher refuses a report that is older
  than the last-run state.
- **The duration history balances the shards.** Each parallel run records the
  measured duration of every file in `.file-durations.json` under the output
  root, and the next run assigns files to shards longest-first from that
  history. Without a usable history the launcher keeps Playwright's own
  `--shard=i/N` split, as `--balance=off` does by choice.
- **`--pass-with-no-tests` accepts an empty selection.** Without it, a rerun
  whose state lists no failure fails before the build starts. A parallel run
  that selects no test leaves the saved state unchanged.

**CI does not run E2E**: neither `task test` nor `task test-no-docker` reaches `test-e2e`.
Run the affected specs locally before claiming that an E2E change works.

- **Never start your own hub.** `startSuiteServer` (`helpers/suiteServer.ts`)
  owns it; the `leapmuxServer` fixture gives its URL, tokens and worker id. Take
  a fresh WORKSPACE. A spec that needs its own process (a restart, a
  deregistration, a second worker) spawns it with `hubSpawnEnv()` merged with
  `leapmuxServer.agentEnv`, so agents still reach the mock.
  `helpers/server.test.ts` fails a `hub`, `solo`, `dev` or `worker` spawn that
  skips that helper, since a raw `process.env` carries real provider
  credentials.
- **An agent reads no instruction file above its working directory.** The
  launcher puts the run root under `/tmp` (by its real path), outside the
  checkout and the home, and writes a sentinel `AGENTS.md`, `CLAUDE.md` and
  the rest into it (`helpers/ancestorInstructions.ts`). The mock refuses a
  request that holds the sentinel. A provider that reads above its working
  directory gets `gitRepositoryWorkingDir`, or a setting or flag that turns
  the files off, as Claude Code's `claudeMdExcludes` and the `pi` wrapper's
  `--no-context-files` do.
- **Undo page state in the reset, not the spec.** `resetSharedPage`
  (`fixtures.ts`) restores listeners, routes, cookies, permissions, storage,
  viewport, device metrics and every media-emulation key. A spec's own cleanup
  runs only on success, so one failure would poison every later spec.
  `203-shared-tab-isolation.spec.ts` guards this; the type of
  `mediaEmulationReset` is `Required<…>`, so a new Playwright media feature
  fails to compile until the reset handles it.
- **Isolate explicitly** in `ISOLATED_CONTEXT_SPECS`. `isMobile`, `hasTouch` and
  a non-default `deviceScaleFactor` isolate automatically — they belong to a
  CONTEXT, not a page.
- **Script the model; never ask it.** The mock answers three model APIs and
  the services of Cursor, Kiro and Amp. The `modelScript` fixture states each
  turn:
  - `queue` — an ordered turn.
  - `rule` — a turn with no known place in the order, such as a subagent's.
  - `fallback` — however many turns a provider starts by itself.
  - `prompt` — marks a prompt as this test's.
  - `waitForSteps` — synchronizes.
  - `allowUnconsumed` — a turn interrupted on purpose.

  An unscripted content turn FAILS with its request recorded.
- **Tool calls come from `helpers/providerToolCalls.ts`**, the one home of each
  provider's tool vocabulary; `satisfies` makes a new provider a type error.
  Never hand-roll a wire shape.
- **Never seed through the database** — no message or control-request row. A
  direct write produces a shape no live provider reaches; script it instead.
- **Never `test.skip()` around model behaviour**; script the turn.
  `requireRegistryRow` fails rather than skips and takes no `test` parameter.
- **No per-call `{ timeout: … }` overrides** on `expect`, `locator.waitFor` or
  the rest, and no per-test timeout argument either: `playwright.config.ts`
  already budgets every spec (a 120s test timeout, a 30s `expect` timeout and a
  15s action timeout for the mock project), so a spec that needs the standard
  budget passes no timeout at all. The one exception sets the bar:
  `claude-code/shell-tool-execution.spec.ts` waits on the Claude CLI's fixed
  30-second `setInterval` through a named constant documenting that period.
  Discuss before adding another. The vitest suites are a different runner:
  `vitest.config.ts` sets one 30s test timeout for every test, so a vitest
  test passes no timeout argument either.
- **Scope a chat locator to `:visible`, and a sidebar locator to `:visible` plus
  `.first()`.** `ChatView` keeps a hidden premeasure copy of each unmeasured row
  (same test ids and text), so a page-rooted chat locator can match TWO elements
  and fail strict mode; use `helpers/ui.ts` (`assistantBubbles`, `userBubbles`,
  `messageBubbles`, `messageContents`, `visibleOnly`) on the OUTERMOST locator.
  The shell mounts the SIDEBAR twice for real (desktop and mobile): the second
  copy may be visible, never hydrates worker-side metadata, and can intercept a
  hover. Use `workspaceRow` / `treeRow` / `branchGroupRow` and
  `sidebarLeafLabels` / `sidebarLeafIds`, never a raw `querySelector`. The agent
  info card renders on two surfaces; scope each row to its popover.
  `src/test-support/visibleChatLocators.test.ts` rejects an unscoped test-id or
  `text=` locator.
- **Wait for Worker lifecycle results.** Canonical publication can precede
  startup, and local tab removal can precede teardown. `emitRemoveTab`
  tombstones at once while `CloseTab` is still stopping the process.
  `listAgentsViaAPI` reads the Hub's `ListTabs`, which can already reflect that
  tombstone. Poll `inspectLastTabCloseViaAPI` for a close verdict, or
  `waitForAgentStartupViaAPI` for startup. The latter returns when status leaves
  `STARTING`, including failed startup. The Worker judges "last tab on the
  branch?" from its own rows, so closing two tabs in a row races the first
  teardown.

### Design language (Warm Precision)

The frontend app, desktop launcher, server-rendered OAuth pages, bundled
`NOTICE.html`, and Hugo website (`site/`) share one Warm Precision design system
backed by two contracts: `contracts/theme-default.json` (warm paper/stone
light and dark palettes, WCAG AA light `--primary` `#0f766e` and light/dark
`--muted-foreground`) and `contracts/design-tokens.json` (radii, code tint
percents, scrollbar geometry/alphas, font stacks, tracking, derived OKLab
color-mix percents, light/dark shadows, focus halo, and motion).

- **Read from contracts; never duplicate literals.** Edit the contract JSON and
  run `task generate-contracts` (plus `task generate-notice` when `NOTICE.html`
  changes). Frontend modules import `~/generated/contracts/design-tokens`, Go
  OAuth pages splice `contracts.OAuthPagePaletteCSS` and
  `contracts.OAuthPageDesignTokensCSS`, and `site/assets/css/theme-tokens.css`
  reads both contracts mounted by `site/hugo.yaml`.
- **Radius ladder:** use `--radius-small` (`2px`, inline code, checkboxes, tight
  tags), `--radius-medium` (`4px`, inputs, buttons, tabs, toolbars, code blocks,
  alerts), `--radius-large` (`8px`, cards, dialogs, popovers, floating windows),
  and `--radius-full` (`9999px`, status dots, pills). Reserve
  `--lm-radius-showcase` (`12px`) for website showcase frames only.
- **Flat controls and elevation hierarchy:** buttons are flat (no 3-sided bevel
  and no `:active` translate shift), and in-flow cards (`.card:not([popover])`)
  cast no shadow (`1px` border only). Reserve `--shadow-medium` and
  `--shadow-large` for floating surfaces (popovers, dialogs, floating windows),
  with warm `--foreground`-tinted shadows in light mode and black shadows in
  dark mode. Text inputs use a `2px` focus halo (`--ring` / `--danger`).
- **Color, contrast, and teal restraint:**
  - Reserve `--primary` / `--lm-theme-primary` for primary actions, active
    navigation/tab indicators, focus rings, and links. Keep passive metadata
    (date pills, step numbers, pre-release badges, secondary tags) neutral on
    `--muted` or `--card` with `--muted-foreground`.
  - Plain `<button>` inherits Oat's solid `--primary` fill, so never leave a
    Cancel button, secondary action, or dropdown trigger unstyled: give Cancel
    and secondary buttons `class="outline"` (and `data-variant="danger"` when
    opening a destructive confirmation), and compose `fieldTrigger` (plus
    `fieldTriggerChevron` from `~/styles/shared.css`) on form-field dropdown
    triggers.
  - **No one-side borders; prefer full-bleed background fills.** Do not
    introduce a one-side border or inset accent bar (`border-left`,
    `border-inline-start`, or `box-shadow: inset Npx 0 0 …`) to mark selected,
    active, or highlighted list, sidebar, or table rows. Prefer a full-bleed
    background fill (`var(--secondary)`, with `var(--muted)` on hover, matching
    `sharedTree.css.ts` and `FilesSection.css.ts`) where the list container
    uses zero horizontal padding (`padding: var(--space-1) 0`) and each row
    carries the horizontal inset and zero border radius so the highlight bleeds
    cleanly to the left and right edges.
  - Use derived OKLab tokens (`--primary-hover`, `--warning-text`,
    `--success-text`, `--danger-text`) for hover fills and semantic text; raw
    `--warning`/`--success`/`--danger` fail light-mode contrast as text. Never
    use a surface token (`--background`, `--card`, `--muted`, `--accent`,
    `--secondary`, `--faint`) as a text `color`.
  - Style alerts (`[role="alert"]`, `.lm-callout`, `.hextra-alert`) with a `1px`
    neutral border, a `3px` semantic inline-start bar, a subtle semantic surface,
    and WCAG AA semantic text/icon tokens.
  - Exceptions kept on purpose: brand mark artwork (`BootSplashIcon`, favicon,
    app icon) keeps `#0D9488`, and website `.lm-phone-frame` hardware mockups
    keep device chassis colors.
- **Typography and icons:** use `overlineProperties` (`~/styles/shared.css`) for
  uppercase section labels (`0.06em` tracking, `--muted-foreground`), keep
  settings row headings (`SettingRow`) at `--text-6` (`16px`), and use
  `lucide-solid` icons in UI controls instead of raw emoji.
- **Website (`site/`) conventions:** consume `--lm-theme-*`, `--lm-radius-*`,
  `--lm-shadow-*`, and `--lm-duration-*` in page stylesheets, `mermaid-card.css`,
  and `panzoom-dialog.css` instead of hardcoded hexes or cool Tailwind slate grays. Keep Hextra's `.dark`
  gray ramp mapped to warm stone tokens (`50–950`, including `500`), keep
  `site/layouts/_shortcodes/callout.html` free of Tailwind `hx:bg-*-100`
  classes, and match or exceed Hextra's unlayered selector specificity when
  overriding `.hextra-code-block`, `.hextra-alert[data-alert]`, or
  `.hextra-scrollbar` in `site/assets/css/custom.css`. After visible frontend UI
  changes, regenerate docs screenshots and clips serially with
  `task generate-site-media` (or `task generate-site-media -- <targets>` when
  only specific screenshots or clips are affected; `-- --list` prints all
  targets), then run `task site`.
- **Guards:** `frontend/src/test-support/noUndefinedCssVars.test.ts` (undefined
  `var(--*)` reads and surface-as-text `color`),
  `frontend/src/styles/themes/themes.test.ts` (OKLab derived contrast across all
  31 variants, Default card-surface AA, scrollbar alpha parity),
  `backend/internal/hub/service/oauth_page_css_internal_test.go` (OAuth token
  resolution), and `scripts/verify-site.mjs` (`verify-site-theme.mjs`: site
  palette, design tokens, `.dark` gray ramp, and zero Tailwind callout classes).

### Frontend CSS (vanilla-extract)

Prefer `var(--space-N)` tokens to pixel literals for `gap`, `margin*` and
`padding*` (`@knadh/oat`: `--space-1` = `0.25rem` (4px), `--space-2` = `0.5rem`
(8px), `--space-3` = `0.75rem` (12px), …) — use the `--radius-*` ladder for
`borderRadius`, and reserve pixel literals for fixed `width`/`height` (resizers,
scrollbars) or absolute positioning offsets unrelated to the spacing scale.

Common styling mistakes to catch in implementation and review:

- **Never guess Tailwind-style token names or invent magic typography numbers.**
  `@knadh/oat` defines `--text-1`..`--text-8` (`--text-6` / `--text-regular` =
  `1rem`, `--text-7` = `0.875rem`, `--text-8` = `0.75rem`), one line-height
  token (`--leading-normal` = `1.5`), `--font-normal` / `--font-medium` /
  `--font-semibold` / `--font-bold`, and `--radius-small` / `--radius-medium` /
  `--radius-large` / `--radius-full`. Undefined tokens like `--text-sm`,
  `--text-xs`, or `--radius-sm` pass TypeScript and ESLint and silently fall
  back to browser defaults (e.g. 16px text, zero radius). Always run
  `task test-frontend -- src/test-support/noUndefinedCssVars.test.ts` after
  editing `.css.ts` files.
- **Align first-line indicators structurally, never with magic line-height
  math.** To align a status dot or icon with the first line of a multi-line
  row, use a CSS Grid (`grid-template-columns: auto minmax(0, 1fr) auto`) with
  the indicator in row 1 (`align-self: center`) instead of hardcoding
  `height: calc(var(--text-7) * 1.3)` or pixel `marginTop` offsets.
- **Pin CSS Grid tracks to `minmax(0, 1fr)` around truncating rows.** A CSS
  Grid container with no explicit column track defaults to `minmax(auto, 1fr)`
  (`min-content` floor), which prevents inner flex labels from shrinking and
  causes text/pills to clip past the sidebar edge instead of ellipsizing. Add
  `grid-template-columns: minmax(0, 1fr)` on the grid wrapper and `min-width: 0`
  on its child whenever rows inside must truncate.

### Imports

Prefer direct imports to re-export aliases. Never add
`export { foo as bar } from '...'` in a barrel/style file only for a
context-specific name; import the canonical name, and rename the canonical
export if it is too generic. Leave an existing alias unless you touch its file
anyway.

### Tooltips

Hover text on an interactive element uses `<Tooltip>`
(`~/components/common/Tooltip`), never a bare `title`. Pass `ariaLabel` when the
control has no visible text, so the tooltip is its accessible name too.

```tsx
<Tooltip text="Remove link, keeping the text" ariaLabel>
  <button onClick={remove}><Icon icon={Trash2} size="xs" /></button>
</Tooltip>
```

**`title` on a DOM element is a lint error** (`no-restricted-syntax` in
`eslint.config.ts`) with no exception, disabled controls included; the lint
message states why, and `Tooltip.tsx` documents how it covers a disabled
control. The rule matches **lowercase** elements only, because `title` on a
component is its own prop (`<Dialog title>` is a heading, `<IconButton title>` a
tooltip). So a component that spreads props onto a DOM node must omit `title`
from its prop type, as `IconButton` and `ConfirmButton` do — the linter cannot
see through the spread.

### Dropdowns and one-of-N choices

Never render a native `<select>`:

- `<PillGroup>` (`~/components/common/PillGroup`) for up to four options on one
  row; it supplies `role="radiogroup"`, roving tabindex and the arrow-key
  contract.
- `<DropdownMenu>` + `<DropdownMenuCheckableItem kind="radio">`
  (`~/components/common/DropdownMenu`) for anything longer, dynamic or with no
  upper limit, as `AgentProviderSelector` and `PreferencesNav` do. A list with
  no upper limit gets a filter box: render the menu `as="div"` so a click inside
  does not dismiss it, and close from the item's own handler.

A `<select>` opens the unthemed OS picker, renders text only (no colour swatch,
icon or second line, which `ThemeChooser` needs), and keeps its selected index as
browser state that callers must repair by hand after a refused write or an
option-list swap. A menu derives from props and cannot drift.

### Browser storage

Never call `localStorage`, `sessionStorage` or `indexedDB` directly: route every
read, write and delete through `~/lib/browserStorage`, and open every database
through `~/lib/idb` (`createIdbConnection`). Callers pass a LOGICAL name
(`'key-pins'`, `'worker-info:w-1'`); the module composes the stored key. A test
resets a store with `localStorageClearForTests` / `sessionStorageClearForTests`
/ `resetBrowserStorageForTests`, not `clear()`. A module that MIRRORS an
account-scoped key in memory subscribes to `onStorageAccountChange`, so the
mirror follows the account.

`browserStorage.ts` and `browserStorageDb.ts` document the rest: the IndexedDB
and sessionStorage backends, expiry and `runCleanup`, the write-behind queue,
and account hydration.

To add a key:

1. Add the constant (`KEY_*`) or prefix (`PREFIX_*`) to `browserStorage.ts`.
2. Register it in `LOCAL_KEY_SPECS` (IndexedDB) or `SESSION_KEY_SPECS`
   (sessionStorage), and choose for a local key:
   - `access`: `sync` only for a reader that cannot await (a `createSignal`
     initializer, a `createMemo`, a constructor); `async` for everything else,
     and for any family with no upper limit.
   - `scope`: `'account'` for anything a user owns; `'device'` only for state
     every account on the origin shares.

   `satisfies` makes a missing `scope` or `access` a compile error.
3. Use its tier's helpers. The wrong tier is a compile error (`SyncLocalKey` /
   `AsyncLocalKey`), and an unregistered name throws, so a mistake fails
   visibly instead of vanishing at the next sweep.

Guards: `no-restricted-globals` / `no-restricted-properties` in
`eslint.config.ts` reject the storage globals outside the gateway (and any
`dexie` import outside `~/lib/idb`); `src/test-support/storageKeysAreRegistered.test.ts`
fails for an exported key constant that neither table registers, or a name both
register.

## Git

Never commit generated files. `generated/` output (sqlc, proto stubs, etc.) is
gitignored; exclude it when staging.

## GitHub issues and pull requests

Apply labels whenever you file an issue or open a pull request so triage and
filtering stay consistent across the repository. Every issue and pull request
should carry at least one **kind** label and one or more **`area:*`** labels
(plus **`platform:*`** when the issue or change is specific to one OS or form
factor).

- **Kind labels** (pick all that apply):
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
- **Area labels** (`area:*`, pick every affected subsystem):
  - `area:providers` — agent provider adapters, native protocols, and ACP
  - `area:chat` — chat transcript, composer, input queue, Markdown, and Outline
  - `area:agents` — provider-agnostic agent lifecycle, sessions, subagents, goals, and automation
  - `area:terminal` — terminal tabs, PTY lifecycle, xterm rendering, and Quake panel
  - `area:browser` — built-in Browser tabs, Playwright/CDP automation, and video/recording
  - `area:artifacts` — Artifact Library, previews, viewers, and exports
  - `area:files-git` — file viewer/browser, diff rendering, Git operations, and worktrees
  - `area:shell` — workspace shell, sidebar, tabs, tiles, shortcuts, and frontend persistence
  - `area:worker` — Worker daemon, supervisor, SSH hosts, tunnels, and Worker diagnostics
  - `area:hub` — Hub server, CRDT sync, database stores, channels, relay, and E2EE
  - `area:desktop` — Tauri desktop app, Solo mode, local Worker, and installers
  - `area:cli` — Control CLI (`leapmux`), MCP server, shell completion, and headless workflows
  - `area:devtools-skills` — built-in Agent Skills, Developer tools setup/repair UI, and onboarding
  - `area:auth` — authentication, OAuth/OIDC, passkeys, sessions, RBAC, and TOFU key pinning
  - `area:ci-build` — CI workflows, Taskfile build system, Docker/Homebrew packaging, and linting
- **Platform labels** (`platform:*`, only when OS- or device-specific):
  `platform:macos`, `platform:windows`, `platform:linux`, `platform:mobile`.
- **Automation:** `.github/workflows/labeler.yaml` (configured by
  `.github/labeler.yaml`) auto-applies path-based `area:*`, `documentation`,
  `github_actions`, and `testing` labels on PRs, and `renovate.json`
  auto-applies `dependencies`, `github_actions`, `area:ci-build`, and
  `security`. Still pass explicit `--label` flags when creating PRs or issues
  for kind labels (`bug`, `enhancement`, `performance`, `refactor`, `ux`,
  `breaking`, `security`, `research`) and `platform:*` labels that file paths
  cannot infer.
