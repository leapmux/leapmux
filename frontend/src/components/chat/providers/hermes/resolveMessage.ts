import type { ParsedMessageContent } from '~/lib/messageParser'
import { HERMES_SUPPLEMENT } from '~/generated/contracts/hermes-protocol'
import { isObject } from '~/lib/jsonPick'

/** Merge the index of the call that a row of a stored message shows into the display copy. */
export function resolveHermesMessage(parsed: ParsedMessageContent): Record<string, unknown> | undefined {
  if (!parsed.parentObject || !isObject(parsed.supplementalContent))
    return undefined
  const index = parsed.supplementalContent[HERMES_SUPPLEMENT.ToolCallIndex]
  return typeof index === 'number' && Number.isSafeInteger(index) && index >= 0
    ? { ...parsed.parentObject, [HERMES_SUPPLEMENT.ToolCallIndex]: index }
    : undefined
}
