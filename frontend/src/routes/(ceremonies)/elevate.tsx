import type { CeremonyConfig } from '~/routes/(ceremonies)'
import { ElevatePage } from '~/components/common/ElevatePage'

export const ceremonyConfig: CeremonyConfig = {
  // A gate would bounce the signed-in visitor this step-up page serves.
  gate: false,
  title: 'Verify Your Identity',
}

export default function ElevateRoute() {
  return <ElevatePage />
}
