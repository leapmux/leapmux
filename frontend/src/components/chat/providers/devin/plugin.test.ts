import { describe, expect, it } from 'vitest'
import { AgentProvider, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { describeACPProviderBasics } from '../acp/testUtils'
import { providerFor } from '../registry'
import { input } from '../testUtils'
import './plugin'

/** The line that ends each turn of Devin. */
function agentStopped(cause: unknown) {
  return {
    jsonrpc: '2.0',
    method: '_cognition.ai/agent_stopped',
    params: {
      sessionId: 'suave-muskox',
      cause,
      stats: { toolCalls: 2 },
    },
  }
}

describe('devin provider', () => {
  const plugin = providerFor(AgentProvider.DEVIN)!

  describeACPProviderBasics(AgentProvider.DEVIN, {
    text: true,
    image: true,
    pdf: true,
    audio: false,
    binary: false,
  })

  it('carries plan mode on the permission-mode axis, with the Code mode as its default', () => {
    expect(plugin.configuration?.planMode).toMatchObject({ groupKey: 'permissionMode', planValue: 'plan', defaultValue: 'accept-edits' })
    expect(plugin.configuration?.triggerModeGroupKey).toBe('permissionMode')
    expect(plugin.configuration?.planMode?.currentMode({ optionValues: {} })).toBe('accept-edits')
  })

  it('states its own reasoning axis for the effort chip', () => {
    expect(plugin.configuration?.effortGroupKey).toBe('thought_level')
  })

  describe('the end of a turn that Devin started', () => {
    it.each([
      [
        'complete',
        MessageCompletion.COMPLETE,
        { label: 'Turn ended' },
      ],
      [
        'cancelled',
        MessageCompletion.INTERRUPTED,
        { label: 'Turn interrupted' },
      ],
      [
        'error',
        MessageCompletion.ERROR,
        { label: 'Turn failed', isError: true },
      ],
    ])('draws the divider of the cause %s', (cause, completion, expected) => {
      const parent = agentStopped(cause)
      expect(plugin.transcript.classify(input(parent, null, AgentProvider.DEVIN))).toEqual({ kind: 'result_divider' })
      expect(drawTurnEnd(plugin.transcript.extractDivider, parent, completion)).toEqual(expected)
    })

    it('shows a cause that is no ordinary end', () => {
      expect(drawTurnEnd(plugin.transcript.extractDivider, agentStopped('output_truncated'), MessageCompletion.COMPLETE)?.label).toContain('output_truncated')
    })

    it('still ends the turn for a line without a readable cause', () => {
      expect(drawTurnEnd(plugin.transcript.extractDivider, agentStopped(7), MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
    })

    it('reads the prompt response of a turn that LeapMux started', () => {
      const parent = { stopReason: 'end_turn' }
      expect(plugin.transcript.classify(input(parent, null, AgentProvider.DEVIN))).toEqual({ kind: 'result_divider' })
      expect(drawTurnEnd(plugin.transcript.extractDivider, parent, MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
    })
  })
})
