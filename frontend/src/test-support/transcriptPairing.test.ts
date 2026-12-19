import type { TranscriptFrame } from '~/test-support/messageFactory'
import { describe, expect, it } from 'vitest'
import { isFinishedToolCallStatus } from '~/components/chat/model/toolCallStatus'
import { openCodeToolPart } from '~/components/chat/providers/opencode/toolResults.fixtures'
import { AgentProvider, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { makeTranscriptMessage } from '~/test-support/messageFactory'
import { createTranscriptScenario } from '~/test-support/transcriptScenario'

// One request/result pair per protocol, through the whole scenario pipeline:
// the real parse, resolution, classification, span pairing, and row extraction.
// Each case states the four facts a protocol's pairing must hold — the span
// roles, the call kind, the row flags — and the one precedence rule that
// protocol's own status words follow. The calls keep their TYPED kind, which a
// degradation never does: the degrade always answers the generic row.
//
// Every Agent Client Protocol speaker shares one adapter, so Kilo stands for
// the family here. The deviations of each family member (Goose's `_meta`,
// and the tool identities of Grok Build, Qwen Code and Kiro) stay covered by that member's own extractor tests.

const SESSION = 'pairing-session'

function frame(id: string, provider: AgentProvider, spanId: string, spanType: string | undefined, content: unknown): TranscriptFrame {
  return {
    id,
    provider,
    spanId,
    agentSessionId: SESSION,
    content,
    ...(spanType === undefined
      ? {}
      : { spanType }),
  }
}

/** The event envelope Copilot reaches the browser as. */
function copilotEvent(type: string, data: Record<string, unknown>): Record<string, unknown> {
  return {
    jsonrpc: '2.0',
    method: 'session.event',
    params: {
      sessionId: 'session-1',
      event: { id: `${type}-1`, type, data },
    },
  }
}

/** One protocol's pair and the status its own words must derive. */
interface PairCase {
  /** The protocol under test, as the suite names it. */
  label: string
  provider: AgentProvider
  spanType?: string
  request: unknown
  result: unknown
  /** The kind the call on both sides must keep. */
  kind: string
  /** The status the protocol's own outcome words must derive on the result side. */
  status: 'completed' | 'failed' | 'cancelled' | 'declined'
  resultCompletion?: MessageCompletion
}

const CASES: PairCase[] = [
  {
    label: 'OpenCode native projections',
    provider: AgentProvider.OPENCODE,
    spanType: 'shell',
    request: openCodeToolPart('native-call', 'shell', { command: 'printf native' }, { status: 'running' }),
    result: openCodeToolPart('native-call', 'shell', { command: 'printf native' }, {
      status: 'completed',
      content: [
        { type: 'text', text: 'native output' },
      ],
    }),
    resultCompletion: MessageCompletion.COMPLETE,
    kind: 'execute',
    status: 'completed',
  },
  {
    label: 'Claude',
    provider: AgentProvider.CLAUDE_CODE,
    spanType: 'Edit',
    request: {
      type: 'assistant',
      message: {
        content: [
          {
            type: 'tool_use',
            id: 'claude-call',
            name: 'Edit',
            input: { file_path: '/project/a.ts', old_string: 'before', new_string: 'after' },
          },
        ],
      },
    },
    result: {
      type: 'user',
      message: {
        content: [
          {
            type: 'tool_result',
            tool_use_id: 'claude-call',
            content: 'Edit failed',
            is_error: true,
          },
        ],
      },
    },
    kind: 'edit',
    // `isError` on the tool_result block is the failure the frame states, over
    // whatever completion the turn recorded.
    status: 'failed',
  },
  {
    label: 'Codex',
    provider: AgentProvider.CODEX,
    request: {
      item: {
        type: 'commandExecution',
        id: 'codex-call',
        command: 'printf codex',
        status: 'inProgress',
      },
    },
    result: {
      item: {
        type: 'commandExecution',
        id: 'codex-call',
        command: 'printf codex',
        status: 'completed',
        aggregatedOutput: 'codex output',
      },
    },
    kind: 'execute',
    // The item's own status word: 'completed' with an aggregated output is a
    // finished call, and the request's 'inProgress' frame must not outvote it.
    status: 'completed',
  },
  {
    label: 'Copilot',
    provider: AgentProvider.GITHUB_COPILOT,
    spanType: 'bash',
    request: copilotEvent('tool.execution_start', {
      toolCallId: 'copilot-call',
      toolName: 'bash',
      arguments: { command: 'printf copilot' },
    }),
    result: copilotEvent('tool.execution_complete', {
      toolCallId: 'copilot-call',
      success: false,
      error: { code: 'tool_error', message: 'copilot failed' },
    }),
    kind: 'execute',
    // `success !== true` on the completion event is the runtime's own fault
    // flag, over the landed result body.
    status: 'failed',
  },
  {
    label: 'Pi',
    provider: AgentProvider.PI,
    spanType: 'bash',
    request: {
      type: 'tool_execution_start',
      toolCallId: 'pi-call',
      toolName: 'bash',
      args: { command: 'printf pi' },
    },
    result: {
      type: 'tool_execution_end',
      toolCallId: 'pi-call',
      toolName: 'bash',
      isError: true,
      result: {
        content: [
          { type: 'text', text: 'pi failed' },
        ],
      },
    },
    kind: 'execute',
    // `isError` on the end event is the failure, over the result body the same
    // frame carries.
    status: 'failed',
  },
  {
    label: 'Oh My Pi',
    provider: AgentProvider.OH_MY_PI,
    spanType: 'read',
    // omp 18.2.11's own pair (probe), path shortened.
    request: {
      type: 'tool_execution_start',
      toolCallId: 'omp-call',
      toolName: 'read',
      args: { path: 'notes.txt' },
    },
    result: {
      type: 'tool_execution_end',
      toolCallId: 'omp-call',
      toolName: 'read',
      result: {
        content: [
          { type: 'text', text: '[notes.txt#C789]\n1:alpha one' },
        ],
        details: {
          displayContent: { text: 'alpha one', startLine: 1 },
        },
      },
      isError: false,
    },
    kind: 'read',
    status: 'completed',
  },
  {
    label: 'ZCode',
    provider: AgentProvider.ZCODE,
    spanType: 'Bash',
    request: {
      type: 'tool.updated',
      payload: {
        kind: 'scheduled',
        toolCallId: 'zcode-call',
        toolName: 'Bash',
        input: { command: 'printf zcode' },
      },
    },
    result: {
      type: 'tool.updated',
      payload: {
        kind: 'result',
        toolCallId: 'zcode-call',
        result: { success: false, content: 'zcode failed' },
      },
    },
    kind: 'execute',
    // `success: false` on the result payload is the failure the app-server
    // reported, over the frame's own completion.
    status: 'failed',
  },
]

describe('one request/result pair per protocol', () => {
  for (const testCase of CASES) {
    it(`pairs and derives status for ${testCase.label}`, () => {
      const scenario = createTranscriptScenario({
        archive: [
          makeTranscriptMessage(frame('request', testCase.provider, 'pair-call', testCase.spanType, testCase.request), 1n),
          makeTranscriptMessage({
            ...frame('result', testCase.provider, 'pair-call', testCase.spanType, testCase.result),
            ...(testCase.resultCompletion === undefined
              ? {}
              : { completion: testCase.resultCompletion }),
          }, 2n),
        ],
      })
      const requestRow = scenario.toolRow('request')
      const resultRow = scenario.toolRow('result')
      expect(requestRow.role, 'the request frame files as the span\'s request side').toBe('request')
      expect(resultRow.role, 'the closing frame files as the span\'s result side').toBe('result')
      // A request row knows nothing about its result row; the result row knows its request row.
      expect(Object.keys(requestRow)).not.toContain('hasResultRow')
      expect(resultRow.hasRequestRow).toBe(true)
      // No degradation: the degrade answers the generic row, so a typed kind on
      // both sides states the draft held every invariant -- and the metadata a
      // degrade would leave states none.
      expect(requestRow.call.kind, `the request call keeps the ${testCase.kind} kind`).toBe(testCase.kind)
      expect(resultRow.call.kind, `the result call keeps the ${testCase.kind} kind`).toBe(testCase.kind)
      expect(requestRow.call.degradation).toBeUndefined()
      expect(resultRow.call.degradation).toBeUndefined()
      // The result row reads its own frame and the request, so it carries the one status
      // the protocol's own outcome words derive. The request row never reads its
      // result: it states no result and no outcome, whatever the result says.
      expect(resultRow.call.status, `the protocol's own status words derive ${testCase.status}`).toBe(testCase.status)
      expect(requestRow.call.result, 'the request row reads no result').toBeUndefined()
      expect(isFinishedToolCallStatus(requestRow.call.status), 'the request row states no outcome').toBe(false)
    })
  }
})
