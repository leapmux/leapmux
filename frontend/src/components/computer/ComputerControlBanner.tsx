import type { LucideIcon } from 'lucide-solid'
import type { Component, JSX } from 'solid-js'
import type { ComputerSessionView } from './computerSessionView'
import type { ComputerState } from '~/generated/proto/leapmux/v1/computer_pb'
import EyeOff from 'lucide-solid/icons/eye-off'
import Hand from 'lucide-solid/icons/hand'
import ShieldAlert from 'lucide-solid/icons/shield-exclamation-point'
import Undo2 from 'lucide-solid/icons/undo-2'
import { Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import {
  ComputerBlockedReason,
  ComputerController,
  ComputerSessionStatus,
} from '~/generated/proto/leapmux/v1/computer_pb'
import { asSentence } from '~/lib/asSentence'
import * as styles from './ComputerPane.css'

export interface ComputerControlBannerProps {
  state: ComputerState | undefined
  session: ComputerSessionView
  picking: boolean
  busy: boolean
  /** The tab has an agent that can take the control. */
  agentBound: boolean
  boundAgentName: string | undefined
  onTakeControl: () => void
  onHandBack: (sessionGeneration: bigint) => void
  onTogglePrivateEntry: (nextPrivateEntry: boolean) => void
  takeControlRef?: (el: HTMLButtonElement) => void
}

export function blockedReasonHeadline(reason: ComputerBlockedReason): string {
  switch (reason) {
    case ComputerBlockedReason.POLICY_DISABLED:
      return 'Paused because Computer Use was disabled on this Worker'
    case ComputerBlockedReason.COMPANION_DISCONNECTED:
      return 'Paused because LeapMux Computer Use disconnected'
    case ComputerBlockedReason.LOCAL_KILL_SWITCH:
      return 'Paused by the local stop shortcut'
    case ComputerBlockedReason.PRIVATE_ENTRY:
      return 'Paused while Private Entry starts or ends'
    default:
      // SESSION_AUTHORITY_LOST has many causes, such as a failover of the agent or a new layout of
      // the displays. The message of the state gives the cause, and the banner shows it below.
      return 'Paused until you hand back control'
  }
}

interface BannerButtonProps {
  'icon': LucideIcon
  'data-testid': string
  /** A request for the control runs. */
  'busy': boolean
  /** Why the button does nothing now; undefined while it works. */
  'disabledReason': string | undefined
  /** What the button does, when its label does not say enough. */
  'hint'?: string
  'aria-pressed'?: boolean
  'solid'?: boolean
  'ref'?: ((el: HTMLButtonElement) => void) | undefined
  'onClick': () => void
  'children': JSX.Element
}

const BannerButton: Component<BannerButtonProps> = props => (
  <Tooltip text={props.disabledReason ?? props.hint ?? ''}>
    <button
      type="button"
      class={`${props.solid ? '' : 'outline '}small ${styles.labeledButton}`}
      data-testid={props['data-testid']}
      aria-pressed={props['aria-pressed']}
      disabled={props.disabledReason !== undefined || props.busy}
      ref={el => props.ref?.(el)}
      onClick={() => props.onClick()}
    >
      <Show when={props.busy} fallback={<Icon icon={props.icon} size="sm" />}>
        <Spinner size="sm" />
      </Show>
      {props.children}
    </button>
  </Tooltip>
)

export const ComputerControlBanner: Component<ComputerControlBannerProps> = (props) => {
  const status = () => props.session.status
  const controller = () => props.session.controller
  const generation = () => props.session.sessionGeneration
  const privateEntry = () => props.session.privateEntry
  const blockedReason = () => props.state?.blockedReason ?? ComputerBlockedReason.UNSPECIFIED
  const awaitingHandback = () => status() === ComputerSessionStatus.AWAITING_HANDBACK
  const resumeDisabledReason = () => props.session.resumeDisabledReason
  const controlMutationReason = () => props.session.controlDisabledReason

  const viewerControls = () => controller() === ComputerController.VIEWER && props.session.viewerOwnsControl
  const canTakeControl = () => controller() !== ComputerController.UNSPECIFIED && !viewerControls()
  const takeControlReason = () => controlMutationReason() ?? (privateEntry()
    ? 'Wait for the controlling viewer to exit Private Entry.'
    : undefined)
  /** What the end of a pause does. The line above the button says why the session paused. */
  const resumeHint = () => {
    if (props.session.observeOnly)
      return 'Show the desktop again.'
    if (props.agentBound)
      return `Show the desktop again, and give control to ${props.boundAgentName ?? 'the agent in To:'}.`
    return props.session.idleController === ComputerController.NOBODY
      ? 'Show the desktop again. Nobody has control then.'
      : 'Show the desktop again. The local user has control then.'
  }
  /** An agent asked for help, and it waits until the user gives it the control. */
  const agentAsks = () => Boolean(props.state?.handoffMessage)
  // On a virtual desktop, the agent starts by itself, except after its request for help.
  const canResumeAgent = () => controller() === ComputerController.LOCAL
    || (controller() === ComputerController.NOBODY && agentAsks())
  /** Who can act on a virtual desktop that nobody controls. */
  const whoCanStart = () => {
    if (props.session.observeOnly)
      return 'This Worker permits only viewing.'
    if (agentAsks())
      return 'The agent waits for you.'
    return props.agentBound
      ? 'The agent can start at any time.'
      : 'Take control, or choose an agent.'
  }
  const resumeAgentReason = () => controlMutationReason() ?? (props.agentBound
    ? undefined
    : 'Choose the agent in To: first.')

  const controllerSlug = () => {
    if (awaitingHandback())
      return 'awaiting-handback'
    switch (controller()) {
      case ComputerController.AGENT:
        return 'agent'
      case ComputerController.VIEWER:
        return 'viewer'
      case ComputerController.LOCAL:
        return 'local'
      case ComputerController.NOBODY:
        return 'nobody'
      default:
        return 'unknown'
    }
  }

  const canShow = () => {
    const s = status()
    return s === ComputerSessionStatus.ACTIVE
      || s === ComputerSessionStatus.READY
      || s === ComputerSessionStatus.AWAITING_HANDBACK
  }

  return (
    <Show when={canShow()}>
      <div
        class={awaitingHandback()
          ? `${styles.banner} ${styles.bannerBlocked}`
          : privateEntry()
            ? `${styles.banner} ${styles.bannerPrivate}`
            : styles.banner}
        role="status"
        data-testid="computer-control-banner"
        data-controller={controllerSlug()}
        data-private-entry={privateEntry() ? 'true' : 'false'}
        data-session-generation={generation().toString()}
      >
        <Show when={props.state?.handoffMessage}>
          {msg => (
            <div class={styles.handoffLine} data-testid="computer-handoff-banner">
              <Icon icon={Hand} size="sm" aria-hidden="true" />
              <span>{`${props.boundAgentName ?? 'An agent'} asks: "${msg()}"`}</span>
            </div>
          )}
        </Show>

        <Show
          when={awaitingHandback()}
          fallback={(
            <div class={styles.bannerRow}>
              <span class={styles.bannerText}>
                <Show when={controller() === ComputerController.AGENT}>
                  <span class={styles.agentDot} aria-hidden="true" />
                  <span>
                    {props.boundAgentName
                      ? `${props.boundAgentName} controls this computer.`
                      : 'An agent controls this computer.'}
                  </span>
                </Show>

                <Show when={controller() === ComputerController.VIEWER}>
                  <Show when={privateEntry()}>
                    <Icon icon={EyeOff} size="sm" aria-hidden="true" />
                  </Show>
                  <span>
                    {props.session.viewerOwnsControl
                      ? props.picking
                        ? 'Point & Ask active — click an element or drag a region. Esc cancels.'
                        : privateEntry()
                          ? 'Private Entry active — recording, audio, and agent reads are off.'
                          : 'You control this computer. Agents wait.'
                      : privateEntry()
                        ? 'Another viewer is in Private Entry.'
                        : 'Another viewer controls this computer.'}
                  </span>
                </Show>

                <Show when={controller() === ComputerController.LOCAL}>
                  <span class={styles.localDot} aria-hidden="true" />
                  <span>Local user controls this computer. Remote actions are paused.</span>
                </Show>

                <Show when={controller() === ComputerController.NOBODY}>
                  <span class={styles.nobodyDot} aria-hidden="true" />
                  <span>{`Nobody controls this virtual desktop. ${whoCanStart()}`}</span>
                </Show>
              </span>

              <div class={styles.bannerActions}>
                <Show when={canTakeControl()}>
                  <BannerButton
                    icon={Hand}
                    data-testid="computer-take-control"
                    busy={props.busy}
                    disabledReason={takeControlReason()}
                    ref={props.takeControlRef}
                    onClick={props.onTakeControl}
                  >
                    Take Control
                  </BannerButton>
                </Show>

                <Show when={viewerControls()}>
                  <BannerButton
                    icon={EyeOff}
                    data-testid="computer-private-entry-toggle"
                    busy={props.busy}
                    disabledReason={controlMutationReason()}
                    hint={privateEntry()
                      ? 'Exit Private Entry and resume normal session rules'
                      : 'Enter Private Entry: hides the desktop from other viewers, ends the recording, and stops audio and agent reads'}
                    aria-pressed={privateEntry()}
                    onClick={() => props.onTogglePrivateEntry(!privateEntry())}
                  >
                    {privateEntry() ? 'Exit Private Entry' : 'Private Entry'}
                  </BannerButton>
                  <BannerButton
                    icon={Undo2}
                    data-testid="computer-hand-back"
                    busy={props.busy}
                    disabledReason={controlMutationReason()}
                    onClick={() => props.onHandBack(generation())}
                  >
                    Hand Back
                  </BannerButton>
                </Show>

                <Show when={canResumeAgent()}>
                  <BannerButton
                    icon={Undo2}
                    data-testid="computer-resume-agent"
                    busy={props.busy}
                    disabledReason={resumeAgentReason()}
                    onClick={() => props.onHandBack(generation())}
                  >
                    Resume Agent
                  </BannerButton>
                </Show>
              </div>
            </div>
          )}
        >
          <div class={styles.bannerRow} data-testid="computer-blocked-banner" data-blocked-reason={String(blockedReason())}>
            <span class={styles.bannerText}>
              <Icon icon={ShieldAlert} size="sm" aria-hidden="true" />
              <span>{blockedReasonHeadline(blockedReason())}</span>
            </span>
            <div class={styles.bannerActions}>
              <BannerButton
                icon={Undo2}
                data-testid="computer-explicit-handback"
                busy={props.busy}
                disabledReason={resumeDisabledReason()}
                hint={resumeHint()}
                solid
                onClick={() => props.onHandBack(generation())}
              >
                {props.session.observeOnly ? 'Resume Viewing' : 'Hand Back / Resume'}
              </BannerButton>
            </div>
          </div>
          <Show when={props.state?.blockedMessage}>
            {msg => <p class={styles.blockedDetail} data-testid="computer-blocked-message">{asSentence(msg())}</p>}
          </Show>
        </Show>
      </div>
    </Show>
  )
}
