import Info from 'lucide-solid/icons/info'
import { createSignal, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { srOnly } from '~/styles/shared.css'
import * as css from './FailedTurnFailoverBanner.css'

export function FailedTurnFailoverBanner(props: {
  agentId: string
  failedTurnSeq?: bigint | undefined
  failedTurnSummary?: string | undefined
  startupFailed?: boolean | undefined
  recoveryRequired?: boolean | undefined
  onFailover?: (() => void) | undefined
}) {
  const [dismissed, setDismissed] = createSignal<ReadonlySet<string>>(new Set())
  const identity = () => `${props.agentId}:${props.startupFailed ? 'startup' : props.failedTurnSeq ?? 0n}`
  const visible = () => props.onFailover && !props.recoveryRequired
    && (props.startupFailed || (props.failedTurnSeq ?? 0n) > 0n)
    && !dismissed().has(identity())
  return (
    <div class={visible() ? css.banner : srOnly} role="status" aria-live="polite" data-testid={visible() ? 'failed-turn-failover-banner' : undefined}>
      <Show when={visible()}>
        <Icon icon={Info} size="xs" class={css.icon} />
        <span class={css.text}>{`${props.failedTurnSummary || 'The last turn failed.'} Continue this tab on another provider?`}</span>
        <div class={css.actions}>
          <button type="button" class={`outline ${css.button}`} onClick={() => setDismissed(previous => new Set([...previous, identity()]))}>Dismiss</button>
          <button type="button" class={`outline ${css.failover}`} onClick={() => props.onFailover?.()}>Failover…</button>
        </div>
      </Show>
    </div>
  )
}
