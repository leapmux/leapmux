import { describe, expect, it } from 'vitest'
import { nativeOutputSnapshot } from '../helpers/nativeOutputReaderCases'
import { readHermesNativeOutput } from './outputFilePaths'

describe('readHermesNativeOutput', () => {
  const callId = 'call-1'
  const path = '/private/tmp/run/.hermes/cache/terminal-output/out-1797454068-87509-f490.log'
  const result = {
    output: 'head\n…\ntail',
    exit_code: 0,
    output_total_chars: 318_894,
    full_output_path: path,
  }

  function snapshot(answer: unknown, id = callId) {
    const frame = {
      type: 'tool.complete',
      payload: {
        tool_id: id,
        name: 'terminal',
        result: JSON.stringify(answer),
      },
    }
    return nativeOutputSnapshot([
      { frame, spanId: id, spanType: 'terminal' },
    ], { agentSessionId: 'session' })
  }

  it('reads the file and the preview of the native result', () => {
    const receipt = readHermesNativeOutput(snapshot(result), callId)
    expect(receipt.paths).toEqual([path])
    expect(receipt.previewText).toBe(result.output)
    expect(receipt.frame).toMatchObject({ type: 'tool.complete' })
  })

  it.each([
    {
      name: 'no file',
      answer: { output: 'all', exit_code: 0 },
    },
    {
      name: 'a file outside the output cache',
      answer: { ...result, full_output_path: '/etc/passwd' },
    },
    {
      name: 'no output',
      answer: { full_output_path: path },
    },
    { name: 'no object', answer: 'text' },
  ])('refuses a result with $name', ({ answer }) => {
    expect(() => readHermesNativeOutput(snapshot(answer), callId)).toThrow('states no file of its output')
  })

  it('refuses the result of another call', () => {
    expect(() => readHermesNativeOutput(snapshot(result, 'other'), callId)).toThrow('exactly one accepted record')
  })
})
