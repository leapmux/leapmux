import type { MockModelRequestRecord, MockModelScenarioStatus } from './mockModelScript'
import type { NativeToolOutcome } from './nativeScenario'
import { Buffer } from 'node:buffer'
import { posix, win32 } from 'node:path'
import { isObject } from '../../../src/lib/jsonPick'
import { escapeRegExp } from '../../../src/lib/regexp'
import { ruleRequest, stepRequest } from './mockModelScript'
import { nativeToolResultContent, nativeToolResultEntry } from './nativeToolResult'

export const PDF_PARAGRAPH = 'Attached PDF files. Read the files with your tools if needed.'

function encodedPDFPaths(path: string): string[] {
  const json = JSON.stringify(path)
  const goJSON = json.replaceAll('&', '\\u0026').replaceAll('<', '\\u003c').replaceAll('>', '\\u003e').replaceAll('\u2028', '\\u2028').replaceAll('\u2029', '\\u2029')
  return Array.from(new Set([json, goJSON]))
}

/** Check both a literal path and the encodings used in PDF mappings. */
export function containsPDFPath(text: string, path: string): boolean {
  return text.includes(path) || encodedPDFPaths(path).some(encoded => text.includes(encoded.slice(1, -1)))
}

/** Only the token can enter the command from the request. */
export function pdfPathCapture(root: string, ordinal: number) {
  const paths = posix.isAbsolute(root)
    ? posix
    : win32
  if (!paths.isAbsolute(root) || !Number.isInteger(ordinal) || ordinal < 1 || ordinal > 100)
    throw new Error('The PDF capture needs an absolute directory and an ordinal between 1 and 100.')
  const path = paths.join(root, '{{batch}}', `${String(ordinal).padStart(3, '0')}.pdf`)
  const split = encodedPDFPaths(path).map(pattern => pattern.split('{{batch}}'))
  const prefixes = split.map(([prefix]) => escapeRegExp(prefix!))
  return { path, pattern: `(?:${prefixes.join('|')})([a-z0-9]{13})${escapeRegExp(split[0]![1]!)}` }
}

export interface PDFInput {
  root: string
  marker: string
  names: readonly string[]
  ordinal: number
}

// JSON.parse discards repeated keys. Match exactly two string members before decoding them.
const JSON_STRING = String.raw`"(?:[^"\\]|\\.)*"`
const JSON_MEMBER = String.raw`\s*${JSON_STRING}\s*:\s*${JSON_STRING}\s*`
const PDF_MAPPING = new RegExp(String.raw`^\{${JSON_MEMBER},${JSON_MEMBER}\}$`)

/** Ensure the current user input or injected segment carries one unambiguous PDF marker. */
export function assertSinglePDFMarker(text: string, marker: string) {
  if (marker && text.split(marker).length !== 2)
    throw new Error('The current input must contain one PDF marker.')
}

/** The caller isolates the current user input or the exact injected segment. */
export function readPDFPath(text: string, input: PDFInput): string {
  assertSinglePDFMarker(text, input.marker)
  const parts = text.split(`${PDF_PARAGRAPH}\n`)
  if (parts.length !== 2 || !parts[0]!.includes(input.marker))
    throw new Error('The current input must introduce its PDF mappings after the marker.')
  const lines = parts[1]!.trimEnd().split('\n')
  if (lines.length !== input.names.length || !input.names[input.ordinal - 1])
    throw new Error('The PDF mapping count or ordinal differs from the upload.')
  let batch: string | undefined
  const paths = lines.map((line, index) => {
    if (!PDF_MAPPING.test(line.trim()))
      throw new Error('The PDF mapping must contain only the expected name and path.')
    const entry: unknown = JSON.parse(line)
    if (!isObject(entry) || Object.keys(entry).length !== 2 || entry.name !== input.names[index] || typeof entry.path !== 'string')
      throw new Error('The PDF mapping must contain only the expected name and path.')
    const capture = pdfPathCapture(input.root, index + 1)
    const token = new RegExp(capture.pattern).exec(JSON.stringify(entry.path))?.[1]
    if (!token || entry.path !== capture.path.replace('{{batch}}', token) || (batch && batch !== token))
      throw new Error('The PDF path differs from the expected directory, batch or ordinal.')
    batch = token
    return entry.path
  })
  return paths[input.ordinal - 1]!
}

/** Read the result envelope for one exact call before interpreting its provider-specific content. */
export function pdfToolResultContent(request: MockModelRequestRecord, callId: string): unknown {
  const entry = nativeToolResultEntry(request, callId)
  if (entry.is_error || entry.truncated || (entry.status !== undefined && entry.status !== 'completed'))
    throw new Error('The native PDF tool returned a failure or truncated result.')
  return nativeToolResultContent(request, callId)
}

export function readPlainPDFToolResult(request: MockModelRequestRecord, callId: string): NativeToolOutcome {
  const text = pdfToolResultContent(request, callId)
  if (typeof text !== 'string')
    throw new TypeError('The native PDF tool must return text.')
  return { text }
}

export function expectPDFBytes(
  read: { callId: string, delimiter: string, bytes: Buffer },
  result: NativeToolOutcome & { callId: string, truncated?: boolean },
  wrapOutput = false,
): Buffer {
  if (!read.callId || read.callId !== result.callId || result.failed || result.truncated || (result.exitCode ?? 0) !== 0)
    throw new Error('The PDF tool call failed, returned partial output or has a different ID.')
  const output = result.text.endsWith('\n')
    ? result.text.slice(0, -1)
    : result.text
  const parts = output.split(read.delimiter)
  const [prefix, encoded, suffix] = parts
  const canonical = read.bytes.toString('base64')
  const expected = wrapOutput
    ? canonical.match(/.{1,512}/g)?.join('\n')
    : canonical
  if (!read.delimiter || parts.length !== 3 || prefix !== '' || suffix !== '' || !encoded || encoded !== expected)
    throw new Error('The tool must return exactly one complete canonical PDF payload.')
  const decoded = Buffer.from(encoded, 'base64')
  if (!decoded.equals(read.bytes))
    throw new Error('The decoded PDF differs from the source.')
  return decoded
}

export type PDFRequestOwner = (request: MockModelRequestRecord) => 'target' | 'other' | 'housekeeping' | 'unknown'

/** Ordered step indices alone skip rules and fallback requests in the same session. */
export function nextPDFRequest(
  status: MockModelScenarioStatus,
  selector: number | string,
  callId: string | { service: true },
  owner: PDFRequestOwner = () => 'target',
): MockModelRequestRecord {
  const request = typeof selector === 'number'
    ? stepRequest(status, selector)
    : ruleRequest(status, selector)
  const matches = status.requests.filter(record => typeof selector === 'number'
    ? record.stepIndex === selector
    : record.rule === selector)
  if (matches.length !== 1 || owner(request) !== 'target'
    || (typeof callId === 'string' && request.response?.toolCalls?.filter(call => call.id === callId).length !== 1)) {
    throw new Error('The PDF read needs one identified request and its exact call.')
  }
  for (const candidate of status.requests.slice(status.requests.indexOf(request) + 1)) {
    const session = owner(candidate)
    if (session === 'target')
      return candidate
    if (session === 'unknown')
      throw new Error('The next PDF request has ambiguous ownership.')
  }
  throw new Error('The native session sent no request after the PDF read.')
}
