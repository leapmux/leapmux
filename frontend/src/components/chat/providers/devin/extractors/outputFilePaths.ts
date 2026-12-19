import type { ToolCall } from '../../../model/toolCall'
import type { RowExtractionInput } from '../../../rowExtractionTypes'
import { DEVIN_OUTPUT_FILE_PATH, DEVIN_SUPPLEMENT } from '~/generated/contracts/devin-protocol'
import { pickObject } from '~/lib/jsonPick'
import { isFilesystemPath } from '~/lib/paths'
import { parsedACPToolCall } from '../../acp/extractors/toolCall'
import { acpToolSupplement } from '../../acp/toolSupplement'

/**
 * The file that holds the complete output of one command, when Devin left lines out of the output that it shows.
 *
 * The Worker reads the path from the session store of Devin. The pointer states its session and its call, so a pointer of
 * another row opens no file here.
 */
export function devinOutputFilePaths(input: RowExtractionInput, call: ToolCall): readonly string[] {
  const native = parsedACPToolCall(input.resolved.parentObject)
  const sessionId = input.resolved.agentSessionId
  if (input.span.role !== 'result' || !native || native.toolCallId !== call.id || native.status !== 'completed' || !sessionId)
    return []
  const pointer = pickObject(acpToolSupplement(native, input.resolved.supplementalContent), DEVIN_SUPPLEMENT.OutputFilePath)
  const path = pointer?.[DEVIN_OUTPUT_FILE_PATH.Path]
  return pointer?.[DEVIN_OUTPUT_FILE_PATH.SessionID] === sessionId
    && pointer[DEVIN_OUTPUT_FILE_PATH.ToolCallID] === call.id
    && isFilesystemPath(path)
    ? [path]
    : []
}
