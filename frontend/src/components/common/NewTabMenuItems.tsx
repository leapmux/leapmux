import type { Component } from 'solid-js'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { WorkerBrowserInfo } from '~/stores/workerBrowserInfo.store'
import Globe from 'lucide-solid/icons/globe'
import Monitor from 'lucide-solid/icons/monitor'
import { createMemo, For, Show } from 'solid-js'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DropdownMenuItemContent } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { PROVIDER_DISPLAY_ORDER } from '~/generated/contracts/providers'
import { getShortcutHintsText } from '~/lib/shortcuts/display'
import { menuSectionHeader } from '~/styles/shared.css'
import * as styles from './NewTabMenuItems.css'

export interface NewTabMenuItemsProps {
  /**
   * Every agent provider the TARGET worker reports. The icon row is absent
   * while this is empty or undefined -- an empty row would take a gap slot in
   * the menu and say nothing.
   */
  availableProviders?: AgentProvider[]
  /** Every shell the target worker reports, one menu item each. */
  availableShells?: string[]
  /** Which of `availableShells` the worker starts by default, if any. */
  defaultShell?: string
  /** Open an agent with this provider now, without a dialog. */
  onNewAgent: (provider: AgentProvider) => void
  /** Open the Agent launcher with the fields set for the target. */
  onNewAgentAdvanced: () => void
  /** Open a terminal with this shell now, without a dialog. */
  onNewTerminalWithShell: (shell: string) => void
  /** Open the Terminal launcher with the fields set for the target. */
  onNewTerminalAdvanced: () => void
  /**
   * Open the Browser launcher even when only one Worker is online.
   */
  onNewBrowser: () => void
  /**
   * Open the Computer launcher for this Worker and location.
   */
  onNewComputer: () => void
  /**
   * The target Worker's browser availability. The Browser item is disabled when it reports that the
   * Worker cannot run one, or that `--browser-enabled` turns them off. Absent
   * while the info has not arrived, which leaves the item enabled: the tab
   * itself then states the Worker's answer.
   */
  browserInfo?: WorkerBrowserInfo | undefined
  /**
   * Show the app-level keyboard-shortcut hints on the items that open a launcher.
   *
   * True only where the items act on the CURRENT tab context, which is what
   * those shortcuts do. A branch row's menu acts on that branch instead, so a
   * hint there would suggest a shortcut for a different location.
   */
  shortcuts?: boolean
  /**
   * Why every item here is unusable, or undefined when they are usable.
   *
   * ONE reason for the whole block, because every item needs the same thing:
   * the Worker the agent or the terminal would run on. The reason goes through
   * `<Tooltip>`, which works on a disabled control and leaves each item its own
   * accessible name -- a `title` this long BECOMES the name instead.
   */
  disabledReason?: string
}

/**
 * Why a Worker cannot open a Browser tab, or undefined when it can or when its
 * availability is unknown.
 *
 * `browserEnabled` false wins: the Worker's owner turned Browser tabs off, so
 * whether a browser could run there is moot.
 */
export function browserUnavailableReason(info: WorkerBrowserInfo | undefined): string | undefined {
  if (info?.browserEnabled === false)
    return info.browserReason || 'Browser tabs are turned off on this Worker (--browser-enabled=false).'
  if (info?.browserAvailable === false)
    return info.browserReason || 'This Worker cannot run a browser.'
  return undefined
}

/**
 * Resolve the effective `browserInfo` for a new-tab menu's Browser item.
 *
 * When the target Worker cannot host a browser, the item stays enabled if
 * another online Worker can host one (or has not reported yet), because
 * clicking Browser opens the launcher where the user can pick that
 * host Worker. Only disable when no online Worker can host a browser.
 */
export function resolveBrowserMenuInfo(
  targetWorkerId: string,
  onlineWorkerIds: readonly string[],
  readBrowserInfo: (workerId: string) => WorkerBrowserInfo | undefined,
): WorkerBrowserInfo | undefined {
  const targetInfo = readBrowserInfo(targetWorkerId)
  if (!browserUnavailableReason(targetInfo))
    return targetInfo
  const others = onlineWorkerIds.filter(id => id !== '' && id !== targetWorkerId)
  if (others.length === 0)
    return targetInfo
  for (const id of others) {
    if (!browserUnavailableReason(readBrowserInfo(id)))
      return undefined
  }
  return {
    browserAvailable: false,
    browserReason: 'No online Worker can run a browser.',
  }
}

/**
 * The `Agents`, `Terminals`, `Browser` and `Computer` sections of a new-tab menu.
 *
 * Three menus render this:
 * - The tab bar's `+` / overflow menu, which opens a tab at the current tab's
 *   working directory.
 * - The branch context menu, which opens one at that branch's checkout.
 * - The repository context menu, which opens one at one checkout of that
 *   repository.
 *
 * The sections used to be the tab bar's private closure, so a menu that copied
 * them would have been a second copy to keep in step.
 *
 * The component is presentational. It fetches neither the two lists nor the
 * Worker's browser facts, and it does not decide where the new tab lands: the
 * caller resolves all of these for the worker it means.
 */
export const NewTabMenuItems: Component<NewTabMenuItemsProps> = (props) => {
  const providers = createMemo(() => {
    const available = new Set(props.availableProviders)
    return PROVIDER_DISPLAY_ORDER.filter(provider => available.has(provider))
  })
  const disabled = () => Boolean(props.disabledReason)
  // The block's own reason first: an unreachable Worker answers nothing about
  // its browser either.
  const browserDisabledReason = () => props.disabledReason ?? browserUnavailableReason(props.browserInfo)

  // Spread-ready shortcut hints, read ONCE each: `getShortcutHintsText`
  // answers undefined when the command has no binding, and the spread keeps
  // `detail` absent then -- the row carries no empty trailing note. A second
  // call beside the first could not be narrowed.
  const detailProps = (commandId: string) => {
    const hints = props.shortcuts
      ? getShortcutHintsText(commandId)
      : undefined
    return hints !== undefined
      ? { detail: hints }
      : {}
  }

  return (
    <>
      <li class={menuSectionHeader}>Agents</li>
      <Show when={providers().length}>
        <li class={styles.providerIconsRow}>
          <For each={providers()}>
            {/* `ariaLabel`, because the button holds a glyph and no text.
                Without it a screen reader announces an unnamed button.

                The label is its own STRING and never `true`. `text` becomes the
                blocked REASON once the worker goes offline, and `ariaLabel`
                that reuses `text` would make that sentence the button's name --
                the exact failure `title` is banned for. Two separate strings
                keep the name a name and leave the reason to the description
                that `<Tooltip>` publishes for a disabled control. */}
            {provider => (
              <Tooltip
                ariaLabel={`New ${agentProviderLabel(provider)} Agent`}
                text={props.disabledReason ?? `New ${agentProviderLabel(provider)} Agent`}
              >
                <button
                  type="button"
                  class={styles.providerButton}
                  data-testid={`menu-new-agent-${provider}`}
                  disabled={disabled()}
                  onClick={() => props.onNewAgent(provider)}
                >
                  <AgentProviderIcon provider={provider} size={16} />
                </button>
              </Tooltip>
            )}
          </For>
        </li>
      </Show>
      <DisabledReasonMenuItem reason={props.disabledReason} onClick={() => props.onNewAgentAdvanced()}>
        <DropdownMenuItemContent
          label="New Agent…"
          {...detailProps('app.newAgent')}
        />
      </DisabledReasonMenuItem>
      <hr />
      <li class={menuSectionHeader}>Terminals</li>
      <DisabledReasonMenuItem reason={props.disabledReason} onClick={() => props.onNewTerminalAdvanced()}>
        <DropdownMenuItemContent
          label="New Terminal…"
          {...detailProps('app.newTerminal')}
        />
      </DisabledReasonMenuItem>
      <For each={props.availableShells ?? []}>
        {shell => (
          <DisabledReasonMenuItem
            reason={props.disabledReason}
            data-testid="menu-new-terminal-shell"
            onClick={() => props.onNewTerminalWithShell(shell)}
          >
            <code>{shell}</code>
            <Show when={shell === props.defaultShell}>
              <span class={styles.shellDefault}>(default)</span>
            </Show>
          </DisabledReasonMenuItem>
        )}
      </For>
      <hr />
      <li class={menuSectionHeader}>Browser</li>
      <DisabledReasonMenuItem
        reason={browserDisabledReason()}
        data-testid="menu-new-browser"
        onClick={() => props.onNewBrowser()}
      >
        <DropdownMenuItemContent
          label={(
            <span class={styles.browserItem}>
              <Icon icon={Globe} size="sm" />
              Browser
            </span>
          )}
          {...detailProps('app.configureBrowserTab')}
        />
      </DisabledReasonMenuItem>
      <hr />
      <li class={menuSectionHeader}>Computer</li>
      <DisabledReasonMenuItem
        reason={props.disabledReason}
        data-testid="menu-new-computer"
        onClick={() => props.onNewComputer()}
      >
        <DropdownMenuItemContent
          label={(
            <span class={styles.browserItem}>
              <Icon icon={Monitor} size="sm" />
              Computer
            </span>
          )}
          {...detailProps('app.configureComputerTab')}
        />
      </DisabledReasonMenuItem>
    </>
  )
}
