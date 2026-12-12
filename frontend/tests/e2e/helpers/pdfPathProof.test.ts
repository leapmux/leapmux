import type { MockModelRequestRecord, MockModelScenarioStatus } from './mockModelScript'
import { Buffer } from 'node:buffer'
import { posix, win32 } from 'node:path'
import { describe, expect, it } from 'vitest'
import { resolveStepCaptures } from './mockModelScript'
import { expectPDFBytes, nextPDFRequest, pdfPathCapture, readPDFPath } from './pdfPathProof'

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
  const result = { callId: 'read1', text: `Exit code: 0\n${output}`, exitCode: 0 }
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
  const result = { ...content, stepIndex: 2 }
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
    const other = { ...content, body: 'other' }
    const owner = (request: MockModelRequestRecord) => request.body === 'target'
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
  it.each([
    { rule: 'intervening' },
    { fallback: true as const },
  ])('does not skip an intervening request %j', (entry) => {
    const intervening = {
      ...content,
      ...entry,
    }
    expect(nextPDFRequest(status(read, intervening, result), 1, 'read')).toBe(intervening)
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
