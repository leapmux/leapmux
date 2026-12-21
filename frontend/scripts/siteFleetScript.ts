/**
 * The scripted model turns of the site media generator (generate-site-media.ts): the agents of the
 * fleet clip, the turns of the main workspace's tabs, and the mock model rules that answer them.
 */

import type { MockModelMatcher, MockModelRule } from '../tests/e2e/helpers/mockModelScript'
import type { FixtureRepos } from './siteFixtures'
import { join } from 'node:path'
import { AgentProvider } from '../src/generated/proto/leapmux/v1/agent_pb'
import { assertNever } from '../src/lib/assertNever'
import { escapeRegExp } from '../src/lib/regexp'
import { CLAUDE_SUMMARIZER_PATTERN } from '../tests/e2e/helpers/manualCompaction'
import { readScenarioStatus } from '../tests/e2e/helpers/mockModelScenario'
import { AMBIENT_SCENARIO_ID, describeScenarioStatus, lastUserText } from '../tests/e2e/helpers/mockModelScript'
import { bashToolCall, editToolCall, readToolCall, updateTodosToolCall } from '../tests/e2e/helpers/providerToolCalls'
import { SAVE_BUTTON_SOURCE, SETTINGS_PAGE_PATH } from './siteBrowserPage'
import { BACKOFF_NEW_SNIPPET, BACKOFF_OLD_SNIPPET } from './siteFixtures'

/**
 * The agents of the fleet clip. Each one works in its own worktree. `earlier` is a turn that ends
 * before the recording starts, so that frame 0 shows three conversations and no empty pane. The
 * mock model answers each prompt through a rule of the same name (see `fleetRules`).
 */
export const FLEET_AGENTS = [
  {
    key: 'claude',
    provider: AgentProvider.CLAUDE_CODE,
    title: 'Retry jitter',
    worktree: 'wtRetryJitter',
    earlier: {
      prompt: 'Which tests cover CalculateBackoff?',
      answer: [
        '`internal/retry/backoff_test.go` holds three tests:',
        '',
        '- `TestCalculateBackoffRespectsCap` checks the cap of `30s`.',
        '- `TestCalculateBackoffZeroAttempt` checks attempt zero.',
        '- `TestCalculateBackoffSpreadsAttempts` checks that the delays differ.',
      ].join('\n'),
      marker: 'checks that the delays differ',
    },
    prompt: 'Add a test for a negative attempt.',
    marker: 'the same as attempt zero',
  },
  {
    key: 'codex',
    provider: AgentProvider.CODEX,
    title: 'Webhook HMAC',
    worktree: 'wtWebhookSigs',
    earlier: {
      prompt: 'How does the handler verify a webhook?',
      answer: '`VerifySignature` in `internal/handler/webhook.go` computes an HMAC-SHA256 of the payload and compares it with the header in constant time.',
      marker: 'in constant time',
    },
    prompt: 'What happens when the signature header is empty?',
    marker: 'answer 401 on a mismatch',
  },
  {
    key: 'antigravity',
    provider: AgentProvider.ANTIGRAVITY_CLI,
    title: 'Token refresh',
    worktree: 'wtTokenRace',
    earlier: {
      prompt: 'What protects the token cache?',
      answer: 'A `sync.RWMutex` in `internal/auth/token.go`. `Valid` takes the read lock before it reads `value` and `expiresAt`.',
      marker: 'takes the read lock',
    },
    prompt: 'Is Valid safe to call while a refresh runs?',
    marker: 'that owns that lock',
  },
] as const

/** The tool call of the fleet clip. The follow-up rule finds this ID in the request body. */
const FLEET_READ_CALL_ID = 'call_fleet_read_tests'

/**
 * The turns of the two agents beside Claude Code in the main workspace. Each one shows another kind
 * of work, so each tab switch of the parallel-worktrees clip shows a new scenario: Claude Code edits
 * and runs the tests, Codex plans with a to-do list, and Antigravity runs a shell command. Neither
 * turn changes a fixture file, so every screenshot keeps the diff of its worktree.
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

/**
 * Dedicated Edit-diff and test turn for `mobile-layout`. Keeping this separate
 * from the main 3-pane workspace lets desktop scenes replace their duplicate
 * inline diff with a Mermaid diagram while the phone screenshot keeps showing
 * an inline diff, a tool result, and the message composer.
 */
export const MOBILE_DIFF_TURN = {
  prompt: 'Add full jitter to CalculateBackoff in internal/retry/backoff.go and run the retry tests.',
  editCallId: 'call_mobile_edit_backoff',
  testCallId: 'call_mobile_test_retry',
  answer: 'All retry package tests passed with `-race`.',
  marker: 'All retry package tests passed',
} as const

/** Mock model rules answering MOBILE_DIFF_TURN in its isolated mobile fixture repository. */
export function mobileDiffRules(repos: FixtureRepos): MockModelRule[] {
  const promptPattern = escapeRegExp(MOBILE_DIFF_TURN.prompt)
  return [
    {
      name: 'mobile-diff-final',
      when: {
        userHistory: promptPattern,
        body: MOBILE_DIFF_TURN.testCallId,
      },
      respond: {
        text: MOBILE_DIFF_TURN.answer,
        usage: {
          inputTokens: 51400,
          outputTokens: 140,
          cacheReadTokens: 39000,
          contextWindow: 200000,
        },
      },
    },
    {
      name: 'mobile-diff-test',
      when: {
        userHistory: promptPattern,
        body: MOBILE_DIFF_TURN.editCallId,
      },
      respond: {
        text: 'The backoff implementation is updated. Next, I will run the retry package tests with the race detector enabled.',
        toolCalls: [
          {
            ...bashToolCall(AgentProvider.CLAUDE_CODE, MOBILE_DIFF_TURN.testCallId, 'go test -race -v ./internal/retry/...'),
            arguments: {
              command: 'go test -race -v ./internal/retry/...',
              description: 'Run retry package tests with race detector',
            },
          },
        ],
        usage: {
          inputTokens: 48200,
          outputTokens: 290,
          cacheReadTokens: 36000,
          contextWindow: 200000,
        },
      },
    },
    {
      name: 'mobile-diff-edit',
      when: {
        user: promptPattern,
      },
      respond: {
        text: '`CalculateBackoff` currently returns an unjittered exponential delay, which lets retrying clients synchronize after an outage. I will update it to apply full jitter via `math/rand/v2` while preserving the `maxBackoff` cap.',
        toolCalls: [
          editToolCall(AgentProvider.CLAUDE_CODE, MOBILE_DIFF_TURN.editCallId, {
            path: repos.mobileBackoffPath,
            before: BACKOFF_OLD_SNIPPET,
            after: BACKOFF_NEW_SNIPPET,
          }),
        ],
        usage: {
          inputTokens: 42800,
          outputTokens: 520,
          cacheReadTokens: 31000,
          contextWindow: 200000,
        },
      },
    },
  ]
}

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
        delayMs: 1000,
        stream: { chunkChars: 10, delayMs: 100 },
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, BROWSER_PICK_TURN.readCallId, `rg -n '<form|id="email"|type="submit"' settings.html`),
        ],
      },
    },
    {
      name: 'browser-workflow-result',
      when: toolResult(workflowPrompt, BROWSER_WORKFLOW_TURN.snapshotCallId, UPDATED_BILLING_EMAIL),
      respond: { text: BROWSER_WORKFLOW_TURN.answer },
    },
    {
      name: 'browser-workflow-snapshot',
      when: toolResult(workflowPrompt, BROWSER_WORKFLOW_TURN.fillCallId),
      respond: {
        delayMs: 1100,
        reasoning: 'I’ll take a snapshot to verify the email field and see what the form shows before saving.',
        stream: { chunkChars: 10, delayMs: 95 },
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, BROWSER_WORKFLOW_TURN.snapshotCallId, 'leapmux browser snapshot -i'),
        ],
      },
    },
    {
      name: 'browser-workflow-fill',
      when: toolResult(workflowPrompt, BROWSER_WORKFLOW_TURN.openCallId, 'opened a new browser tab'),
      respond: {
        delayMs: 1200,
        reasoning: 'The billing page is in the right tile. I’ll update its email field and leave the form open for review.',
        stream: { chunkChars: 10, delayMs: 95 },
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, BROWSER_WORKFLOW_TURN.fillCallId, `leapmux browser fill css=#email ${UPDATED_BILLING_EMAIL}`),
        ],
      },
    },
    {
      name: 'browser-workflow-open',
      when: { user: workflowPrompt },
      respond: {
        text: 'I’ll split this tile and open the billing page on the right.',
        delayMs: 550,
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, BROWSER_WORKFLOW_TURN.openCallId, [
            'right_tile=$(leapmux tile split self -q)',
            `leapmux browser open --tile "$right_tile" http://localhost:{{port}}${SETTINGS_PAGE_PATH}`,
            'leapmux browser viewport 520x660 --scale 2',
          ].join(' && ')),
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
 * The mock model rules of the fleet clip. Each rule has the normal priority: a high-priority rule
 * that matches a prompt also takes the title request of that prompt. A rule has no `once`, because
 * the clip runs once for each theme.
 */
export function fleetRules(repos: FixtureRepos): MockModelRule[] {
  const [claude, codex, antigravity] = FLEET_AGENTS
  const earlier = FLEET_AGENTS.map(agent => ({
    name: `fleet-${agent.key}-earlier`,
    when: {
      user: escapeRegExp(agent.earlier.prompt),
    },
    respond: {
      text: agent.earlier.answer,
      usage: agent.key === 'claude'
        ? {
            inputTokens: 48_000,
            cacheReadTokens: 35_000,
            outputTokens: 420,
            contextWindow: 200_000,
          }
        : agent.key === 'codex'
          ? {
              inputTokens: 82_000,
              cacheReadTokens: 61_000,
              outputTokens: 1_180,
              contextWindow: 200_000,
            }
          : {
              inputTokens: 58_000,
              cacheReadTokens: 42_000,
              outputTokens: 760,
              contextWindow: 1_000_000,
            },
      ...(agent.key === 'claude'
        ? {
            rateLimits: {
              type: 'five_hour',
              status: 'allowed_warning',
              utilization: 0.78,
              resetsAt: futureResetAt(2 * 3600),
            },
          }
        : agent.key === 'codex'
          ? {
              rateLimits: {
                type: 'five_hour',
                status: 'allowed',
                utilization: 0.62,
                resetsAt: futureResetAt(3 * 3600),
              },
            }
          : {}),
    },
  }))
  return [
    ...earlier,
    // The second request of the Claude Code turn: it holds the tool call of the first answer.
    // This rule precedes the rule of the prompt, which the second request can match also.
    {
      name: 'fleet-claude-result',
      when: {
        userHistory: escapeRegExp(claude.prompt),
        body: FLEET_READ_CALL_ID,
      },
      respond: {
        text: [
          'The three tests check attempts from zero up. This test covers a negative attempt:',
          '',
          '```go',
          'func TestCalculateBackoffNegativeAttempt(t *testing.T) {',
          '\tif got := CalculateBackoff(-3); got != baseBackoff {',
          '\t\tt.Fatalf("CalculateBackoff(-3) = %v, want %v", got, baseBackoff)',
          '\t}',
          '}',
          '```',
          '',
          'It passes against the current code: a negative attempt returns `baseBackoff`, the same as attempt zero.',
        ].join('\n'),
        delayMs: 3200,
      },
    },
    {
      name: 'fleet-claude',
      when: {
        user: escapeRegExp(claude.prompt),
      },
      respond: {
        text: 'I will read the existing tests first, so that the new test follows their form.',
        toolCalls: [
          readToolCall(AgentProvider.CLAUDE_CODE, FLEET_READ_CALL_ID, join(repos.wtRetryJitter, 'internal/retry/backoff_test.go')),
        ],
        delayMs: 1800,
      },
    },
    {
      name: 'fleet-codex',
      when: {
        user: escapeRegExp(codex.prompt),
      },
      respond: {
        reasoning: 'Read VerifySignature and its caller before the answer.',
        text: [
          '`VerifySignature` returns `false`. It builds `sha256=<hex digest>` from the payload and compares that text with the header through `hmac.Equal`, which reports `false` when the lengths differ.',
          '',
          '`HandleWebhook` does not call `VerifySignature` yet: it answers `202 Accepted` for every request. The next step is to read the signature header there, and to answer 401 on a mismatch.',
        ].join('\n'),
        delayMs: 1200,
        stream: { chunkChars: 9, delayMs: 110 },
      },
    },
    {
      name: 'fleet-antigravity',
      when: {
        user: escapeRegExp(antigravity.prompt),
      },
      respond: {
        text: [
          'Yes, on this branch. `Valid` holds the read lock while it reads both fields, so it never sees a new `value` with an old `expiresAt`.',
          '',
          'One gap remains. The code that stores a new token must take the write lock with `c.mu.Lock()`, and this package has no such function yet. I recommend a `Store(value string, expiresAt time.Time)` method that owns that lock.',
        ].join('\n'),
        delayMs: 900,
        stream: { chunkChars: 9, delayMs: 120 },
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
export function transcriptNavRules(repos: FixtureRepos): MockModelRule[] {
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
        // Match both the tool_use_id and the Read error text strictly on the final user
        // message so each follow-up rule matches only its own tool_result without relying
        // on whole-body matching or declaration order.
        failedToolResultRules.push({
          name: `transcript-nav-turn-${num}-result`,
          when: {
            lastMessage: {
              role: 'user',
              text: [step.toolCallId, 'File does not exist'],
            },
          },
          respond: { text: step.answer },
        })
        pushTurnRule(`transcript-nav-turn-${num}-call`, step.prompt, {
          text: step.preToolText,
          toolCalls: [
            readToolCall(
              AgentProvider.CLAUDE_CODE,
              step.toolCallId,
              join(repos.wtRetryJitter, step.missingRelPath),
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
