import type { NativeToolResultReader } from '../helpers/nativeScenario'
import { isObject } from '../../../src/lib/jsonPick'
import { pdfToolResultContent } from '../helpers/pdfPathProof'

const NODE_COLOR_WARNING = /\n\(node:\d+\) Warning: The 'NO_COLOR' env is ignored due to the 'FORCE_COLOR' env being set\.\n\(Use `node --trace-warnings \.\.\.` to show where the warning was created\)\n$/u

/** Muse merges stderr into output. Allow the exact Node warning from the sandbox launcher's color variables. */
export const readMusePDFToolResult: NativeToolResultReader = (request, callId) => {
  const content = pdfToolResultContent(request, callId)
  const result: unknown = typeof content === 'string'
    ? JSON.parse(content)
    : undefined
  if (!isObject(result) || result.terminal_status !== 'completed' || result.exit_code !== 0 || result.truncated !== false || typeof result.output !== 'string')
    throw new Error('The Muse PDF tool must complete with exit code zero and complete output.')
  return {
    text: result.output.replace(NODE_COLOR_WARNING, '\n'),
    exitCode: 0,
  }
}
