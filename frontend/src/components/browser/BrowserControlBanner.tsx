import type { LucideIcon } from 'lucide-solid'
import type { Component, JSX } from 'solid-js'
import type { Tab } from '~/stores/tab.types'
import Hand from 'lucide-solid/icons/hand'
import Undo2 from 'lucide-solid/icons/undo-2'
import { Match, Show, Switch } from 'solid-js'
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
      return tab.title
        ? `${provider} · ${tab.title}`
        : provider
    }
    case TabType.TERMINAL:
      // With no title of either kind, the display label is "Terminal" itself.
      return tab.title || tab.ptyTitle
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
  /** A control change is on its way: the button waits for it. */
  busy: boolean
  onTakeControl: () => void
  onHandBack: () => void
  /** The Take control button, so a press on the page while an agent controls can focus it. */
  takeControlRef?: (el: HTMLButtonElement) => void
  /**
   * The agent's hand-off request (`leapmux browser handoff`): the agent that
   * asked, by name, and its message. The banner shows it while the user
   * controls, which the hand-off made so. Undefined while none is open.
   */
  handoff?: BrowserHandoffRequest | undefined
  /** A line below the state, such as a dialog that waits for the agent. */
  children?: JSX.Element
}

/** The banner's one button: Take control or Hand back. */
const ControlButton: Component<{
  label: string
  icon: LucideIcon
  testId: string
  disabledReason: string | undefined
  busy: boolean
  onClick: () => void
  buttonRef?: ((el: HTMLButtonElement) => void) | undefined
}> = props => (
  // `''` rather than undefined: `Tooltip` decides by truthiness, and the empty
  // string is its spelling for "nothing to show".
  <Tooltip text={props.disabledReason ?? ''}>
    <button
      type="button"
      class={`outline small ${styles.labeledButton}`}
      data-testid={props.testId}
      disabled={props.disabledReason !== undefined || props.busy}
      onClick={() => props.onClick()}
      ref={el => props.buttonRef?.(el)}
    >
      <Show when={props.busy} fallback={<Icon icon={props.icon} size="sm" />}>
        <Spinner size="sm" />
      </Show>
      {props.label}
    </button>
  </Tooltip>
)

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
 * - Agents control the browser. The button offers **Take control**.
 *   Viewers watch, and the page area forwards no input. While the window of
 *   the page is shown on the Worker's display, the line also says that input
 *   there is ignored.
 * - The user controls: "You control this browser. Agents wait.", with
 *   **Hand back**. The Worker refuses agent page input until then. While
 *   the window is shown, the line says that the user acts in the pane or the
 *   window. While the element picker runs, the banner says how to pick
 *   instead; the picker took control for the user, and Hand back stops it
 *   too. When an agent handed control over to ask for help, such as a
 *   sign-in, its request shows above that line until the user hands back.
 *
 * Control is an explicit act: no click on the page takes it, so a user who
 * clicks to focus the pane never interrupts the agent.
 */
export const BrowserControlBanner: Component<BrowserControlBannerProps> = props => (
  <Switch>
    <Match when={props.controller === BrowserController.AGENT}>
      <div class={styles.banner} role="status" data-testid="browser-control-banner" data-controller="agent">
        <div class={styles.bannerRow}>
          <span class={styles.bannerText}>
            <span class={styles.agentDot} aria-hidden="true" />
            {agentLine(props.windowShown === true)}
          </span>
          <ControlButton
            label="Take control"
            icon={Hand}
            testId="browser-take-control"
            disabledReason={props.disabledReason}
            busy={props.busy}
            onClick={() => props.onTakeControl()}
            buttonRef={props.takeControlRef}
          />
        </div>
        {props.children}
      </div>
    </Match>
    <Match when={props.controller === BrowserController.USER}>
      <div class={styles.banner} role="status" data-testid="browser-control-banner" data-controller="user">
        <Show when={props.handoff}>
          {handoff => (
            <div class={styles.handoffLine} data-testid="browser-handoff">
              <Icon icon={Hand} size="sm" aria-hidden="true" />
              <span>{`${handoff().agentName ?? 'An agent'} asks: "${handoff().message}"`}</span>
            </div>
          )}
        </Show>
        <div class={styles.bannerRow}>
          <span class={styles.bannerText}>
            {props.picking
              ? 'Click an element to select it. Esc cancels.'
              : userLine(props.windowShown === true)}
          </span>
          <ControlButton
            label="Hand back"
            icon={Undo2}
            testId="browser-hand-back"
            disabledReason={props.disabledReason}
            busy={props.busy}
            onClick={() => props.onHandBack()}
          />
        </div>
        {props.children}
      </div>
    </Match>
  </Switch>
)
