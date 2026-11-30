import type { TurnEndDetails, TurnOutcome } from '../../../turnEndLabel'
import { ANTIGRAVITY_FRAME } from '~/generated/contracts/antigravity-protocol'
import { isObject } from '~/lib/jsonPick'

export function antigravityResultDivider(parsed: unknown, _outcome: TurnOutcome): TurnEndDetails | null {
  if (!isObject(parsed) || parsed.name !== ANTIGRAVITY_FRAME.TurnEnd)
    return null
  return {}
}
