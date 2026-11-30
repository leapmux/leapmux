import type { TurnEnd } from '~/components/chat/model/divider'
import type { TurnEndDetails, TurnOutcome } from '~/components/chat/turnEndLabel'
import type { MessageCompletion } from '~/generated/proto/leapmux/v1/agent_pb'
import { turnEndDivider, turnOutcomeOf } from '~/components/chat/turnEndLabel'

/** Draw a turn-end divider through a plugin extractor using the shared outcome and colour rule. */
export function drawTurnEnd(
  extract: (parsed: unknown, outcome: TurnOutcome) => TurnEndDetails | null,
  parsed: unknown,
  completion?: MessageCompletion,
): TurnEnd | null {
  const outcome = turnOutcomeOf(completion)
  const details = extract(parsed, outcome)
  if (!details)
    return null
  return turnEndDivider(outcome, details)
}
