/**
 * The scripted model turns of the site media generator (generate-site-media.ts): the agents of the
 * clips, the turns of the main workspace's tabs, and the mock model rules that answer them.
 */

import type { MockModelMatcher, MockModelRule, MockModelTextStream, MockModelToolCall } from '../tests/e2e/helpers/mockModelScript'
import type { FixtureRepos } from './siteFixtures'
import { basename, dirname, join } from 'node:path'
import { AgentProvider } from '../src/generated/proto/leapmux/v1/agent_pb'
import { assertNever } from '../src/lib/assertNever'
import { escapeRegExp } from '../src/lib/regexp'
import { CLAUDE_SUMMARIZER_PATTERN } from '../tests/e2e/helpers/manualCompaction'
import { readScenarioStatus } from '../tests/e2e/helpers/mockModelScenario'
import { AMBIENT_SCENARIO_ID, describeScenarioStatus, lastUserText } from '../tests/e2e/helpers/mockModelScript'
import { askUserQuestionToolCall, bashToolCall, editToolCall, updateTodosToolCall } from '../tests/e2e/helpers/providerToolCalls'
import { SAVE_BUTTON_SOURCE, SETTINGS_PAGE_PATH } from './siteBrowserPage'
import { BACKOFF_NEW_SNIPPET, BACKOFF_OLD_SNIPPET, TOKEN_INITIAL, WEBHOOK_INITIAL } from './siteFixtures'
import { DEFAULT_CAPTURE_SLOWDOWN } from './siteVideoRecorder'

/**
 * Scripted time of a clip, in the wall-clock milliseconds of the mock model. The recorder captures at
 * `DEFAULT_CAPTURE_SLOWDOWN`, so an unscaled model delay of `n` milliseconds would play much shorter
 * than the waits of the clip's script. This scale times each pause and each streamed answer of an agent
 * as a scripted wait, which plays at the recorder's pace like every other step.
 */
function clipMs(playbackMs: number): number {
  return playbackMs * DEFAULT_CAPTURE_SLOWDOWN
}

/**
 * A streamed answer of a clip, timed in playback milliseconds per piece. LeapMux shows a
 * Claude Code message only when it is complete, so a stream to Claude Code shows nothing while it
 * runs and reads as a pause. Its answer arrives whole instead.
 */
function clipStream(provider: AgentProvider, chunkChars: number, playbackDelayMs: number): { stream?: MockModelTextStream } {
  return provider === AgentProvider.CLAUDE_CODE
    ? {}
    : {
        stream: {
          chunkChars,
          delayMs: clipMs(playbackDelayMs),
        },
      }
}

/**
 * A shell call that states what it does. Claude Code shows the description of its Bash call as the
 * title of the tool card, so a generic description would read as scripted.
 */
function describedBashToolCall(provider: AgentProvider, id: string, command: string, description: string): MockModelToolCall {
  const call = bashToolCall(provider, id, command)
  return call.arguments && 'description' in call.arguments
    ? {
        ...call,
        arguments: { ...call.arguments, description },
      }
    : call
}

/** The text of a fixture source after its `package` line, which an edit replaces. */
function afterPackageLine(source: string): string {
  return source.slice(source.indexOf('\n\n') + 2).trimEnd()
}

/**
 * The worker agents of the team clip. The lead starts each one with `leapmux agent open` in a new tile
 * and a new worktree on `branch`, from the committed state of the main checkout. Each worker edits
 * one file for real, builds the module, and reports. `worker` names the Worker that runs the agent,
 * when it is not the Worker of the lead.
 */
export const TEAM_WORKERS = [
  {
    key: 'codex',
    provider: AgentProvider.CODEX,
    providerFlag: 'codex',
    title: 'Webhook HMAC',
    branch: 'webhook-signature',
    worker: undefined,
    prompt: 'Make HandleWebhook answer 401 unless the X-Signature-256 header matches an HMAC of the body.',
    file: 'internal/handler/webhook.go',
    before: afterPackageLine(WEBHOOK_INITIAL),
    after: [
      'import (',
      '\t"crypto/hmac"',
      '\t"crypto/sha256"',
      '\t"encoding/hex"',
      '\t"io"',
      '\t"net/http"',
      '\t"os"',
      ')',
      '',
      'func VerifySignature(secret, payload []byte, header string) bool {',
      '\tmac := hmac.New(sha256.New, secret)',
      '\tmac.Write(payload)',
      '\texpected := "sha256=" + hex.EncodeToString(mac.Sum(nil))',
      '\treturn hmac.Equal([]byte(expected), []byte(header))',
      '}',
      '',
      'func HandleWebhook(w http.ResponseWriter, r *http.Request) {',
      '\tpayload, err := io.ReadAll(r.Body)',
      '\tif err != nil || !VerifySignature([]byte(os.Getenv("WEBHOOK_SECRET")), payload, r.Header.Get("X-Signature-256")) {',
      '\t\tw.WriteHeader(http.StatusUnauthorized)',
      '\t\treturn',
      '\t}',
      '\tw.WriteHeader(http.StatusAccepted)',
      '}',
    ].join('\n'),
    check: 'go build ./... && go vet ./internal/handler/',
    checkDescription: 'Build the module and vet the handler',
    reasoning: 'Compute the HMAC-SHA256 of the body, compare it with the header in constant time, and reject the request before it is accepted.',
    lead: 'I will add `VerifySignature` and call it before `HandleWebhook` accepts a request.',
    report: '`HandleWebhook` now reads the body, checks `X-Signature-256` with `VerifySignature`, and answers `401 Unauthorized` on a mismatch. The module builds, and `go vet` reports nothing.',
    marker: 'on a mismatch. The module builds',
    summary: 'unsigned and forged webhooks now get `401 Unauthorized`.',
  },
  {
    key: 'antigravity',
    provider: AgentProvider.ANTIGRAVITY_CLI,
    providerFlag: 'antigravity',
    title: 'Token cache',
    branch: 'token-cache-lock',
    worker: undefined,
    prompt: 'Guard TokenCache with a read-write lock, and add a Store method that sets the token under the write lock.',
    file: 'internal/auth/token.go',
    before: afterPackageLine(TOKEN_INITIAL),
    after: [
      'import (',
      '\t"sync"',
      '\t"time"',
      ')',
      '',
      'type TokenCache struct {',
      '\tmu        sync.RWMutex',
      '\tvalue     string',
      '\texpiresAt time.Time',
      '}',
      '',
      'func (c *TokenCache) Valid(now time.Time) bool {',
      '\tc.mu.RLock()',
      '\tdefer c.mu.RUnlock()',
      '\treturn c.value != "" && now.Before(c.expiresAt)',
      '}',
      '',
      'func (c *TokenCache) Store(value string, expiresAt time.Time) {',
      '\tc.mu.Lock()',
      '\tdefer c.mu.Unlock()',
      '\tc.value = value',
      '\tc.expiresAt = expiresAt',
      '}',
    ].join('\n'),
    check: 'go build ./... && go vet ./internal/auth/',
    checkDescription: 'Build the module and vet the auth package',
    reasoning: undefined,
    lead: 'I will add a `sync.RWMutex` to `TokenCache`, take its read lock in `Valid`, and add `Store`.',
    report: '`TokenCache` now holds a `sync.RWMutex`. `Valid` reads under the read lock, and the new `Store` method sets the token and its expiry under the write lock. The module builds, and `go vet` reports nothing.',
    marker: 'under the write lock. The module builds',
    summary: '`Valid` and the new `Store` share a `sync.RWMutex`, so a refresh no longer races with a read.',
  },
  {
    key: 'claude',
    provider: AgentProvider.CLAUDE_CODE,
    providerFlag: 'claude',
    title: 'Retry jitter',
    branch: 'retry-jitter',
    worker: 'gpu-devbox',
    prompt: 'Switch CalculateBackoff to full jitter, keep the 30s cap, and vet the retry package.',
    file: 'internal/retry/backoff.go',
    before: BACKOFF_OLD_SNIPPET,
    after: BACKOFF_NEW_SNIPPET,
    check: 'go build ./... && go vet ./internal/retry/',
    checkDescription: 'Build the module and vet the retry package',
    reasoning: undefined,
    lead: 'I will replace the doubling delay with a random delay up to the capped ceiling.',
    report: '`CalculateBackoff` now returns a random delay in `[0, ceiling]`, where the ceiling doubles with each attempt up to the `30s` cap. Attempt zero still waits `baseBackoff`. The module builds, and `go vet` reports nothing.',
    marker: 'Attempt zero still waits',
    summary: '`CalculateBackoff` returns full jitter up to the `30s` cap.',
  },
] as const

export type TeamWorker = typeof TEAM_WORKERS[number]

/** The lead agent of the team clip. It works in the main checkout and starts every worker. */
export const TEAM_LEAD = {
  title: 'Lead',
  earlier: {
    prompt: 'What blocks the checkout hardening?',
    answer: [
      'Three issues, in three packages:',
      '',
      '1. `CalculateBackoff` in `internal/retry/backoff.go` doubles its delay without jitter, so clients retry in lockstep after an outage.',
      '2. `HandleWebhook` in `internal/handler/webhook.go` accepts every request without checking its signature.',
      '3. `TokenCache` in `internal/auth/token.go` has no lock, so a refresh can race with `Valid`.',
    ].join('\n'),
    marker: 'so a refresh can race with',
    durationMs: 7200,
  },
  // The prompt states what the viewer then sees: the layout, the child tabs, and the agent of each task.
  prompt: 'Fix all three in parallel, each in its own worktree as a child tab, in a 2x2 grid with this tile. Give the webhook to Codex, the token cache to Antigravity, and the retry jitter to Claude Code on gpu-devbox. Report back when they finish.',
  marker: 'Review each diff in the sidebar before you merge.',
} as const

/** The tool calls of the team clip. A follow-up rule finds the ID of its call in the request body. */
const TEAM_CALL_IDS = {
  leadStart: 'call_team_start_workers',
  leadWait: 'call_team_wait_workers',
  workerEdit: (worker: TeamWorker) => `call_team_${worker.key}_edit`,
  workerCheck: (worker: TeamWorker) => `call_team_${worker.key}_check`,
} as const

/**
 * The path of a worker's worktree. LeapMux places a new worktree at
 * `<repo-parent>/<repo-dirname>-worktrees/<branch>` (see worktrees-and-branches.md).
 */
export function teamWorktreePath(repos: Pick<FixtureRepos, 'paymentsMain'>, branch: string): string {
  return join(dirname(repos.paymentsMain), `${basename(repos.paymentsMain)}-worktrees`, branch)
}

/**
 * The path that a worker's edit gives. The apply_patch instructions of Codex require a relative path ("File references
 * can only be relative, NEVER ABSOLUTE"), and its exec card shows the patch text as it is. The edit tools of the other
 * agents take the absolute path, and their tool cards show it relative to the working directory.
 */
export function teamEditPath(repos: Pick<FixtureRepos, 'paymentsMain'>, worker: TeamWorker): string {
  return worker.provider === AgentProvider.CODEX
    ? worker.file
    : join(teamWorktreePath(repos, worker.branch), worker.file)
}

/**
 * The script that the lead runs: the 2x2 grid of the prompt, and one new child agent in a new worktree
 * in each cell but the first. `tile make-grid -q` prints the cells one per line in row-major order, and
 * `set --` makes them `$1` to `$4` in bash and zsh alike. `$1` holds the lead's own tab.
 */
export function teamStartScript(): string {
  const lines: string[] = [`set -- $(leapmux tile make-grid self --rows 2 --cols 2 -q)`]
  TEAM_WORKERS.forEach((worker, index) => {
    lines.push([
      'leapmux agent open',
      '--child',
      `--tile "$${index + 2}"`,
      // On another Worker, `agent open` starts in that Worker's own home unless --dir states the checkout.
      ...(worker.worker === undefined
        ? []
        : [`--worker name:${worker.worker}`, '--dir "$PWD"']),
      `--provider ${worker.providerFlag}`,
      `--worktree ${worker.branch}`,
      '--permissions bypass',
      `--title "${worker.title}"`,
      `"${worker.prompt}"`,
    ].join(' '))
  })
  return lines.join('\n')
}

/**
 * The command with which the lead waits for every worker to settle. `children` selects the lead's own
 * child agents. A title would be ambiguous: the main workspace of a full run holds an agent titled
 * "Webhook HMAC" too.
 */
export function teamWaitCommand(): string {
  return 'leapmux agent wait children'
}

/**
 * The turns of the two agents beside Claude Code in the main workspace. Each one shows another kind
 * of work, so the screenshots of the workspace's tabs show three scenarios: Claude Code edits and runs
 * the tests, Codex plans with a to-do list, and Antigravity runs a shell command. Neither turn changes
 * a fixture file, so every screenshot keeps the diff of its worktree.
 *
 * Each turn makes one tool call, and the follow-up rule of the turn finds its `callId` in the
 * request that carries the result. `marker` is a text of the final answer.
 */
export const WORKSPACE_TAB_TURNS = {
  codex: {
    prompt: 'Plan the signature check for HandleWebhook.',
    callId: 'call_webhook_plan',
    reasoning: 'Read HandleWebhook and VerifySignature, then split the work into steps that each end with a test.',
    plan: [
      { step: 'Read the X-Signature-256 header in HandleWebhook', status: 'completed' },
      { step: 'Answer 401 when VerifySignature returns false', status: 'in_progress' },
      { step: 'Test an empty, a short, and a forged signature', status: 'pending' },
    ],
    answer: 'The plan is in the to-do list. `HandleWebhook` reads the header now, and the next step answers 401 on a mismatch.',
    marker: 'the next step answers 401',
  },
  antigravity: {
    prompt: 'Find every read and write of the token cache.',
    callId: 'call_token_grep',
    command: 'grep -n "c\\.\\(mu\\|value\\|expiresAt\\)" internal/auth/token.go',
    answer: [
      'Only `Valid` touches the cache, and it holds the read lock while it reads both fields.',
      '',
      'No code writes `value` or `expiresAt` yet, so the refresh needs a method that takes `c.mu.Lock()`.',
    ].join('\n'),
    marker: 'No code writes',
  },
} as const

/** Return a deterministic future Unix-second reset timestamp relative to now. */
function futureResetAt(offsetSecs: number): number {
  return Math.floor(Date.now() / 1000) + offsetSecs
}

/** The mock model rules of WORKSPACE_TAB_TURNS. A follow-up rule precedes the rule of its prompt, which its request matches also. */
export function workspaceTabRules(): MockModelRule[] {
  const { codex, antigravity } = WORKSPACE_TAB_TURNS
  return [
    {
      name: 'tab-codex-plan-result',
      when: {
        userHistory: escapeRegExp(codex.prompt),
        body: codex.callId,
      },
      respond: {
        text: codex.answer,
        usage: {
          inputTokens: 92_400,
          cacheReadTokens: 71_000,
          outputTokens: 1_420,
          contextWindow: 200_000,
        },
        rateLimits: {
          type: 'five_hour',
          status: 'allowed',
          utilization: 0.62,
          resetsAt: futureResetAt(3 * 3600),
        },
      },
    },
    {
      name: 'tab-codex-plan',
      when: {
        user: escapeRegExp(codex.prompt),
      },
      respond: {
        reasoning: codex.reasoning,
        toolCalls: [
          updateTodosToolCall(AgentProvider.CODEX, codex.callId, [...codex.plan]),
        ],
        usage: {
          inputTokens: 84_000,
          cacheReadTokens: 62_000,
          outputTokens: 1_850,
          contextWindow: 200_000,
        },
        rateLimits: {
          type: 'seven_day',
          status: 'allowed',
          utilization: 0.36,
          resetsAt: futureResetAt(5 * 86400),
        },
      },
    },
    {
      name: 'tab-antigravity-grep-result',
      when: {
        userHistory: escapeRegExp(antigravity.prompt),
        body: antigravity.callId,
      },
      respond: {
        text: antigravity.answer,
        usage: {
          inputTokens: 71_500,
          cacheReadTokens: 54_000,
          outputTokens: 1_150,
          contextWindow: 1_000_000,
        },
      },
    },
    {
      name: 'tab-antigravity-grep',
      when: {
        user: escapeRegExp(antigravity.prompt),
      },
      respond: {
        text: 'I will search the package for each use of the cache fields.',
        toolCalls: [
          bashToolCall(AgentProvider.ANTIGRAVITY_CLI, antigravity.callId, antigravity.command),
        ],
        usage: {
          inputTokens: 64_000,
          cacheReadTokens: 48_000,
          outputTokens: 920,
          contextWindow: 1_000_000,
        },
      },
    },
  ]
}

/** The part of BROWSER_TAB_TURN's prompt after its URL. The rules match it, because the URL differs in each run. */
const BROWSER_TAB_PROMPT_TAIL = 'in a browser tab, and check that Save keeps the billing email.'

/**
 * The turn of the Browser tab screenshots. The agent opens the settings page of the billing app
 * with `leapmux browser open`, so it owns the new Browser tab and controls it, and reads the page
 * with a snapshot. The page server chooses its port at run time, so the prompt states the URL,
 * and the rule copies the port from there.
 */
export const BROWSER_TAB_TURN = {
  prompt: (url: string) => `Open ${url} ${BROWSER_TAB_PROMPT_TAIL}`,
  callId: 'call_browser_open',
  answer: 'The settings page is open in the browser tab beside this one. The billing email is `billing@acme.dev`, and the Save button is in the save bar at the bottom of the page.',
  marker: 'in the save bar at the bottom of the page',
} as const

/** Source location that the browser pick attaches to the Save button in the billing page fixture. */
const SAVE_BUTTON_LOCATION = `${SAVE_BUTTON_SOURCE.file}:${SAVE_BUTTON_SOURCE.line}`

const UPDATED_BILLING_EMAIL = 'accounts@acme.dev'
const BROWSER_WORKFLOW_PROMPT_START = 'Split this tile to the right and open'
const BROWSER_WORKFLOW_PROMPT_END = 'in the new tile. Then change the billing email to'

export const BROWSER_WORKFLOW_TURN = {
  prompt: (url: string) => `${BROWSER_WORKFLOW_PROMPT_START} ${url} ${BROWSER_WORKFLOW_PROMPT_END} ${UPDATED_BILLING_EMAIL}.`,
  openCallId: 'call_browser_open_in_right_tile',
  fillCallId: 'call_browser_fill_billing_email',
  snapshotCallId: 'call_browser_verify_billing_email',
  answer: `The browser is beside our chat. The snapshot shows \`${UPDATED_BILLING_EMAIL}\` in the Billing email field. The form is ready to save.`,
  marker: 'The form is ready to save.',
} as const

/**
 * How long the browser clip holds on the agent's conversation after the pick's Send, in playback
 * milliseconds, before the agent answers.
 */
export const BROWSER_PICK_SENT_HOLD_MS = 2200

export const BROWSER_PICK_TURN = {
  note: 'Save does nothing after I change the billing email. Why?',
  readCallId: 'call_browser_read_billing_form',
  answer: 'Save reloads the page with the original billing email. The form uses the default GET request, and the email field has no name, so the request omits the new address. Add a submit handler that sends the new email to a billing update API.',
  marker: 'sends the new email to a billing update API',
} as const

/**
 * Match the pick before the page-opening turn. Later requests
 * include the page-opening turn in their history. Each tool result rule
 * precedes the rule for the prompt that started the tool call.
 */
export function browserTabRules(): MockModelRule[] {
  const tail = escapeRegExp(BROWSER_TAB_PROMPT_TAIL)
  const workflowPrompt = [
    escapeRegExp(BROWSER_WORKFLOW_PROMPT_START),
    escapeRegExp(BROWSER_WORKFLOW_PROMPT_END),
    escapeRegExp(UPDATED_BILLING_EMAIL),
  ]
  // The port of the prompt's URL, which the page server chose. The composer sends the URL as Markdown: a typed
  // URL as `http\://…`, because the GFM autolink rule escapes its colon, and a parsed one as a link. The port
  // and the path read the same in each form.
  const captures = { port: String.raw`localhost:(\d+)${escapeRegExp(SETTINGS_PAGE_PATH)}` }
  const pickPrompt = [
    escapeRegExp(BROWSER_PICK_TURN.note),
    '```leapmux-browser-pick',
    escapeRegExp(SAVE_BUTTON_LOCATION),
  ]
  const toolResult = (prompt: string[], callId: string, ...evidence: string[]): MockModelMatcher => ({
    userHistory: prompt,
    lastMessage: {
      role: 'user',
      text: [callId, ...evidence].map(escapeRegExp),
    },
  })
  return [
    {
      name: 'browser-pick-reply',
      when: toolResult(pickPrompt, BROWSER_PICK_TURN.readCallId, '<form id="billing" novalidate>', '<input id="email" type="email" value="billing@acme.dev">'),
      respond: {
        text: BROWSER_PICK_TURN.answer,
        delayMs: 450,
        stream: { chunkChars: 9, delayMs: 105 },
        usage: { inputTokens: 5400, outputTokens: 52, contextWindow: 200000 },
      },
    },
    {
      name: 'browser-pick-read-source',
      when: { user: pickPrompt },
      respond: {
        reasoning: 'The pick identifies the Save button. I’ll read the form and the email field in the page source to see what Save submits.',
        // Longer than BROWSER_PICK_SENT_HOLD_MS, so the clip shows the message that Send wrote before
        // the agent's first words push it up.
        delayMs: clipMs(BROWSER_PICK_SENT_HOLD_MS + 600),
        stream: { chunkChars: 10, delayMs: 100 },
        toolCalls: [
          describedBashToolCall(AgentProvider.CLAUDE_CODE, BROWSER_PICK_TURN.readCallId, `rg -n '<form|id="email"|type="submit"' settings.html`, 'Find the form, the email field, and Save in the page source'),
        ],
      },
    },
    {
      name: 'browser-workflow-result',
      when: toolResult(workflowPrompt, BROWSER_WORKFLOW_TURN.snapshotCallId, UPDATED_BILLING_EMAIL),
      respond: {
        text: BROWSER_WORKFLOW_TURN.answer,
        delayMs: clipMs(900),
      },
    },
    {
      name: 'browser-workflow-snapshot',
      when: toolResult(workflowPrompt, BROWSER_WORKFLOW_TURN.fillCallId),
      respond: {
        delayMs: clipMs(1100),
        reasoning: 'I’ll take a snapshot to verify the email field and see what the form shows before saving.',
        toolCalls: [
          describedBashToolCall(AgentProvider.CLAUDE_CODE, BROWSER_WORKFLOW_TURN.snapshotCallId, 'leapmux browser snapshot -i', 'Read the page to check the billing email'),
        ],
      },
    },
    {
      name: 'browser-workflow-fill',
      when: toolResult(workflowPrompt, BROWSER_WORKFLOW_TURN.openCallId, 'opened a new browser tab'),
      respond: {
        // The clip closes in on the form during this pause, so the viewer sees the field change.
        delayMs: clipMs(1800),
        reasoning: 'The billing page is in the right tile. I’ll update its email field and leave the form open for review.',
        toolCalls: [
          describedBashToolCall(AgentProvider.CLAUDE_CODE, BROWSER_WORKFLOW_TURN.fillCallId, `leapmux browser fill css=#email ${UPDATED_BILLING_EMAIL}`, 'Change the billing email'),
        ],
      },
    },
    {
      name: 'browser-workflow-open',
      when: { user: workflowPrompt },
      respond: {
        text: 'I’ll split this tile and open the billing page on the right.',
        delayMs: clipMs(900),
        toolCalls: [
          describedBashToolCall(AgentProvider.CLAUDE_CODE, BROWSER_WORKFLOW_TURN.openCallId, [
            'right_tile=$(leapmux tile split self -q)',
            `leapmux browser open --tile "$right_tile" http://localhost:{{port}}${SETTINGS_PAGE_PATH}`,
            'leapmux browser viewport 520x660 --scale 2',
          ].join(' && '), 'Split the tile and open the billing page'),
        ],
        captures,
      },
    },
    {
      name: 'browser-tab-open-result',
      when: toolResult([tail], BROWSER_TAB_TURN.callId),
      respond: {
        text: BROWSER_TAB_TURN.answer,
        usage: {
          inputTokens: 38_000,
          cacheReadTokens: 27_000,
          outputTokens: 260,
          contextWindow: 200_000,
        },
        rateLimits: {
          type: 'five_hour',
          status: 'allowed_warning',
          utilization: 0.78,
          resetsAt: futureResetAt(2 * 3600),
        },
      },
    },
    {
      name: 'browser-tab-open',
      when: {
        user: tail,
      },
      respond: {
        text: 'I will open the settings page in a browser tab beside this one, and read its form.',
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, BROWSER_TAB_TURN.callId, `leapmux browser open http://localhost:{{port}}${SETTINGS_PAGE_PATH} && leapmux browser snapshot -i`),
        ],
        captures,
      },
    },
  ]
}

/**
 * The mock model rules of the team clip. Each rule has the normal priority: a high-priority rule that
 * matches a prompt also takes the title request of that prompt. A rule has no `once`, because the clip
 * runs once for each theme.
 *
 * A turn with tool calls takes several requests, and each later request still holds the prompt. So
 * the rule of a tool result precedes the rule of the request before it, and the last result comes
 * first. Every edit applies to the committed text of the main checkout, which each new worktree holds.
 */
export function teamRules(repos: Pick<FixtureRepos, 'paymentsMain'>): MockModelRule[] {
  const workerSummary = TEAM_WORKERS.map((worker) => {
    const where = worker.worker === undefined
      ? ''
      : ` on ${worker.worker}`
    const agent = { codex: 'Codex', antigravity: 'Antigravity', claude: 'Claude Code' }[worker.key]
    return `- **${worker.title}** (\`${worker.branch}\`, ${agent}${where}): ${worker.summary}`
  })
  const lead: MockModelRule[] = [
    {
      name: 'team-lead-earlier',
      when: {
        user: escapeRegExp(TEAM_LEAD.earlier.prompt),
      },
      respond: {
        text: TEAM_LEAD.earlier.answer,
        delayMs: TEAM_LEAD.earlier.durationMs,
        usage: {
          inputTokens: 52_000,
          cacheReadTokens: 38_000,
          outputTokens: 610,
          contextWindow: 200_000,
        },
      },
    },
    {
      name: 'team-lead-summary',
      when: {
        userHistory: escapeRegExp(TEAM_LEAD.prompt),
        body: TEAM_CALL_IDS.leadWait,
      },
      respond: {
        text: [
          'All three agents finished, each on its own branch:',
          '',
          ...workerSummary,
          '',
          `Each branch builds, and \`go vet\` reports nothing. ${TEAM_LEAD.marker}`,
        ].join('\n'),
        delayMs: clipMs(1200),
        ...clipStream(AgentProvider.CLAUDE_CODE, 12, 110),
      },
    },
    {
      name: 'team-lead-wait',
      when: {
        userHistory: escapeRegExp(TEAM_LEAD.prompt),
        body: TEAM_CALL_IDS.leadStart,
      },
      respond: {
        text: 'All three agents are working. I will wait until each one finishes.',
        toolCalls: [
          describedBashToolCall(AgentProvider.CLAUDE_CODE, TEAM_CALL_IDS.leadWait, teamWaitCommand(), 'Wait for the three agents'),
        ],
        delayMs: clipMs(1100),
      },
    },
    {
      name: 'team-lead',
      when: {
        user: escapeRegExp(TEAM_LEAD.prompt),
      },
      respond: {
        text: 'I will split this tile into a 2x2 grid and start one child agent for each issue, each in its own worktree.',
        toolCalls: [
          describedBashToolCall(AgentProvider.CLAUDE_CODE, TEAM_CALL_IDS.leadStart, teamStartScript(), 'Start one agent for each issue'),
        ],
        delayMs: clipMs(1800),
      },
    },
  ]
  const workers = TEAM_WORKERS.flatMap((worker): MockModelRule[] => [
    {
      name: `team-${worker.key}-report`,
      when: {
        userHistory: escapeRegExp(worker.prompt),
        body: TEAM_CALL_IDS.workerCheck(worker),
      },
      respond: {
        text: worker.report,
        delayMs: clipMs(900),
        ...clipStream(worker.provider, 10, 105),
      },
    },
    {
      name: `team-${worker.key}-check`,
      when: {
        userHistory: escapeRegExp(worker.prompt),
        body: TEAM_CALL_IDS.workerEdit(worker),
      },
      respond: {
        toolCalls: [
          describedBashToolCall(worker.provider, TEAM_CALL_IDS.workerCheck(worker), worker.check, worker.checkDescription),
        ],
        delayMs: clipMs(1000),
      },
    },
    {
      name: `team-${worker.key}`,
      when: {
        user: escapeRegExp(worker.prompt),
      },
      respond: {
        ...(worker.reasoning === undefined
          ? {}
          : { reasoning: worker.reasoning }),
        text: worker.lead,
        toolCalls: [
          editToolCall(worker.provider, TEAM_CALL_IDS.workerEdit(worker), {
            path: teamEditPath(repos, worker),
            before: worker.before,
            after: worker.after,
          }),
        ],
        delayMs: clipMs(1600),
        ...clipStream(worker.provider, 9, 80),
      },
    },
  ])
  return [
    ...lead,
    ...workers,
  ]
}

/** The webhook handler after the earlier turn of the review clip: it checks the signature with `==`. */
const REVIEW_WEBHOOK_SIGNED = [
  'import (',
  '\t"crypto/hmac"',
  '\t"crypto/sha256"',
  '\t"encoding/hex"',
  '\t"io"',
  '\t"net/http"',
  '\t"os"',
  ')',
  '',
  '// VerifySignature reports whether header holds the HMAC-SHA256 of payload under secret.',
  'func VerifySignature(secret, payload []byte, header string) bool {',
  '\tmac := hmac.New(sha256.New, secret)',
  '\tmac.Write(payload)',
  '\treturn header == "sha256="+hex.EncodeToString(mac.Sum(nil))',
  '}',
  '',
  'func HandleWebhook(w http.ResponseWriter, r *http.Request) {',
  '\tpayload, err := io.ReadAll(r.Body)',
  '\tif err != nil || !VerifySignature([]byte(os.Getenv("WEBHOOK_SECRET")), payload, r.Header.Get("X-Signature-256")) {',
  '\t\tw.WriteHeader(http.StatusUnauthorized)',
  '\t\treturn',
  '\t}',
  '\tw.WriteHeader(http.StatusAccepted)',
  '}',
].join('\n')

/** The line of VerifySignature that compares the signatures, which the fix replaces. */
const REVIEW_COMPARISON_LINE = '\treturn header == "sha256="+hex.EncodeToString(mac.Sum(nil))'

/** The body of VerifySignature, which the reviewer selects by its line numbers and quotes. */
const REVIEW_QUOTED_LINES = [
  '\tmac := hmac.New(sha256.New, secret)',
  '\tmac.Write(payload)',
  REVIEW_COMPARISON_LINE,
] as const

/**
 * The line number of `line` in the handler after the earlier turn. The earlier edit keeps the package
 * line and the blank line after it, which come before REVIEW_WEBHOOK_SIGNED.
 */
function reviewLineNumber(line: string): number {
  const index = REVIEW_WEBHOOK_SIGNED.split('\n').indexOf(line)
  if (index < 0)
    throw new Error(`The reviewed handler has no line ${JSON.stringify(line)}.`)
  return index + 3
}

/**
 * The review clip: an agent added a signature check in an earlier turn. The reviewer drags down the
 * line numbers of the check in the diff, quotes the lines into the agent's composer with a note, and
 * the agent fixes the comparison and builds the module. The diff beside the chat follows the file.
 */
export const REVIEW_CLIP = {
  workspaceTitle: 'Webhook review',
  agentTitle: 'Webhook HMAC',
  branch: 'webhook-review',
  file: 'internal/handler/webhook.go',
  earlier: {
    prompt: 'Reject a webhook unless its X-Signature-256 header matches an HMAC-SHA256 of the body.',
    lead: 'I will add `VerifySignature` and call it before `HandleWebhook` accepts a request.',
    before: afterPackageLine(WEBHOOK_INITIAL),
    after: REVIEW_WEBHOOK_SIGNED,
    answer: '`HandleWebhook` now answers `401 Unauthorized` unless `X-Signature-256` matches the HMAC of the body. The module builds, and `go vet` reports nothing.',
    marker: 'matches the HMAC of the body. The module builds',
  },
  /** The lines that the reviewer selects by dragging down their line numbers, and quotes. */
  quoted: {
    lines: REVIEW_QUOTED_LINES,
    firstLine: reviewLineNumber(REVIEW_QUOTED_LINES[0]),
    lastLine: reviewLineNumber(REVIEW_COMPARISON_LINE),
  },
  // The composer edits Markdown, so the note holds no punctuation that Markdown could read as a mark.
  note: 'Compare in constant time. The string comparison returns at the first byte that differs, so its timing leaks the signature.',
  fix: {
    lead: 'I will compare the two signatures with `hmac.Equal`.',
    reasoning: '`==` on strings stops at the first byte that differs. `hmac.Equal` compares every byte of the two signatures.',
    before: REVIEW_COMPARISON_LINE,
    after: [
      '\texpected := "sha256=" + hex.EncodeToString(mac.Sum(nil))',
      '\treturn hmac.Equal([]byte(header), []byte(expected))',
    ].join('\n'),
    answer: '`VerifySignature` now compares with `hmac.Equal`, which reads every byte, so its timing does not depend on where the signatures differ. The module builds, and `go vet` reports nothing.',
    marker: 'does not depend on where the signatures differ',
  },
  check: 'go build ./... && go vet ./internal/handler/',
  checkDescription: 'Build the module and vet the handler',
} as const

const REVIEW_CALL_IDS = {
  earlierEdit: 'call_review_earlier_edit',
  earlierCheck: 'call_review_earlier_check',
  fixEdit: 'call_review_fix_edit',
  fixCheck: 'call_review_fix_check',
} as const

/** The path of the review clip's worktree, which the clip creates with git before it opens the agent. */
export function reviewWorktreePath(repos: Pick<FixtureRepos, 'paymentsMain'>): string {
  return teamWorktreePath(repos, REVIEW_CLIP.branch)
}

/** Mock model rules for the two turns of the review clip. A tool result comes before the prompt of its turn. */
export function reviewRules(repos: Pick<FixtureRepos, 'paymentsMain'>): MockModelRule[] {
  const path = join(reviewWorktreePath(repos), REVIEW_CLIP.file)
  const earlier = escapeRegExp(REVIEW_CLIP.earlier.prompt)
  const note = escapeRegExp(REVIEW_CLIP.note)
  const check = (id: string) => describedBashToolCall(AgentProvider.CLAUDE_CODE, id, REVIEW_CLIP.check, REVIEW_CLIP.checkDescription)
  // The latest turn comes first: a request of the fix turn still holds the tool results of the earlier turn.
  return [
    {
      name: 'review-fix-final',
      when: { userHistory: note, body: REVIEW_CALL_IDS.fixCheck },
      respond: {
        text: REVIEW_CLIP.fix.answer,
        delayMs: clipMs(1100),
      },
    },
    {
      name: 'review-fix-check',
      when: { userHistory: note, body: REVIEW_CALL_IDS.fixEdit },
      respond: {
        toolCalls: [
          check(REVIEW_CALL_IDS.fixCheck),
        ],
        delayMs: clipMs(900),
      },
    },
    {
      name: 'review-fix',
      when: { user: note },
      respond: {
        reasoning: REVIEW_CLIP.fix.reasoning,
        text: REVIEW_CLIP.fix.lead,
        toolCalls: [
          editToolCall(AgentProvider.CLAUDE_CODE, REVIEW_CALL_IDS.fixEdit, {
            path,
            before: REVIEW_CLIP.fix.before,
            after: REVIEW_CLIP.fix.after,
          }),
        ],
        delayMs: clipMs(1600),
      },
    },
    {
      name: 'review-earlier-final',
      when: { userHistory: earlier, body: REVIEW_CALL_IDS.earlierCheck },
      respond: { text: REVIEW_CLIP.earlier.answer },
    },
    {
      name: 'review-earlier-check',
      when: { userHistory: earlier, body: REVIEW_CALL_IDS.earlierEdit },
      respond: {
        toolCalls: [
          check(REVIEW_CALL_IDS.earlierCheck),
        ],
      },
    },
    {
      name: 'review-earlier',
      when: { user: earlier },
      respond: {
        text: REVIEW_CLIP.earlier.lead,
        toolCalls: [
          editToolCall(AgentProvider.CLAUDE_CODE, REVIEW_CALL_IDS.earlierEdit, {
            path,
            before: REVIEW_CLIP.earlier.before,
            after: REVIEW_CLIP.earlier.after,
          }),
        ],
      },
    },
  ]
}

/**
 * The phone clip: an agent asks which jitter strategy to use, and the reviewer answers on a phone. The
 * agent then edits the backoff and builds the module. The question is the first turn, which runs before
 * the recording, so frame 0 shows the agent waiting for an answer.
 */
export const PHONE_CLIP = {
  workspaceTitle: 'Retry policy',
  agentTitle: 'Retry jitter',
  branch: 'retry-policy',
  file: 'internal/retry/backoff.go',
  prompt: 'Add jitter to CalculateBackoff. Ask me which strategy to use first.',
  intro: 'Before I change `CalculateBackoff`, choose the jitter strategy.',
  question: {
    header: 'Jitter',
    question: 'Which jitter strategy should CalculateBackoff use?',
    options: [
      { label: 'Full jitter (Recommended)', description: 'A random delay up to the capped exponential ceiling. It spreads retries the most.' },
      { label: 'Equal jitter', description: 'Half of the delay stays fixed, and the other half is random.' },
      { label: 'Decorrelated jitter', description: 'Each delay grows from the previous one, up to the cap.' },
    ],
  },
  /** The option that the reviewer taps. */
  choice: 'Full jitter (Recommended)',
  lead: 'Full jitter it is. I will draw the delay at random up to the capped ceiling.',
  check: 'go build ./... && go vet ./internal/retry/',
  checkDescription: 'Build the module and vet the retry package',
  // The diagram shows that a phone renders Mermaid too. Top-down, so that it fits a phone's width.
  answer: [
    '`CalculateBackoff` now waits a random delay up to the ceiling, which doubles with each attempt up to `30s`. The module builds, and `go vet` reports nothing.',
    '',
    '```mermaid',
    'flowchart TD',
    '  A["Attempt n fails"] --> B["ceiling = min(150ms × 2ⁿ, 30s)"]',
    '  B --> C["Wait a random delay up to the ceiling"]',
    '  C --> D["Retry"]',
    '```',
  ].join('\n'),
  marker: 'The module builds, and',
} as const

const PHONE_CALL_IDS = {
  ask: 'call_phone_ask_jitter',
  edit: 'call_phone_edit_backoff',
  check: 'call_phone_check_retry',
} as const

/** The path of the phone clip's worktree, which the clip creates with git before it opens the agent. */
export function phoneWorktreePath(repos: Pick<FixtureRepos, 'paymentsMain'>): string {
  return teamWorktreePath(repos, PHONE_CLIP.branch)
}

/** Mock model rules for the phone clip. A tool result comes before the request that made its call. */
export function phoneRules(repos: Pick<FixtureRepos, 'paymentsMain'>): MockModelRule[] {
  const prompt = escapeRegExp(PHONE_CLIP.prompt)
  return [
    {
      name: 'phone-final',
      when: { userHistory: prompt, body: PHONE_CALL_IDS.check },
      respond: {
        text: PHONE_CLIP.answer,
        delayMs: clipMs(1000),
      },
    },
    {
      name: 'phone-check',
      when: { userHistory: prompt, body: PHONE_CALL_IDS.edit },
      respond: {
        toolCalls: [
          describedBashToolCall(AgentProvider.CLAUDE_CODE, PHONE_CALL_IDS.check, PHONE_CLIP.check, PHONE_CLIP.checkDescription),
        ],
        delayMs: clipMs(900),
      },
    },
    {
      name: 'phone-edit',
      when: {
        userHistory: prompt,
        body: [
          PHONE_CALL_IDS.ask,
          escapeRegExp(PHONE_CLIP.choice),
        ],
      },
      respond: {
        text: PHONE_CLIP.lead,
        toolCalls: [
          editToolCall(AgentProvider.CLAUDE_CODE, PHONE_CALL_IDS.edit, {
            path: join(phoneWorktreePath(repos), PHONE_CLIP.file),
            before: BACKOFF_OLD_SNIPPET,
            after: BACKOFF_NEW_SNIPPET,
          }),
        ],
        delayMs: clipMs(1400),
      },
    },
    {
      name: 'phone-ask',
      when: { user: prompt },
      respond: {
        text: PHONE_CLIP.intro,
        toolCalls: [
          askUserQuestionToolCall(AgentProvider.CLAUDE_CODE, PHONE_CALL_IDS.ask, [
            {
              header: PHONE_CLIP.question.header,
              question: PHONE_CLIP.question.question,
              options: PHONE_CLIP.question.options.map(option => ({ ...option })),
            },
          ]),
        ],
      },
    },
  ]
}

/**
 * The prompt that the input-queue clip queues, moves, edits, and steers into the running turn, and the
 * words that its edit adds.
 */
export const QUEUE_CLIP = {
  prompt: 'Verify zero allocations under -race before merging.',
  edit: ' Then update the benchmark table in README.md.',
} as const

/** The prompt that starts the held turn of the input-queue screenshots and clip (prepareActiveInputQueue). */
export const QUEUE_HOLD_PROMPT = 'Run the retry stress benchmark across 16 goroutines and report any allocations.'

/**
 * How a held answer of the input queue streams: one character every 1.5 seconds, so an answer of 600
 * characters keeps its turn running for 15 minutes. The queue behind a running turn stays as it is, for
 * the screenshots and for both takes of the clip.
 *
 * A silent hold cannot do this. A delay or a gate sends no byte until it ends, and Claude Code abandons
 * a request that sends no byte for a few minutes and asks again: the retry finds no scripted answer, and
 * the failed turn changes the queue. A stream sends a byte every 1.5 seconds, so no request goes silent.
 */
const HELD_ANSWER_STREAM = { chunkChars: 1, delayMs: 1500 } as const

/** The rules of the held turn and of the prompt that the input-queue clip steers into it. */
export function queueClipRules(): MockModelRule[] {
  return [
    {
      // Every agent that starts the held turn gets it: the input-queue screenshots and each take of the clip.
      name: 'input-queue-hold',
      priority: 'high',
      when: {
        user: escapeRegExp(QUEUE_HOLD_PROMPT),
      },
      respond: {
        text: [
          'Completed the 16-goroutine retry stress benchmark with zero heap allocations.',
          '`BenchmarkRetryStress-16` ran 4.1 million iterations at 287 ns/op, 0 B/op, and 0 allocs/op.',
          '`CalculateBackoff` stays free of allocations under contention, because the jitter draws from the',
          'ChaCha8 source of `math/rand/v2` for each goroutine, and the capped exponent keeps every shift inside',
          'one machine word. The race detector reported nothing across 32 runs, and the p99 latency of a call',
          'stayed under 1.2 µs at every level of `GOMAXPROCS` from 1 to 16.',
        ].join(' '),
        stream: HELD_ANSWER_STREAM,
      },
    },
    {
      // Claude Code reads a steer when the held answer ends, in the next request of the same turn.
      name: 'input-queue-steer-hold',
      priority: 'high',
      when: {
        user: escapeRegExp(QUEUE_CLIP.prompt),
      },
      respond: {
        text: [
          'Verified zero allocations under `-race`: every benchmark of the retry package reports 0 allocs/op,',
          'and the race detector reported nothing across 32 runs of 16 goroutines each. Next, I will update',
          'the benchmark table in `README.md` with the numbers of this run: 287 ns/op for `CalculateBackoff`,',
          '0 B/op, and the p99 latency of 1.2 µs, with one row for each level of `GOMAXPROCS` from 1 to 16, so',
          'that the table states the machine, the Go version, and the flags of the run beside the numbers.',
        ].join(' '),
        stream: HELD_ANSWER_STREAM,
      },
    },
  ]
}

export type TranscriptNavStep
  = | {
    kind: 'normal'
    prompt: string
    answer: string
    marker: string
  }
  | {
    kind: 'failed-tool'
    prompt: string
    preToolText: string
    toolCallId: string
    missingRelPath: string
    answer: string
    marker: string
  }
  | {
    kind: 'error'
    prompt: string
    errorMessage: string
  }
  | {
    kind: 'interrupt'
    prompt: string
    heldText: string
  }
  | {
    kind: 'compact'
  }

/**
 * Eighteen domain-authentic turns plus three compaction boundaries for the transcript
 * navigation screenshots and demo clip. Exercises every lane of the 5-2-5 scroll rail:
 * reader prompts (teal), completed turns (green), interrupted turns (amber), failed turns
 * (red), and center-spine ambient compactions (gray) plus standalone failed tool reads (red).
 *
 * Compactions sit in the middle of the transcript (steps 11, 14, 16, each after a completed
 * turn) so both the top of the docked Outline panel and the bottom chat viewport show clean
 * gateway-audit turns while the rail spans the full history. Only one prompt mentions
 * "webhook" so the Outline text-filter demo matches a single episode.
 */
export const TRANSCRIPT_NAV_TURNS: readonly TranscriptNavStep[] = [
  {
    kind: 'normal',
    prompt: 'Audit CalculateBackoff in internal/retry/backoff.go for retry storms after an upstream outage.',
    answer: [
      'Deterministic exponential backoff lets clients retry on the same millisecond boundary after an outage.',
      '',
      'Switching `CalculateBackoff` in `internal/retry/backoff.go` to full jitter via `math/rand/v2` spreads retries uniformly across `[0, ceiling]` while keeping the `30s` ceiling and clamping negative attempt counts to attempt zero.',
    ].join('\n'),
    marker: 'clamping negative attempt counts',
  },
  {
    kind: 'failed-tool',
    prompt: 'Inspect internal/handler/legacy_refund.go to confirm whether old refund callbacks skip HMAC checks.',
    preToolText: 'Checking `internal/handler/legacy_refund.go` first.',
    toolCallId: 'tnav_read_missing_legacy_refund',
    missingRelPath: 'internal/handler/legacy_refund.go',
    answer: '`internal/handler/legacy_refund.go` was already removed from this branch; all refund callbacks now route through the unified HMAC middleware.',
    marker: 'unified HMAC middleware',
  },
  {
    kind: 'normal',
    prompt: 'Check how idempotency keys behave when a retried charge arrives after the first response dropped.',
    answer: [
      'Idempotency keys store the serialized response and status inside the same transaction as the ledger entry.',
      '',
      'A duplicate request to `internal/handler/charge.go` with a different payload hash returns `409 Conflict` instead of replaying `200 OK`, so client retries cannot silently charge a different amount.',
    ].join('\n'),
    marker: 'silently charge a different amount',
  },
  {
    kind: 'normal',
    prompt: 'Review webhook signature verification in internal/handler/webhook.go for timing leaks and empty headers.',
    answer: [
      'Signature verification compares HMAC-SHA256 digests in constant time and rejects mismatched lengths safely.',
      '',
      'One gap remains in `HandleWebhook`: missing `X-Signature-256` headers should fail fast with `401 Unauthorized` before reading the full JSON body.',
    ].join('\n'),
    marker: 'reading the full JSON body',
  },
  {
    kind: 'error',
    prompt: 'Replay the March card-processor outage capture against the staging sandbox.',
    errorMessage: 'Staging sandbox schema refused the replay payload.',
  },
  {
    kind: 'normal',
    prompt: 'Evaluate the circuit breaker thresholds when the card processor returns sustained 503 responses.',
    answer: [
      'The breaker trips after five consecutive 5xx responses within a 30-second sliding window and stays open for 15 seconds before allowing a single half-open probe.',
      '',
      'Adding jitter to the half-open cooldown prevents every worker instance from probing the recovering processor at the exact same instant.',
    ].join('\n'),
    marker: 'exact same instant',
  },
  {
    kind: 'interrupt',
    prompt: 'Run a 5-minute load profile against the checkout worker pool with 200 concurrent connections.',
    heldText: 'Running the 5-minute load profile against 200 concurrent checkout workers...',
  },
  {
    kind: 'normal',
    prompt: 'Verify HTTP connection pool timeouts so slow TLS handshakes cannot starve healthy checkout workers.',
    answer: [
      'Transport dial and TLS handshake timeouts are capped at 3s and 5s, while response header timeout is still unset.',
      '',
      'Setting an explicit 10-second `ResponseHeaderTimeout` and capping `MaxConnsPerHost` at 64 in `internal/client/transport.go` keeps a single degraded upstream from exhausting file descriptors.',
    ].join('\n'),
    marker: 'exhausting file descriptors',
  },
  {
    kind: 'failed-tool',
    prompt: 'Compare internal/ledger/reconcile_v1.go against the new double-entry ledger writer.',
    preToolText: 'Opening `internal/ledger/reconcile_v1.go` to diff against the current writer.',
    toolCallId: 'tnav_read_missing_reconcile_v1',
    missingRelPath: 'internal/ledger/reconcile_v1.go',
    answer: '`internal/ledger/reconcile_v1.go` is no longer present in the tree; settlement reconciliation runs solely through the v2 double-entry ledger writer.',
    marker: 'v2 double-entry ledger writer',
  },
  {
    kind: 'normal',
    prompt: 'Audit rate-limiter bucket eviction under bursty merchant traffic.',
    answer: 'Token buckets evict idle merchant keys via an LRU ring capped at 10,000 entries, preventing unbounded heap growth during flash sales.',
    marker: 'unbounded heap growth',
  },
  {
    kind: 'compact',
  },
  {
    kind: 'error',
    prompt: 'Trigger a synthetic failover drill on the secondary card-processor endpoint.',
    errorMessage: 'Secondary processor failover endpoint refused the synthetic drill payload.',
  },
  {
    kind: 'normal',
    prompt: 'Check database lock contention and retry-safe transaction isolation across internal/ledger.',
    answer: 'Ledger writes acquire row locks in deterministic account-ID order under `READ COMMITTED`, eliminating cross-account deadlocks under parallel settlement batches.',
    marker: 'parallel settlement batches',
  },
  {
    kind: 'compact',
  },
  {
    kind: 'normal',
    prompt: 'Audit dead-letter queue replay behavior when settlement notifications fail twice in a row.',
    answer: 'Dead-letter replays carry the original `settlement_id` deduplication key and cap retries at five attempts before alerting the on-call rotation.',
    marker: 'alerting the on-call rotation',
  },
  {
    kind: 'compact',
  },
  {
    kind: 'interrupt',
    prompt: 'Dump full goroutine stacks across every gateway worker during synthetic backpressure.',
    heldText: 'Collecting goroutine stack snapshots across gateway workers...',
  },
  {
    kind: 'failed-tool',
    prompt: 'Inspect internal/audit/pii_redactor_legacy.go for unredacted card numbers in debug logs.',
    preToolText: 'Checking `internal/audit/pii_redactor_legacy.go` for debug logging paths.',
    toolCallId: 'tnav_read_missing_pii_legacy',
    missingRelPath: 'internal/audit/pii_redactor_legacy.go',
    answer: 'The legacy redactor file is gone; structured logging now applies central PAN and CVV scrubbing in `internal/audit/redact.go`.',
    marker: 'central PAN and CVV scrubbing',
  },
  {
    kind: 'normal',
    prompt: 'Verify TLS certificate rotation and OCSP stapling on the upstream card-processor client.',
    answer: 'The TLS dialer reloads leaf certificates through `GetClientCertificate` on a 5-minute mtime check without dropping pooled HTTP/2 connections.',
    marker: 'without dropping pooled HTTP/2 connections',
  },
  {
    kind: 'normal',
    prompt: 'Confirm structured audit logs redact PANs, CVVs, and raw authorization headers.',
    answer: 'Verified `internal/audit/redact.go`: bearer tokens, HMAC headers, PANs, and CVVs are masked before JSON serialization.',
    marker: 'masked before JSON serialization',
  },
  {
    kind: 'normal',
    prompt: 'List the latency and error metrics we should export before shipping the gateway hardening changes.',
    answer: [
      'Export three Prometheus series for backoff latency, signature rejections, and breaker state:',
      '',
      '- `payments_gateway_retry_backoff_seconds` histogram labeled by `attempt` and `outcome`.',
      '- `payments_gateway_signature_rejections_total` counter labeled by `reason` (`missing`, `malformed`, `mismatch`).',
      '- `payments_gateway_circuit_breaker_state` gauge (`0` closed, `1` open, `2` half-open) per upstream processor.',
    ].join('\n'),
    marker: 'per upstream processor',
  },
]

/** Every step (including `/compact` commands submitted through the composer) creates one reader landmark. */
export const TRANSCRIPT_NAV_PROMPT_COUNT = TRANSCRIPT_NAV_TURNS.length

/** Extra turn appended for the "New since" read-position screenshot after a simulated 11-minute absence. */
export const TRANSCRIPT_NAV_NEW_TURN = {
  prompt: 'Run the full payment gateway test suite with -race and summarize any remaining gaps.',
  answer: [
    'Ran `go test -race ./internal/...`: all 42 tests across `retry`, `handler`, `auth`, and `client` passed with zero data races.',
    '',
    'The only remaining follow-up is adding a load test for half-open circuit breaker probes under 50 concurrent workers.',
  ].join('\n'),
  marker: '50 concurrent workers',
} as const

/** Mock model rules answering TRANSCRIPT_NAV_TURNS and TRANSCRIPT_NAV_NEW_TURN cleanly across both themes. */
export function transcriptNavRules(): MockModelRule[] {
  const rules: MockModelRule[] = [
    {
      name: 'transcript-nav-compact-summary',
      priority: 'high',
      when: {
        user: CLAUDE_SUMMARIZER_PATTERN,
      },
      respond: {
        text: '## Summary\nPayment gateway audit findings compacted across retry backoff, idempotency, signature verification, and ledger checks.',
      },
    },
  ]

  const failedToolResultRules: MockModelRule[] = []
  const turnRules: MockModelRule[] = []
  const pushTurnRule = (name: string, prompt: string, respond: MockModelRule['respond']) => {
    turnRules.unshift({
      name,
      when: {
        user: escapeRegExp(prompt),
      },
      respond,
    })
  }

  // Order turn rules newest-first (unshift) so that after a failed or interrupted turn (when
  // Claude Code combines the unanswered prompt with the next user prompt in one user turn),
  // the newer turn's prompt always matches first.
  for (const [index, step] of TRANSCRIPT_NAV_TURNS.entries()) {
    const num = index + 1
    switch (step.kind) {
      case 'compact':
        break
      case 'normal':
        pushTurnRule(`transcript-nav-turn-${num}`, step.prompt, {
          text: step.answer,
          ...(num === 1
            ? {
                usage: {
                  inputTokens: 44_000,
                  cacheReadTokens: 32_000,
                  outputTokens: 310,
                  contextWindow: 200_000,
                },
                rateLimits: {
                  type: 'five_hour',
                  status: 'allowed_warning',
                  utilization: 0.78,
                  resetsAt: futureResetAt(2 * 3600),
                },
              }
            : {}),
        })
        break
      case 'failed-tool':
        // Match both the tool_use_id and the shell's error text strictly on the final user
        // message so each follow-up rule matches only its own tool_result without relying
        // on whole-body matching or declaration order. The command reads the file by its
        // relative path, so its error names no directory of the machine that runs the agent.
        failedToolResultRules.push({
          name: `transcript-nav-turn-${num}-result`,
          when: {
            lastMessage: {
              role: 'user',
              text: [step.toolCallId, 'No such file or directory'],
            },
          },
          respond: { text: step.answer },
        })
        pushTurnRule(`transcript-nav-turn-${num}-call`, step.prompt, {
          text: step.preToolText,
          toolCalls: [
            describedBashToolCall(
              AgentProvider.CLAUDE_CODE,
              step.toolCallId,
              `cat ${step.missingRelPath}`,
              `Read ${step.missingRelPath}`,
            ),
          ],
        })
        break
      case 'error':
        pushTurnRule(`transcript-nav-turn-${num}-error`, step.prompt, {
          error: {
            status: 400,
            code: 'invalid_request_error',
            message: step.errorMessage,
          },
        })
        break
      case 'interrupt':
        pushTurnRule(`transcript-nav-turn-${num}-interrupt`, step.prompt, {
          text: step.heldText,
          delayMs: 30_000,
        })
        break
      default:
        assertNever(step)
    }
  }

  rules.push(
    ...failedToolResultRules,
    {
      name: 'transcript-nav-new-turn',
      when: {
        user: escapeRegExp(TRANSCRIPT_NAV_NEW_TURN.prompt),
      },
      respond: { text: TRANSCRIPT_NAV_NEW_TURN.answer },
    },
    ...turnRules,
  )
  return rules
}

/**
 * Print which answer each model request received. A run that stops because an agent got no
 * answer, or the answer of another agent, shows its cause here: every agent shares one ordered
 * queue, so one request that no rule matches takes the next queued answer.
 */
export async function printModelRequests(mockModelUrl: string): Promise<void> {
  const status = await readScenarioStatus(mockModelUrl, AMBIENT_SCENARIO_ID)
  console.error(`Model requests of the run (${describeScenarioStatus(status)}):`)
  const shorten = (text: string) => text.replace(/\s+/g, ' ').trim().slice(0, 110)
  for (const request of status.requests) {
    const answer = request.rule !== undefined
      ? `rule ${request.rule}`
      : request.stepIndex !== undefined
        ? `step ${request.stepIndex}`
        : 'no answer'
    console.error(`  ${request.protocol} -> ${answer}: ${shorten(lastUserText(request.protocol, request.body))}`)
  }
  for (const request of status.unexpectedRequests)
    console.error(`  ${request.protocol} -> NOT ANSWERED (${request.reason}): ${shorten(lastUserText(request.protocol, request.body))}`)
}
