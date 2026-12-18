import { describe, expect, it } from 'vitest'
import { hermesRow, hermesStoredCalls, hermesStoredResult, hermesToolComplete, hermesToolStart } from '../testRows.fixtures'
import { hermesOutputFilePaths } from './outputFilePaths'
import { hermesToolCall } from './toolCall'
import '../plugin'

const path = '/home/u/.hermes/cache/terminal/out-1.txt'
const args = { command: 'seq 1 30000' }

function paths(row: Record<string, unknown>, request?: Record<string, unknown>): readonly string[] {
  const input = hermesRow(row, request)
  const call = hermesToolCall(input)
  expect(call).not.toBeNull()
  return hermesOutputFilePaths(input, call!)
}

describe('hermesOutputFilePaths', () => {
  it('gives the file with the whole output of a command', () => {
    const answer = { output: '1\n2', exit_code: 0, full_output_path: path }
    expect(paths(hermesToolComplete('terminal', args, answer))).toEqual([path])
    expect(paths(hermesStoredResult('a', 'terminal', answer), hermesStoredCalls([
      { id: 'a', name: 'terminal', args },
    ], 0))).toEqual([path])
  })

  it('gives nothing for a whole output, another tool, a request or a path that is no file', () => {
    expect(paths(hermesToolComplete('terminal', args, { output: '1', exit_code: 0 }))).toEqual([])
    expect(paths(hermesToolComplete('execute_code', { code: 'x' }, { output: '1', exit_code: 0, full_output_path: path }))).toEqual([])
    expect(paths(hermesToolStart('terminal', args))).toEqual([])
    for (const full_output_path of [
      'https://example.com/x',
      'relative.txt',
      7,
      '',
    ])
      expect(paths(hermesToolComplete('terminal', args, { output: '1', exit_code: 0, full_output_path }))).toEqual([])
  })
})
