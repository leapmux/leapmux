import type { NativeToolResultReader } from '../helpers/nativeScenario'
import { isObject } from '../../../src/lib/jsonPick'
import { pdfToolResultContent } from '../helpers/pdfPathProof'

const COMMAND_OUTPUT = String.raw`^Command finished with exit code 0\.\nCommand output:\n(?<output>[\s\S]*?)\n\n`
const TERMINAL_STATUS = String.raw`<terminal_status>\nCurrent directory: [^\r\n]+\nScratch directory for temporary files, wiped at session end: [^\r\n]+\n(?:New environment variables:\n  JUNIE_TMPDIR=[^\r\n]+\n)?</terminal_status>\n\n`
const LANGUAGE_DETECTION = [
  String.raw`<language_detection>\nUser's language detected: (?<language>[a-z-]+)\.\n`,
  String.raw`## RESPONSE FORMAT \(additional instructions\):\n`,
  String.raw`  - All assistant free-form text, such as thoughts, analysis, planning, questions, or answers must be written in \[\k<language>\] language\.\n`,
  String.raw`</language_detection>\n$`,
].join('')
const JUNIE_COMMAND_RESULT = new RegExp(COMMAND_OUTPUT + TERMINAL_STATUS + LANGUAGE_DETECTION, 'u')

/** Junie follows its command output with terminal status and language instructions. */
export const readJuniePDFToolResult: NativeToolResultReader = (request, callId) => {
  const content = pdfToolResultContent(request, callId)
  const block: unknown = Array.isArray(content) && content.length === 1
    ? content[0]
    : undefined
  const output = isObject(block) && block.type === 'text' && typeof block.text === 'string'
    ? JUNIE_COMMAND_RESULT.exec(block.text)?.groups?.output
    : undefined
  if (output === undefined)
    throw new Error('The Junie PDF tool must return one complete command result with exit code zero.')
  return { text: output, exitCode: 0 }
}
