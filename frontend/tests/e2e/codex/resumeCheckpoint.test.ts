import { describe, expect, it } from 'vitest'
import { PDF_PARAGRAPH } from '../helpers/pdfPathProof'
import { hasCodexPDFCheckpoint } from './resumeCheckpoint'

const pdfInput = {
  marker: 'PDF-CHECKPOINT',
  root: String.raw`C:\work & research\.leapmux\uploads\pdfs`,
  names: ['copy.pdf'],
  ordinal: 1,
}
const checkpoint = {
  sessionId: '019b90ee-0000-7000-8000-000000000001',
  pdfInput,
  pdfPath: String.raw`${pdfInput.root}\abcd1234efgh5\001.pdf`,
  answer: 'The PDF read completed.',
}
const meta = {
  type: 'session_meta',
  payload: { id: checkpoint.sessionId },
}
const savedMapping = JSON.stringify({ name: pdfInput.names[0], path: checkpoint.pdfPath })
const originalTurn = 'original-turn'

function start(turnId: string) {
  return {
    type: 'event_msg',
    payload: { type: 'task_started', turn_id: turnId },
  }
}

function input(text: string, role = 'user') {
  return {
    type: 'response_item',
    payload: {
      type: 'message',
      role,
      content: [
        { type: 'input_text', text },
      ],
    },
  }
}

function complete(turnId: string, result: { answer?: string, error?: { message: string } } = {}) {
  return {
    type: 'event_msg',
    payload: {
      type: 'task_complete',
      turn_id: turnId,
      last_agent_message: result.answer ?? checkpoint.answer,
      error: result.error,
    },
  }
}

function rollout(...records: unknown[]): string {
  return records.map(record => JSON.stringify(record)).join('\n')
}

const prompt = (mapping: string) => `${pdfInput.marker}\n\n${PDF_PARAGRAPH}\n${mapping}`

describe('hasCodexPDFCheckpoint', () => {
  it.each([
    savedMapping,
    savedMapping.replaceAll('&', String.raw`\u0026`),
  ])('decodes the exact path from the completed user turn: %s', (mapping) => {
    expect(hasCodexPDFCheckpoint(rollout(meta, start(originalTurn), input(prompt(mapping)), complete(originalTurn)), checkpoint)).toBe(true)
  })

  it('requires the native session and the exact mapped path', () => {
    const records = rollout(meta, start(originalTurn), input(prompt(savedMapping)), complete(originalTurn))
    expect(hasCodexPDFCheckpoint(records, { ...checkpoint, sessionId: 'other-session' })).toBe(false)
    expect(hasCodexPDFCheckpoint(records, {
      ...checkpoint,
      pdfPath: checkpoint.pdfPath.replace('001.pdf', '002.pdf'),
    })).toBe(false)
    expect(hasCodexPDFCheckpoint(records, {
      ...checkpoint,
      pdfInput: { ...pdfInput, marker: 'other-prompt' },
    })).toBe(false)
  })

  it('requires the exact path in a user mapping', () => {
    expect(hasCodexPDFCheckpoint(rollout(meta, start(originalTurn), input(prompt(savedMapping), 'assistant'), complete(originalTurn)), checkpoint))
      .toBe(false)
    expect(hasCodexPDFCheckpoint(rollout(meta, start(originalTurn), input(prompt(JSON.stringify(checkpoint.pdfPath))), complete(originalTurn)), checkpoint))
      .toBe(false)
  })

  it('requires the matching successful completion after the prompt', () => {
    const originalInput = input(prompt(savedMapping))
    const differentAnswer = complete(originalTurn, { answer: 'Earlier answer.' })
    const failed = complete(originalTurn, {
      error: { message: 'Failed.' },
    })
    expect(hasCodexPDFCheckpoint('', checkpoint)).toBe(false)
    expect(hasCodexPDFCheckpoint(rollout(meta, start(originalTurn), originalInput), checkpoint)).toBe(false)
    expect(hasCodexPDFCheckpoint(rollout(meta, start(originalTurn), complete(originalTurn), originalInput), checkpoint)).toBe(false)
    expect(hasCodexPDFCheckpoint(rollout(meta, start(originalTurn), originalInput, differentAnswer), checkpoint)).toBe(false)
    expect(hasCodexPDFCheckpoint(rollout(meta, start(originalTurn), originalInput, failed), checkpoint)).toBe(false)
  })

  it('rejects an answer from another turn after the PDF turn fails', () => {
    const records = rollout(
      meta,
      start(originalTurn),
      input(prompt(savedMapping)),
      complete(originalTurn, {
        error: { message: 'Failed.' },
      }),
      start('different-turn'),
      input('An unrelated prompt.'),
      complete('different-turn'),
    )
    expect(hasCodexPDFCheckpoint(records, checkpoint)).toBe(false)
  })

  it('rejects an unrelated completion even without a recorded completion for the PDF turn', () => {
    const records = rollout(meta, start(originalTurn), input(prompt(savedMapping)), complete('another-turn'))
    expect(hasCodexPDFCheckpoint(records, checkpoint)).toBe(false)
  })

  it('clears the matching prompt when its turn aborts', () => {
    const aborted = {
      type: 'event_msg',
      payload: { type: 'turn_aborted', turn_id: originalTurn },
    }
    const records = rollout(meta, start(originalTurn), input(prompt(savedMapping)), aborted, complete(originalTurn))
    expect(hasCodexPDFCheckpoint(records, checkpoint)).toBe(false)
  })

  it('refuses a truncated completion record', () => {
    const records = rollout(meta, start(originalTurn), input(prompt(savedMapping)), complete(originalTurn))
    expect(() => hasCodexPDFCheckpoint(records.slice(0, -1), checkpoint)).toThrow(SyntaxError)
  })
})
