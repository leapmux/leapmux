import { describe, expect, it } from 'vitest'
import { antigravityFinishReport } from './report'
import { antigravityToolCall, antigravityToolRow } from './toolCall'
import { antigravityStep } from './toolCommon'

describe('antigravityFinishReport', () => {
  it('reads a text result as Markdown and preprocesses Antigravity tags, links, and goal markers', () => {
    expect(antigravityFinishReport({ result: '**No defect** found.' })).toEqual({ text: '**No defect** found.', format: 'markdown' })
    expect(antigravityFinishReport({
      result: 'Checked [row.ts](cci:7://file:///repo/row.ts:0:0-0:0) and [Worker](conversation://51d620af-a7ad-4eeb-8103-a4f2760d3312).\n\n<!-- GOAL_COMPLETE -->',
    })).toEqual({
      text: 'Checked [row.ts](file:///repo/row.ts) and Worker (51d620af).',
      format: 'markdown',
    })
    expect(antigravityFinishReport({ result: '<!-- GOAL_COMPLETE -->' })).toBeUndefined()
  })

  it('reads a structured result as a JSON code block', () => {
    expect(antigravityFinishReport({
      result: {
        verdict: 'REFUTED',
        reasons: ['guarded'],
      },
    })).toEqual({
      text: '```json\n{\n    "verdict": "REFUTED",\n    "reasons": ["guarded"]\n}\n```',
      format: 'markdown',
    })
  })

  it.each([
    [0, '0'],
    [false, 'false'],
    [[], '[]'],
  ])('keeps the falsy structured result %j', (result, json) => {
    expect(antigravityFinishReport({ result })).toEqual({ text: `\`\`\`json\n${json}\n\`\`\``, format: 'markdown' })
  })

  it.each([
    ['no result', {}],
    [
      'a null result',
      { result: null },
    ],
    [
      'an empty result',
      { result: '' },
    ],
    [
      'a blank result',
      { result: ' \n ' },
    ],
  ])('states no report for %s', (_name, args) => {
    expect(antigravityFinishReport(args)).toBeUndefined()
  })

  it('does not fall back to raw generic output when a finish string report reduces to blank after preprocessing', () => {
    const step = antigravityStep({
      type: 'CORTEX_STEP_TYPE_GENERIC',
      status: 'CORTEX_STEP_STATUS_DONE',
      metadata: {
        toolCall: {
          name: 'finish',
          argumentsJson: JSON.stringify({ result: '<!-- GOAL_COMPLETE -->' }),
        },
      },
      generic: {
        result: { result: 'OK' },
      },
    })
    expect(step).not.toBeNull()
    const call = antigravityToolCall(antigravityToolRow(step!))
    expect(call.kind).toBe('report')
    expect(call.result).toBeUndefined()
  })
})
