import { execFileSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, relative } from 'node:path'
import process from 'node:process'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { PROVIDER_FRAME_KINDS } from '~/generated/contracts/provider-frame-kinds'
import { frontendRoot } from '~/test-support/sourceTree'
import { PROVIDER_WIRE_TOKENS, wireTokenSources } from '../../oxlint/providerWireTokens'

// A rule guards nothing when the pattern of its override stops matching the tree: a typo in
// a path, or a directory that a refactor moved. The lint then passes, and no message says
// that the rule never ran. That already happened once with a rule that shared its options
// with another one.
//
// So this suite lints probes through the REAL configuration, `oxlint.config.ts` at the
// repository root. Each probe is a small file at a path of the guarded tree, and it breaks
// one rule there. A second group holds the exceptions, which the rules must leave alone.

const repositoryRoot = dirname(frontendRoot)

/** One probe: a source text, and the file of `frontend/` that holds it. */
interface LintSample {
  file: string
  label: string
  source: string
}

/**
 * Imports across a layer boundary. Each probe imports a small module of the other layer.
 * The layer probes take a leaf module, a module with no imports of its own.
 * `chat-pipeline/layer-imports` reads the path alone, so any module of the layer proves
 * the rule.
 *
 * The model may import three modules of `../diff/`, and no other: `diffBuilder`,
 * `diffTypes` and `unifiedDiffParser`. No module of `../diff/` outside those three is a
 * leaf, so its probe takes `diffWorker`, which imports only sibling diff modules.
 */
const RESTRICTED_IMPORT_SAMPLES: LintSample[] = [
  { label: 'model static type import', file: 'src/components/chat/model/auditProbe.ts', source: 'import type { TOOL_FILE_PATH_KEYS } from \'../providers/toolInputKeys\'' },
  { label: 'model re-export', file: 'src/components/chat/model/auditProbe.ts', source: 'export * from \'../providers/toolInputKeys\'' },
  { label: 'model side-effect import', file: 'src/components/chat/model/auditProbe.ts', source: 'import \'../providers/toolInputKeys\'' },
  { label: 'model dynamic import', file: 'src/components/chat/model/auditProbe.ts', source: 'void import(\'../providers/toolInputKeys\')' },
  { label: 'model computed dynamic import', file: 'src/components/chat/model/auditProbe.ts', source: 'void import(modulePath)' },
  { label: 'model require call', file: 'src/components/chat/model/auditProbe.ts', source: 'require(\'../results/collapse\')' },
  { label: 'model import-equals declaration', file: 'src/components/chat/model/auditProbe.ts', source: 'import collapse = require(\'../results/collapse\')' },
  { label: 'model import type', file: 'src/components/chat/model/auditProbe.ts', source: 'type ProviderModule = typeof import(\'../providers/toolInputKeys\')' },
  { label: 'model import of a diff module that is not pure', file: 'src/components/chat/model/auditProbe.ts', source: 'import type { DiffRequest } from \'../diff/diffWorker\'' },
  { label: 'provider side-effect import', file: 'src/components/chat/providers/auditProbe.ts', source: 'import \'../results/collapse\'' },
  { label: 'provider dynamic import', file: 'src/components/chat/providers/auditProbe.ts', source: 'void import(\'../results/collapse\')' },
  { label: 'provider require call', file: 'src/components/chat/providers/auditProbe.ts', source: 'require(\'../results/collapse\')' },
  { label: 'provider computed require call', file: 'src/components/chat/providers/auditProbe.ts', source: 'require(modulePath)' },
  { label: 'provider import-equals declaration', file: 'src/components/chat/providers/auditProbe.ts', source: 'import collapse = require(\'../results/collapse\')' },
  { label: 'provider import type', file: 'src/components/chat/providers/auditProbe.ts', source: 'type ResultModule = typeof import(\'../results/collapse\')' },
  { label: 'result type re-export', file: 'src/components/chat/results/auditProbe.ts', source: 'export type { TOOL_FILE_PATH_KEYS } from \'../providers/toolInputKeys\'' },
  { label: 'result dynamic import', file: 'src/components/chat/results/auditProbe.ts', source: 'void import(\'../providers/toolInputKeys\')' },
  { label: 'result require call', file: 'src/components/chat/results/auditProbe.ts', source: 'require(\'../providers/toolInputKeys\')' },
  { label: 'result import-equals declaration', file: 'src/components/chat/results/auditProbe.ts', source: 'import keys = require(\'../providers/toolInputKeys\')' },
  { label: 'result import type', file: 'src/components/chat/results/auditProbe.ts', source: 'type ProviderModule = typeof import(\'../providers/toolInputKeys\')' },
]

const RESTRICTED_ASSERTION_SAMPLES: LintSample[] = [
  { label: 'unsafe assertion inside a const object', file: 'src/components/chat/results/auditProbe.ts', source: 'const result = { call: value as ToolCall } as const\nvoid result' },
  { label: 'tool call as assertion', file: 'src/components/chat/results/auditProbe.ts', source: 'value as ToolCall' },
  { label: 'tool call angle-bracket assertion', file: 'src/components/chat/results/auditProbe.ts', source: '<ToolCall>value' },
  { label: 'tool call helper assertion', file: 'src/components/chat/results/auditProbe.ts', source: 'value as ToolCallVariant<\'read\'>' },
  { label: 'qualified tool call assertion', file: 'src/components/chat/results/auditProbe.ts', source: 'value as ChatIR.ToolCall' },
  { label: 'wrapped tool call assertion', file: 'src/components/chat/results/auditProbe.ts', source: 'value as Readonly<ToolCall>' },
  { label: 'imported tool call assertion', file: 'src/components/chat/results/auditProbe.ts', source: 'value as import(\'../model/toolCall\').ToolCall' },
  { label: 'tool payload helper assertion', file: 'src/components/chat/providers/auditProbe.ts', source: 'value as ToolCallSpecVariant<\'read\'>' },
  { label: 'tool request indexed assertion', file: 'src/components/chat/results/auditProbe.ts', source: 'value as ToolRequestByKind[\'read\']' },
  { label: 'qualified tool request indexed assertion', file: 'src/components/chat/results/auditProbe.ts', source: 'value as ChatIR.ToolRequestByKind[\'read\']' },
  { label: 'tool result indexed angle-bracket assertion', file: 'src/components/chat/providers/auditProbe.ts', source: '<ToolResultByKind[\'read\']>value' },
  { label: 'resolved content as assertion', file: 'src/components/chat/results/auditProbe.ts', source: 'value as ResolvedMessageContent' },
  { label: 'resolved content angle-bracket assertion', file: 'src/components/chat/providers/auditProbe.ts', source: '<ResolvedMessageContent>value' },
  { label: 'qualified resolved content assertion', file: 'src/components/chat/providers/auditProbe.ts', source: 'value as Pipeline.ResolvedMessageContent' },
  { label: 'wrapped resolved content assertion', file: 'src/components/chat/providers/auditProbe.ts', source: 'value as Readonly<ResolvedMessageContent>' },
  { label: 'imported resolved content assertion', file: 'src/components/chat/providers/auditProbe.ts', source: 'value as import(\'../rowExtractionTypes\').ResolvedMessageContent' },
  // The text of these two spells no forbidden name, so only the type decides.
  { label: 'tool call through an alias', file: 'src/components/chat/results/auditProbe.ts', source: 'import type { ToolCall } from \'~/components/chat/model/toolCall\'\ntype Row = ToolCall\nexport const row = {} as Row' },
  { label: 'resolved content through an alias', file: 'src/components/chat/results/auditProbe.ts', source: 'import type { ResolvedMessageContent } from \'~/components/chat/rowExtractionTypes\'\ntype Body = Readonly<ResolvedMessageContent>\nexport const body = {} as Body' },
  { label: 'tool call assertion outside components/chat', file: 'src/app.tsx', source: 'value as ToolCall' },
]

/**
 * A working directory of a native agent that a file opening real agents makes by hand. `leapmux/no-handmade-working-dir`
 * refuses a cast to the brand in every spelling, and the import of the brand for unit tests. A pattern that stops
 * matching the tree leaves the type check as the only guard, and a cast passes it.
 */
const WORKING_DIR_BRAND_SAMPLES: LintSample[] = [
  { label: 'as assertion in a spec', file: 'tests/e2e/auditProbe.spec.ts', source: 'const dir = \'/run\' as ProviderWorkingDir\nvoid dir' },
  { label: 'angle-bracket assertion in a helper', file: 'tests/e2e/helpers/auditProbe.ts', source: 'const dir = <ProviderWorkingDir>\'/run\'\nvoid dir' },
  { label: 'double assertion', file: 'tests/e2e/auditProbe.spec.ts', source: 'const dir = \'/run\' as unknown as ProviderWorkingDir\nvoid dir' },
  { label: 'qualified assertion', file: 'tests/e2e/auditProbe.spec.ts', source: 'const dir = \'/run\' as WorkingDirs.ProviderWorkingDir\nvoid dir' },
  { label: 'imported type assertion', file: 'tests/e2e/auditProbe.spec.ts', source: 'const dir = \'/run\' as import(\'./helpers/providerWorkingDir\').ProviderWorkingDir\nvoid dir' },
  { label: 'wrapped assertion', file: 'tests/e2e/auditProbe.spec.ts', source: 'const dir = \'/run\' as Readonly<ProviderWorkingDir>\nvoid dir' },
  { label: 'unit-test brand in a spec', file: 'tests/e2e/auditProbe.spec.ts', source: 'import { unitWorkingDir } from \'~/test-support/unitWorkingDir\'\nvoid unitWorkingDir' },
  { label: 'unit-test brand by a relative path in a helper', file: 'tests/e2e/helpers/auditProbe.ts', source: 'import { unitWorkingDir } from \'../../../src/test-support/unitWorkingDir\'\nvoid unitWorkingDir' },
]

/**
 * A regex literal under the `m` flag that opens with `^\s*` or `^\s+`. `\s` also matches a
 * line terminator, so the scan takes time quadratic in a run of blank lines, and the rule
 * refuses it in every file. `afterLineIndent` from `~/lib/regexp` is the
 * linear form.
 */
const LINE_START_WHITESPACE_SAMPLES: LintSample[] = [
  { label: '^\\s* under the m flag in src', file: 'src/components/chat/auditProbe.ts', source: 'void /^\\s*x/m' },
  { label: '^\\s+ under the g and m flags in an E2E helper', file: 'tests/e2e/helpers/auditProbe.ts', source: 'void /^\\s+x/gm' },
  { label: '^\\s* inside a leading non-capturing group', file: 'tests/e2e/auditProbe.spec.ts', source: 'void /^(?:\\s*[-+*]\\s|\\d)/m' },
]

/** A tag that describes another parameter than the function has. */
const STALE_PARAM_TAG_SAMPLES: LintSample[] = [
  { label: 'a @param tag for a renamed parameter in src', file: 'src/lib/auditProbe.ts', source: '/** @param before text */\nexport function probe(after: string) { return after }' },
  { label: 'a @param tag for a renamed parameter in a component', file: 'src/components/auditProbe.tsx', source: '/** @param before text */\nexport function probe(after: string) { return after }' },
  { label: 'a @param tag for a renamed parameter in an E2E helper', file: 'tests/e2e/helpers/auditProbe.ts', source: '/** @param before text */\nexport function probe(after: string) { return after }' },
  { label: 'two @param tags in the wrong order', file: 'src/lib/auditProbe.ts', source: '/**\n * @param b text\n * @param a text\n */\nexport const probe = (a: string, b: string) => a + b' },
  { label: 'a @param tag for a property that the function does not read', file: 'src/lib/auditProbe.ts', source: '/**\n * @param input text\n * @param input.before text\n */\nexport const probe = ({ after }: { after: string }) => after' },
]

const STALE_RETURNS_TAG_SAMPLES: LintSample[] = [
  { label: 'a @returns tag on a function that returns nothing', file: 'src/lib/auditProbe.ts', source: '/** @returns the text */\nexport function probe(value: string) { void value }' },
]

const STALE_YIELDS_TAG_SAMPLES: LintSample[] = [
  { label: 'a @yields tag on a generator that yields nothing', file: 'src/lib/auditProbe.ts', source: '/** @yields the text */\nexport function* probe(value: string) { void value }' },
]

const TAG_NAME_SAMPLES: LintSample[] = [
  { label: 'a misspelled @param tag', file: 'src/lib/auditProbe.ts', source: '/** @parm value text */\nexport function probe(value: string) { return value }' },
]

const ALLOWED_ARCHITECTURE_SAMPLES: LintSample[] = [
  // A line-start pattern that cannot cross a line terminator, or that has no `m` flag,
  // so that `^` matches at the start of the text alone.
  { label: '^\\s* without the m flag', file: 'src/components/chat/auditProbe.ts', source: 'void /^\\s*x/' },
  { label: '^ * under the m flag', file: 'src/components/chat/auditProbe.ts', source: 'void /^ *x/m' },
  { label: 'line indentation class under the m flag', file: 'tests/e2e/helpers/auditProbe.ts', source: 'void /^[^\\S\\n\\r\\u2028\\u2029]*x/m' },
  // The module of the brand makes it, and a unit test opens no agent.
  { label: 'working directory brand in its own module', file: 'tests/e2e/helpers/providerWorkingDir.ts', source: 'const dir = \'/run\' as ProviderWorkingDir\nvoid dir' },
  { label: 'working directory assertion in a unit test', file: 'tests/e2e/helpers/auditProbe.test.ts', source: 'const dir = \'/run\' as ProviderWorkingDir\nvoid dir' },
  { label: 'unit-test brand in a unit test', file: 'tests/e2e/helpers/auditProbe.test.ts', source: 'import { unitWorkingDir } from \'~/test-support/unitWorkingDir\'\nvoid unitWorkingDir' },
  { label: 'working directory annotation in a spec', file: 'tests/e2e/auditProbe.spec.ts', source: 'declare function make(): ProviderWorkingDir\nconst dir: ProviderWorkingDir = make()\nvoid dir' },
  { label: 'native block table const assertion', file: 'src/components/chat/providers/auditProbe.ts', source: 'const blocks = { ToolResult: \'tool_result\', Text: \'text\' } as const\nvoid blocks' },
  { label: 'native block table angle const assertion', file: 'src/components/chat/providers/auditProbe.ts', source: 'const blocks = <const>{ ToolResult: \'tool_result\', Text: \'text\' }\nvoid blocks' },
  { label: 'model allowed dynamic diff import', file: 'src/components/chat/model/auditProbe.ts', source: 'void import(\'../diff/diffTypes\')' },
  { label: 'model allowed sibling import type', file: 'src/components/chat/model/auditProbe.ts', source: 'type ToolModule = typeof import(\'./toolCall\')' },
  { label: 'registry resolved content assertion', file: 'src/components/chat/providers/registry.ts', source: 'value as ResolvedMessageContent' },
  { label: 'checked builder tool call assertion', file: 'src/components/chat/model/createToolCall.ts', source: 'value as ToolCall' },
  { label: 'plugin imported request hook', file: 'src/components/chat/providers/probe/plugin.ts', source: 'import { requestNeeded } from \'./spanRole\'\nconst plugin = { transcript: { needsRequest: requestNeeded } }' },
  { label: 'plugin imported hook factory', file: 'src/components/chat/providers/probe/plugin.ts', source: 'import { requestNeeded } from \'./spanRole\'\nconst plugin = { transcript: { needsRequest: requestNeeded() } }' },
  { label: 'registration factory parameter hook', file: 'src/components/chat/providers/probe/registerProbeProvider.ts', source: 'export function registerProbeProvider(opts: { spanRole: () => string }) {\n  const plugin = { transcript: { spanRole: opts.spanRole } }\n  return plugin\n}' },
  { label: 'imported capability helper', file: 'src/components/chat/auditProbe.ts', source: 'import { agentTabSupportsInterrupt } from \'~/stores/tab.helpers\'\nvoid agentTabSupportsInterrupt(undefined)' },
  // A wire token matches the whole literal. A word that only CONTAINS a token is not
  // a token, and a match that lost an anchor would reject it.
  { label: 'word that starts with a wire token', file: 'src/components/chat/auditProbe.ts', source: 'const key: string = \'item.startedAt\'\nvoid key' },
  { label: 'word that ends with a wire token', file: 'src/components/chat/auditProbe.ts', source: 'const key: string = \'last.tool.result\'\nvoid key' },
  // Shared code spells ordinary words for its own meaning, although a provider can send
  // the same word as a frame kind.
  { label: 'frame kind that is an ordinary word', file: 'src/components/chat/auditProbe.ts', source: 'const status: string = \'error\'\nvoid status' },
  { label: 'key under a prefix with an ordinary stem', file: 'src/components/chat/auditProbe.ts', source: 'const key: string = \'model.row\'\nvoid key' },
  { label: 'path under a namespace with an ordinary stem', file: 'src/components/chat/auditProbe.ts', source: 'const key: string = \'cursor/pointer\'\nvoid key' },
]

const PROVIDER_DECISION_SAMPLES: LintSample[] = [
  { label: 'provider alias comparison', file: 'src/components/chat/auditProbe.ts', source: 'import { AgentProvider } from \'~/generated/proto/leapmux/v1/agent_pb\'\nconst selected: AgentProvider = AgentProvider.CODEX\nvoid (selected === AgentProvider.CLAUDE_CODE)' },
  { label: 'provider array includes', file: 'src/components/chat/auditProbe.ts', source: 'import { AgentProvider } from \'~/generated/proto/leapmux/v1/agent_pb\'\nconst providers: AgentProvider[] = [AgentProvider.CODEX]\nvoid providers.includes(AgentProvider.CLAUDE_CODE)' },
  { label: 'provider set has', file: 'src/components/chat/auditProbe.ts', source: 'import { AgentProvider } from \'~/generated/proto/leapmux/v1/agent_pb\'\nconst providers = new Set<AgentProvider>()\nvoid providers.has(AgentProvider.CODEX)' },
  { label: 'provider map get', file: 'src/components/chat/auditProbe.ts', source: 'import { AgentProvider } from \'~/generated/proto/leapmux/v1/agent_pb\'\nconst providers = new Map<AgentProvider, string>()\nvoid providers.get(AgentProvider.CODEX)' },
  { label: 'provider table lookup', file: 'src/components/chat/auditProbe.ts', source: 'import { AgentProvider } from \'~/generated/proto/leapmux/v1/agent_pb\'\nconst selected: AgentProvider = AgentProvider.CODEX\nconst labels: Partial<Record<AgentProvider, string>> = {}\nvoid labels[selected]' },
  { label: 'provider switch alias', file: 'src/components/chat/auditProbe.ts', source: 'import { AgentProvider } from \'~/generated/proto/leapmux/v1/agent_pb\'\nconst selected: AgentProvider = AgentProvider.CODEX\nswitch (selected) { case AgentProvider.CODEX: break }' },
  { label: 'destructured provider comparison', file: 'src/components/chat/auditProbe.ts', source: 'import { AgentProvider } from \'~/generated/proto/leapmux/v1/agent_pb\'\nconst { CODEX: codex, CLAUDE_CODE: claude } = AgentProvider\nvoid (codex === claude)' },
  { label: 'imported provider helper', file: 'src/components/chat/auditProbe.ts', source: 'import { AgentProvider } from \'~/generated/proto/leapmux/v1/agent_pb\'\nimport { isCodexProvider } from \'~/test-support/lintFixtures/providerDecision\'\nconst selected: AgentProvider = AgentProvider.CODEX\nvoid isCodexProvider(selected)' },
  { label: 'grok wire token', file: 'src/components/chat/auditProbe.ts', source: 'void (\'_x.ai/ask_user_question\')' },
  { label: 'aliased imported provider helper', file: 'src/components/chat/auditProbe.ts', source: 'import { AgentProvider } from \'~/generated/proto/leapmux/v1/agent_pb\'\nimport { isCodexProvider } from \'~/test-support/lintFixtures/providerDecision\'\nconst selected: AgentProvider = AgentProvider.CODEX\nconst matchesProvider = isCodexProvider\nvoid matchesProvider(selected)' },
  { label: 'bare Oh My Pi frame type', file: 'src/components/chat/auditProbe.ts', source: 'const type: string = \'subagent_lifecycle\'\nvoid type' },
]

/** A bare wire token in shared chat code, which `no-provider-decision` must reject. */
function wireTokenSample(label: string, token: string): LintSample {
  const quoted = `'${token.replaceAll('\\', '\\\\').replaceAll('\'', '\\\'')}'`
  return { label, file: 'src/components/chat/auditProbe.ts', source: `const type: string = ${quoted}\nvoid type` }
}

/**
 * Wire tokens spelled by hand: each kind of match, and known frames of each provider.
 * The lint reads the same generated list as the samples below, so these hold the list
 * to known tokens. A table that loses its `frameKind` mark fails here with the name of
 * a frame, not only as a shorter list.
 */
const WIRE_TOKEN_SAMPLES: LintSample[] = [
  wireTokenSample('Copilot event', 'session.idle'),
  wireTokenSample('Copilot event family', 'assistant.fusion_step'),
  wireTokenSample('bare Copilot event family', 'session.canvas.'),
  wireTokenSample('ZCode event', 'session.created'),
  wireTokenSample('ZCode method', 'interaction/requestUserInput'),
  wireTokenSample('Claude compaction boundary', 'compact_boundary'),
  wireTokenSample('ACP update', 'agent_message_chunk'),
  wireTokenSample('Codex method', 'turn/plan/updated'),
  wireTokenSample('Grok method that no contract holds', '_x.ai/future_method'),
  wireTokenSample('Oh My Pi compaction frame', 'auto_compaction_start'),
  wireTokenSample('Oh My Pi subagent frame', 'subagent_event'),
  wireTokenSample('OpenCode permission event', 'permission.asked'),
]

/**
 * One wire token for each contract table that the lint guards: the first literal of
 * the table that the token index guards. A table whose literals are all ordinary words
 * gives no sample, because the lint leaves those words to shared code. The unit tests
 * of `providerWireTokens.ts` cover the index. These samples prove that the real config
 * applies it to every table.
 */
function contractTableSamples(): LintSample[] {
  const first = new Map<string, string>()
  for (const kind of PROVIDER_FRAME_KINDS) {
    if (!first.has(kind.source) && wireTokenSources(PROVIDER_WIRE_TOKENS, kind.literal).includes(kind.source))
      first.set(kind.source, kind.literal)
  }
  return [...first].map(([source, literal]) => wireTokenSample(`${source}: ${literal}`, literal))
}

const CONTRACT_TABLE_SAMPLES = contractTableSamples()

const REGISTRATION_SAMPLES: LintSample[] = [
  { label: 'plugin inline request hook', file: 'src/components/chat/providers/probe/plugin.ts', source: 'const plugin = { transcript: { needsRequest: () => false } }' },
  { label: 'plugin inline role hook', file: 'src/components/chat/providers/probe/plugin.ts', source: 'const plugin = { transcript: { spanRole() { return \'other\' } } }' },
  { label: 'plugin local named hook', file: 'src/components/chat/providers/probe/plugin.ts', source: 'const spanRole = () => \'other\'\nconst plugin = { transcript: { spanRole } }' },
  { label: 'plugin inline control-response hook', file: 'src/components/chat/providers/probe/plugin.ts', source: 'const plugin = { controls: { buildControlResponse() { return {} } } }' },
  { label: 'plugin inline question hook', file: 'src/components/chat/providers/probe/plugin.ts', source: 'const plugin = { controls: { askUserQuestion: { sendAnswer: async () => {} } } }' },
  { label: 'plugin local control hook', file: 'src/components/chat/providers/probe/plugin.ts', source: 'const buildControlResponse = () => ({})\nconst plugin = { controls: { buildControlResponse } }' },
  { label: 'plugin inline session hook', file: 'src/components/chat/providers/probe/plugin.ts', source: 'const plugin = { session: { contextUsageFromMessage: () => null } }' },
  { label: 'plugin inline configuration hook', file: 'src/components/chat/providers/probe/plugin.ts', source: 'const plugin = { configuration: { planMode: { currentMode: () => \'plan\' } } }' },
  { label: 'plugin future inline hook', file: 'src/components/chat/providers/probe/plugin.ts', source: 'const plugin = { transcript: { hookAddedLater: () => null } }' },
  { label: 'registration factory inline role hook', file: 'src/components/chat/providers/probe/registerProbeProvider.ts', source: 'const plugin = { transcript: { spanRole() { return \'other\' } } }' },
]

/** The rules that the probes break. A probe can break another rule also, such as one about its layout. */
const PROBED_PLUGINS = ['chat-pipeline', 'leapmux', 'jsdoc', 'jsdoc-js']

/** What the linter reported for the probes. */
interface Inspection {
  /** The project rules that each probe breaks, by its label. */
  ruleIds: Map<string, string[]>
  /** The files that the linter could not read, with its message. */
  parseErrors: string[]
}

interface OxlintDiagnostic {
  code?: string
  filename: string
  message: string
}

/**
 * Lint each sample in one SUBPROCESS, through the real configuration.
 *
 * oxlint reads files and takes no source text, so each probe is a file in a copy of the
 * directory layout. The patterns of a configuration resolve against the directory that
 * holds it, so the root of the copy re-exports the real configuration.
 *
 * Several samples share one path. `auditProbe` in a file name and `/probe/` in a directory
 * therefore get the number of the sample, which no rule reads.
 */
function inspectProbes(root: string, samples: readonly LintSample[]): Inspection {
  const write = (path: string, text: string): void => {
    mkdirSync(dirname(join(root, path)), { recursive: true })
    writeFileSync(join(root, path), text)
  }
  const real = (path: string): string => relative(root, join(repositoryRoot, path)).replaceAll('\\', '/')
  // Plain JavaScript, because Node strips no types from a file below node_modules.
  // The rules of the project run in the plugins, so the separate type-aware linter stays off.
  write('oxlint.config.mjs', `import config from '${real('oxlint.config.ts')}'\nexport default { ...config, options: { ...config.options, typeAware: false } }\n`)
  // The typed rules read the types of a probe. `~` reaches the real sources, so a probe sees
  // the real `AgentProvider`.
  write('frontend/tsconfig.json', JSON.stringify({
    extends: `../${real('frontend/tsconfig.json')}`,
    compilerOptions: {
      paths: { '~/*': [`../${real('frontend/src')}/*`] },
      types: [],
    },
    include: ['src', 'tests'],
  }))

  const labels = new Map<string, string>()
  for (const [index, { file, label, source }] of samples.entries()) {
    const path = `frontend/${file.replace('auditProbe', `auditProbe${index}`).replace('/probe/', `/probe${index}/`)}`
    if (labels.has(path))
      throw new Error(`Two samples write ${path}: ${labels.get(path)} and ${label}.`)
    labels.set(path, label)
    write(path, `${source}\n`)
  }

  let stdout: string
  try {
    stdout = execFileSync(process.execPath, [
      join(frontendRoot, 'node_modules/oxlint/bin/oxlint'),
      '--config=oxlint.config.mjs',
      '--format=json',
      // Git ignores the directory of the probes.
      '--no-ignore=vcs',
      'frontend',
    ], {
      cwd: root,
      encoding: 'utf8',
      maxBuffer: 64 * 1024 * 1024,
    })
  }
  catch (error) {
    // The linter exits with 1 when it reports a finding, which every run here does.
    const failed = error as { stdout?: string, stderr?: string }
    stdout = failed.stdout ?? ''
    if (!stdout.startsWith('{'))
      throw new Error(`oxlint reported no result:\n${stdout}${failed.stderr ?? ''}`, { cause: error })
  }

  const ruleIds = new Map<string, string[]>(samples.map(({ label }) => [label, []]))
  const parseErrors: string[] = []
  for (const { code, filename, message } of (JSON.parse(stdout) as { diagnostics: OxlintDiagnostic[] }).diagnostics) {
    const label = labels.get(filename.replaceAll('\\', '/'))
    const [, plugin, rule] = /^([\w@/-]+)\(([\w-]+)\)$/.exec(code ?? '') ?? []
    if (label === undefined || plugin === undefined || rule === undefined)
      parseErrors.push(`${filename}: ${message}`)
    else if (PROBED_PLUGINS.includes(plugin) || rule.startsWith('no-restricted-') || rule === 'no-const-enum')
      ruleIds.get(label)!.push(`${plugin}/${rule}`)
  }
  return { ruleIds, parseErrors }
}

/** A probe in each tree that ships or that opens a browser, for the rules that hold in every file. */
const EVERYWHERE = [
  { tree: 'the app', file: 'src/auditProbe.tsx' },
  { tree: 'a chat provider', file: 'src/components/chat/providers/acp/auditProbe.tsx' },
  { tree: 'an E2E helper', file: 'tests/e2e/helpers/auditProbe.tsx' },
]

const DOM_TITLE_SAMPLES: LintSample[] = EVERYWHERE.map(({ tree, file }) => (
  { label: `DOM title in ${tree}`, file, source: 'export const row = <button type="button" title="Close">x</button>' }))

const CONST_ENUM_SAMPLES: LintSample[] = EVERYWHERE.map(({ tree, file }) => (
  { label: `const enum in ${tree}`, file, source: 'export const enum Side { Left }' }))

const PROVIDER_MARKUP_SAMPLES: LintSample[] = [
  { label: 'element in a provider', file: 'src/components/chat/providers/auditProbe.tsx', source: 'export const row = <div />' },
  { label: 'fragment in a provider', file: 'src/components/chat/providers/auditProbe.tsx', source: 'export const row = <></>' },
]

const SUSPENDING_IMPORT_SAMPLES: LintSample[] = [
  { label: 'resource in the app', file: 'src/auditProbe.tsx', source: 'import { createResource as fetchData } from \'solid-js\'' },
  { label: 'resource through the Solid namespace', file: 'src/hooks/auditProbe.ts', source: 'import * as solid from \'solid-js\'' },
  { label: 'route data in a hook', file: 'src/hooks/auditProbe.ts', source: 'import { createAsync } from \'@solidjs/router\'' },
  { label: 'suspense boundary', file: 'src/auditProbe.tsx', source: 'import { Suspense } from \'solid-js\'' },
  { label: 'suspense from solid web', file: 'src/auditProbe.tsx', source: 'import { Suspense as Load } from \'solid-js/web\'' },
  { label: 'suspense re-export', file: 'src/auditProbe.tsx', source: 'export { Suspense } from \'solid-js\'' },
  { label: 're-export of all of Solid', file: 'src/auditProbe.tsx', source: 'export * from \'solid-js\'' },
  { label: 'dynamic solid import', file: 'src/auditProbe.tsx', source: 'void import(\'solid-js\')' },
  { label: 'dynamic router import', file: 'src/auditProbe.tsx', source: 'void import(\'@solidjs/router\')' },
  { label: 'dynamic solid web in a provider', file: 'src/components/chat/providers/auditProbe.tsx', source: 'void import(`solid-js/web`)' },
  // The one module that may import Dexie still may not suspend a view.
  { label: 'resource in the storage scaffold', file: 'src/lib/idb.ts', source: 'import { createResource } from \'solid-js\'' },
]

const DEXIE_SAMPLES: LintSample[] = [
  { label: 'Dexie in a store', file: 'src/lib/auditProbe.ts', source: 'import Dexie from \'dexie\'' },
]

// `no-restricted-globals` still takes its list as options, so an override replaces the
// whole list. These probes read one entry of each part in each tree.
const RESTRICTED_GLOBAL_SAMPLES: LintSample[] = [
  { label: 'local storage in the app', file: 'src/lib/auditProbe.ts', source: 'localStorage.clear()' },
  { label: 'session storage by index in the app', file: 'src/lib/auditProbe.ts', source: 'sessionStorage[\'draft\'] = \'x\'' },
  { label: 'IndexedDB in the app', file: 'src/lib/auditProbe.ts', source: 'indexedDB.open(\'leapmux\')' },
  { label: 'process in the app', file: 'src/lib/auditProbe.ts', source: 'export const mode = process.env.MODE' },
  { label: 'process in the storage scaffold', file: 'src/lib/browserStorageDb.ts', source: 'export const mode = process.env.MODE' },
  { label: 'self in an E2E helper', file: 'tests/e2e/helpers/auditProbe.ts', source: 'export const scope = self' },
]

const RESTRICTED_PROPERTY_SAMPLES: LintSample[] = [
  { label: 'local storage of the window', file: 'src/lib/auditProbe.ts', source: 'window.localStorage.clear()' },
  { label: 'IndexedDB of globalThis', file: 'src/lib/auditProbe.ts', source: 'globalThis.indexedDB.open(\'leapmux\')' },
]

const BARE_EXPECT_SAMPLES: LintSample[] = [
  { label: 'expect without a matcher in a unit test', file: 'src/lib/auditProbe.test.ts', source: 'expect(1)' },
  { label: 'awaited expect without a matcher in a spec', file: 'tests/e2e/auditProbe.spec.ts', source: 'await expect(1)' },
  { label: 'soft expect without a matcher in a spec', file: 'tests/e2e/auditProbe.spec.ts', source: 'expect.soft(1)' },
]

const ALLOWED_IMPORT_SAMPLES: LintSample[] = [
  { label: 'other exports of Solid', file: 'src/auditProbe.tsx', source: 'import { createSignal, Show } from \'solid-js\'' },
  { label: 'type of a resource', file: 'src/auditProbe.tsx', source: 'import type { Suspense } from \'solid-js\'' },
  { label: 'suspense in a test', file: 'src/auditProbe.test.tsx', source: 'import { Suspense } from \'solid-js\'' },
  { label: 'raw storage in the storage gateway', file: 'src/lib/browserStorage.ts', source: 'localStorage.clear()' },
  { label: 'raw storage in a test', file: 'src/lib/auditProbe.test.ts', source: 'localStorage.clear()' },
  { label: 'Dexie type in a store', file: 'src/lib/auditProbe.ts', source: 'import type { Table } from \'dexie\'' },
  { label: 'title of a component', file: 'src/auditProbe.tsx', source: 'export const dialog = <Dialog title="Rename" />' },
  { label: 'markup in a provider test', file: 'src/components/chat/providers/auditProbe.test.tsx', source: 'export const row = <div />' },
  { label: 'markup in a provider test helper', file: 'src/components/chat/providers/acp/testUtils.tsx', source: 'export const row = <div />' },
  { label: 'expect with a matcher', file: 'src/lib/auditProbe.test.ts', source: 'expect(1).toBe(1)' },
  { label: 'expect that a helper returns', file: 'src/lib/auditProbe.test.ts', source: 'export const check = (value: number) => expect(value)' },
]

/** Each group of samples, with the rule that must reject every one of them. */
const REJECTED: Array<{ rule: string, samples: LintSample[] }> = [
  { rule: 'leapmux/no-dom-title', samples: DOM_TITLE_SAMPLES },
  { rule: 'oxc/no-const-enum', samples: CONST_ENUM_SAMPLES },
  { rule: 'leapmux/no-provider-markup', samples: PROVIDER_MARKUP_SAMPLES },
  { rule: 'leapmux/no-suspending-import', samples: SUSPENDING_IMPORT_SAMPLES },
  { rule: 'eslint/no-restricted-imports', samples: DEXIE_SAMPLES },
  { rule: 'eslint/no-restricted-globals', samples: RESTRICTED_GLOBAL_SAMPLES },
  { rule: 'eslint/no-restricted-properties', samples: RESTRICTED_PROPERTY_SAMPLES },
  { rule: 'leapmux/no-bare-expect', samples: BARE_EXPECT_SAMPLES },
  { rule: 'leapmux/no-handmade-working-dir', samples: WORKING_DIR_BRAND_SAMPLES },
  { rule: 'leapmux/no-line-start-whitespace-run', samples: LINE_START_WHITESPACE_SAMPLES },
  { rule: 'jsdoc-js/check-param-names', samples: STALE_PARAM_TAG_SAMPLES },
  { rule: 'jsdoc-js/require-returns-check', samples: STALE_RETURNS_TAG_SAMPLES },
  { rule: 'jsdoc-js/require-yields-check', samples: STALE_YIELDS_TAG_SAMPLES },
  { rule: 'jsdoc/check-tag-names', samples: TAG_NAME_SAMPLES },
  { rule: 'chat-pipeline/layer-imports', samples: RESTRICTED_IMPORT_SAMPLES },
  { rule: 'chat-pipeline/no-forbidden-assertion', samples: RESTRICTED_ASSERTION_SAMPLES },
  { rule: 'chat-pipeline/no-provider-decision', samples: [...PROVIDER_DECISION_SAMPLES, ...WIRE_TOKEN_SAMPLES, ...CONTRACT_TABLE_SAMPLES] },
  { rule: 'chat-pipeline/plugin-registration-only', samples: REGISTRATION_SAMPLES },
]

const ALLOWED = [...ALLOWED_ARCHITECTURE_SAMPLES, ...ALLOWED_IMPORT_SAMPLES]

describe('the lint rules of the project reach the trees that they guard', () => {
  let root: string
  let inspection: Inspection

  // The hook boots one subprocess, which loads the whole configuration and builds a
  // TypeScript program for the typed rules. It takes about ten seconds alone. The limit is
  // sized so that only a hang trips it, not the load of the machine.
  beforeAll(() => {
    // Inside node_modules, so that Node resolves the packages of the configuration, and so
    // that Git, Vite and the lint itself ignore the probes. A fresh install has no `.cache`.
    const cache = join(frontendRoot, 'node_modules/.cache')
    mkdirSync(cache, { recursive: true })
    root = mkdtempSync(join(cache, 'lint-probes-'))
    inspection = inspectProbes(root, [...REJECTED.flatMap(({ samples }) => samples), ...ALLOWED])
  }, 180_000)

  afterAll(() => rmSync(root, { recursive: true, force: true }))

  it('parses every probe', () => {
    // The linter reports no rule for a file that it cannot parse, so an exception would pass
    // its check with no rule run on it.
    expect(inspection.parseErrors).toEqual([])
  })

  it('draws a sample from each contract table that the lint guards', () => {
    // Zero samples would pass the check below for every table, including a list that
    // lost every mark.
    expect(CONTRACT_TABLE_SAMPLES.length).toBeGreaterThanOrEqual(30)
  })

  describe.each(REJECTED)('$rule', ({ rule, samples }) => {
    it.each(samples)('rejects $label', ({ label }) => {
      expect(inspection.ruleIds.get(label)).toContain(rule)
    })
  })

  it.each(ALLOWED)('leaves the exception alone: $label', ({ label }) => {
    expect(inspection.ruleIds.get(label)).toEqual([])
  })
})
