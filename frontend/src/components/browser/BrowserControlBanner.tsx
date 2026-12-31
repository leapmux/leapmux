import type { LucideIcon } from 'lucide-solid'
import type { Component, JSX } from 'solid-js'
import type { Tab } from '~/stores/tab.types'
import Hand from 'lucide-solid/icons/hand'
import Undo2 from 'lucide-solid/icons/undo-2'
import { createEffect, Show } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { Icon } from '~/components/common/Icon'
import { Spinner } from '~/components/common/Spinner'
import { Tooltip } from '~/components/common/Tooltip'
import { BrowserController } from '~/generated/proto/leapmux/v1/browser_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { tabDisplayLabel } from '~/stores/tab.helpers'
import * as styles from './BrowserPane.css'

/**
 * The name of an agent or terminal tab in a handoff or activity entry: the provider and the tab's title (`Claude Code · fix-auth`), or the
 * terminal's label (`Terminal · zsh`, or `Terminal` for a terminal with no
 * title). Undefined for no tab.
 */
export function browserActorLabel(tab: Tab | undefined): string | undefined {
  if (!tab)
    return undefined
  switch (tab.type) {
    case TabType.AGENT: {
      const provider = agentProviderLabel(tab.agentProvider)
      const label = tab.title || tab.cachedTitle
      return label
        ? `${provider} · ${label}`
        : provider
    }
    case TabType.TERMINAL:
      // With no title of either kind, the display label is "Terminal" itself.
      return tab.title || tab.ptyTitle || tab.cachedTitle
        ? `Terminal · ${tabDisplayLabel(tab)}`
        : 'Terminal'
    default:
      return tabDisplayLabel(tab)
  }
}

/** An agent's hand-off request, as the banner states it. */
export interface BrowserHandoffRequest {
  /** The agent that asked; undefined when this client does not know its tab. */
  agentName: string | undefined
  message: string
}

export interface BrowserControlBannerProps {
  /** Who controls the tab; UNSPECIFIED before the stream answers, which shows no banner. */
  controller: BrowserController
  /** The element picker runs: the user's banner says how to pick, and how to stop. */
  picking: boolean
  /**
   * The window of the active page is shown on the Worker's display: the
   * banner says where input goes. Absent is false.
   */
  windowShown?: boolean | undefined
  /** Why neither button can act, such as an archived workspace. Undefined while they can. */
  disabledReason: string | undefined
  handBackDisabledReason?: string | undefined
  handBackTarget?: string | undefined
  /** A control change is on its way: the button waits for it. */
  busy: boolean
  onTakeControl: () => void
  onHandBack: () => void
  /** The Take Control button, so a press on the page while an agent controls can focus it. */
  takeControlRef?: (el: HTMLButtonElement) => void
  /** The agent that asked, by name, and its message. */
  handoff?: BrowserHandoffRequest | undefined
  /** True when the tab runs in hermetic offline artifact preview mode. */
  offline?: boolean | undefined
  /** A line below the state, such as a dialog that waits for the agent. */
  children?: JSX.Element
}

/** The banner's one button: Take Control or Hand Back. */
const ControlButton: Component<{
  label: string
  accessibleLabel?: string | undefined
  icon: LucideIcon
  testId: string
  disabledReason: string | undefined
  busy: boolean
  onClick: () => void
  buttonRef?: ((el: HTMLButtonElement) => void) | undefined
}> = (props) => {
  let buttonEl: HTMLButtonElement | undefined
  createEffect(() => {
    const ref = props.buttonRef
    if (ref && buttonEl)
      ref(buttonEl)
  })
  return (
    // `''` rather than undefined: `Tooltip` decides by truthiness, and the empty
    // string is its spelling for "nothing to show".
    <Tooltip text={props.disabledReason ?? ''}>
      <button
        type="button"
        class={`outline small ${styles.labeledButton}`}
        data-testid={props.testId}
        aria-label={props.accessibleLabel}
        disabled={props.disabledReason !== undefined || props.busy}
        onClick={() => props.onClick()}
        ref={(el) => {
          buttonEl = el
          props.buttonRef?.(el)
        }}
      >
        <Show when={props.busy} fallback={<Icon icon={props.icon} size="sm" />}>
          <Spinner size="sm" />
        </Show>
        {props.label}
      </button>
    </Tooltip>
  )
}

function agentLine(windowShown: boolean): string {
  return windowShown
    ? 'Agents control this browser. The window ignores input.'
    : 'Agents control this browser'
}

/** The user's line of the banner, while the picker does not run. */
function userLine(windowShown: boolean): string {
  return windowShown
    ? 'You control this browser, in the pane or its window. Agents wait.'
    : 'You control this browser. Agents wait.'
}

/**
 * Who controls a Browser tab, and the one button that changes it.
 *
 * - Agents control the browser. The button offers **Take Control**.
 *   Viewers watch, and the page area forwards no input. While the window of
 *   the page is shown on the Worker's display, the line also says that input
 *   there is ignored.
 * - The user controls: "You control this browser. Agents wait.", with
 *   **Hand Back**. The Worker refuses agent page input until then. While
 *   the window is shown, the line says that the user acts in the pane or the
 *   window. While the element picker runs, the banner says how to pick
 *   instead; the picker took control for the user, and Hand Back stops it
 *   too. When an agent handed control over to ask for help, such as a
 *   sign-in, its request shows above that line until the user hands back.
 *
 * Control is an explicit act: no click on the page takes it, so a user who
 * clicks to focus the pane never interrupts the agent.
 */
export const BrowserControlBanner: Component<BrowserControlBannerProps> = (props) => {
  const isAgent = () => props.controller === BrowserController.AGENT
  const isUser = () => props.controller === BrowserController.USER

  return (
    <Show when={isAgent() || isUser()}>
      <div
        class={styles.banner}
        role="status"
        data-testid="browser-control-banner"
        data-controller={isAgent()
          ? 'agent'
          : 'user'}
      >
        <Show when={isUser() && props.handoff}>
          {handoff => (
            <div class={styles.handoffLine} data-testid="browser-handoff">
              <Icon icon={Hand} size="sm" aria-hidden="true" />
              <span>{`${handoff().agentName ?? 'An agent'} asks: "${handoff().message}"`}</span>
            </div>
          )}
        </Show>
        <div class={styles.bannerRow}>
          <span class={styles.bannerText}>
            <Show when={isAgent()}>
              <span class={styles.agentDot} aria-hidden="true" />
            </Show>
            {isAgent()
              ? agentLine(props.windowShown === true)
              : props.picking
                ? 'Click an element to select it. Esc cancels.'
                : userLine(props.windowShown === true)}
            <Show when={props.offline}>
              <span class={`badge compact ${styles.offlineBadge}`} data-variant="secondary" data-testid="browser-offline-badge">Offline preview</span>
            </Show>
          </span>
          <ControlButton
            label={isAgent()
              ? 'Take Control'
              : 'Hand Back'}
            icon={isAgent()
              ? Hand
              : Undo2}
            testId={isAgent()
              ? 'browser-take-control'
              : 'browser-hand-back'}
            disabledReason={props.disabledReason ?? (isUser() ? props.handBackDisabledReason : undefined)}
            accessibleLabel={isUser() && props.handBackTarget ? `Hand back to ${props.handBackTarget}` : undefined}
            busy={props.busy}
            onClick={() => (isAgent()
              ? props.onTakeControl()
              : props.onHandBack())}
            buttonRef={isAgent()
              ? props.takeControlRef
              : undefined}
          />
        </div>
        {props.children}
      </div>
    </Show>
  )
}
