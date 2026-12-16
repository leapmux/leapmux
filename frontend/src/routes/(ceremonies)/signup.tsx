import type { CeremonyConfig } from '~/routes/(ceremonies)'
import { SignupPage } from '~/components/common/SignupPage'

export const ceremonyConfig: CeremonyConfig = {
  gate: 'redirect',
  title: 'Sign Up',
}

export default function SignupRoute() {
  return <SignupPage />
}
