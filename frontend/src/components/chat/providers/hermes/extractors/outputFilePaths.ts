import type { ToolCall } from '../../../model/toolCall'
import type { RowExtractionInput } from '../../../rowExtractionTypes'
import { HERMES_TOOL } from '~/generated/contracts/hermes-protocol'
import { pickString } from '~/lib/jsonPick'
import { isFilesystemPath } from '~/lib/paths'
import { hermesToolOutcome } from '../protocol'
import { hermesToolAnswer } from '../toolAnswer'

/** The file that holds the whole output of a command whose output Hermes shortened. */
export function hermesOutputFilePaths(input: RowExtractionInput, call: ToolCall): readonly string[] {
  const outcome = hermesToolOutcome(input.resolved.parentObject)
  if (input.span.role !== 'result' || !outcome || outcome.id !== call.id || call.name !== HERMES_TOOL.Terminal)
    return []
  const path = pickString(hermesToolAnswer(outcome.content).value, 'full_output_path')
  return isFilesystemPath(path)
    ? [path]
    : []
}
