import { describe, expect, it } from 'vitest'
import { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { drawTurnEnd } from '~/test-support/turnEndDivider'
import { clineEndsRun, clineResultDivider } from './resultDivider'

function end(name: string, payload: Record<string, unknown>, extra: Record<string, unknown> = {}) {
  return {
    version: 'v1',
    event: name,
    sessionId: 's1',
    payload,
    ...extra,
  }
}

describe('clineResultDivider', () => {
  it('reads a run that completed, with the duration the worker measured', () => {
    expect(drawTurnEnd(clineResultDivider, end('run.completed', { reason: 'completed' }, { duration_ms: 2000 }), MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended (2.0s)' })
    expect(drawTurnEnd(clineResultDivider, end('run.completed', { reason: 'completed' }), MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended' })
  })

  it('states a limit that ended the run', () => {
    expect(drawTurnEnd(clineResultDivider, end('run.completed', { reason: 'max_iterations' }), MessageCompletion.COMPLETE)).toEqual({ label: 'Turn ended (iteration limit)' })
  })

  it('reads a run that failed, with Cline\'s error', () => {
    expect(drawTurnEnd(clineResultDivider, end('run.failed', { reason: 'error', error: 'mock failure' }), MessageCompletion.ERROR))
      .toEqual({ label: 'Turn failed — mock failure', isError: true })
    expect(drawTurnEnd(clineResultDivider, end('run.failed', {
      reason: 'mistake_limit',
      result: { text: 'Too many mistakes.' },
    }), MessageCompletion.ERROR))
      .toEqual({ label: 'Turn failed (mistake limit) — Too many mistakes.', isError: true })
    expect(drawTurnEnd(clineResultDivider, end('run.completed', { reason: 'completed' }), MessageCompletion.ERROR)).toEqual({ label: 'Turn failed', isError: true })
  })

  it('reads a run that was aborted, or that the reader stopped, as interrupted', () => {
    expect(drawTurnEnd(clineResultDivider, end('run.aborted', { reason: 'aborted' }), MessageCompletion.INTERRUPTED)).toEqual({ label: 'Turn interrupted' })
    expect(drawTurnEnd(clineResultDivider, end('run.aborted', { reason: 'error' }), MessageCompletion.INTERRUPTED)).toEqual({ label: 'Turn interrupted' })
    expect(drawTurnEnd(clineResultDivider, end('run.failed', { reason: 'error', error: 'aborted' }), MessageCompletion.INTERRUPTED)).toEqual({ label: 'Turn interrupted' })
  })

  it('reads an interrupted completion with its duration', () => {
    expect(drawTurnEnd(clineResultDivider, end('run.completed', { reason: 'aborted' }, { duration_ms: 1500 }), MessageCompletion.INTERRUPTED)).toEqual({ label: 'Turn interrupted (1.5s)' })
    expect(drawTurnEnd(clineResultDivider, end('run.aborted', {}), MessageCompletion.INTERRUPTED)).toEqual({ label: 'Turn interrupted' })
  })

  it('reads a failed run that states no words as a plain failure', () => {
    expect(drawTurnEnd(clineResultDivider, end('run.failed', { reason: 'error' }), MessageCompletion.ERROR)).toEqual({ label: 'Turn failed', isError: true })
    expect(drawTurnEnd(clineResultDivider, end('run.failed', {}), MessageCompletion.ERROR)).toEqual({ label: 'Turn failed', isError: true })
  })

  it('answers null for another row', () => {
    expect(clineResultDivider(end('assistant.finished', { text: 'x' }), 'ended')).toBeNull()
    expect(clineResultDivider(null, 'ended')).toBeNull()
    expect(clineResultDivider('run.completed', 'ended')).toBeNull()
  })
})

describe('clineEndsRun', () => {
  it('holds the three end events of a run alone', () => {
    expect(['run.completed', 'run.failed', 'run.aborted'].every(clineEndsRun)).toBe(true)
    expect(clineEndsRun('run.started')).toBe(false)
  })
})
