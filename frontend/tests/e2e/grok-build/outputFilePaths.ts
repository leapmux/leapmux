import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import type { NativeMessageSnapshot, NativeToolOutputRecord } from '../helpers/nativeMessages'
import { realpathSync } from 'node:fs'
import { isAbsolute, relative, sep } from 'node:path'
import { pickObject } from '../../../src/lib/jsonPick'
import { acpClosedToolCall } from '../helpers/acpToolFrame'
import { readNativeToolOutputRecord } from '../helpers/nativeMessages'
import { readGrokToolResult } from './toolResult'

/** The original native result of one long foreground command, which Grok Build 2.0 cut to its tail. */
export interface GrokTruncatedOutput {
  record: NativeToolOutputRecord
  /** The tail of the output that the result keeps, decoded from its UTF-8 bytes. */
  previewText: string
}

/**
 * Read the original native result of a long foreground command. Grok Build 2.0.15 keeps the tail of the output,
 * states `truncated`, and leaves `output_file` empty: the result names no file that holds the whole output.
 */
export function readGrokTruncatedOutput(snapshot: NativeMessageSnapshot, callId: string): GrokTruncatedOutput {
  const record = readNativeToolOutputRecord(snapshot, {
    callId,
    spanId: callId,
    accepts: frame => acpClosedToolCall(frame, callId),
  })
  const output = pickObject(record.frame, 'rawOutput')
  if (output?.type !== 'Bash' || output.truncated !== true)
    throw new Error('The native Grok result is no truncated shell result.')
  if (output.output_file !== '')
    throw new Error('The native Grok result names an output file.')
  const bytes = output.output
  if (!Array.isArray(bytes) || bytes.some(value => !Number.isInteger(value) || value < 0 || value > 255))
    throw new Error('The native Grok result has invalid preview bytes.')
  return {
    record,
    previewText: new TextDecoder('utf-8', { fatal: true }).decode(new Uint8Array(bytes)),
  }
}

/**
 * The file that holds the whole output of one long command, as the model's tool result states it:
 * `[truncated: showing last <size> of <size> - full output at: <path>]` on its first line.
 * The file must be a tool output file of the private Grok home:
 * `<home>/agent-host/projects/<project>/agent-tools/<id>.txt`.
 */
export function grokModelOutputPath(request: MockModelRequestRecord, callId: string, grokHome: string): string {
  const text = readGrokToolResult(request, callId)
  const firstLine = text.split('\n', 1)[0] ?? ''
  const path = / - full output at: (\S.*)\]$/u.exec(firstLine)?.[1]
  if (!path || !isAbsolute(path))
    throw new Error('The native Grok result tells the model of no full output file.')
  const parts = relative(realpathSync(grokHome), realpathSync(path)).split(sep)
  if (parts.length !== 5 || parts[0] !== 'agent-host' || parts[1] !== 'projects' || parts[3] !== 'agent-tools'
    || !parts[4]?.endsWith('.txt')) {
    throw new Error('The native Grok output file is no tool output file of the private Grok home.')
  }
  return path
}
