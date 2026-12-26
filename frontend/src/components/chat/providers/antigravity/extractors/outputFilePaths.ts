import type { ToolCall } from '../../../model/toolCall'
import type { RowExtractionInput } from '~/components/chat/rowExtractionTypes'
import { ANTIGRAVITY_TOOL } from '~/generated/contracts/antigravity-protocol'
import { pickObject, pickString } from '~/lib/jsonPick'
import { fileUriToPath } from '~/lib/paths'

export function antigravityOutputFilePaths(input: RowExtractionInput, _call?: ToolCall): readonly string[] {
  // `update_steps` always writes its trivial "OK" acknowledgement to a step output file;
  // surfacing that path adds noise above every checklist card.
  const toolName = pickString(pickObject(pickObject(input.resolved.parentObject, 'metadata'), 'toolCall'), 'name')
  if (toolName === ANTIGRAVITY_TOOL.UpdateSteps)
    return []
  const generic = pickObject(input.resolved.parentObject, 'generic')
  const result = pickObject(generic, 'result')
  const output = pickString(pickObject(pickObject(input.resolved.parentObject, 'runCommand'), 'combinedOutput'), 'full')
  const uri = /file:\/\/[^\\\s]+output\.txt/.exec(output)?.[0] || pickString(result, 'fullOutputUri')
  const path = fileUriToPath(uri) ?? uri
  return path
    ? [path]
    : []
}
