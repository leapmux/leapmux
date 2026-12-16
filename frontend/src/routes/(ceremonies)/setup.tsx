import type { CeremonyConfig } from '~/routes/(ceremonies)'
import { SetupPage } from '~/components/common/SetupPage'

export const ceremonyConfig: CeremonyConfig = {
  gate: 'redirect',
  title: 'Setup',
}

export default function SetupRoute() {
  return <SetupPage />
}
