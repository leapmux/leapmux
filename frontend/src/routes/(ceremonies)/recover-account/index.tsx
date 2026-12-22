import type { CeremonyConfig } from '~/routes/(ceremonies)'
import { RecoverPage } from '~/components/common/RecoverPage'

export const ceremonyConfig: CeremonyConfig = {
  gate: 'redirect',
  title: 'Recover Your Account',
}

export default function RecoverAccountRoute() {
  return <RecoverPage />
}
