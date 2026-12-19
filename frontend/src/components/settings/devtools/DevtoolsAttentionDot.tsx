import { attentionDot } from './DevtoolsAttentionDot.css'

export const DEVTOOLS_ATTENTION_DESCRIPTION = 'Developer tools need attention'

export function DevtoolsAttentionDot() {
  return <span class={attentionDot} data-testid="devtools-attention" aria-hidden="true" />
}
