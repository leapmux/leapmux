import type { MockModelRequestRecord, MockModelScenarioStatus } from './mockModelScript'
import { Buffer } from 'node:buffer'
import { posix, win32 } from 'node:path'
import { describe, expect, it } from 'vitest'
import { readAmpPDFToolResult } from '../amp/toolResult'
import { readClinePDFToolResult } from '../cline/pdfToolResult'
import { readCodexPDFToolResult } from '../codex/execResult'
import { readDiracPDFToolResult } from '../dirac/pdfToolResult'
import { readJuniePDFToolResult } from '../junie/pdfToolResult'
import { readKimiPDFToolResult } from '../kimi-code/pdfToolResult'
import { readMusePDFToolResult } from '../muse-code/pdfToolResult'
import { resolveStepCaptures } from './mockModelScript'
import { expectPDFBytes, nextPDFRequest, pdfPathCapture, readPDFPath, readPlainPDFToolResult } from './pdfPathProof'

const root = '/repo [+] "docs" (x) & \\data/.leapmux/uploads/pdfs'
const token = 'abcd1234abcde'
const label = 'same "doc".pdf'
const path = posix.join(root, token, '001.pdf')
const map = (path: string) => JSON.stringify({ name: label, path })
const input = {
  root,
  marker: 'CURRENT',
  names: [label],
  ordinal: 1,
}
const header = 'CURRENT\n\nAttached PDF files. Read the files with your tools if needed.\n'

describe('pdfPathCapture', () => {
  it('captures only the directory token from the literal root and ordinal', () => {
    const capture = pdfPathCapture(root, 1)
    const step = {
      captures: { batch: capture.pattern },
      text: capture.path,
    }
    expect(resolveStepCaptures(step, { prompt: header + map(path) })).toEqual({
      step: { text: path },
    })
    for (const bad of [
      '../escape',
      '$(touch bad)',
      'abcde;1234567',
      'ABCD1234ABCDE',
      `${token}x`,
    ])
      expect(resolveStepCaptures(step, map(path.replace(token, bad)))).toEqual({ unmatchedCapture: 'batch' })
    expect(() => pdfPathCapture(root, 0)).toThrow()
    expect(() => pdfPathCapture(root, 101)).toThrow()
  })
  it('matches the final ordinal and the JSON escapes emitted by the Worker', () => {
    const file = posix.join(root, token, '100.pdf')
    const capture = pdfPathCapture(root, 100)
    const escaped = map(file).replaceAll('&', '\\u0026')
    expect(escaped).not.toContain('&')
    expect(resolveStepCaptures({
      captures: { batch: capture.pattern },
      text: capture.path,
    }, escaped)).toEqual({
      step: { text: file },
    })
    expect(new RegExp(capture.pattern).test(escaped.replace('100.pdf', '099.pdf'))).toBe(false)
    expect(() => pdfPathCapture('relative/uploads', 1)).toThrow()
    expect(() => pdfPathCapture(root, -1)).toThrow()
    expect(() => pdfPathCapture(root, 1.5)).toThrow()
  })

  it('handles JSON escapes on Windows', () => {
    const directory = 'C:\\workspace (a)\\pdfs'
    const file = win32.join(directory, token, '001.pdf')
    const capture = pdfPathCapture(directory, 1)
    expect(new RegExp(capture.pattern).exec(map(file))?.[1]).toBe(token)
    expect(readPDFPath(header + map(file), { ...input, root: directory })).toBe(file)
  })
})

describe('readPDFPath', () => {
  it('requires an unambiguous marker before delegating to a native copy reader', () => {
    const nativePath = (text: string) => text.split('@')[1] ?? ''
    const native = { ...input, nativePath }
    expect(readPDFPath('CURRENT @copy.pdf', native)).toBe('copy.pdf')
    for (const text of ['OLD @copy.pdf', 'CURRENT CURRENT @copy.pdf'])
      expect(() => readPDFPath(text, native)).toThrow('one PDF marker')
  })

  it('checks each ordinal even when labels repeat', () => {
    const second = path.replace('001', '002')
    const text = `${header + map(path)}\n${map(second)}`
    expect(readPDFPath(text, {
      ...input,
      ordinal: 2,
      names: [label, label],
    })).toBe(second)
    expect(() => readPDFPath(text.replace(token, 'another123456'), {
      ...input,
      names: [label, label],
    })).toThrow()
  })
  it.each([
    '"name":"discarded.pdf"',
    '"n\\u0061me":"discarded.pdf"',
    '"path":"/discarded.pdf"',
    '"p\\u0061th":"/discarded.pdf"',
  ])('rejects a repeated JSON key even when the later value matches the upload %s', (member) => {
    expect(() => readPDFPath(`${header}{${member},${map(path).slice(1)}`, input)).toThrow('expected name and path')
  })

  it.each([
    '',
    header,
    `${header}{`,
    `${header + map(path)}\n${map(path)}`,
    header.replace('CURRENT', 'OLDER') + map(path),
    header + map(`/wrong/${token}/001.pdf`),
    header + map(path.replace(token, `../${token}`)),
    header + map(path.replace('001', '002')),
    header + map(`${path}; echo bad`),
    header + map(path).replace('same', 'different'),
    header + map(path).replace('}', ',"extra":true}'),
  ])('rejects missing or invalid current input %s', (text) => {
    expect(() => readPDFPath(text, input)).toThrow()
  })
})

describe('expectPDFBytes', () => {
  const bytes = Buffer.from([0, 255, 1, 128])
  const read = { callId: 'read1', delimiter: 'PDFnonce!', bytes }
  const output = 'PDFnonce!AP8BgA==PDFnonce!'
  const result = { callId: 'read1', text: `${output}\n`, exitCode: 0 }
  it('accepts only the requested line breaks in a wrapped read', () => {
    const bytes = Buffer.alloc(400, 0xA5)
    const encoded = bytes.toString('base64')
    const output = (at: number) => ({ ...result, text: `${read.delimiter}${encoded.slice(0, at)}\n${encoded.slice(at)}${read.delimiter}` })
    const wrapped = { ...read, bytes }
    expect(expectPDFBytes(wrapped, output(512), true)).toEqual(bytes)
    expect(() => expectPDFBytes(wrapped, output(511), true)).toThrow()
    expect(() => expectPDFBytes(wrapped, output(512))).toThrow()
  })

  it('decodes the exact binary result', () => {
    expect(expectPDFBytes(read, result)).toEqual(bytes)
  })
  it.each([
    { callId: 'other' },
    { failed: true },
    { exitCode: 1 },
    { truncated: true },
    { text: output + output },
    { text: `Exit code: 7\n${output}` },
    { text: `${output}\nExit code: 7` },
    { text: `arbitrary header\n${output}` },
    { text: `${output}\ntrailing garbage` },
    { text: `${output}\n\n` },
    {
      text: output.slice(0, -1),
    },
    { text: '' },
    ...[
      '',
      'AP8B',
      'AP8BgA',
      'AP8BgA==!',
      'AP8BgB==',
      'AP8BgQ==',
    ].map(value => ({
      text: output.replace('AP8BgA==', value),
    })),
  ])('rejects a different, incomplete or failed result %j', (change) => {
    expect(() => expectPDFBytes(read, {
      ...result,
      ...change,
    })).toThrow()
  })
})

describe('nextPDFRequest', () => {
  const content: MockModelRequestRecord = { protocol: 'openai-responses', path: '/responses', body: 'target' }
  const read = {
    ...content,
    stepIndex: 1,
    response: {
      status: 200,
      headers: {},
      toolCalls: [
        { id: 'read', name: 'bash' },
      ],
    },
  }
  const bytes = Buffer.from([0, 255, 1, 128])
  const expected = { bytes, delimiter: 'PDFnonce!', callId: 'read' }
  const result = {
    ...content,
    stepIndex: 2,
    protocol: 'openai-responses',
    body: {
      input: [
        { type: 'function_call_output', call_id: 'read', output: 'PDFnonce!AP8BgA==PDFnonce!\n' },
      ],
    },
  } satisfies MockModelRequestRecord
  const status = (...requests: MockModelRequestRecord[]): MockModelScenarioStatus => ({
    complete: true,
    nextStep: 3,
    stepCount: 3,
    requests,
    ruleMatches: {},
    pendingGates: [],
    unexpectedRequests: [],
  })
  it('selects the immediate request and skips only identified housekeeping', () => {
    expect(nextPDFRequest(status(read, result), 1, 'read')).toBe(result)
    expect(nextPDFRequest(status(read, { ...content, rule: 'classifier' }, result), 1, 'read', request => request.rule === 'classifier'
      ? 'housekeeping'
      : 'target')).toBe(result)
  })
  it('rejects duplicate call IDs even when the read step is unique', () => {
    const duplicate = {
      ...read,
      response: {
        ...read.response,
        toolCalls: [
          ...read.response.toolCalls,
          ...read.response.toolCalls,
        ],
      },
    }
    expect(() => nextPDFRequest(status(duplicate, result), 1, 'read')).toThrow('exact call')
  })

  it('requires the same conversation for service receipts without HTTP completion', () => {
    const opening = { ...content, stepIndex: 0 }
    const other = { ...content, path: '/other' }
    const owner = (request: MockModelRequestRecord) => request.path === content.path
      ? 'target' as const
      : 'other' as const
    expect(nextPDFRequest(status(opening, other, result), 0, { service: true }, owner)).toBe(result)
    expect(() => nextPDFRequest(status(opening, other), 0, { service: true }, owner)).toThrow('no request')
    expect(() => nextPDFRequest(status(opening, result), 0, 'read', owner)).toThrow('exact call')
  })

  it('checks child ownership independently of the result', () => {
    const child = { ...content, response: read.response, rule: 'child' }
    const parent = { ...content, body: 'parent' }
    expect(nextPDFRequest(status(child, parent, result), 'child', 'read', request => request.body === 'parent'
      ? 'other'
      : 'target')).toBe(result)
  })
  function proveNextRequest(...requests: MockModelRequestRecord[]) {
    const next = nextPDFRequest(status(...requests), 1, expected.callId)
    return expectPDFBytes(expected, {
      ...readPlainPDFToolResult(next, expected.callId),
      callId: expected.callId,
    })
  }

  it('proves the exact PDF when the next request carries the tool result', () => {
    expect(proveNextRequest(read, result)).toEqual(bytes)
  })

  it.each([
    { rule: 'intervening' },
    { fallback: true as const },
  ])('rejects a later exact result when the immediately following request lacks it %j', (entry) => {
    const intervening = {
      ...content,
      ...entry,
    }
    expect(() => proveNextRequest(read, intervening, result)).toThrow('contains 0 results for read')
  })
  it('rejects missing or ambiguous requests and unrelated calls', () => {
    expect(() => nextPDFRequest(status(result), 1, 'read')).toThrow()
    expect(() => nextPDFRequest(status(read), 1, 'read')).toThrow()
    expect(() => nextPDFRequest(status(read, read, result), 1, 'read')).toThrow()
    expect(() => nextPDFRequest(status(read, result), 1, 'other')).toThrow()
    expect(() => nextPDFRequest(status(read, result), 1, 'read', r => r === read
      ? 'target'
      : 'unknown')).toThrow()
  })
})

describe('provider PDF tool results', () => {
  const callId = 'read'
  const read = {
    callId,
    delimiter: 'PDFnonce!',
    bytes: Buffer.from([0, 255, 1, 128]),
  }
  const output = 'PDFnonce!AP8BgA==PDFnonce!'
  const command = `node -e '…' '/repo/doc.pdf'`
  const textBlock = (text: string) => [
    { type: 'text', text },
  ]
  const chatRequest = (content: unknown, fields = {}): MockModelRequestRecord => ({
    protocol: 'openai-chat-completions',
    path: '/v1/chat/completions',
    body: {
      messages: [
        {
          role: 'assistant',
          tool_calls: [
            {
              id: callId,
              type: 'function',
              function: {
                name: 'execute_command',
                arguments: JSON.stringify({
                  commands: [command],
                }),
              },
            },
          ],
        },
        {
          role: 'tool',
          tool_call_id: callId,
          content,
          ...fields,
        },
      ],
    },
  })
  const responsesRequest = (output: unknown): MockModelRequestRecord => ({
    protocol: 'openai-responses',
    path: '/responses',
    body: {
      input: [
        { type: 'function_call_output', call_id: callId, output },
      ],
    },
  })
  const ampRequest = (content: unknown): MockModelRequestRecord => ({
    protocol: 'anthropic-messages',
    path: '/v1/messages',
    body: {
      messages: [
        {
          role: 'user',
          content: [
            {
              type: 'tool_result',
              tool_use_id: callId,
              content: JSON.stringify(content),
            },
          ],
        },
      ],
    },
  })

  it('verifies Amp shell output only after the exact executor run finishes', () => {
    const result = { output: `${output}\n`, exitCode: 0 }
    const outcome = readAmpPDFToolResult(ampRequest({ status: 'done', result }), callId)
    expect(expectPDFBytes(read, { callId, ...outcome })).toEqual(read.bytes)
    for (const receipt of [
      { status: 'pending', result },
      {
        status: 'done',
        result: { output, exitCode: 1 },
      },
      {
        status: 'done',
        result: { output },
      },
      { status: 'done', error: result },
    ]) {
      expect(() => readAmpPDFToolResult(ampRequest(receipt), callId)).toThrow('must finish with exit code zero')
    }
  })

  it('requires one successful Cline result and checks the outer tool record', async () => {
    const result = { query: command, result: `${output}\n`, success: true }
    const request = chatRequest(JSON.stringify([result]))
    expect(expectPDFBytes(read, {
      callId,
      ...await readClinePDFToolResult(request, callId),
    })).toEqual(read.bytes)
    for (const results of [
      [
        { ...result, success: false },
      ],
      [
        { query: command, result: output },
      ],
      [
        { ...result, error: 'Command exited with code 3' },
      ],
      [result, result],
    ]) {
      expect(() => readClinePDFToolResult(chatRequest(JSON.stringify(results)), callId)).toThrow('one successful command result')
    }
    expect(() => readClinePDFToolResult(chatRequest(JSON.stringify([result]), { truncated: true }), callId)).toThrow('truncated result')
  })

  it('requires a completed Codex execution', () => {
    const request = responsesRequest({ output: `${output}\n`, exit_code: 0 })
    expect(expectPDFBytes(read, {
      callId,
      ...readCodexPDFToolResult(request, callId),
    })).toEqual(read.bytes)
    expect(() => readCodexPDFToolResult(responsesRequest({ output, session_id: 123 }), callId)).toThrow('must finish with exit code zero')
    expect(() => readCodexPDFToolResult(responsesRequest({ output, exit_code: 3 }), callId)).toThrow('must finish with exit code zero')
  })

  it('checks the exact Dirac command and its success line before extracting the output', async () => {
    const header = `--- Output for '${command}' ---\nCommand executed successfully (exit code 0).\nOutput:\n`
    const outcome = await readDiracPDFToolResult(chatRequest(header + output), callId)
    expect(expectPDFBytes(read, { callId, ...outcome })).toEqual(read.bytes)
    for (const change of [
      header.replace('exit code 0', 'exit code 7'),
      header.replace(command, 'different command'),
      `unexpected preface\n${header}`,
      '',
    ]) {
      expect(() => readDiracPDFToolResult(chatRequest(change + output), callId)).toThrow('exact command with exit code zero')
    }
  })

  it('checks Junie command status and removes only its native metadata', async () => {
    const text = `Command finished with exit code 0.\nCommand output:\n${output}\n\n`
      + '<terminal_status>\nCurrent directory: /repo\nScratch directory for temporary files, wiped at session end: /tmp/junie\n</terminal_status>\n\n'
      + '<language_detection>\nUser\'s language detected: en.\n## RESPONSE FORMAT (additional instructions):\n'
      + '  - All assistant free-form text, such as thoughts, analysis, planning, questions, or answers must be written in [en] language.\n</language_detection>\n'
    const outcome = await readJuniePDFToolResult(chatRequest(textBlock(text)), callId)
    expect(expectPDFBytes(read, { callId, ...outcome })).toEqual(read.bytes)
    for (const change of [
      text.replace('exit code 0', 'exit code 7'),
      text.replace('<terminal_status>', 'unexpected metadata'),
      `${text}unexpected trailing content\n`,
      `${text}\n`,
    ]) {
      expect(() => readJuniePDFToolResult(chatRequest(textBlock(change)), callId)).toThrow('one complete command result')
    }
    expect(() => readJuniePDFToolResult(chatRequest([
      ...textBlock(text),
      ...textBlock(text),
    ]), callId)).toThrow('one complete command result')
  })

  it('allows the Kimi elapsed-time header and rejects native failure text', async () => {
    const header = 'Wall time: 0.134 seconds\n'
    const outcome = await readKimiPDFToolResult(chatRequest(`${header}${output}\n`), callId)
    expect(expectPDFBytes(read, { callId, ...outcome })).toEqual(read.bytes)
    const failure = await readKimiPDFToolResult(chatRequest(`${header}<system>ERROR: Tool execution failed.</system>\n${output}`), callId)
    expect(() => expectPDFBytes(read, { callId, ...failure })).toThrow('one complete canonical PDF payload')
  })

  it('requires completed, untruncated Muse output and removes its exact Node color warning', async () => {
    const warning = '(node:42743) Warning: The \'NO_COLOR\' env is ignored due to the \'FORCE_COLOR\' env being set.\n'
      + '(Use `node --trace-warnings ...` to show where the warning was created)\n'
    const result = {
      exit_code: 0,
      terminal_status: 'completed',
      truncated: false,
      output: `${output}\n${warning}`,
    }
    const outcome = await readMusePDFToolResult(responsesRequest(JSON.stringify(result)), callId)
    expect(expectPDFBytes(read, { callId, ...outcome })).toEqual(read.bytes)
    for (const change of [
      { exit_code: 5 },
      { terminal_status: 'running' },
      { truncated: true },
      { truncated: undefined },
    ]) {
      const response = responsesRequest(JSON.stringify({
        ...result,
        ...change,
      }))
      expect(() => readMusePDFToolResult(response, callId)).toThrow('complete with exit code zero')
    }
    const response = responsesRequest(JSON.stringify({ ...result, output: `${output}\nunknown stderr\n` }))
    const unexpected = await readMusePDFToolResult(response, callId)
    expect(() => expectPDFBytes(read, { callId, ...unexpected })).toThrow('one complete canonical PDF payload')
  })
})
