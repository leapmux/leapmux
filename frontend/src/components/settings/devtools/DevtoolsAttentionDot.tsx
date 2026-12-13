import { statusDot } from '~/styles/shared.css'
import { statusDotWarning } from '~/styles/statusDot.css'

export const DEVTOOLS_ATTENTION_DESCRIPTION = 'Developer tools need attention'

export function DevtoolsAttentionDot() {
  return <span class={`${statusDot} ${statusDotWarning}`} data-testid="devtools-attention" aria-hidden="true" />
}
