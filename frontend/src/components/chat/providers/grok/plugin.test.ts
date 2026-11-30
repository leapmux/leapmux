import { describe, expect, it, vi } from 'vitest'
import { AgentProvider, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { describeACPCallRows, describeACPProviderBasics } from '../acp/testUtils'
import { providerFor } from '../registry'
import { input } from '../testUtils'

import './plugin'

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    updateAgentSettings: vi.fn(),
  },
}))

/** A turn end that Grok states for a turn it started by itself. */
function turnCompleted(update: Record<string, unknown>) {
  return {
    jsonrpc: '2.0',
    method: '_x.ai/session_notification',
    params: {
      sessionId: 's',
      update: { sessionUpdate: 'turn_completed', ...update },
    },
  }
}

describe('grok provider', () => {
  const plugin = providerFor(AgentProvider.GROK_BUILD)!

  describeACPProviderBasics(AgentProvider.GROK_BUILD, {
    text: true,
    image: true,
    pdf: true,
    audio: false,
    binary: true,
  })

  it('carries plan mode on the permission-mode axis', () => {
    expect(plugin.configuration?.planMode).toMatchObject({ groupKey: 'permissionMode', planValue: 'plan', defaultValue: 'default' })
    expect(plugin.configuration?.triggerModeGroupKey).toBe('permissionMode')
  })

  // An agent that reports no mode yet is in Grok's default mode, not in plan mode.
  it('reads the current mode from the permission-mode option, and the default mode when it is absent', () => {
    const planMode = plugin.configuration?.planMode
    expect(planMode?.currentMode({
      optionValues: { permissionMode: 'plan' },
    })).toBe('plan')
    expect(planMode?.currentMode({
      optionValues: { permissionMode: 'ask' },
    })).toBe('ask')
    expect(planMode?.currentMode({ optionValues: {} })).toBe('default')
    expect(planMode?.currentMode({})).toBe('default')
  })

  it('states its own reasoning axis for the effort chip', () => {
    expect(plugin.configuration?.effortGroupKey).toBe('reasoning_effort')
  })

  // Grok never reports its own approval mode, so LeapMux holds it as an option of
  // its own, and each preset sets that option.
  it('maps smart and bypass permissions to the approval mode', () => {
    expect(plugin.controls?.permissionPresets).toEqual({
      smart: {
        sets: { approvalMode: 'auto' },
      },
      bypass: {
        sets: { approvalMode: 'always-approve' },
      },
    })
  })

  describe('the end of a turn Grok started', () => {
    it('draws a divider from the stop reason of turn_completed', () => {
      const parent = turnCompleted({ stop_reason: 'end_turn', prompt_id: 'p' })
      expect(plugin.transcript.classify(input(parent, null, AgentProvider.GROK_BUILD))).toEqual({ kind: 'result_divider' })
      expect(drawTurnEnd(plugin.transcript.extractDivider, parent, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
    })

    it('states a reason that is not the ordinary end', () => {
      expect(drawTurnEnd(plugin.transcript.extractDivider, turnCompleted({ stop_reason: 'max_tokens' }), MessageCompletion.COMPLETE)?.label).toContain('max_tokens')
      expect(drawTurnEnd(plugin.transcript.extractDivider, turnCompleted({ stop_reason: 'cancelled' }), MessageCompletion.INTERRUPTED)).toEqual({ label: 'Turn interrupted' })
      expect(drawTurnEnd(plugin.transcript.extractDivider, turnCompleted({ stop_reason: 'error' }), MessageCompletion.ERROR)).toEqual({ label: 'Turn failed', isError: true })
    })

    it('still reads the prompt response of a turn LeapMux started', () => {
      const parent = { stopReason: 'end_turn' }
      expect(plugin.transcript.classify(input(parent, null, AgentProvider.GROK_BUILD))).toEqual({ kind: 'result_divider' })
      expect(drawTurnEnd(plugin.transcript.extractDivider, parent, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
    })
  })
})

// Grok merges a to-do update into the list that it holds, and only the answer states
// that whole list. The request row draws the items that the call asked for, and the
// result row the list that Grok holds after it.
describe('grok call rows', () => {
  describeACPCallRows(AgentProvider.GROK_BUILD, [
    {
      name: 'a to-do update that merges into the held list',
      request: {
        sessionUpdate: 'tool_call',
        toolCallId: 'grok-todo',
        title: 'todo_write',
        status: 'pending',
        rawInput: {
          merge: true,
          todos: [
            { id: '2', content: 'Write hello file', status: 'in_progress' },
          ],
        },
        _meta: {
          'x.ai/tool': { version: 1, name: 'todo_write' },
        },
      },
      result: {
        sessionUpdate: 'tool_call_update',
        toolCallId: 'grok-todo',
        status: 'completed',
        rawOutput: {
          type: 'Todo',
          TodosUpdated: {
            todos: [
              { content: 'Write probe file', status: 'completed' },
              { content: 'Write hello file', status: 'in_progress' },
            ],
          },
        },
      },
      requestCall: {
        kind: 'todo',
        status: 'pending',
        request: {
          items: [
            { content: 'Write hello file' },
          ],
        },
      },
      resultCall: {
        kind: 'todo',
        status: 'completed',
        request: {
          items: [
            { content: 'Write hello file' },
          ],
        },
        result: {
          items: [
            { content: 'Write probe file' },
            { content: 'Write hello file' },
          ],
        },
      },
    },
  ])
})
