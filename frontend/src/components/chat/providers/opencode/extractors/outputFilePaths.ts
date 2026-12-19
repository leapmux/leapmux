import type { ToolCall } from '../../../model/toolCall'
import type { RowExtractionInput } from '../../../rowExtractionTypes'
import { OPENCODE_NATIVE_TOOL_STATUS } from '~/generated/contracts/opencode-native-protocol'
import { isObject } from '~/lib/jsonPick'
import { isFilesystemPath } from '~/lib/paths'
import { OPENCODE_TOOL_NAMES } from '../toolNames'
import { openCodeToolRecord, sameOpenCodeTool } from './toolCommon'

/**
 * The cut note of a long native shell output, in a paragraph of its own between
 * the kept start and the kept end of the output (cutNote in
 * packages/core/src/shell.ts of OpenCode 2.5.1):
 *
 * - `[lines 289-7717 of 8001 cut (652 KB); full output saved to <file>]`
 * - `[part of line 3 of 5 cut (1.2 MB); full output saved to <file>]`
 * - `[652 KB cut; full output saved to <file>]`, when the line count is unknown
 */
const SHELL_CUT_NOTE = /(?:^|\n\n)\[(?:(?:part of )?lines? \d+(?:-\d+)? of \d+ cut \([\d.]+ (?:bytes?|KB|MB)\)|[\d.]+ (?:bytes?|KB|MB) cut); full output saved to ([^\n]+?)\](?=\n\n|$)/g

/** Read only the native result's declared filesystem pointer. */
export function openCodeOutputFilePaths(input: RowExtractionInput, call: ToolCall): readonly string[] {
  const record = openCodeToolRecord(input.resolved.parentObject)
  if (input.span.role !== 'result' || input.spanId !== call.id || !record || record.name !== call.name
    || record.status === OPENCODE_NATIVE_TOOL_STATUS.Running) {
    return []
  }
  if (record.wireForm === 'event' && input.resolved.agentSessionId !== undefined && record.sessionId !== input.resolved.agentSessionId)
    return []
  const request = input.span.request && openCodeToolRecord(input.span.request.parentObject)
  if (request && !sameOpenCodeTool(request, record))
    return []
  const path = record.metadata.outputPath
  if (isFilesystemPath(path))
    return [path]
  const shellID = record.metadata.shellID
  if (record.name !== OPENCODE_TOOL_NAMES.Shell || record.metadata.truncated !== true || typeof shellID !== 'string' || !shellID)
    return []
  // Native shell success events omit the structured output pointer. The cut note
  // of the shell output states it, and progress metadata identifies its shell.
  // The kept output can print a note of its own, so a second file name makes the
  // real one unknown.
  const paths = new Set<string>()
  for (const part of record.content) {
    if (!isObject(part) || part.type !== 'text' || typeof part.text !== 'string')
      continue
    for (const note of part.text.matchAll(SHELL_CUT_NOTE)) {
      const nativePath = note[1]
      if (isFilesystemPath(nativePath) && nativePath.split(/[\\/]/).at(-1) === `${shellID}.out`)
        paths.add(nativePath)
    }
  }
  return paths.size === 1
    ? [...paths]
    : []
}
