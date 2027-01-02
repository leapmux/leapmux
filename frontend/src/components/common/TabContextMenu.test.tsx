import type { ComputerTab, Tab } from '~/stores/tab.types'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createEffect, createMemo, createSignal, Show } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { WORKSPACE_KEYBINDINGS } from '~/lib/shortcuts/defaults'
import { formatShortcut } from '~/lib/shortcuts/display'
import { activateBindings } from '~/lib/shortcuts/keybindings'
import { reasonOf } from '~/test-support/tooltipReason'
import { sharedTabMenuActions, TabContextMenu } from './TabContextMenu'

/** Records the menu anchor and transition handler from the DropdownMenu mock. */
const captured: {
  contextMenuFor?: () => HTMLElement | undefined
  onBeforeToggle?: (opening: boolean) => void
} = {}

// Mock DropdownMenu to render children directly (jsdom lacks the popover API).
// Submenus pass a `trigger` + `onToggle` so clicking the trigger mounts the
// submenu popover's children via `<Show when={open()}>`.
vi.mock('~/components/common/DropdownMenu', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/components/common/DropdownMenu')>()
  return {
    DropdownMenuOpen: actual.DropdownMenuOpen,
    DropdownMenu(props: any) {
      const [open, setOpen] = createSignal(false)
      createEffect(() => {
        if (!props.trigger) {
          captured.contextMenuFor = props.contextMenuFor
          captured.onBeforeToggle = props.onBeforeToggle
        }
      })
      const toggle = () => {
        const next = !open()
        setOpen(next)
        props.onToggle?.(next)
      }
      const triggerEl = createMemo(() => {
        const trigger = props.trigger
        if (typeof trigger === 'function' && trigger.length > 0) {
          return trigger({
            'aria-expanded': open(),
            'ref': () => {},
            'onPointerDown': () => {},
            'onClick': toggle,
          })
        }
        return trigger
      })
      return (
        <Show when={props.trigger} fallback={<>{props.children}</>}>
          {triggerEl()}
          {props['data-testid']
            ? <div data-testid={props['data-testid']}>{props.children}</div>
            : props.children}
        </Show>
      )
    },
    DropdownMenuSectionHeader(props: any) {
      return <div>{props.children}</div>
    },
    DropdownMenuItemContent(props: any) {
      return (
        <>
          <span>{props.label}</span>
          {props.detail
            ? <span>{props.detail}</span>
            : null}
        </>
      )
    },
    DropdownMenuCheckableItem(props: any) {
      return (
        <button
          type="button"
          role={props.kind === 'checkbox'
            ? 'menuitemcheckbox'
            : 'menuitemradio'}
          aria-checked={props.checked}
          disabled={props.disabled}
          data-testid={props['data-testid']}
          onClick={() => props.onSelect()}
        >
          {props.leading}
          <span>{props.label}</span>
        </button>
      )
    },
  }
})

describe('TabContextMenu', () => {
  it('updates an open tile submenu and moves the clicked inactive tab', () => {
    const source: Tab = { id: 'clicked', type: TabType.AGENT, workspaceId: 'inactive', tileId: 'source' }
    const [tiles, setTiles] = createSignal(['empty', 'floating'])
    const [title, setTitle] = createSignal('Workspace A')
    const move = vi.fn()
    // oxlint-disable-next-line solid/reactivity -- the menu reads destinations reactively while open
    const destinations = vi.fn((tab: Tab) => tiles().map(tileId => ({
      tileId,
      label: tileId === 'floating' ? 'Floating window 1' : 'Right tile',
      detail: tileId === 'floating' ? 'Existing tab' : 'Empty',
      workspaceTitle: title(),
      move: () => move(tab, tileId),
    })))
    const [archived, setArchived] = createSignal(false)
    render(() => <TabContextMenu {...sharedTabMenuActions(source, { destinations }, archived())} />)
    captured.onBeforeToggle?.(true)
    fireEvent.click(screen.getByTestId('tab-menu-move-to-tile'))
    expect(screen.getByText('Workspace A')).toBeInTheDocument()
    expect(screen.getByRole('menuitem', { name: 'Right tile Empty' })).toHaveAttribute('data-tile-destination', 'empty')
    setTitle('Renamed while open')
    setTiles(['floating'])
    expect(screen.queryByText('Workspace A')).toBeNull()
    expect(screen.getByText('Renamed while open')).toBeInTheDocument()
    expect(screen.queryByText('Right tile')).toBeNull()
    fireEvent.click(screen.getByRole('menuitem', { name: 'Floating window 1 Existing tab' }))
    expect(move).toHaveBeenCalledExactlyOnceWith(source, 'floating')
    expect(destinations.mock.calls.every(([tab]) => tab === source)).toBe(true)
    setArchived(true)
    expect(screen.queryByTestId('tab-menu-move-to-tile')).toBeNull()
  })

  it('offers failover between fork and restart', () => {
    render(() => (
      <TabContextMenu
        onRename={vi.fn()}
        onTogglePin={vi.fn()}
        onFork={vi.fn()}
        onFailover={vi.fn()}
        restartAction={{ agentId: 'source', kind: 'process', label: 'Restart Agent…', disabled: false, run: vi.fn() }}
      />
    ))
    captured.onBeforeToggle?.(true)
    const rename = screen.getByRole('menuitem', { name: 'Rename' })
    expect(rename.nextElementSibling).toBe(screen.getByRole('menuitem', { name: 'Pin Tab' }))
    const failover = screen.getByRole('menuitem', { name: 'Failover to Another Agent…' })
    expect(failover.previousElementSibling).toBe(screen.getByRole('menuitem', { name: 'Fork Agent…' }))
    expect(failover.nextElementSibling).toBe(screen.getByRole('menuitem', { name: 'Restart Agent…' }))
  })
  it('keeps one restart row after Fork for the clicked nested root', () => {
    const run = vi.fn()
    const [pending, setPending] = createSignal(false)
    const [archived, setArchived] = createSignal(false)
    const [closing, setClosing] = createSignal(false)
    const tab: Tab = {
      id: 'other',
      type: TabType.AGENT,
      workspaceId: 'inactive',
      parentTabId: 'parent',
    }
    render(() => (
      <TabContextMenu
        {...sharedTabMenuActions(tab, {
          onFork: vi.fn(),
          restartAction: clicked => ({
            agentId: clicked.id,
            kind: 'gateway',
            label: 'Restart Hermes Gateway…',
            disabled: pending(),
            run,
          }),
        }, archived())}
        isClosing={closing()}
      />
    ))
    captured.onBeforeToggle?.(true)
    const row = () => screen.getByRole('menuitem', { name: 'Restart Hermes Gateway…' })
    expect(screen.getByText('Fork Agent…').nextElementSibling).toBe(row())
    row().click()
    setPending(true)
    expect(row()).toBeDisabled()
    setPending(false)
    setClosing(true)
    expect(row()).toBeDisabled()
    expect(run).toHaveBeenCalledOnce()
    setArchived(true)
    expect(row()).toBeDisabled()
    captured.onBeforeToggle?.(false)
    expect(screen.queryByRole('menuitem')).toBeNull()
  })

  it('opens a fresh sibling from the current agent or terminal and disables the action during close', () => {
    const onNewWithSameSettings = vi.fn()
    const [archived, setArchived] = createSignal(false)
    const [closing, setClosing] = createSignal(false)
    const agent: Tab = {
      type: TabType.AGENT,
      id: 'agent',
      workspaceId: 'other',
      parentTabId: '',
    }
    const terminal: Tab = {
      type: TabType.TERMINAL,
      id: 'shell',
      workspaceId: 'other',
      parentTabId: 'parent',
    }
    const [tab, setTab] = createSignal<Tab>(agent)
    render(() => <TabContextMenu {...sharedTabMenuActions(tab(), { onNewWithSameSettings }, archived())} isClosing={closing()} />)
    const item = () => screen.getByRole('menuitem', { name: 'New Tab with Same Settings' })
    fireEvent.click(item())
    expect(onNewWithSameSettings).toHaveBeenCalledExactlyOnceWith(agent)
    setTab(terminal)
    setClosing(true)
    expect(item()).toBeDisabled()
    setClosing(false)
    fireEvent.click(item())
    expect(onNewWithSameSettings).toHaveBeenLastCalledWith(terminal)
    setArchived(true)
    expect(screen.queryByRole('menuitem')).not.toBeInTheDocument()
    setArchived(false)
    setTab({
      type: TabType.AGENT,
      id: 'virtual',
      workspaceId: 'other',
      nativeRootAgentId: 'root',
    })
    expect(screen.queryByRole('menuitem')).not.toBeInTheDocument()
    setTab({
      type: TabType.FILE,
      id: 'file',
      workspaceId: 'other',
      parentTabId: '',
    })
    expect(screen.queryByRole('menuitem')).not.toBeInTheDocument()
  })

  it('renders nothing when the tab offers no action', () => {
    const { container } = render(() => <TabContextMenu />)

    expect(container.textContent).toBe('')
    expect(screen.queryByRole('menuitem')).not.toBeInTheDocument()
  })

  it('offers rename and close for an ordinary tab', () => {
    render(() => <TabContextMenu onRename={() => {}} onClose={() => {}} />)

    expect(screen.getByTestId('tab-menu-rename')).toBeInTheDocument()
    expect(screen.getByTestId('tab-menu-close')).toBeInTheDocument()
  })

  it('hides rename for a tab that cannot be renamed', () => {
    render(() => <TabContextMenu onClose={() => {}} />)

    expect(screen.queryByTestId('tab-menu-rename')).not.toBeInTheDocument()
    expect(screen.getByTestId('tab-menu-close')).toBeInTheDocument()
  })

  it('hides close for a tab that cannot be closed', () => {
    render(() => <TabContextMenu onRename={() => {}} />)

    expect(screen.getByTestId('tab-menu-rename')).toBeInTheDocument()
    expect(screen.queryByTestId('tab-menu-close')).not.toBeInTheDocument()
  })

  it('shows the pop affordance with the label the surface supplied', () => {
    const onClick = vi.fn()
    render(() => (
      <TabContextMenu
        onClose={() => {}}
        pop={{ label: 'Pop Out to Floating Window', onClick }}
      />
    ))

    const item = screen.getByTestId('tab-menu-pop')
    expect(item).toHaveTextContent('Pop Out to Floating Window')

    fireEvent.click(item)
    expect(onClick).toHaveBeenCalledTimes(1)
  })

  it('omits the pop affordance when the surface has none', () => {
    render(() => <TabContextMenu onRename={() => {}} onClose={() => {}} />)

    expect(screen.queryByTestId('tab-menu-pop')).not.toBeInTheDocument()
  })

  it('runs rename and close exactly once each', () => {
    const onRename = vi.fn()
    const onClose = vi.fn()
    render(() => <TabContextMenu onRename={onRename} onClose={onClose} />)

    fireEvent.click(screen.getByTestId('tab-menu-rename'))
    fireEvent.click(screen.getByTestId('tab-menu-close'))

    expect(onRename).toHaveBeenCalledTimes(1)
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('keeps close visible but inert while a close is already in flight', () => {
    const onClose = vi.fn()
    render(() => <TabContextMenu onRename={() => {}} onClose={onClose} isClosing />)

    const item = screen.getByTestId('tab-menu-close')
    // Visible, so the menu does not reshape under the user mid-click.
    expect(item).toBeInTheDocument()
    // The native `disabled` attribute is the mechanism; the guard in the handler
    // is what keeps it correct if this ever moves to `aria-disabled`.
    expect(item).toBeDisabled()
    expect(reasonOf(item)).toBe('This tab is closing')

    fireEvent.click(item)
    expect(onClose).not.toHaveBeenCalled()
  })

  it('separates close from the items above it, and only when there are any', () => {
    const { container: withRename } = render(() => (
      <TabContextMenu onRename={() => {}} onClose={() => {}} />
    ))
    expect(withRename.querySelector('hr')).toBeInTheDocument()

    const { container: closeOnly } = render(() => <TabContextMenu onClose={() => {}} />)
    expect(closeOnly.querySelector('hr')).not.toBeInTheDocument()
  })

  it('forwards contextMenuFor so the row itself opens the menu', () => {
    const row = document.createElement('div')

    render(() => <TabContextMenu contextMenuFor={() => row} onClose={() => {}} />)

    expect(captured.contextMenuFor?.()).toBe(row)
  })

  it('invokes updated hierarchy and provenance callbacks after reactive prop updates', () => {
    const firstOpen = vi.fn()
    const secondOpen = vi.fn()
    const firstJump = vi.fn()
    const secondJump = vi.fn()
    const [openCb, setOpenCb] = createSignal(firstOpen)
    const [jumpCb, setJumpCb] = createSignal(firstJump)

    render(() => (
      <TabContextMenu
        onOpenChild={openCb()}
        onJumpToSourceAgent={jumpCb()}
        onClose={() => {}}
      />
    ))

    setOpenCb(() => secondOpen)
    setJumpCb(() => secondJump)

    fireEvent.click(screen.getByText('New Child Tab…'))
    fireEvent.click(screen.getByTestId('tab-menu-jump-source-agent'))

    expect(firstOpen).not.toHaveBeenCalled()
    expect(secondOpen).toHaveBeenCalledTimes(1)
    expect(firstJump).not.toHaveBeenCalled()
    expect(secondJump).toHaveBeenCalledTimes(1)
  })

  it('renders a separator before close when only hierarchy or provenance items precede it', () => {
    const { container } = render(() => (
      <TabContextMenu onJumpToSourceAgent={() => {}} onClose={() => {}} />
    ))
    expect(container.querySelector('hr')).toBeInTheDocument()
  })

  it('renders Reopen Closed Tab with clean dividers and honors canReopenClosedTab disabled state', () => {
    const onReopen = vi.fn()
    const { container: reopenOnly, unmount: u1 } = render(() => (
      <TabContextMenu onReopenClosedTab={onReopen} canReopenClosedTab={false} />
    ))
    expect(reopenOnly.querySelectorAll('hr')).toHaveLength(0)
    const disabledItem = screen.getByTestId('tab-menu-reopen-closed')
    expect(disabledItem).toBeDisabled()
    fireEvent.click(disabledItem)
    expect(onReopen).not.toHaveBeenCalled()
    u1()

    const { container: full, unmount: u2 } = render(() => (
      <TabContextMenu onRename={() => {}} onReopenClosedTab={onReopen} canReopenClosedTab onClose={() => {}} />
    ))
    expect(full.querySelectorAll('hr')).toHaveLength(2)
    const enabledItem = screen.getByTestId('tab-menu-reopen-closed')
    expect(enabledItem).not.toBeDisabled()
    fireEvent.click(enabledItem)
    expect(onReopen).toHaveBeenCalledOnce()
    u2()

    const { container: reopenAndClose } = render(() => (
      <TabContextMenu onReopenClosedTab={onReopen} canReopenClosedTab onClose={() => {}} />
    ))
    expect(reopenAndClose.querySelectorAll('hr')).toHaveLength(1)
  })

  it('shows only the primary Reopen Closed Tab shortcut hint in menus when alias bindings exist', () => {
    activateBindings(WORKSPACE_KEYBINDINGS, 'workspace')
    try {
      render(() => <TabContextMenu onReopenClosedTab={() => {}} canReopenClosedTab />)
      const reopenBtn = screen.getByTestId('tab-menu-reopen-closed')
      expect(reopenBtn.textContent).toContain(formatShortcut('$mod+Shift+t'))
      expect(reopenBtn.textContent).not.toContain(formatShortcut('$mod+Shift+n'))
    }
    finally {
      activateBindings([], 'workspace')
    }
  })

  it('offers Notifications submenu with Delegated to Parent only on ordinary child tabs and covers native subagents', () => {
    const onSetAttentionMode = vi.fn()
    const onNewWithSameSettings = vi.fn()
    const onChooseParent = vi.fn()
    const [archived, setArchived] = createSignal(false)
    const topLevelAgent: Tab = {
      type: TabType.AGENT,
      id: 'top-agent',
      workspaceId: 'ws-1',
      parentTabId: '',
      attentionMode: TabAttentionMode.NORMAL,
    }
    const childAgent: Tab = {
      type: TabType.AGENT,
      id: 'child-agent',
      workspaceId: 'ws-1',
      parentTabId: 'top-agent',
      attentionMode: TabAttentionMode.DELEGATED,
    }
    const nativeSubagent: Tab = {
      type: TabType.AGENT,
      id: 'sub-agent',
      workspaceId: 'ws-1',
      nativeRootAgentId: 'top-agent',
      attentionMode: TabAttentionMode.NORMAL,
    }
    const normalFile: Tab = {
      type: TabType.FILE,
      id: 'file-normal',
      workspaceId: 'ws-1',
      parentTabId: '',
      attentionMode: TabAttentionMode.NORMAL,
    }
    const mutedFile: Tab = {
      type: TabType.FILE,
      id: 'file-muted',
      workspaceId: 'ws-1',
      parentTabId: '',
      attentionMode: TabAttentionMode.MUTED,
    }

    const [tab, setTab] = createSignal<Tab>(topLevelAgent)
    const { container } = render(() => (
      <TabContextMenu
        {...sharedTabMenuActions(tab(), {
          onSetAttentionMode,
          onNewWithSameSettings,
          onChooseParent,
        }, archived())}
        onClose={() => {}}
      />
    ))

    // Top-level agent: Normal (checked) and Muted, no Delegated to Parent.
    fireEvent.click(screen.getByTestId('tab-menu-attention'))
    expect(screen.getByTestId('tab-menu-attention-normal')).toHaveAttribute('aria-checked', 'true')
    expect(screen.queryByTestId('tab-menu-attention-delegated')).not.toBeInTheDocument()
    expect(screen.getByTestId('tab-menu-attention-muted')).toHaveAttribute('aria-checked', 'false')
    fireEvent.click(screen.getByTestId('tab-menu-attention-muted'))
    expect(onSetAttentionMode).toHaveBeenLastCalledWith(topLevelAgent, TabAttentionMode.MUTED)

    // Ordinary child agent: shows Delegated to Parent (checked) with the corner-left-up icon.
    setTab(childAgent)
    const delegatedItem = screen.getByTestId('tab-menu-attention-delegated')
    expect(delegatedItem).toHaveAttribute('aria-checked', 'true')
    expect(delegatedItem.querySelector('svg')).toHaveClass('lucide-corner-left-up')
    expect(screen.getByTestId('tab-menu-attention-normal')).toHaveAttribute('aria-checked', 'false')
    fireEvent.click(screen.getByTestId('tab-menu-attention-normal'))
    expect(onSetAttentionMode).toHaveBeenLastCalledWith(childAgent, TabAttentionMode.NORMAL)

    // Native subagent: omits ordinary-tab actions, keeps Notifications (Normal + Muted only) and separator before Close.
    setTab(nativeSubagent)
    expect(screen.queryByRole('menuitem', { name: 'New Tab with Same Settings' })).not.toBeInTheDocument()
    expect(screen.queryByRole('menuitem', { name: 'Make Child Tab…' })).not.toBeInTheDocument()
    expect(screen.getByTestId('tab-menu-attention')).toBeInTheDocument()
    expect(screen.queryByTestId('tab-menu-attention-delegated')).not.toBeInTheDocument()
    expect(screen.getByTestId('tab-menu-attention-muted')).toBeInTheDocument()
    expect(container.querySelector('hr')).toBeInTheDocument()

    // File tab: hidden when NORMAL, shown when non-NORMAL so the user can restore it.
    setTab(normalFile)
    expect(screen.queryByTestId('tab-menu-attention')).not.toBeInTheDocument()
    setTab(mutedFile)
    expect(screen.getByTestId('tab-menu-attention')).toBeInTheDocument()
    fireEvent.click(screen.getByTestId('tab-menu-attention'))
    expect(screen.getByTestId('tab-menu-attention-muted')).toHaveAttribute('aria-checked', 'true')

    // Archived workspace hides Notifications completely.
    setArchived(true)
    expect(screen.queryByTestId('tab-menu-attention')).not.toBeInTheDocument()
  })

  it('renders a Notifications-only menu and normalizes UNSPECIFIED to Normal', () => {
    const onSetAttentionMode = vi.fn()
    render(() => (
      <TabContextMenu
        attentionMode={TabAttentionMode.UNSPECIFIED}
        onSetAttentionMode={onSetAttentionMode}
      />
    ))
    expect(screen.getByTestId('tab-menu-attention')).toBeInTheDocument()
    fireEvent.click(screen.getByTestId('tab-menu-attention'))
    expect(screen.getByTestId('tab-menu-attention-normal')).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByTestId('tab-menu-attention-muted')).toHaveAttribute('aria-checked', 'false')
    fireEvent.click(screen.getByTestId('tab-menu-attention-muted'))
    expect(onSetAttentionMode).toHaveBeenCalledExactlyOnceWith(TabAttentionMode.MUTED)
  })

  it('renders Pin Tab, Unpin Tab, and disabled Close reason, and exposes pinning for native subagent views when not archived', () => {
    const onTogglePin = vi.fn()
    const onClose = vi.fn()
    const { unmount: u1 } = render(() => (
      <TabContextMenu pinned={false} onTogglePin={onTogglePin} onClose={vi.fn()} />
    ))
    const pinBtn = screen.getByTestId('tab-menu-pin')
    expect(pinBtn).toHaveTextContent('Pin Tab')
    fireEvent.click(pinBtn)
    expect(onTogglePin).toHaveBeenCalledOnce()
    expect(screen.getByTestId('tab-menu-close')).toBeEnabled()
    u1()

    const { unmount: u2 } = render(() => (
      <TabContextMenu
        pinned
        onTogglePin={onTogglePin}
        onClose={onClose}
      />
    ))
    const unpinBtn = screen.getByTestId('tab-menu-unpin')
    expect(unpinBtn).toHaveTextContent('Unpin Tab')
    const disabledClose = screen.getByTestId('tab-menu-close')
    expect(disabledClose).toBeDisabled()
    expect(disabledClose).toHaveTextContent('Close')
    expect(reasonOf(disabledClose)).toBe('Unpin this tab before closing it')
    fireEvent.click(disabledClose)
    expect(onClose).not.toHaveBeenCalled()
    u2()

    // sharedTabMenuActions includes Pin/Unpin on native subagent views (parentTabId === undefined), and omits when archived.
    const nativeTab: Tab = {
      type: TabType.AGENT,
      id: 'native-1',
      workspaceId: 'ws-1',
      nativeRootAgentId: 'root-1',
      pinned: true,
    }
    const nativeProps = sharedTabMenuActions(nativeTab, { onTogglePin }, false)
    expect(nativeProps.pinned).toBe(true)
    expect(nativeProps.onTogglePin).toBeTypeOf('function')
    nativeProps.onTogglePin?.()
    expect(onTogglePin).toHaveBeenLastCalledWith(nativeTab)

    expect(sharedTabMenuActions(nativeTab, { onTogglePin }, true)).toEqual({})
    // The menu blocks Close from `pinned`, so a surface without the pin action passes it also.
    expect(sharedTabMenuActions(nativeTab, undefined, false)).toEqual({
      mention: { id: 'native-1', kind: 'agent', label: 'Agent' },
      pinned: true,
    })

    const insert = vi.fn(() => true)
    const { unmount: u3 } = render(() => (
      <ContextSelectionComposer.Provider value={() => ({
        title: 'Target Agent',
        insert,
        formatSourcePath: p => p,
      })}
      >
        <TabContextMenu {...sharedTabMenuActions(nativeTab, { onTogglePin }, false)} />
      </ContextSelectionComposer.Provider>
    ))
    fireEvent.click(screen.getByTestId('tab-menu-mention'))
    expect(insert).toHaveBeenCalledExactlyOnceWith('[Agent](leapmux:agent/native-1)', 'inline')
    u3()
  })

  it('mentions a Computer tab by its own kind', () => {
    const tab: ComputerTab = { type: TabType.COMPUTER, id: 'computer-1', title: 'Desktop', tileId: 't1', position: 'a', workspaceId: 'ws-1', workerId: 'w-1' }
    expect(sharedTabMenuActions(tab, undefined, false).mention).toMatchObject({ id: 'computer-1', kind: 'computer', label: 'Desktop', workerId: 'w-1' })
  })

  it('omits a leading divider before Close when destinations resolves empty or the tab is closing', () => {
    const { container: emptyDest, unmount: u1 } = render(() => (
      <TabContextMenu destinations={() => []} onClose={() => {}} />
    ))
    expect(emptyDest.querySelectorAll('hr')).toHaveLength(0)
    u1()

    const { container: closingDest } = render(() => (
      <TabContextMenu
        isClosing
        destinations={() => [{ tileId: 't-2', label: 'Tile 2', detail: '', move: () => {} }]}
        onClose={() => {}}
      />
    ))
    expect(closingDest.querySelectorAll('hr')).toHaveLength(0)
  })
})
