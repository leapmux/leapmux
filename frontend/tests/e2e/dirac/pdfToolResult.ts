import type { NativeToolResultReader } from '../helpers/nativeScenario'
import { DIRAC_TOOL } from '../../../src/generated/contracts/dirac-protocol'
import { isObject } from '../../../src/lib/jsonPick'
import { nativeToolCallArguments } from '../helpers/nativeToolResult'
import { readPlainPDFToolResult } from '../helpers/pdfPathProof'

/** Dirac repeats its exact command before the completion status and output. */
export const readDiracPDFToolResult: NativeToolResultReader = (request, callId) => {
  const call = nativeToolCallArguments(request, callId)
  const commands = isObject(call.arguments)
    ? call.arguments.commands
    : undefined
  const command: unknown = Array.isArray(commands) && commands.length === 1
    ? commands[0]
    : undefined
  if (call.name !== DIRAC_TOOL.ExecuteCommand || typeof command !== 'string')
    throw new Error('The Dirac PDF tool result must follow an execute_command call.')
  const { text } = readPlainPDFToolResult(request, callId)
  const header = `--- Output for '${command}' ---\nCommand executed successfully (exit code 0).\nOutput:\n`
  if (!text.startsWith(header))
    throw new Error('The Dirac PDF tool did not complete the exact command with exit code zero.')
  return {
    text: text.slice(header.length),
    exitCode: 0,
  }
}
