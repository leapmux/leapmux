/**
 * The scripted model turns of the site media generator (generate-site-media.ts): the agents of the
 * fleet clip, the turns of the main workspace's tabs, and the mock model rules that answer them.
 */

import type { MockModelRule } from '../tests/e2e/helpers/mockModelScript'
import type { FixtureRepos } from './siteFixtures'
import { join } from 'node:path'
import { AgentProvider } from '../src/generated/proto/leapmux/v1/agent_pb'
import { escapeRegExp } from '../src/lib/regexp'
import { readScenarioStatus } from '../tests/e2e/helpers/mockModelScenario'
import { AMBIENT_SCENARIO_ID, describeScenarioStatus, lastUserText } from '../tests/e2e/helpers/mockModelScript'
import { bashToolCall, readToolCall, updateTodosToolCall } from '../tests/e2e/helpers/providerToolCalls'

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
      respond: { text: codex.answer },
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
      },
    },
    {
      name: 'tab-antigravity-grep-result',
      when: {
        userHistory: escapeRegExp(antigravity.prompt),
        body: antigravity.callId,
      },
      respond: { text: antigravity.answer },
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
    respond: { text: agent.earlier.answer },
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
