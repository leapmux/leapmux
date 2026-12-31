import type { Component } from 'solid-js'
import type { ContextMenuTargetProps, DropdownMenuProps } from '~/components/common/DropdownMenu'
import type { SelectionSource } from '~/components/common/selectionDestination'
import type { AgentRestartAction, Tab, TabDestination, TabItemOps, TabRoleMenu, TabRoleMenuGroup } from '~/stores/tab.types'
import Bell from 'lucide-solid/icons/bell'
import BellOff from 'lucide-solid/icons/bell-off'
import CornerLeftUp from 'lucide-solid/icons/corner-left-up'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show, untrack, useContext } from 'solid-js'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { DisabledReasonMenuItem } from '~/components/common/DisabledReasonMenuItem'
import { DropdownMenu, DropdownMenuCheckableItem, DropdownMenuDivider, DropdownMenuItemContent, DropdownMenuSectionHeader } from '~/components/common/DropdownMenu'
import { MentionInChatMenuItem } from '~/components/common/MentionInChatMenuItem'
import { SubMenu } from '~/components/common/SubMenu'
import { NO_ROLE, repositoryRoleName } from '~/components/memory/roleMenu'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { effectiveTabAttentionMode } from '~/lib/attentionPolicy'
import { formatMentionMarkdown } from '~/lib/mentions/mentionUri'
import { optionalProp } from '~/lib/optionalProp'
import { getPrimaryShortcutHintText } from '~/lib/shortcuts/display'
import { isSubagentTab, tabDisplayLabel } from '~/stores/tab.helpers'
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

export interface TabMentionDescriptor {
  id: string
  kind: 'agent' | 'terminal' | 'browser' | 'tab'
  label: string
  workerId?: string | undefined
  source?: SelectionSource | undefined
}

export interface TabContextMenuProps extends ContextMenuTargetProps {
  'trigger'?: DropdownMenuProps['trigger']
  /** Structured mention descriptor for "Mention in Chat". */
  'mention'?: TabMentionDescriptor | undefined
  /** Whether the tab is pinned. It selects Pin Tab or Unpin Tab, and it disables Close with a reason. */
  'pinned'?: boolean
  /** Toggle pinned state on the tab. Omit to hide Pin Tab / Unpin Tab. */
  'onTogglePin'?: () => void
  /** Reveal this tab in the sidebar without selecting it. */
  'onLocate'?: () => void
  'destinations'?: () => readonly TabDestination[]
  /** Start the inline rename. Omit to hide the item. */
  'onRename'?: () => void
  'onChooseParent'?: () => void
  'onDetach'?: () => void
  'onNewWithSameSettings'?: () => void
  'onOpenChild'?: () => void
  'restartAction'?: AgentRestartAction
  'role'?: TabRoleMenu
  'onFork'?: () => void
  'onFailover'?: () => void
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
  /** Close the tab. Omit to hide the item, as for a tab in an archived workspace. A pinned tab keeps the item, disabled with a reason. */
  'onClose'?: () => void
  /** A close is already in flight. The item stays visible, so the row's menu does not reshape mid-click. */
  'isClosing'?: boolean
  'pop'?: TabPopAction
  'data-testid'?: string
}

function tabMentionKind(tab: Tab): 'agent' | 'terminal' | 'browser' | 'tab' {
  switch (tab.type) {
    case TabType.AGENT:
      return 'agent'
    case TabType.TERMINAL:
      return 'terminal'
    case TabType.BROWSER:
      return 'browser'
    default:
      return 'tab'
  }
}

// Both menus act on the clicked tab, which may belong to an inactive workspace.
export function sharedTabMenuActions(tab: Tab, actions: TabItemOps | undefined, archived: boolean | undefined): TabContextMenuProps {
  if (archived)
    return {}
  const mention: TabMentionDescriptor = {
    id: tab.id,
    kind: tabMentionKind(tab),
    label: tabDisplayLabel(tab),
    ...(tab.workerId ? { workerId: tab.workerId } : {}),
    ...(tab.workerId || tab.workingDir
      ? {
          source: {
            ...(tab.workerId ? { workerId: tab.workerId } : {}),
            ...(tab.workingDir ? { workingDir: tab.workingDir } : {}),
          },
        }
      : {}),
  }
  // The menu blocks Close from `pinned`, so a surface without the action needs it also.
  const pinState: TabContextMenuProps = {
    mention,
    pinned: Boolean(tab.pinned),
    ...(actions?.onTogglePin && {
      onTogglePin: () => actions.onTogglePin?.(tab),
    }),
  }
  if (!actions)
    return pinState
  const isOrdinary = tab.parentTabId !== undefined
  const attentionMode = effectiveTabAttentionMode(tab)
  const showAttention = Boolean(
    actions.onSetAttentionMode
    && (isAgentTab(tab) || isTerminalTab(tab) || attentionMode !== TabAttentionMode.NORMAL),
  )
  return {
    ...pinState,
    ...(actions.destinations && { destinations: () => actions.destinations!(tab) }),
    ...(isOrdinary && {
      ...(isAgentTab(tab) && !isSubagentTab(tab) && actions.onFailover && {
        onFailover: () => actions.onFailover?.(tab),
      }),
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
    }),
    ...(showAttention && {
      attentionMode,
      canDelegateAttention: Boolean(tab.parentTabId) && !isSubagentTab(tab),
      onSetAttentionMode: (mode: TabAttentionMode) => actions.onSetAttentionMode?.(tab, mode),
    }),
  }
}

/** The role of an agent. The agent gets another one with its next input. */
const RoleSubMenu: Component<{ role: TabRoleMenu, disabled: boolean }> = (props) => {
  const [repoGroup, setRepoGroup] = createSignal<TabRoleMenuGroup | undefined>()
  const [open, setOpen] = createSignal(false)
  let activeFetch: AbortController | undefined

  const cancelFetch = () => {
    activeFetch?.abort()
    activeFetch = undefined
  }

  const startLoad = () => {
    cancelFetch()
    const loader = props.role.loadRepositoryGroup
    if (!loader) {
      setRepoGroup(undefined)
      return
    }
    const abort = new AbortController()
    activeFetch = abort
    void loader(abort.signal).then(
      (group) => {
        if (abort.signal.aborted)
          return
        setRepoGroup(group)
      },
      () => {
        if (!abort.signal.aborted)
          setRepoGroup(undefined)
      },
    )
  }

  const folderKey = createMemo(() => props.role.folderKey)
  createEffect(on(folderKey, () => {
    cancelFetch()
    setRepoGroup(undefined)
    if (untrack(open))
      startLoad()
  }, { defer: true }))

  onCleanup(() => {
    cancelFetch()
  })

  const current = () =>
    props.role.roles.find(({ id }) => id === props.role.value)?.name
    ?? repoGroup()?.roles.find(({ id }) => id === props.role.value)?.name
    ?? (repositoryRoleName(props.role.value) || NO_ROLE)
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
    <SubMenu
      label={<DropdownMenuItemContent label="Role" detail={current()} />}
      aria-label="Role"
      data-testid="tab-menu-role"
      popoverTestId="tab-menu-roles"
      onToggle={(isOpen) => {
        setOpen(isOpen)
        if (isOpen) {
          startLoad()
        }
        else {
          cancelFetch()
          setRepoGroup(undefined)
        }
      }}
    >
      {item('', NO_ROLE)}
      <Show when={props.role.roles.length > 0}>
        <DropdownMenuDivider />
        <For each={props.role.roles}>{({ id, name }) => item(id, name)}</For>
      </Show>
      <Show when={repoGroup()}>
        {group => (
          <>
            <Show when={props.role.roles.length === 0}>
              <DropdownMenuDivider />
            </Show>
            <DropdownMenuSectionHeader>{group().label}</DropdownMenuSectionHeader>
            <For each={group().roles}>{({ id, name }) => item(id, name)}</For>
          </>
        )}
      </Show>
      <DropdownMenuDivider />
      <button type="button" role="menuitem" onClick={() => props.role.onManage(repoGroup())}>Manage Roles…</button>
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
  const [open, setOpen] = createSignal(false)
  const hasComposer = useContext(ContextSelectionComposer) !== undefined
  const destinations = createMemo(() => open() ? props.destinations?.() ?? [] : [])
  const [heldRestart, setHeldRestart] = createSignal<AgentRestartAction>()
  const canRestart = () => {
    const held = heldRestart()
    const current = props.restartAction
    return !!held && !!current && held.agentId === current.agentId && held.kind === current.kind
      && !props.isClosing && !held.disabled && !current.disabled
  }
  const closeBlockedReason = () => {
    if (props.pinned)
      return 'Unpin this tab before closing it'
    return props.isClosing
      ? 'This tab is closing'
      : undefined
  }
  const hasDestinationItems = () => !props.isClosing && destinations().length > 0
  const hasPrimaryItems = () => Boolean(
    props.onTogglePin
    || props.onRename
    || props.onLocate
    || (props.mention && hasComposer)
    || hasDestinationItems()
    || props.pop
    || props.onNewWithSameSettings
    || props.onOpenChild
    || props.onFork
    || props.onFailover
    || props.role
    || heldRestart()
    || props.onChooseParent
    || props.onDetach
    || props.onJumpToSourceAgent
    || props.onSetAttentionMode,
  )
  const hasAnyItem = () => hasPrimaryItems()
    || Boolean(props.restartAction || props.onReopenClosedTab || props.onClose)
    || (!props.isClosing && (props.destinations?.().length ?? 0) > 0)

  return (
    <Show when={hasAnyItem()}>
      <DropdownMenu
        trigger={props.trigger}
        onBeforeToggle={(opening) => {
          setOpen(opening)
          setHeldRestart(opening ? props.restartAction : undefined)
        }}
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

        <Show when={props.onLocate}>
          {locate => <button type="button" role="menuitem" data-testid="tab-menu-locate" onClick={() => locate()()}>Locate in Sidebar</button>}
        </Show>
        <Show when={props.mention}>
          {mention => (
            <MentionInChatMenuItem
              source={mention().source}
              text={() => formatMentionMarkdown(
                mention().kind,
                mention().id,
                mention().label,
                mention().workerId ? { worker: mention().workerId } : undefined,
              )}
              testId="tab-menu-mention"
            />
          )}
        </Show>
        <Show when={!props.isClosing && destinations().length}>
          <SubMenu label="Move to Tile" placement={{ placement: 'beside', offset: 8 }} data-testid="tab-menu-move-to-tile" popoverTestId="tab-destinations">
            <Show when={destinations()[0]?.workspaceTitle}>
              {title => <DropdownMenuSectionHeader>{title()}</DropdownMenuSectionHeader>}
            </Show>
            <For each={destinations()}>
              {destination => (
                <button type="button" role="menuitem" data-tile-destination={destination.tileId} onClick={destination.move}>
                  <DropdownMenuItemContent label={destination.label} detail={destination.detail} />
                </button>
              )}
            </For>
          </SubMenu>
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
        <Show when={props.onFailover}>
          <button type="button" role="menuitem" data-testid="tab-menu-failover" onClick={() => props.onFailover?.()}>
            Failover to Another Agent…
          </button>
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
                  leading={<CornerLeftUp size={12} aria-hidden="true" />}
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

        <Show when={props.onClose}>
          {/* Only when something precedes it, so a Close-only menu has no leading rule. */}
          <Show when={hasPrimaryItems() || Boolean(props.onReopenClosedTab)}>
            <hr />
          </Show>
          <DisabledReasonMenuItem
            reason={closeBlockedReason()}
            onClick={() => {
              if (!closeBlockedReason())
                props.onClose!()
            }}
            class={dangerMenuItem}
            data-testid="tab-menu-close"
          >
            Close
          </DisabledReasonMenuItem>
        </Show>
      </DropdownMenu>
    </Show>
  )
}
