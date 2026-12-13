import type { NativeToolResultReader } from '../helpers/nativeScenario'
import { KIMI_WALL_TIME_HEADER } from '../../../src/components/chat/providers/kimi/protocol'
import { readPlainPDFToolResult } from '../helpers/pdfPathProof'

/** Kimi places its elapsed time before the command output. */
export const readKimiPDFToolResult: NativeToolResultReader = (request, callId) => {
  const { text } = readPlainPDFToolResult(request, callId)
  const header = KIMI_WALL_TIME_HEADER.exec(text)
  if (!header)
    throw new Error('The Kimi PDF tool result must start with its elapsed time.')
  return {
    text: text.slice(header[0].length),
  }
}
