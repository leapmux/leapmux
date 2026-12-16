import type { CeremonyConfig } from '~/routes/(ceremonies)'
import { RecoverCompletePage } from '~/components/common/RecoverCompletePage'

export const ceremonyConfig: CeremonyConfig = {
  // The address carries a single-use recovery token. A silent bounce would
  // take the tokened address out of the tab's history and explain nothing,
  // so the screen explains the conflict and leaves the token unused.
  gate: 'explain',
  title: 'Choose a new password',
}

export default function RecoverAccountCompleteRoute() {
  return <RecoverCompletePage />
}
