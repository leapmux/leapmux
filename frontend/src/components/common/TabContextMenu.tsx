import type { Component } from 'solid-js'
import type { ContextMenuTargetProps, DropdownMenuProps } from '~/components/common/DropdownMenu'
import type { AgentRestartAction, Tab, TabItemOps } from '~/stores/tab.types'
import Bell from 'lucide-solid/icons/bell'
import BellOff from 'lucide-solid/icons/bell-off'
import CornerUpLeft from 'lucide-solid/icons/corner-up-left'
import { createSignal, Show } from 'solid-js'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DropdownMenu, DropdownMenuCheckableItem, DropdownMenuItemContent } from '~/components/common/DropdownMenu'
import { SubMenu } from '~/components/common/SubMenu'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { effectiveTabAttentionMode } from '~/lib/attentionPolicy'
import { optionalProp } from '~/lib/optionalProp'
import { getPrimaryShortcutHintText } from '~/lib/shortcuts/display'
import { isSubagentTab } from '~/stores/tab.helpers'
import { canParentTab, isAgentTab, isTerminalTab } from '~/stores/tab.types'
import { dangerMenuItem } from '~/styles/shared.css'

/**
 * The pop-out / pop-in affordance, when the surface offers one. Declared here in
 * the common layer so this component does not depend on the shell; the
 * tile-level affordance is its subtype -- see `TilePopAction` in
 * ~/components/shell/TileActionsMenu.tsx, which adds the `testId` its own
 * trigger carries.
 */
export interface TabPopAction {
  label: string
  onClick: () => void
}

export interface TabContextMenuProps extends ContextMenuTargetProps {
  'trigger'?: DropdownMenuProps['trigger']
  /** Whether the tab is currently pinned. */
  'pinned'?: boolean
  /** Toggle pinned state on the tab. Omit to hide Pin Tab / Unpin Tab. */
  'onTogglePin'?: () => void
  /** Reveal this tab in the sidebar without selecting it. */
  'onLocate'?: () => void
  /** Start the inline rename. Omit to hide the item. */
  'onRename'?: () => void
  'onChooseParent'?: () => void
  'onDetach'?: () => void
  'onNewWithSameSettings'?: () => void
  'onOpenChild'?: () => void
  'restartAction'?: AgentRestartAction
  'onFork'?: () => void
  'onJumpToSourceAgent'?: () => void
  /** Current per-tab notification mode shown in the Notifications submenu. */
  'attentionMode'?: TabAttentionMode
  /** Whether the tab is an ordinary child tab eligible for `Delegated to Parent`. */
  'canDelegateAttention'?: boolean
  /** Change the tab's notification mode. Omit to hide the Notifications submenu. */
  'onSetAttentionMode'?: (mode: TabAttentionMode) => void
  /** Reopen the most recently closed tab in this workspace. Omit to hide (e.g., archived workspace). */
  'onReopenClosedTab'?: () => void
  /** Whether the workspace has at least one reopenable closed tab. */
  'canReopenClosedTab'?: boolean
  /** Close the tab. Omit to hide the item -- a tab the surface refuses to close has no Close. */
  'onClose'?: () => void
  /** Reason the Close item is disabled (for example, a pinned tab). Renders a disabled Close item with a tooltip. */
  'closeDisabledReason'?: string
  /** A close is already in flight. The item stays visible, so the row's menu does not reshape mid-click. */
  'isClosing'?: boolean
  'pop'?: TabPopAction
  'data-testid'?: string
}

// Both menus act on the clicked tab, which may belong to an inactive workspace.
export function sharedTabMenuActions(tab: Tab, actions: TabItemOps | undefined, archived: boolean | undefined): TabContextMenuProps {
  if (archived || !actions)
    return {}
  const isOrdinary = tab.parentTabId !== undefined
  const attentionMode = effectiveTabAttentionMode(tab)
  const showAttention = Boolean(
    actions.onSetAttentionMode
    && (isAgentTab(tab) || isTerminalTab(tab) || attentionMode !== TabAttentionMode.NORMAL),
  )
  const pinAction: TabContextMenuProps = actions.onTogglePin
    ? {
        pinned: Boolean(tab.pinned),
        onTogglePin: () => actions.onTogglePin?.(tab),
      }
    : {}
  return {
    ...pinAction,
    ...(isOrdinary && {
      ...optionalProp('restartAction', isAgentTab(tab)
        ? actions.restartAction?.(tab)
        : undefined),
      ...(actions.onChooseParent && {
        onChooseParent: () => actions.onChooseParent?.(tab),
      }),
      ...(tab.parentTabId && actions.onDetach && {
        onDetach: () => actions.onDetach?.(tab),
      }),
      ...((isAgentTab(tab) || isTerminalTab(tab)) && actions.onNewWithSameSettings && {
        onNewWithSameSettings: () => actions.onNewWithSameSettings?.(tab),
      }),
      ...(canParentTab(tab) && actions.onOpenChild && {
        onOpenChild: () => actions.onOpenChild?.(tab),
      }),
      ...(isAgentTab(tab) && actions.onFork && {
        onFork: () => actions.onFork?.(tab),
      }),
    }),
    ...(showAttention && {
      attentionMode,
      canDelegateAttention: Boolean(tab.parentTabId) && !isSubagentTab(tab),
      onSetAttentionMode: (mode: TabAttentionMode) => actions.onSetAttentionMode?.(tab, mode),
    }),
  }
}

/**
 * Both the sidebar and tile tab bar open this menu on right-click or long press.
 * The sidebar also supplies a three-dot button beside Close.
 *
 * Renders nothing when no item would appear. A menu that opens empty is worse than
 * a right-click that falls through to the browser's own.
 */
export const TabContextMenu: Component<TabContextMenuProps> = (props) => {
  const [heldRestart, setHeldRestart] = createSignal<AgentRestartAction>()
  const canRestart = () => {
    const held = heldRestart()
    const current = props.restartAction
    return !!held && !!current && held.agentId === current.agentId && held.kind === current.kind
      && !props.isClosing && !held.disabled && !current.disabled
  }
  const hasPrimaryItems = () => Boolean(
    props.onTogglePin
    || props.onRename
    || props.onLocate
    || props.pop
    || props.onNewWithSameSettings
    || props.onOpenChild
    || props.onFork
    || heldRestart()
    || props.onChooseParent
    || props.onDetach
    || props.onJumpToSourceAgent
    || props.onSetAttentionMode,
  )
  const hasAnyItem = () => hasPrimaryItems() || Boolean(props.restartAction || props.onReopenClosedTab || props.onClose || props.closeDisabledReason)

  return (
    <Show when={hasAnyItem()}>
      <DropdownMenu
        trigger={props.trigger}
        onBeforeToggle={opening => setHeldRestart(opening ? props.restartAction : undefined)}
        {...optionalProp('contextMenuKeyboardTarget', props.contextMenuKeyboardTarget)}
        {...(props.contextMenuFor !== undefined
          ? { contextMenuFor: props.contextMenuFor }
          : {})}
        {...(props['data-testid'] !== undefined
          ? { 'data-testid': props['data-testid'] }
          : {})}
      >
        <Show when={props.onTogglePin}>
          {togglePin => (
            <button
              type="button"
              role="menuitem"
              data-testid={props.pinned ? 'tab-menu-unpin' : 'tab-menu-pin'}
              onClick={() => togglePin()()}
            >
              <DropdownMenuItemContent
                label={props.pinned ? 'Unpin Tab' : 'Pin Tab'}
                {...optionalProp('detail', getPrimaryShortcutHintText('app.togglePinTab'))}
              />
            </button>
          )}
        </Show>

        <Show when={props.onRename}>
          <button type="button" role="menuitem" data-testid="tab-menu-rename" onClick={() => props.onRename!()}>
            Rename
          </button>
        </Show>

        <Show when={props.onLocate}>
          {locate => <button type="button" role="menuitem" data-testid="tab-menu-locate" onClick={() => locate()()}>Locate in Sidebar</button>}
        </Show>
        <Show when={props.pop}>
          {pop => (
            <button type="button" role="menuitem" data-testid="tab-menu-pop" onClick={() => pop().onClick()}>
              {pop().label}
            </button>
          )}
        </Show>
        <Show when={props.onNewWithSameSettings}>
          {open => <button type="button" role="menuitem" disabled={props.isClosing} onClick={() => open()()}>New Tab with Same Settings</button>}
        </Show>
        <Show when={props.onOpenChild}>
          {open => <button type="button" role="menuitem" onClick={() => open()()}>New Child Tab…</button>}
        </Show>
        <Show when={props.onFork}>
          {fork => <button type="button" role="menuitem" onClick={() => fork()()}>Fork Agent…</button>}
        </Show>
        <Show when={heldRestart()}>
          {action => (
            <button
              type="button"
              role="menuitem"
              disabled={!canRestart()}
              onClick={() => {
                if (canRestart())
                  action().run()
              }}
            >
              {action().label}
            </button>
          )}
        </Show>
        <Show when={props.onChooseParent}>
          {choose => <button type="button" role="menuitem" onClick={() => choose()()}>{props.onDetach ? 'Change Tab Parent…' : 'Make Child Tab…'}</button>}
        </Show>
        <Show when={props.onDetach}>
          {detach => <button type="button" role="menuitem" onClick={() => detach()()}>Move to Top Level</button>}
        </Show>
        <Show when={props.onJumpToSourceAgent}>
          {jump => <button type="button" role="menuitem" data-testid="tab-menu-jump-source-agent" onClick={() => jump()()}>Jump to Source Agent</button>}
        </Show>
        <Show when={props.onSetAttentionMode}>
          {setMode => (
            <SubMenu
              label="Notifications"
              aria-label="Tab Notifications"
              data-testid="tab-menu-attention"
              popoverTestId="tab-menu-attention-popover"
            >
              <DropdownMenuCheckableItem
                kind="radio"
                label="Normal"
                checked={effectiveTabAttentionMode({ attentionMode: props.attentionMode }) === TabAttentionMode.NORMAL}
                leading={<Bell size={12} aria-hidden="true" />}
                data-testid="tab-menu-attention-normal"
                onSelect={() => setMode()(TabAttentionMode.NORMAL)}
              />
              <Show when={props.canDelegateAttention}>
                <DropdownMenuCheckableItem
                  kind="radio"
                  label="Delegated to Parent"
                  checked={effectiveTabAttentionMode({ attentionMode: props.attentionMode }) === TabAttentionMode.DELEGATED}
                  leading={<CornerUpLeft size={12} aria-hidden="true" />}
                  data-testid="tab-menu-attention-delegated"
                  onSelect={() => setMode()(TabAttentionMode.DELEGATED)}
                />
              </Show>
              <DropdownMenuCheckableItem
                kind="radio"
                label="Muted"
                checked={effectiveTabAttentionMode({ attentionMode: props.attentionMode }) === TabAttentionMode.MUTED}
                leading={<BellOff size={12} aria-hidden="true" />}
                data-testid="tab-menu-attention-muted"
                onSelect={() => setMode()(TabAttentionMode.MUTED)}
              />
            </SubMenu>
          )}
        </Show>

        <Show when={props.onReopenClosedTab}>
          <Show when={hasPrimaryItems()}>
            <hr />
          </Show>
          <button
            type="button"
            role="menuitem"
            data-testid="tab-menu-reopen-closed"
            disabled={!props.canReopenClosedTab}
            onClick={() => {
              if (props.canReopenClosedTab)
                props.onReopenClosedTab!()
            }}
          >
            <DropdownMenuItemContent label="Reopen Closed Tab" {...optionalProp('detail', getPrimaryShortcutHintText('app.reopenClosedTab'))} />
          </button>
        </Show>

        <Show when={props.closeDisabledReason || props.onClose}>
          {/* Only when something precedes it, so a Close-only menu has no leading rule. */}
          <Show when={hasPrimaryItems() || Boolean(props.onReopenClosedTab)}>
            <hr />
          </Show>
          <Show
            when={props.closeDisabledReason}
            fallback={(
              <button
                type="button"
                role="menuitem"
                class={dangerMenuItem}
                data-testid="tab-menu-close"
                disabled={props.isClosing}
                onClick={() => {
                  if (!props.isClosing)
                    props.onClose!()
                }}
              >
                Close
              </button>
            )}
          >
            {reason => (
              <DisabledReasonMenuItem
                reason={reason()}
                onClick={() => {}}
                class={dangerMenuItem}
                data-testid="tab-menu-close"
              >
                Close
              </DisabledReasonMenuItem>
            )}
          </Show>
        </Show>
      </DropdownMenu>
    </Show>
  )
}
