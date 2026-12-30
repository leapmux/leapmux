import type { Component } from 'solid-js'
import PauseCircle from 'lucide-solid/icons/circle-pause'
import { Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { AgentInputQueuePauseReason } from '~/generated/proto/leapmux/v1/agent_pb'
import { srOnly } from '~/styles/shared.css'
import * as styles from './AgentInputQueuePauseBanner.css'

/**
 * Why the queue stopped, in one sentence for each reason.
 *
 * `satisfies Record<...>` requires a sentence for every pause reason.
 * Automatic pauses need an explanation even when the user pressed nothing.
 *
 * A sentence states only what the Worker knows. No reason says who caused the
 * pause: another agent can interrupt this one with the CLI, and LeapMux also
 * restarts for an update, a crash, or a reboot. So no sentence blames the user.
 *
 * `UNSPECIFIED` reads as the manual case on purpose. A Worker that sends it has
 * told us nothing, and inventing a cause is worse than describing the state.
 */
const PAUSE_SENTENCES = {
  [AgentInputQueuePauseReason.UNSPECIFIED]: 'Queue paused. New messages wait here until you resume.',
  [AgentInputQueuePauseReason.MANUAL]: 'Queue paused. New messages wait here until you resume.',
  [AgentInputQueuePauseReason.INTERRUPTED]: 'Queue paused because the agent was interrupted.',
  [AgentInputQueuePauseReason.AGENT_STOPPED]: 'Queue paused because the agent stopped.',
  [AgentInputQueuePauseReason.DELIVERY_FAILED]: 'Queue paused because an input did not reach the agent.',
  [AgentInputQueuePauseReason.DELIVERY_UNCERTAIN]: 'Queue paused because an input may not have reached the agent.',
  [AgentInputQueuePauseReason.STORE_FAULT]: 'Queue paused because the Worker could not read its own data. Resume to try again.',
  [AgentInputQueuePauseReason.PROCESS_RECOVERY]: 'Queued input is waiting for login recovery.',
  [AgentInputQueuePauseReason.WORKER_RESTARTED]: 'Queue paused because LeapMux restarted while the agent worked.',
  [AgentInputQueuePauseReason.RUN_ENDED]: 'This run has ended. Send a message to continue it.',
} satisfies Record<AgentInputQueuePauseReason, string>

/**
 * The sentence for a reason, including one this build does not know.
 *
 * A Worker ahead of this client sends an enum number the table has no key for,
 * and protobuf-es passes that number through unchanged. `UNSPECIFIED` is
 * already the "the Worker told us nothing" bucket, so the fallback points
 * there rather than at a second reason that happens to read the same.
 */
export function pauseSentence(reason: AgentInputQueuePauseReason): string {
  return PAUSE_SENTENCES[reason] ?? PAUSE_SENTENCES[AgentInputQueuePauseReason.UNSPECIFIED]
}

export interface AgentInputQueuePauseBannerProps {
  paused: boolean
  reason: AgentInputQueuePauseReason
  /** How many inputs wait in the queue. An ended run has nothing to resume without one. */
  waitingInputs: number
  /** A resume RPC is in flight, so the button refuses a second press. */
  busy?: boolean
  onResume?: () => void
  recoveryRequired?: boolean
  providerLabel?: string
  onRecover?: (() => void) | undefined
  onFailover?: (() => void) | undefined
}

/**
 * ONE node carries the sentence, and it is ALWAYS mounted. A live region that
 * appears together with its content announces nothing on several screen
 * readers, and several pause reasons arrive with no user action to
 * explain them -- so the region cannot wait for the pause. A SECOND node
 * holding the same sentence is equally wrong: a screen reader then announces
 * the sentence twice, and every lookup that matches on that text resolves two
 * elements. So the class swaps instead. While the queue runs the region is
 * `srOnly`, which is `position: absolute` and therefore out of `inputArea`'s
 * flex flow, so it opens no gap; once the queue pauses the same node becomes
 * the visible banner.
 */
export const AgentInputQueuePauseBanner: Component<AgentInputQueuePauseBannerProps> = (props) => {
  const recovery = () => props.recoveryRequired || (props.paused && props.reason === AgentInputQueuePauseReason.PROCESS_RECOVERY)
  const visible = () => props.paused || recovery()
  const canResume = () => props.reason !== AgentInputQueuePauseReason.RUN_ENDED || props.waitingInputs > 0
  const sentence = () => {
    const reason = props.paused
      ? pauseSentence(props.reason)
      : ''
    if (!recovery() || props.reason === AgentInputQueuePauseReason.PROCESS_RECOVERY)
      return reason
    return [reason, `${props.providerLabel || 'The agent'} needs login recovery.`].filter(Boolean).join(' ')
  }
  return (
    <div
      class={visible()
        ? styles.banner
        : srOnly}
      role="status"
      aria-live="polite"
      data-testid={visible()
        ? 'queue-pause-banner'
        : undefined}
    >
      <Show when={visible()}>
        <Icon icon={PauseCircle} size="xs" class={styles.icon} />
        <span class={styles.text}>{sentence()}</span>
        <Show when={recovery() && props.onFailover}>
          <button class={`outline ${styles.resume}`} type="button" onClick={() => props.onFailover?.()}>Failover…</button>
        </Show>
        <Show when={recovery() || canResume()}>
          <button
            class={recovery() ? styles.resume : `outline ${styles.resume}`}
            type="button"
            disabled={props.busy || (recovery() && !props.onRecover)}
            onClick={() => recovery()
              ? props.onRecover?.()
              : props.onResume?.()}
            data-testid="queue-pause-banner-resume"
          >
            {recovery()
              ? 'Recover Login'
              : 'Resume'}
          </button>
        </Show>
      </Show>
    </div>
  )
}
