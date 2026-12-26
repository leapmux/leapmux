import type { Component } from 'solid-js'
import type { ContextMenuTargetProps, DropdownMenuProps } from '~/components/common/DropdownMenu'
import type { AgentRestartAction, Tab, TabItemOps, TabRoleMenu } from '~/stores/tab.types'
import { createSignal, For, Show } from 'solid-js'
import { DropdownMenu, DropdownMenuCheckableItem, DropdownMenuDivider, DropdownMenuItemContent } from '~/components/common/DropdownMenu'
import { SubMenu } from '~/components/common/SubMenu'
import { NO_ROLE } from '~/components/memory/roleMenu'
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
  /** Reveal this tab in the sidebar without selecting it. */
  'onLocate'?: () => void
  /** Start the inline rename. Omit to hide the item. */
  'onRename'?: () => void
  'onChooseParent'?: () => void
  'onDetach'?: () => void
  'onNewWithSameSettings'?: () => void
  'onOpenChild'?: () => void
  'restartAction'?: AgentRestartAction
  'role'?: TabRoleMenu
  'onFork'?: () => void
  'onJumpToSourceAgent'?: () => void
  /** Reopen the most recently closed tab in this workspace. Omit to hide (e.g., archived workspace). */
  'onReopenClosedTab'?: () => void
  /** Whether the workspace has at least one reopenable closed tab. */
  'canReopenClosedTab'?: boolean
  /** Close the tab. Omit to hide the item -- a tab the surface refuses to close has no Close. */
  'onClose'?: () => void
  /** A close is already in flight. The item stays visible, so the row's menu does not reshape mid-click. */
  'isClosing'?: boolean
  'pop'?: TabPopAction
  'data-testid'?: string
}

// Both menus act on the clicked tab, which may belong to an inactive workspace.
export function sharedTabMenuActions(tab: Tab, actions: TabItemOps | undefined, archived: boolean | undefined): TabContextMenuProps {
  if (archived || !actions || tab.parentTabId === undefined)
    return {}
  return {
    ...optionalProp('restartAction', isAgentTab(tab)
      ? actions.restartAction?.(tab)
      : undefined),
    // A subagent has no settings of its own.
    ...optionalProp('role', isAgentTab(tab) && !isSubagentTab(tab)
      ? actions.roleMenu?.(tab)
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
  }
}

/** The role of an agent. The agent gets another one with its next input. */
const RoleSubMenu: Component<{ role: TabRoleMenu, disabled: boolean }> = (props) => {
  const current = () => props.role.roles.find(({ id }) => id === props.role.value)?.name ?? NO_ROLE
  const item = (id: string, name: string) => (
    <DropdownMenuCheckableItem
      kind="radio"
      label={name}
      checked={id === props.role.value}
      disabled={props.disabled}
      onSelect={() => {
        if (id !== props.role.value)
          props.role.onSelect(id)
      }}
    />
  )
  return (
    <SubMenu label={<DropdownMenuItemContent label="Role" detail={current()} />} aria-label="Role" data-testid="tab-menu-role" popoverTestId="tab-menu-roles">
      {item('', NO_ROLE)}
      <Show when={props.role.roles.length > 0}>
        <DropdownMenuDivider />
        <For each={props.role.roles}>{({ id, name }) => item(id, name)}</For>
      </Show>
      <DropdownMenuDivider />
      <button type="button" role="menuitem" onClick={() => props.role.onManage()}>Manage Roles…</button>
    </SubMenu>
  )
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
    props.onRename
    || props.onLocate
    || props.pop
    || props.onNewWithSameSettings
    || props.onOpenChild
    || props.onFork
    || props.role
    || heldRestart()
    || props.onChooseParent
    || props.onDetach
    || props.onJumpToSourceAgent,
  )
  const hasAnyItem = () => hasPrimaryItems() || Boolean(props.restartAction || props.onReopenClosedTab || props.onClose)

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
        <Show when={props.role}>
          {role => <RoleSubMenu role={role()} disabled={props.isClosing === true} />}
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

        <Show when={props.onClose}>
          {/* Only when something precedes it, so a Close-only menu has no leading rule. */}
          <Show when={hasPrimaryItems() || Boolean(props.onReopenClosedTab)}>
            <hr />
          </Show>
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
        </Show>
      </DropdownMenu>
    </Show>
  )
}
