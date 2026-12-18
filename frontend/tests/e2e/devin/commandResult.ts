import type { NativeToolResultReader } from '../helpers/nativeScenario'
import { pdfToolResultContent } from '../helpers/pdfPathProof'

/** The text that Devin gives the model about one command: a heading, the output as it is, and the exit code. */
const COMMAND_RESULT = /^Output from command in shell [0-9a-z]+:\n(?<output>[\s\S]*)\n\nExit code: (?<exitCode>-?\d+)$/

/** Read the output and the exit code of one finished command, without the text that Devin puts around them. */
export const readDevinCommandResult: NativeToolResultReader = (request, callId) => {
  const content = pdfToolResultContent(request, callId)
  const result = typeof content === 'string'
    ? COMMAND_RESULT.exec(content)?.groups
    : undefined
  if (result?.output === undefined)
    throw new Error('The Devin command must return its whole output and its exit code.')
  return {
    text: result.output,
    exitCode: Number(result.exitCode),
  }
}
