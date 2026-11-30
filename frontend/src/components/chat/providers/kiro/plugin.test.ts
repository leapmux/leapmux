import type { ControlPrompt } from '../../model/controlPrompt'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it, vi } from 'vitest'
import { ControlDecisionSchema, ElicitationAction } from '~/generated/proto/leapmux/v1/agent_control_pb'
import { AgentProvider, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { extractChatRow, extractedRow } from '../../rowExtraction'
import { describeACPCallRows, describeACPProviderBasics } from '../acp/testUtils'
import { providerFor } from '../registry'
import { input } from '../testUtils'

import './plugin'

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    updateAgentSettings: vi.fn(),
  },
}))

/** Kiro's end of a turn it started by itself, as the worker stores it. */
function turnEnd(stopReason: string) {
  return {
    sessionUpdate: 'session_info_update',
    _meta: {
      kiro: {
        turnEnd: { stopReason },
        kind: 'turn_end',
        stopReason,
        messageId: 'm',
      },
    },
  }
}

describe('kiro provider', () => {
  const plugin = providerFor(AgentProvider.KIRO)!

  // The same policy as the worker's ValidateAttachment.
  describeACPProviderBasics(AgentProvider.KIRO, {
    text: true,
    image: true,
    pdf: true,
    audio: false,
    binary: [
      'application/msword',
      'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
      'application/vnd.ms-excel',
      'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
    ],
  })

  it('carries plan mode on the permission-mode axis', () => {
    expect(plugin.configuration?.planMode).toMatchObject({ groupKey: 'permissionMode', planValue: 'plan', defaultValue: 'vibe' })
    expect(plugin.configuration?.triggerModeGroupKey).toBe('permissionMode')
  })

  // Kiro's default mode is `vibe`, so an agent that reports no mode yet is not in plan mode.
  it('reads the current mode from the permission-mode option, and the default mode when it is absent', () => {
    const planMode = plugin.configuration?.planMode
    expect(planMode?.currentMode({
      optionValues: { permissionMode: 'plan' },
    })).toBe('plan')
    expect(planMode?.currentMode({ optionValues: {} })).toBe('vibe')
    expect(planMode?.currentMode({})).toBe('vibe')
  })

  it('states its own effort axis for the effort chip', () => {
    expect(plugin.configuration?.effortGroupKey).toBe('effortLevel')
  })

  // Kiro never reports its policy preset, so LeapMux holds it as an option of its
  // own. Kiro has no preset between its own rules and every call, so only Bypass maps.
  it('maps bypass to the allow-all policy preset, and offers no smart preset', () => {
    expect(plugin.controls?.permissionPresets).toEqual({
      bypass: {
        sets: { policyPreset: 'allow-all' },
      },
    })
  })

  // The row reads the form from the prompt that the Worker recorded, and the shared
  // form display answers before Kiro's own display, which reads no form.
  it('shows a saved MCP form answer through the shared form display', () => {
    const request = {
      jsonrpc: '2.0',
      id: 1,
      method: '_kiro/mcp/elicitation',
      params: {
        elicitation: {
          mode: 'form',
          message: 'Choose',
          requestedSchema: {
            type: 'object',
            properties: {
              size: { type: 'string', title: 'Size' },
            },
          },
        },
      },
    }
    const prompt: ControlPrompt = {
      kind: 'elicitation',
      elicitation: {
        mode: 'form',
        message: 'Choose',
        schema: request.params.elicitation.requestedSchema,
      },
    }
    const response = {
      requestId: 'jsonrpc:1',
      claimToken: 'c',
      request,
      response: {
        jsonrpc: '2.0',
        id: 1,
        result: {
          action: 'accept',
          content: { size: 'Large' },
        },
      },
      prompt,
      decision: create(ControlDecisionSchema, {
        kind: {
          case: 'elicitation',
          value: { action: ElicitationAction.ACCEPT, contentJson: '{"size":"Large"}' },
        },
      }),
    }
    expect(extractedRow(extractChatRow(AgentProvider.KIRO, input({}, null, AgentProvider.KIRO), { kind: 'control_response', response }))).toEqual({
      kind: 'control-response',
      display: { kind: 'label', text: 'Approved\nSize: Large' },
    })
  })

  describe('the end of a turn Kiro started', () => {
    it('draws a divider from the stop reason of turn_end', () => {
      const parent = turnEnd('end_turn')
      expect(plugin.transcript.classify(input(parent, null, AgentProvider.KIRO))).toEqual({ kind: 'result_divider' })
      expect(drawTurnEnd(plugin.transcript.extractDivider, parent, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
    })

    it('states a reason that is not the ordinary end', () => {
      expect(drawTurnEnd(plugin.transcript.extractDivider, turnEnd('max_tokens'), MessageCompletion.COMPLETE)?.label).toContain('max_tokens')
      expect(drawTurnEnd(plugin.transcript.extractDivider, turnEnd('cancelled'), MessageCompletion.INTERRUPTED)).toEqual({ label: 'Turn interrupted' })
      expect(drawTurnEnd(plugin.transcript.extractDivider, turnEnd('error'), MessageCompletion.ERROR)).toEqual({ label: 'Turn failed', isError: true })
    })

    it('still reads the prompt response of a turn LeapMux started', () => {
      const parent = { stopReason: 'end_turn' }
      expect(plugin.transcript.classify(input(parent, null, AgentProvider.KIRO))).toEqual({ kind: 'result_divider' })
      expect(drawTurnEnd(plugin.transcript.extractDivider, parent, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
      expect(drawTurnEnd(plugin.transcript.extractDivider, { stopReason: 'error' }, MessageCompletion.ERROR)).toEqual({ label: 'Turn failed', isError: true })
    })

    it('hides every other session_info_update', () => {
      const parent = {
        sessionUpdate: 'session_info_update',
        _meta: {
          kiro: { kind: 'turn_start' },
        },
      }
      expect(plugin.transcript.classify(input(parent, null, AgentProvider.KIRO))).toEqual({ kind: 'hidden' })
    })
  })
})

// A Kiro task list asks for the tasks that it adds, and only the answer states the
// whole list that Kiro holds. The request row draws the asked tasks, and the result
// row the held list.
describe('kiro call rows', () => {
  describeACPCallRows(AgentProvider.KIRO, [
    {
      name: 'a task list that answers with the held list',
      request: {
        sessionUpdate: 'tool_call',
        toolCallId: 'kiro-tasks',
        kind: 'other',
        title: 'Task List',
        status: 'pending',
        rawInput: {
          tasks: [
            { task_description: 'Add tests' },
          ],
        },
      },
      result: {
        sessionUpdate: 'tool_call_update',
        toolCallId: 'kiro-tasks',
        status: 'completed',
        rawOutput: {
          tasks: [
            { id: '1', task_description: 'Write code', completed: true },
            { id: '2', task_description: 'Add tests', completed: false },
          ],
        },
      },
      requestCall: {
        kind: 'todo',
        status: 'pending',
        request: {
          items: [
            { content: 'Add tests' },
          ],
        },
      },
      resultCall: {
        kind: 'todo',
        status: 'completed',
        result: {
          items: [
            { content: 'Write code' },
            { content: 'Add tests' },
          ],
        },
      },
    },
  ])
})
