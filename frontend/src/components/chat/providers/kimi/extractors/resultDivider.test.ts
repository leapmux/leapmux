import { describe, expect, it } from 'vitest'
import { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { kimiConversationTurnRecord, kimiTranscriptTurnFrame } from '~/test-support/kimiFixtures'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { kimiResultDivider } from './resultDivider'

function end(fields: Record<string, unknown>, completion?: MessageCompletion) {
  return drawTurnEnd(kimiResultDivider, kimiConversationTurnRecord(fields), completion)
}

describe('kimiResultDivider', () => {
  it.each([
    [
      'completed',
      MessageCompletion.COMPLETE,
      undefined,
      'Turn ended',
    ],
    [
      'completed',
      MessageCompletion.COMPLETE,
      2100,
      'Turn ended (2.1s)',
    ],
    [
      'interrupted',
      MessageCompletion.INTERRUPTED,
      undefined,
      'Turn interrupted',
    ],
    [
      'interrupted',
      MessageCompletion.INTERRUPTED,
      2100,
      'Turn interrupted (2.1s)',
    ],
  ])('words a native %s turn with duration %s', (outcome, completion, durationMs, label) => {
    expect(end({ status: 'ended', outcome, duration_ms: durationMs }, completion)).toStrictEqual({ label })
  })

  it('reads the native failure message without requiring a duration', () => {
    expect(end({
      status: 'ended',
      outcome: 'failed',
      error: { code: 'native_failure', message: 'The model refused the request.' },
    }, MessageCompletion.ERROR)).toStrictEqual({ label: 'Turn failed — The model refused the request.', isError: true })
    expect(end({
      status: 'ended',
      outcome: 'failed',
      duration_ms: 2100,
      error: { code: 'native_failure', message: 'Blocked by a hook or a policy.' },
    }, MessageCompletion.ERROR)).toStrictEqual({ label: 'Turn failed (2.1s) — Blocked by a hook or a policy.', isError: true })
  })

  it.each([undefined, '', '  '])('reads a failed native turn without a nonempty error %s', (reason) => {
    const error = reason === undefined
      ? undefined
      : { code: 'native_failure', message: reason }
    expect(end({ status: 'ended', outcome: 'failed', error }, MessageCompletion.ERROR)).toStrictEqual({ label: 'Turn failed', isError: true })
  })

  it.each([
    'running',
    'queued',
    'paused',
    undefined,
  ])('reads no divider for a non-final or unknown status %s', (status) => {
    expect(end({ status }, MessageCompletion.COMPLETE)).toBeNull()
  })

  it('ignores obsolete transcript completion frames', () => {
    expect(kimiResultDivider(kimiTranscriptTurnFrame({ state: 'completed' }), 'ended')).toBeNull()
  })

  it('reads no divider from another row', () => {
    expect(kimiResultDivider({ content: 'hello' }, 'ended')).toBeNull()
    expect(kimiResultDivider(null, 'ended')).toBeNull()
  })
})
