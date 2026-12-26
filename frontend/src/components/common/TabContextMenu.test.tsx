import type { Tab } from '~/stores/tab.types'
import { fireEvent, render, screen } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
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
vi.mock('~/components/common/DropdownMenu', () => ({
  DropdownMenu(props: any) {
    // oxlint-disable-next-line solid/reactivity -- capturing the accessor itself for the assertion, not reading it
    captured.contextMenuFor = props.contextMenuFor
    // oxlint-disable-next-line solid/reactivity -- keep the event callback to simulate opening the menu
    captured.onBeforeToggle = props.onBeforeToggle
    return <>{props.children}</>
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
}))

describe('TabContextMenu', () => {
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

  it('renders Pin Tab, Unpin Tab, and disabled Close reason, and exposes pinning for native subagent views when not archived', () => {
    const onTogglePin = vi.fn()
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
        closeDisabledReason="Unpin this tab before closing it"
      />
    ))
    const unpinBtn = screen.getByTestId('tab-menu-unpin')
    expect(unpinBtn).toHaveTextContent('Unpin Tab')
    const disabledClose = screen.getByTestId('tab-menu-close')
    expect(disabledClose).toBeDisabled()
    expect(disabledClose).toHaveTextContent('Close')
    expect(reasonOf(disabledClose)).toBe('Unpin this tab before closing it')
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
  })
})
