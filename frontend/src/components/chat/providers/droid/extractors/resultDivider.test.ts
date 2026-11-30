import { describe, expect, it } from 'vitest'
import { AgentProvider, MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { extractChatRow, extractedRow } from '../../../rowExtraction'
import { resolveMessageForRendering } from '../../registry'
import { droidResultDivider } from './resultDivider'
// Side-effect import: the pipeline case resolves the frame through the registered plugin.
import '../plugin'

function turnCompleted(reason: string | undefined): Record<string, unknown> {
  return {
    type: 'agent_turn_completed',
    ...(reason === undefined
      ? {}
      : { reason }),
    turnId: 'turn-1',
  }
}

describe('droidResultDivider', () => {
  it.each([
    'permission_rejected',
    'structured_output_missing',
    'structured_output_invalid',
    'structured_output_schema_invalid',
    'model_usage_exhausted',
    'model_authentication_failed',
    'model_request_rejected',
    'model_provider_unreachable',
    'model_provider_unavailable',
    'model_rate_limited',
    'prompt_rejected',
    'completion_persistence_failed',
    'no_approver_available',
  ])('reports native reason %s as a failure', (reason) => {
    expect(drawTurnEnd(droidResultDivider, turnCompleted(reason), MessageCompletion.ERROR)).toEqual({ label: 'Turn failed', isError: true })
  })

  it('reports an early process exit as an interruption without the danger colour', () => {
    expect(drawTurnEnd(droidResultDivider, turnCompleted('process_exit'), MessageCompletion.INTERRUPTED)).toEqual({ label: 'Turn interrupted' })
  })

  it('keeps a native handoff successful', () => {
    expect(drawTurnEnd(droidResultDivider, turnCompleted('spec_handoff'), MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
  })

  it('reports an unknown native outcome or a recorded failure as failed', () => {
    expect(drawTurnEnd(droidResultDivider, turnCompleted('unknown-outcome'), MessageCompletion.ERROR)).toEqual({ label: 'Turn failed', isError: true })
    expect(drawTurnEnd(droidResultDivider, turnCompleted('completed'), MessageCompletion.ERROR)).toEqual({ label: 'Turn failed', isError: true })
  })

  it('says a completed turn ended', () => {
    expect(drawTurnEnd(droidResultDivider, turnCompleted('completed'), MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
  })

  it('says a turn ended when the frame states no reason', () => {
    expect(drawTurnEnd(droidResultDivider, turnCompleted(undefined), MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
  })

  it('states a turn that Droid cancelled as an interruption without the danger colour', () => {
    expect(drawTurnEnd(droidResultDivider, turnCompleted('cancelled'), MessageCompletion.INTERRUPTED)).toEqual({ label: 'Turn interrupted' })
  })

  it('states a stop that LeapMux recorded as an interruption, whatever the frame says', () => {
    expect(drawTurnEnd(droidResultDivider, turnCompleted('completed'), MessageCompletion.INTERRUPTED)).toEqual({ label: 'Turn interrupted' })
  })

  it('states a turn that Droid ended with an error as a failure', () => {
    expect(drawTurnEnd(droidResultDivider, turnCompleted('error'), MessageCompletion.ERROR)).toEqual({ label: 'Turn failed', isError: true })
  })

  it('returns null for a row that is no turn end', () => {
    expect(droidResultDivider({ type: 'settings_updated', reason: 'cancelled' }, 'ended')).toBeNull()
    expect(droidResultDivider('agent_turn_completed', 'ended')).toBeNull()
    expect(droidResultDivider(null, 'ended')).toBeNull()
  })

  it('draws a turn that Droid cancelled as an interruption without the danger colour', () => {
    const frame = turnCompleted('cancelled')
    const resolved = resolveMessageForRendering({
      wrapper: null,
      topLevel: frame,
      parentObject: frame,
      rawText: '',
      supplementalContent: undefined,
      messageMetadata: undefined,
    }, AgentProvider.DROID)
    const row = extractedRow(extractChatRow(
      AgentProvider.DROID,
      resolved,
      { kind: 'result_divider' },
      { completion: MessageCompletion.INTERRUPTED },
    ))
    expect(row?.kind).toBe('divider')
    if (row?.kind !== 'divider')
      return
    expect(row.divider.label).toBe('Turn interrupted')
    expect(row.divider.isError).toBeUndefined()
  })
})
