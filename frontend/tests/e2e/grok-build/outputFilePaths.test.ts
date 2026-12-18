import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { afterEach, describe, expect, it } from 'vitest'
import { EXACTLY_ONE_RECORD, nativeOutputSnapshot, READER_CALL_ID, READER_PREVIEW } from '../helpers/nativeOutputReaderCases'
import { grokModelOutputPath, readGrokTruncatedOutput } from './outputFilePaths'

/** The final native result of a long foreground command, as Grok Build 2.0.15 sends it. */
function truncatedFrame(rawOutput: Record<string, unknown> = {}) {
  return {
    sessionUpdate: 'tool_call_update',
    toolCallId: READER_CALL_ID,
    status: 'completed',
    rawOutput: {
      type: 'Bash',
      truncated: true,
      output_file: '',
      // Grok sends the preview as an array of UTF-8 bytes.
      output: [
        ...new TextEncoder().encode(READER_PREVIEW),
      ],
      ...rawOutput,
    },
  }
}

describe('readGrokTruncatedOutput', () => {
  it('reads the tail that the result keeps', () => {
    const frame = truncatedFrame()
    const output = readGrokTruncatedOutput(nativeOutputSnapshot([
      { frame },
    ]), READER_CALL_ID)
    expect(output.previewText).toBe(READER_PREVIEW)
    expect(output.record.frame).toEqual(frame)
  })

  it.each([
    [
      'a result that names an output file',
      { output_file: '/native/output.log' },
      'names an output file',
    ],
    [
      'a result that is not truncated',
      { truncated: false },
      'no truncated shell result',
    ],
    [
      'a result of another type',
      { type: 'BackgroundTaskStarted' },
      'no truncated shell result',
    ],
    [
      'invalid preview bytes',
      {
        output: [256],
      },
      'invalid preview bytes',
    ],
  ])('refuses %s', (_name, rawOutput, error) => {
    expect(() => readGrokTruncatedOutput(nativeOutputSnapshot([
      {
        frame: truncatedFrame(rawOutput),
      },
    ]), READER_CALL_ID)).toThrow(error)
  })

  it('refuses a call without a result and a call with two', () => {
    expect(() => readGrokTruncatedOutput(nativeOutputSnapshot([]), READER_CALL_ID)).toThrow(EXACTLY_ONE_RECORD)
    const frame = truncatedFrame()
    expect(() => readGrokTruncatedOutput(nativeOutputSnapshot([
      { frame },
      { frame },
    ]), READER_CALL_ID)).toThrow(EXACTLY_ONE_RECORD)
  })
})

describe('grokModelOutputPath', () => {
  const directories: string[] = []
  const scratchRoot = resolve(dirname(fileURLToPath(import.meta.url)), '../../../../.tmp')
  afterEach(() => {
    for (const directory of directories.splice(0))
      rmSync(directory, { recursive: true, force: true })
  })

  /** A private Grok home that holds one tool output file, and that file's path. */
  function grokHome(): { home: string, log: string } {
    mkdirSync(scratchRoot, { recursive: true })
    const home = mkdtempSync(join(scratchRoot, 'grok-home-'))
    directories.push(home)
    const log = join(home, 'agent-host', 'projects', 'repo', 'agent-tools', 'c6566ecc-860a-4653-a230-c246b01390e6.txt')
    mkdirSync(dirname(log), { recursive: true })
    writeFileSync(log, 'output\n')
    return { home, log }
  }

  function request(text: string): MockModelRequestRecord {
    return {
      protocol: 'openai-chat-completions',
      path: '/v1/chat/completions',
      body: {
        messages: [
          {
            role: 'tool',
            tool_call_id: READER_CALL_ID,
            content: JSON.stringify(text),
          },
        ],
      },
    }
  }

  it('reads the tool output file that the model is told of', () => {
    const { home, log } = grokHome()
    const text = `exit: 0 [truncated: showing last 57.6 KB of 345.7 KB - full output at: ${log}]\nLINE\n`
    expect(grokModelOutputPath(request(text), READER_CALL_ID, home)).toBe(log)
  })

  it('refuses a result that names no output file', () => {
    const { home } = grokHome()
    expect(() => grokModelOutputPath(request('exit: 0\nLINE\n'), READER_CALL_ID, home)).toThrow('no full output file')
  })

  it.each([
    [
      'outside the tool output files',
      ['agent-host', 'other.txt'],
    ],
    [
      'in the terminal logs',
      [
        'agent-host',
        'projects',
        'repo',
        'terminals',
        '272703.txt',
      ],
    ],
    [
      'that is no text file',
      [
        'agent-host',
        'projects',
        'repo',
        'agent-tools',
        'c6566ecc.json',
      ],
    ],
  ])('refuses a file of the private Grok home %s', (_name, segments) => {
    const { home } = grokHome()
    const other = join(home, ...segments)
    mkdirSync(dirname(other), { recursive: true })
    writeFileSync(other, 'output\n')
    expect(() => grokModelOutputPath(request(`exit: 0 [truncated: x - full output at: ${other}]\n`), READER_CALL_ID, home)).toThrow('no tool output file')
  })
})
