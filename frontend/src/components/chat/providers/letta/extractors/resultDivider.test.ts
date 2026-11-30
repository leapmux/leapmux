import { describe, expect, it } from 'vitest'
import { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { lettaResultDivider } from './resultDivider'

/** One native `turn_finished` frame, as the App Server sends it. */
function turnFinished(stopReason = 'end_turn'): Record<string, unknown> {
  return {
    type: 'turn_finished',
    turn_id: 'batch-direct-native-turn',
    stop_reason: stopReason,
    run_id: 'local-run-2',
    runtime: { agent_id: 'agent-local-1', conversation_id: 'local-conv-1' },
  }
}

describe('lettaResultDivider', () => {
  // The Worker records how the native `stop_reason` ended the turn, so the divider
  // reads that record and never the stop words of one Letta Code release.
  it('reads a turn that the Worker recorded as interrupted as an interrupted turn', () => {
    expect(drawTurnEnd(lettaResultDivider, turnFinished('cancelled'), MessageCompletion.INTERRUPTED)).toEqual({ label: 'Turn interrupted' })
  })

  it('reads a turn that the Worker recorded as failed as a failed turn', () => {
    expect(drawTurnEnd(lettaResultDivider, turnFinished('error'), MessageCompletion.ERROR)).toEqual({ label: 'Turn failed', isError: true })
  })

  it('states the native error on the failed divider with separate detail', () => {
    const error = JSON.stringify({
      error: {
        error: { message: 'First line.\nSecond line.' },
      },
    })
    expect(drawTurnEnd(lettaResultDivider, {
      ...turnFinished('error'),
      error,
    }, MessageCompletion.ERROR))
      .toEqual({ label: 'Turn failed — First line.', detail: 'Second line.', isError: true })
    expect(drawTurnEnd(lettaResultDivider, {
      ...turnFinished('error'),
      error: '  ',
    }, MessageCompletion.ERROR))
      .toEqual({ label: 'Turn failed', isError: true })
  })

  it.each([
    ['a complete turn', MessageCompletion.COMPLETE],
    ['a turn with no record', undefined],
    ['a turn with an unspecified record', MessageCompletion.UNSPECIFIED],
  ])('reads %s as an ended turn', (_name, completion) => {
    expect(drawTurnEnd(lettaResultDivider, turnFinished(), completion)).toEqual({ label: 'Turn ended' })
  })

  it('does not claim an old kind discriminator that the worker never stores', () => {
    const { type: _type, ...frame } = turnFinished()
    expect(lettaResultDivider({ ...frame, kind: 'turn_finished' }, 'interrupted')).toBeNull()
  })

  it.each([
    [
      'a stream delta',
      {
        type: 'stream_delta',
        delta: { message_type: 'status', message: 'Interrupted', level: 'warning' },
      },
    ],
    [
      'a loop status',
      {
        type: 'update_loop_status',
        loop_status: { status: 'WAITING_ON_INPUT' },
      },
    ],
    [
      'an array',
      [
        turnFinished(),
      ],
    ],
    ['a string', 'turn_finished'],
    ['null', null],
  ])('returns null for %s', (_name, frame) => {
    expect(lettaResultDivider(frame, 'interrupted')).toBeNull()
  })
})
