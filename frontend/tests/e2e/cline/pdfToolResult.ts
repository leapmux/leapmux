import type { NativeToolResultReader } from '../helpers/nativeScenario'
import { isObject } from '../../../src/lib/jsonPick'
import { pdfToolResultContent } from '../helpers/pdfPathProof'

/** One Cline run_commands call runs exactly one command for the PDF proof. */
export const readClinePDFToolResult: NativeToolResultReader = (request, callId) => {
  const content = pdfToolResultContent(request, callId)
  if (typeof content !== 'string')
    throw new TypeError('The Cline PDF tool must return its JSON command results.')
  const records: unknown = JSON.parse(content)
  const result: unknown = Array.isArray(records) && records.length === 1
    ? records[0]
    : undefined
  if (!isObject(result) || typeof result.query !== 'string' || typeof result.result !== 'string'
    || result.success !== true || Object.hasOwn(result, 'error')) {
    throw new Error('The Cline PDF tool must return one successful command result.')
  }
  return { text: result.result }
}
