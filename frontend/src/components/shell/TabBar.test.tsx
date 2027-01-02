import type { Launcher } from './useLauncher'
import type { MobileOverlay } from '~/components/shell/MobileLayout'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { Worker } from '~/generated/proto/leapmux/v1/worker_pb'
import type { Tab } from '~/stores/tab.types'
import { fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library'
import { useDragDropContext } from '@thisbeyond/solid-dnd'
import { createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMobileOverlayState } from '~/components/shell/MobileLayout'
import { PendingLaunches } from '~/components/shell/PendingLaunches'
import { SectionDragProvider } from '~/components/shell/SectionDragContext'
import { TabBar } from '~/components/shell/TabBar'
import * as tabBarStyles from '~/components/shell/TabBar.css'
import * as terminalStatusStyles from '~/components/shell/terminalStatus.css'
import { PreferencesProvider } from '~/context/PreferencesContext'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { AgentActivityState, AgentProvider, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ComputerSessionMode } from '~/generated/proto/leapmux/v1/computer_pb'
import { SetupCapabilityState, SetupNoteSeverity } from '~/generated/proto/leapmux/v1/setup_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { TerminalProgress_State, TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { loadBrowserPrefs } from '~/lib/browserPreferences'
import { KEY_BROWSER_PREFS, localStorageClearForTests, localStorageSet } from '~/lib/browserStorage'
import { attachDragActivators } from '~/lib/dragActivators'
import { createGuardedDraggableRow } from '~/lib/dragRow'
import { WORKSPACE_KEYBINDINGS } from '~/lib/shortcuts/defaults'
import { activateBindings, unbindAll } from '~/lib/shortcuts/keybindings'
import { devtoolsAttention } from '~/stores/devtoolsAttention'
import { createDraftTabStore } from '~/stores/draftTabs.store'
import { tabKey } from '~/stores/tab.helpers'
import { TERMINAL_DISCONNECTED } from '~/stores/tab.types'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { createWorkerOnlineStore } from '~/stores/workerOnline.store'
import { motion } from '~/styles/tokens'
import { deferred, flush } from '~/test-support/async'
import { hoverForTooltip, stubClipped, unhoverTooltip } from '~/test-support/clipStub'
import { setupHost } from '~/test-support/devtools'
import { createManualFrames } from '~/test-support/manualFrames'
import { pointerEvent } from '~/test-support/pointer'
import { reasonOf } from '~/test-support/tooltipReason'

const updateUserSetting = vi.hoisted(() => vi.fn(async ({ key, partialJson }: { key: string, partialJson: string }) => ({
  value: {
    key,
    effectiveJson: partialJson,
    valueJson: partialJson,
    customized: true,
    secretSet: {},
  },
})))

vi.mock('~/api/clients', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/clients')>()
  return {
    ...actual,
    userClient: {
      ...actual.userClient,
      listUserSettings: vi.fn().mockResolvedValue({ descriptors: [], values: [] }),
      updateUserSetting,
      resetUserSetting: vi.fn().mockResolvedValue({}),
    },
  }
})

function dispatchTouchTap(el: HTMLElement, pointerId: number, clientX = 60, clientY = 20) {
  el.dispatchEvent(new PointerEvent('pointerdown', {
    bubbles: true,
    isPrimary: true,
    button: 0,
    pointerId,
    pointerType: 'touch',
    clientX,
    clientY,
  }))
  vi.advanceTimersByTime(30)
  el.dispatchEvent(new PointerEvent('pointerup', {
    bubbles: true,
    isPrimary: true,
    button: 0,
    pointerId,
    pointerType: 'touch',
    clientX,
    clientY,
  }))
  el.dispatchEvent(new MouseEvent('click', { bubbles: true, detail: 1, clientX, clientY }))
}

const menuScope = new AbortController()
vi.mock('~/context/AuthContext', () => ({
  useOptionalAuth: () => undefined,
  useAuth: () => ({
    workerTrustScope: () => menuScope,
    logout: vi.fn(async () => {}),
    user: () => ({ username: 'admin', isAdmin: false }),
  }),
}))

vi.mock('@solidjs/router', () => ({
  useNavigate: () => vi.fn(),
}))

const {
  setShowAboutDialog,
  openPreferences,
  isDesktopApp,
  isAutoAuthenticated,
} = vi.hoisted(() => ({
  setShowAboutDialog: vi.fn(),
  openPreferences: vi.fn(),
  isDesktopApp: { value: false },
  isAutoAuthenticated: { value: false },
}))

vi.mock('~/components/shell/UserMenuState', () => ({
  setShowAboutDialog,
  openPreferences,
  showPreferencesDialog: () => false,
  showAboutDialog: () => false,
}))

vi.mock('~/lib/systemInfo', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/lib/systemInfo')>()
  return {
    ...actual,
    isDesktopApp: () => isDesktopApp.value,
    isAutoAuthenticated: () => isAutoAuthenticated.value,
  }
})

// Most tests inspect menu children directly. The held-row test needs real
// popover transitions.
let renderRealStripMenu = false
vi.mock('~/components/common/DropdownMenu', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/components/common/DropdownMenu')>()
  const { createSignal, createContext, createEffect, onCleanup, Show } = await import('solid-js')
  const { attachContextMenuGesture } = await import('~/components/common/contextMenuGesture')
  return {
    ...actual,
    DropdownMenuOpen: createContext(() => true),
    createContextMenuAnchor: () => {
      const [anchor, setAnchor] = createSignal<HTMLElement>()
      return [anchor, setAnchor]
    },
    DropdownMenu(props: any) {
      const usesRealPopover = () => (renderRealStripMenu && props['data-testid'] === 'tab-bar-tab-menu')
        || props['data-testid'] === 'nav-history-popover'
      createEffect(() => {
        if (usesRealPopover())
          return
        const row = props.contextMenuFor?.()
        if (row && props.contextMenuKeyboardTarget) {
          onCleanup(attachContextMenuGesture(row, {
            keyboardTarget: props.contextMenuKeyboardTarget,
            onOpen: () => {
              props.onBeforeToggle?.(true)
              row.dispatchEvent(new Event('strip-menu-open', { bubbles: true }))
            },
          }))
        }
      })
      const trigger = () => typeof props.trigger === 'function'
        ? props.trigger({
            'aria-expanded': false,
            'ref': () => {},
            'onPointerDown': () => {},
            'onClick': () => {},
          })
        : props.trigger
      return (
        <Show
          when={usesRealPopover()}
          fallback={(
            <>
              {trigger()}
              {props['data-testid']
                ? <div data-testid={props['data-testid']}>{props.children}</div>
                : props.children}
            </>
          )}
        >
          <actual.DropdownMenu {...props} />
        </Show>
      )
    },
    DropdownMenuItemContent(props: any) {
      return (
        <span>
          <span>{props.label}</span>
          {props.detail
            ? <span>{props.detail}</span>
            : null}
        </span>
      )
    },
    DropdownMenuCheckableItem(props: any) {
      return (
        <button
          role={props.kind === 'checkbox'
            ? 'menuitemcheckbox'
            : 'menuitemradio'}
          aria-checked={props.checked}
          disabled={props.disabled}
          data-testid={props['data-testid']}
          onClick={() => props.onSelect()}
        >
          <input type={props.kind} checked={props.checked} disabled />
          <span>{props.label}</span>
        </button>
      )
    },
  }
})

// Mock TabBar.css to provide minimal class names
vi.mock('~/components/shell/TabBar.css', () => ({
  tabBar: 'tabBar',
  tabList: 'tabList',
  tab: 'tab',
  selectTab: 'selectTab',
  arrange: 'arrange',
  sheetNavActions: 'sheetNavActions',
  tabIcon: 'tabIcon',
  tabText: 'tabText',
  attentionModeIndicator: 'attentionModeIndicator',
  tabEditInput: 'tabEditInput',
  tabTrailingSlot: 'tabTrailingSlot',
  tabTrailingResting: 'tabTrailingResting',
  tabPin: 'tabPin',
  pinnedDivider: 'pinnedDivider',
  sheetPinnedDivider: 'sheetPinnedDivider',
  tabClose: 'tabClose',
  tooltipTrigger: 'tooltipTrigger',
  newTabWrapper: 'newTabWrapper',
  collapsedNewTab: 'collapsedNewTab',
  collapsedOverflow: 'collapsedOverflow',
  tabChip: 'tabChip',
  mobileBarSpacer: 'mobileBarSpacer',
  mobileClippedLabel: 'mobileClippedLabel',
  tabChipCount: 'tabChipCount',
  tabChipChevron: 'tabChipChevron',
  mobileNewTab: 'mobileNewTab',
  sheetPanel: 'sheetPanel',
  sheetPanelOpen: 'sheetPanelOpen',
  sheetPanelClip: 'sheetPanelClip',
  sheetHeader: 'sheetHeader',
  sheetTitle: 'sheetTitle',
  sheetList: 'sheetList',
  sheetContent: 'sheetContent',
  sheetRow: 'sheetRow',
  sheetRowHeight: 44,
  sheetCheck: 'sheetCheck',
  sheetRowLabel: 'sheetRowLabel',
  sheetEmpty: 'sheetEmpty',
  sheetGripSpacer: 'sheetGripSpacer',
  draftTabIcon: 'draftTabIcon',
  draftDirtyDot: 'draftDirtyDot',
}))

function noop() {}

/**
 * getAllBy* throws rather than answering an empty list, so the index is in
 * range whenever a query returned; the throw is the type-level guard alone.
 */
function nthOf<T>(list: T[], index: number): T {
  const el = list[index]
  if (el === undefined)
    throw new Error(`expected index ${index} to exist`)
  return el
}

const defaultProps = {
  workspaceId: 'ws-1',
  childCount: () => 0,
  tileId: 'tile-1',
  tabs: [] as any[],
  isWorkerStreamOnline: () => true,
  activeTabKey: null,
  onSelect: noop,
  onClose: noop,
  onRename: noop as any,
  newTab: {
    showAddButton: true,
    onNewAgent: noop,
  },
}

function makeTab(type: Tab['type'], id: string, title?: string): Tab {
  return {
    type,
    id,
    title,
    workspaceId: 'ws-1',
    position: '0|',
  } as Tab
}

function getBrowserPrefs() {
  return loadBrowserPrefs() as Record<string, unknown>
}

beforeEach(() => {
  localStorageClearForTests()
  isDesktopApp.value = false
  isAutoAuthenticated.value = false
})

// `activateBindings` writes into a module singleton and installs a document
// listener, so a test that activates them owes an unbind even when it FAILS.
// Unbinding at the end of the test body only runs on the happy path, which is
// the one case that needed it least: a thrown assertion would leave the
// bindings live for every later test in this worker, turning one real failure
// into a cascade that hides it. An unconditional afterEach is idempotent when
// nothing was bound.
afterEach(() => {
  renderRealStripMenu = false
  unbindAll()
})

describe('tabBar archived prop', () => {
  it.each(['F10', 'ContextMenu'])('opens the strip menu once for %s on its tab button', async (key) => {
    const run = vi.fn()
    const close = vi.fn()
    const { container } = render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={[
            {
              ...makeTab(TabType.AGENT, 'root'),
              parentTabId: '',
            },
          ]}
          onClose={close}
          tabItemOps={{
            restartAction: tab => ({
              agentId: tab.id,
              kind: 'gateway',
              label: 'Restart Hermes Gateway…',
              disabled: false,
              run,
            }),
          }}
        />
      </PreferencesProvider>
    ))
    const opened = vi.fn()
    container.addEventListener('strip-menu-open', opened)
    const button = screen.getByRole('tab')
    button.focus()
    await fireEvent.keyDown(button, { key, shiftKey: key === 'F10' })
    await waitFor(() => expect(opened).toHaveBeenCalledOnce())
    expect(button).toHaveFocus()
    screen.getByText('Restart Hermes Gateway…').click()
    expect(run).toHaveBeenCalledOnce()
    expect(close).not.toHaveBeenCalled()
  })

  it('requires a fresh strip menu before opening a review for a changed provider', () => {
    renderRealStripMenu = true
    const inspect = vi.fn()
    const tab = {
      ...makeTab(TabType.AGENT, 'root'),
      parentTabId: '',
    }
    const [provider, setProvider] = createSignal(AgentProvider.CODEX)
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={[tab]}
          tabItemOps={{
            restartAction: (clicked) => {
              const initialProvider = provider()
              const gateway = initialProvider === AgentProvider.HERMES
              return {
                agentId: clicked.id,
                kind: gateway ? 'gateway' : 'process',
                label: gateway ? 'Restart Hermes Gateway…' : 'Restart Agent…',
                get disabled() { return initialProvider !== provider() },
                run: () => inspect(initialProvider),
              }
            },
          }}
        />
      </PreferencesProvider>
    ))
    const menu = screen.getByTestId('tab-bar-tab-menu')
    menu.showPopover()
    expect(menu.matches(':popover-open')).toBe(true)
    const held = screen.getByText('Restart Agent…')
    setProvider(AgentProvider.HERMES)
    fireEvent.click(held)
    expect(inspect).not.toHaveBeenCalled()
    expect(held).toHaveTextContent('Restart Agent…')
    expect(held).toBeDisabled()

    menu.hidePopover()
    menu.showPopover()
    screen.getByText('Restart Hermes Gateway…').click()
    expect(inspect).toHaveBeenCalledExactlyOnceWith(AgentProvider.HERMES)
  })

  it('shows shortcut hints on dialog menu items', () => {
    activateBindings(WORKSPACE_KEYBINDINGS, 'workspace')
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          newTab={{ ...defaultProps.newTab, availableProviders: [] }}
        />
      </PreferencesProvider>
    ))

    expect(screen.getAllByRole('menuitem', { name: /New Agent…\s*Ctrl\+N/ }).length).toBeGreaterThan(0)
    expect(screen.getAllByRole('menuitem', { name: /New Terminal…\s*Ctrl\+T/ }).length).toBeGreaterThan(0)
  })

  // The Agents and Terminals sections come from the shared NewTabMenuItems
  // block, which the branch context menu renders too. A provider glyph in the
  // more-menu opens an agent on the current tab context.
  it('opens the clicked provider from the more-menu on the current context', async () => {
    const onNewAgent = vi.fn()
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          newTab={{
            ...defaultProps.newTab,
            availableProviders: [AgentProvider.CLAUDE_CODE, AgentProvider.CODEX],
            onNewAgent,
          }}
        />
      </PreferencesProvider>
    ))

    // The mocked DropdownMenu renders every variant's children inline, so the
    // glyph exists once per menu host — click the first.
    await fireEvent.click(nthOf(screen.getAllByTestId(`menu-new-agent-${AgentProvider.CODEX}`), 0))

    expect(onNewAgent).toHaveBeenCalledWith(AgentProvider.CODEX)
  })

  it('renders draft buttons for agent, terminal, and browser plus the more-menu dropdown', () => {
    const onNewAgentAdvanced = vi.fn()
    const onNewTerminalAdvanced = vi.fn()
    const onNewBrowser = vi.fn()
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          newTab={{
            ...defaultProps.newTab,
            availableProviders: [AgentProvider.CLAUDE_CODE, AgentProvider.CODEX],
            onNewAgentAdvanced,
            onNewTerminalAdvanced,
            onNewBrowser,
          }}
        />
      </PreferencesProvider>
    ))

    expect(screen.queryByTestId(`new-agent-button-${AgentProvider.CLAUDE_CODE}`)).not.toBeInTheDocument()
    expect(screen.queryByTestId(`new-agent-button-${AgentProvider.CODEX}`)).not.toBeInTheDocument()

    const agentBtn = screen.getAllByTestId('new-tab-button')[0]!
    const terminalBtn = screen.getByTestId('new-terminal-button')
    const browserBtn = screen.getByTestId('new-browser-button')

    fireEvent.click(agentBtn)
    fireEvent.click(terminalBtn)
    fireEvent.click(browserBtn)

    expect(onNewAgentAdvanced).toHaveBeenCalledOnce()
    expect(onNewTerminalAdvanced).toHaveBeenCalledOnce()
    expect(onNewBrowser).toHaveBeenCalledOnce()
  })

  it('disables the browser draft button with the unavailable reason while preserving its accessible name', () => {
    const onNewBrowser = vi.fn()
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          newTab={{
            ...defaultProps.newTab,
            onNewBrowser,
            browserInfo: {
              browserAvailable: false,
              browserEnabled: true,
              browserReason: 'Chrome for Testing needs libnss3.so.',
            },
          }}
        />
      </PreferencesProvider>
    ))

    const browserBtn = screen.getByTestId('new-browser-button')
    expect(browserBtn).toBeDisabled()
    expect(browserBtn).toHaveAccessibleName('New Browser')
    expect(document.getElementById(browserBtn.getAttribute('aria-describedby')!)?.textContent).toBe('Chrome for Testing needs libnss3.so.')
    fireEvent.click(browserBtn)
    expect(onNewBrowser).not.toHaveBeenCalled()
  })

  it('uses the default disabled reason on the browser draft button when browser tabs are turned off', () => {
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          newTab={{
            ...defaultProps.newTab,
            browserInfo: {
              browserAvailable: true,
              browserEnabled: false,
              browserReason: '',
            },
          }}
        />
      </PreferencesProvider>
    ))

    const browserBtn = screen.getByTestId('new-browser-button')
    expect(browserBtn).toBeDisabled()
    expect(browserBtn).toHaveAccessibleName('New Browser')
    expect(document.getElementById(browserBtn.getAttribute('aria-describedby')!)?.textContent)
      .toContain('--browser-enabled=false')
  })

  it('disables all more-menu triggers while a menu quick-launch agent or shell is loading', () => {
    const first = render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          newTab={{
            ...defaultProps.newTab,
            newAgentLoadingProvider: AgentProvider.CLAUDE_CODE,
          }}
        />
      </PreferencesProvider>
    ))
    expect(screen.getByTestId('tab-more-menu')).toBeDisabled()
    expect(screen.getByTestId('collapsed-new-tab-button')).toBeDisabled()
    expect(screen.getByTestId('collapsed-overflow-button')).toBeDisabled()
    first.unmount()

    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          newTab={{
            ...defaultProps.newTab,
            newShellLoading: true,
          }}
        />
      </PreferencesProvider>
    ))
    expect(screen.getByTestId('tab-more-menu')).toBeDisabled()
    expect(screen.getByTestId('collapsed-new-tab-button')).toBeDisabled()
    expect(screen.getByTestId('collapsed-overflow-button')).toBeDisabled()
  })

  it('lists the worker\'s shells in the more-menu and opens the clicked one', async () => {
    const onNewTerminalWithShell = vi.fn()
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          newTab={{
            ...defaultProps.newTab,
            availableProviders: [],
            availableShells: ['/bin/zsh', '/bin/bash'],
            defaultShell: '/bin/zsh',
            onNewTerminalWithShell,
          }}
        />
      </PreferencesProvider>
    ))

    expect(nthOf(screen.getAllByText('/bin/zsh'), 0).closest('button')?.textContent).toContain('(default)')
    await fireEvent.click(nthOf(screen.getAllByText('/bin/bash'), 0))

    expect(onNewTerminalWithShell).toHaveBeenCalledWith('/bin/bash')
  })

  it('shows close button for all tab types when archived is false', () => {
    const tabs = [
      makeTab(TabType.AGENT, 'a1', 'Agent Olivia'),
      makeTab(TabType.TERMINAL, 't1', 'Terminal Liam'),
      makeTab(TabType.FILE, 'f1', 'File 1'),
    ]
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={tabs}
          archived={false}
        />
      </PreferencesProvider>
    ))
    const closeButtons = screen.getAllByTestId('tab-close')
    expect(closeButtons).toHaveLength(3)
  })

  it('shows a leading closing spinner, marks the tab row closing, and disables close without a second spinner', () => {
    const tabs: Tab[] = [
      {
        ...makeTab(TabType.AGENT, 'a1', 'Agent Olivia'),
        agentStatus: AgentStatus.ACTIVE,
      } as Tab,
    ]
    const [closingKeys, setClosingKeys] = createSignal<Set<string>>(new Set([`${TabType.AGENT}:a1`]))
    const onClose = vi.fn()
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={tabs}
          onClose={onClose}
          closingTabKeys={closingKeys()}
          archived={false}
        />
      </PreferencesProvider>
    ))
    const row = screen.getByTestId('tab')
    const closeBtn = screen.getByTestId('tab-close')
    expect(row).toHaveAttribute('data-closing', 'true')
    expect(within(row).getByTestId('tab-closing-spinner')).toBeInTheDocument()
    expect(row.querySelector('[data-working]')).toBeNull()
    expect(closeBtn).toBeDisabled()
    expect(closeBtn).not.toHaveAttribute('data-closing')
    expect(closeBtn.querySelector('.lucide-loader-circle')).toBeNull()

    fireEvent.click(closeBtn)
    fireEvent(row, new MouseEvent('auxclick', { bubbles: true, button: 1 }))
    expect(onClose).not.toHaveBeenCalled()

    setClosingKeys(new Set<string>())
    expect(row).not.toHaveAttribute('data-closing')
    expect(within(row).queryByTestId('tab-closing-spinner')).toBeNull()
    expect(closeBtn).not.toBeDisabled()
  })

  it('hides close buttons for all tab types when archived is true', () => {
    const tabs = [
      makeTab(TabType.AGENT, 'a1', 'Agent Olivia'),
      makeTab(TabType.TERMINAL, 't1', 'Terminal Liam'),
      makeTab(TabType.FILE, 'f1', 'readme.md'),
      makeTab(TabType.IMAGE, 'i1', 'image.png'),
    ]
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={tabs}
          archived={true}
        />
      </PreferencesProvider>
    ))
    const closeButtons = screen.queryAllByTestId('tab-close')
    expect(closeButtons).toHaveLength(0)
  })

  it('hides add-tab buttons when archived is true', () => {
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={[
            makeTab(TabType.AGENT, 'a1', 'Agent'),
          ]}
          archived={true}
          newTab={{ ...defaultProps.newTab, showAddButton: false }}
        />
      </PreferencesProvider>
    ))
    expect(screen.queryByTestId('new-tab-button')).not.toBeInTheDocument()
    expect(screen.queryByTestId('new-terminal-button')).not.toBeInTheDocument()
    expect(screen.queryByTestId('new-browser-button')).not.toBeInTheDocument()
    expect(screen.queryByTestId('tab-more-menu')).not.toBeInTheDocument()
  })

  it('scrolls the tab list horizontally on vertical wheel input when overflowing', () => {
    const tabs = [
      makeTab(TabType.AGENT, 'a1', 'Agent Olivia'),
      makeTab(TabType.TERMINAL, 't1', 'Terminal Liam'),
      makeTab(TabType.FILE, 'f1', 'File 1'),
    ]
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={tabs}
          archived={false}
        />
      </PreferencesProvider>
    ))

    const tabList = screen.getByTestId('tab-list') as HTMLDivElement
    Object.defineProperty(tabList, 'clientWidth', { configurable: true, value: 120 })
    Object.defineProperty(tabList, 'scrollWidth', { configurable: true, value: 480 })
    Object.defineProperty(tabList, 'scrollLeft', { configurable: true, writable: true, value: 0 })

    fireEvent.wheel(tabList, { deltaY: 60, deltaX: 0 })

    expect(tabList.scrollLeft).toBe(60)
  })

  it('renders the Advanced section with Expand agent thoughts before Show hidden messages', () => {
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          newTab={{ ...defaultProps.newTab, availableProviders: [] }}
        />
      </PreferencesProvider>
    ))

    expect(screen.getAllByText('Advanced').length).toBeGreaterThan(0)
    expect(screen.queryByText('Developer')).not.toBeInTheDocument()

    const expandItems = screen.getAllByRole('menuitemcheckbox', { name: /Expand Agent Thoughts/ })
    const hiddenItems = screen.getAllByRole('menuitemcheckbox', { name: /Show Hidden Messages/ })
    expect(expandItems.length).toBeGreaterThan(0)
    expect(hiddenItems.length).toBeGreaterThan(0)
    expect(nthOf(expandItems, 0).compareDocumentPosition(nthOf(hiddenItems, 0)) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
  })

  it('toggles Expand agent thoughts via the active tier (account default when unoverridden, browser pref when overridden)', async () => {
    updateUserSetting.mockClear()
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          newTab={{ ...defaultProps.newTab, availableProviders: [] }}
        />
      </PreferencesProvider>
    ))

    // The toggles carry role=menuitemcheckbox, so a screen reader announces
    // their on/off state; the display-only indicator is aria-hidden.
    const menuItem = nthOf(screen.getAllByRole('menuitemcheckbox', { name: /Expand Agent Thoughts/ }), 0)
    expect(menuItem).toHaveTextContent('Expand Agent Thoughts')
    expect(menuItem).toHaveAttribute('aria-checked', 'true')
    const checkbox = menuItem.querySelector('input[type="checkbox"]') as HTMLInputElement
    expect(checkbox.checked).toBe(true)
    expect(getBrowserPrefs().expandAgentThoughts).toBeUndefined()

    // No browser override active: toggling writes the Hub account setting, not a device override.
    fireEvent.click(menuItem)
    await waitFor(() => expect(updateUserSetting).toHaveBeenCalledWith(expect.objectContaining({
      key: 'expand_agent_thoughts',
      partialJson: 'false',
    })))
    expect(checkbox.checked).toBe(false)
    expect(menuItem).toHaveAttribute('aria-checked', 'false')
    expect(getBrowserPrefs().expandAgentThoughts).toBeUndefined()

    fireEvent.click(menuItem)
    await waitFor(() => expect(updateUserSetting).toHaveBeenCalledWith(expect.objectContaining({
      key: 'expand_agent_thoughts',
      partialJson: 'true',
    })))
    expect(checkbox.checked).toBe(true)
    expect(getBrowserPrefs().expandAgentThoughts).toBeUndefined()

    // With a device override active: toggling writes the browser override without an account RPC.
    updateUserSetting.mockClear()
    localStorageSet(KEY_BROWSER_PREFS, { expandAgentThoughts: true })
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          newTab={{ ...defaultProps.newTab, availableProviders: [] }}
        />
      </PreferencesProvider>
    ))
    const overriddenItems = screen.getAllByRole('menuitemcheckbox', { name: /Expand Agent Thoughts/ })
    const overriddenMenuItem = overriddenItems[overriddenItems.length - 1]!
    fireEvent.click(overriddenMenuItem)
    expect(overriddenMenuItem).toHaveAttribute('aria-checked', 'false')
    expect(getBrowserPrefs().expandAgentThoughts).toBe(false)
    expect(updateUserSetting).not.toHaveBeenCalled()
  })

  it('keeps About / Preferences out of the desktop more-options menu (titlebar owns them)', () => {
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          newTab={{ ...defaultProps.newTab, availableProviders: [] }}
        />
      </PreferencesProvider>
    ))
    expect(screen.queryByRole('menuitem', { name: /Preferences/ })).toBeNull()
    expect(screen.queryByRole('menuitem', { name: /About/ })).toBeNull()
    expect(screen.queryByText('App')).toBeNull()
  })
})

describe('tabBar tileActions for grid', () => {
  it('shows Make a 2×2 grid in the micro overflow when canMakeGrid is true', () => {
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tileActions={{
            canSplit: true,
            canMakeGrid: true,
            closeMode: { kind: 'tile' },
            onSplit: noop,
            onMakeGrid: noop,
            onClose: noop,
          }}
        />
      </PreferencesProvider>
    ))
    expect(screen.getByTestId('make-grid-menu-item')).toBeInTheDocument()
  })

  it('hides the make-grid menu item when canMakeGrid is false', () => {
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tileActions={{
            canSplit: true,
            canMakeGrid: false,
            closeMode: { kind: 'tile' },
            onSplit: noop,
            onMakeGrid: noop,
            onClose: noop,
          }}
        />
      </PreferencesProvider>
    ))
    expect(screen.queryByTestId('make-grid-menu-item')).toBeNull()
  })

  it('renders Close grid label for closeMode=grid', () => {
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tileActions={{
            canSplit: false,
            canMakeGrid: false,
            closeMode: { kind: 'grid', gridId: 'g1' },
            onSplit: noop,
            onMakeGrid: noop,
            onClose: noop,
          }}
        />
      </PreferencesProvider>
    ))
    expect(screen.getByTestId('close-grid-menu-item')).toHaveTextContent(/Close Grid/)
    expect(screen.queryByTestId('close-tile-menu-item')).toBeNull()
  })

  it('hides the tile-close menu item entirely for closeMode=none', () => {
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tileActions={{
            canSplit: false,
            canMakeGrid: false,
            closeMode: { kind: 'none' },
            onSplit: noop,
            onMakeGrid: noop,
            onClose: noop,
          }}
        />
      </PreferencesProvider>
    ))
    expect(screen.queryByTestId('close-grid-menu-item')).toBeNull()
    expect(screen.queryByTestId('close-tile-menu-item')).toBeNull()
  })
})

/**
 * A `Tab` is a join result, rebuilt whenever any field it derives from
 * `tabMetadata` changes. Keying the strip's `<For>` on those objects made every
 * such change dispose the row and mount a fresh one, which is fatal for the two
 * things a row can hold: the inline rename `<input>` that the user types
 * into, and `createSortable`'s drag handle.
 */
describe('tabBar row identity', () => {
  it('keeps the same row element when a tab field changes', () => {
    const [tabs, setTabs] = createSignal<Tab[]>([
      makeTab(TabType.AGENT, 'a1', 'Agent Olivia'),
      makeTab(TabType.TERMINAL, 't1', 'Terminal Liam'),
    ])
    render(() => (
      <PreferencesProvider>
        <TabBar {...defaultProps} tabs={tabs()} activeTabKey={`${TabType.AGENT}:a1`} />
      </PreferencesProvider>
    ))

    const before = screen.getAllByTestId('tab')
    expect(before).toHaveLength(2)

    // What a title rename, a git badge, an agent status flip or an MRU stamp
    // all look like from here: the SAME tabs, as freshly built objects.
    setTabs([
      makeTab(TabType.AGENT, 'a1', 'Agent Renamed'),
      makeTab(TabType.TERMINAL, 't1', 'Terminal Liam'),
    ])

    const after = screen.getAllByTestId('tab')
    expect(nthOf(after, 0), 'the row must be updated in place, not replaced').toBe(nthOf(before, 0))
    expect(nthOf(after, 1), 'an untouched sibling must not be remounted either').toBe(nthOf(before, 1))
    // ...and the change still reaches the DOM through the row's own reactivity.
    expect(nthOf(after, 0).textContent).toContain('Agent Renamed')
  })

  it('remounts rows only when a tab is actually added, removed, or reordered', () => {
    const [tabs, setTabs] = createSignal<Tab[]>([
      makeTab(TabType.AGENT, 'a1', 'Agent Olivia'),
      makeTab(TabType.TERMINAL, 't1', 'Terminal Liam'),
    ])
    render(() => (
      <PreferencesProvider>
        <TabBar {...defaultProps} tabs={tabs()} activeTabKey={`${TabType.AGENT}:a1`} />
      </PreferencesProvider>
    ))
    const before = screen.getAllByTestId('tab')

    setTabs([
      makeTab(TabType.AGENT, 'a1', 'Agent Olivia'),
      makeTab(TabType.TERMINAL, 't1', 'Terminal Liam'),
      makeTab(TabType.FILE, 'f1', 'readme.md'),
    ])

    const after = screen.getAllByTestId('tab')
    expect(after).toHaveLength(3)
    expect(nthOf(after, 0), 'adding a tab must not disturb the existing rows').toBe(nthOf(before, 0))
    expect(nthOf(after, 1)).toBe(nthOf(before, 1))
  })

  it('keeps the row that the user renames mounted through an unrelated tab\'s change', () => {
    const [tabs, setTabs] = createSignal<Tab[]>([
      makeTab(TabType.AGENT, 'a1', 'Agent Olivia'),
      makeTab(TabType.TERMINAL, 't1', 'Terminal Liam'),
    ])
    render(() => (
      <PreferencesProvider>
        <TabBar {...defaultProps} tabs={tabs()} activeTabKey={`${TabType.AGENT}:a1`} />
      </PreferencesProvider>
    ))

    // Double-click opens the inline rename input on the agent row.
    fireEvent.dblClick(nthOf(screen.getAllByTestId('tab'), 0))
    const input = document.querySelector('input.tabEditInput') as HTMLInputElement
    expect(input, 'double-click must open the rename input').toBeTruthy()
    fireEvent.input(input, {
      target: { value: 'half-typed name' },
    })

    // A sibling's status flips while the user is mid-rename.
    setTabs([
      makeTab(TabType.AGENT, 'a1', 'Agent Olivia'),
      makeTab(TabType.TERMINAL, 't1', 'Terminal Renamed Elsewhere'),
    ])

    const stillThere = document.querySelector('input.tabEditInput') as HTMLInputElement
    expect(stillThere, 'the rename input must survive a sibling row updating').toBe(input)
    expect(stillThere.value, 'and keep what the user typed').toBe('half-typed name')
  })

  it('saves the first rename after an Escape cancellation', () => {
    const tab = makeTab(TabType.AGENT, 'a1', 'Alpha')
    const onRename = vi.fn()
    render(() => (
      <PreferencesProvider>
        <TabBar {...defaultProps} tabs={[tab]} activeTabKey={tabKey(tab)} onRename={onRename} />
      </PreferencesProvider>
    ))
    fireEvent.dblClick(screen.getByTestId('tab'))
    fireEvent.keyDown(screen.getByTestId('tab-rename-input'), { key: 'Escape' })
    expect(onRename).not.toHaveBeenCalled()
    fireEvent.dblClick(screen.getByTestId('tab'))
    const input = screen.getByTestId('tab-rename-input')
    fireEvent.input(input, {
      target: { value: 'Beta' },
    })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onRename).toHaveBeenCalledExactlyOnceWith(tab, 'Beta')
  })

  it('reveals simultaneous selections in two strips before the next frame', () => {
    const drafts = createDraftTabStore()
    const launcher = { drafts } as Launcher
    const tab = makeTab(TabType.AGENT, 'a', 'Alpha')
    const other = makeTab(TabType.AGENT, 'b', 'Beta')
    render(() => (
      <PreferencesProvider>
        <TabBar {...defaultProps} tileId="one" tabs={[tab]} activeTabKey={tabKey(tab)} launcher={launcher} />
        <TabBar {...defaultProps} tileId="two" tabs={[other]} activeTabKey={tabKey(other)} launcher={launcher} />
      </PreferencesProvider>
    ))
    const strips = screen.getAllByTestId('tab-list')
    for (const strip of strips) {
      Object.defineProperty(strip, 'clientWidth', { value: 200 })
      strip.getBoundingClientRect = () => new DOMRect(0, 0, 200, 24)
      within(strip).getByTestId('tab').getBoundingClientRect = () => new DOMRect(300, 0, 100, 24)
    }
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)
    try {
      drafts.selectReal('one', tabKey(tab))
      drafts.selectReal('two', tabKey(other))
      frames.runFrames()
      expect(strips.map(strip => strip.scrollLeft)).toEqual([250, 250])
      // A moved tab must not cause its old strip to scroll to the replacement.
      strips[0]!.scrollLeft = 0
      drafts.selectReal('one', tabKey(tab))
      drafts.selectReal('one', tabKey(other))
      frames.runFrames()
      expect(strips[0]!.scrollLeft).toBe(0)
      expect(drafts.stripReveal('one')).toBeUndefined()
    }
    finally {
      vi.unstubAllGlobals()
    }
  })

  it('ignores a browser dblclick whose preceding click landed on a different tab', () => {
    const tabs = [
      makeTab(TabType.AGENT, 'a1', 'Alpha'),
      makeTab(TabType.AGENT, 'a2', 'Beta'),
    ]
    render(() => (
      <PreferencesProvider>
        <TabBar {...defaultProps} tabs={tabs} activeTabKey={`${TabType.AGENT}:a1`} />
      </PreferencesProvider>
    ))

    const rows = screen.getAllByTestId('tab')
    const alpha = nthOf(rows, 0)
    const beta = nthOf(rows, 1)

    // Two rapid clicks on different tabs (e.g. after strip scroll/resize)
    // can cause the browser to synthesize `dblclick` on the second tab.
    fireEvent.click(alpha)
    fireEvent.click(beta)
    fireEvent.dblClick(beta)
    expect(screen.queryByTestId('tab-rename-input')).toBeNull()

    // Clicking the same tab a second time followed by dblclick still renames.
    fireEvent.click(beta)
    fireEvent.dblClick(beta)
    expect(screen.getByTestId('tab-rename-input')).toBeInTheDocument()
  })

  it('ignores a browser dblclick after closing another tab slides a neighbor under the pointer', () => {
    const tabs = [
      makeTab(TabType.AGENT, 'a1', 'Alpha'),
      makeTab(TabType.AGENT, 'a2', 'Beta'),
    ]
    render(() => (
      <PreferencesProvider>
        <TabBar {...defaultProps} tabs={tabs} activeTabKey={`${TabType.AGENT}:a1`} />
      </PreferencesProvider>
    ))

    const rows = screen.getAllByTestId('tab')
    const alphaClose = within(nthOf(rows, 0)).getByTestId('tab-close')
    const beta = nthOf(rows, 1)

    fireEvent.click(alphaClose)
    fireEvent.click(beta)
    fireEvent.dblClick(beta)
    expect(screen.queryByTestId('tab-rename-input')).toBeNull()
  })

  it('opens inline rename on a touch double-tap in the desktop strip without triggering new tab', () => {
    vi.useFakeTimers()
    try {
      const onSelect = vi.fn()
      const onNewAgentAdvanced = vi.fn()
      const tabs = [makeTab(TabType.AGENT, 'a1', 'Alpha')]
      render(() => (
        <PreferencesProvider>
          <TabBar
            {...defaultProps}
            tabs={tabs}
            activeTabKey={`${TabType.AGENT}:a1`}
            onSelect={onSelect}
            newTab={{ ...defaultProps.newTab, onNewAgentAdvanced }}
          />
        </PreferencesProvider>
      ))

      const row = screen.getByTestId('tab')
      dispatchTouchTap(row, 1, 40, 16)
      expect(onSelect).toHaveBeenCalledTimes(1)
      expect(screen.queryByTestId('tab-rename-input')).toBeNull()

      vi.advanceTimersByTime(140)
      dispatchTouchTap(row, 2, 40, 16)
      expect(onSelect).toHaveBeenCalledTimes(1)
      expect(screen.getByTestId('tab-rename-input')).toBeInTheDocument()

      // A trailing browser dblclick is absorbed by the row and never bubbles to the empty strip.
      fireEvent.dblClick(row)
      expect(onNewAgentAdvanced).not.toHaveBeenCalled()

      // Double-clicking inside the rename input selects text without bubbling to the empty strip.
      fireEvent.dblClick(screen.getByTestId('tab-rename-input'))
      expect(onNewAgentAdvanced).not.toHaveBeenCalled()
    }
    finally {
      vi.useRealTimers()
    }
  })
})

describe('TabBar terminal status', () => {
  const terminal = (status: TerminalStatus): Tab => ({
    ...makeTab(TabType.TERMINAL, 't1', 'Terminal Liam'),
    workerId: 'w-1',
    status,
  } as Tab)

  function renderTab(tab: Tab, isWorkerStreamOnline: (workerId: string) => boolean) {
    render(() => (
      <PreferencesProvider>
        <TabBar {...defaultProps} isWorkerStreamOnline={isWorkerStreamOnline} tabs={[tab]} />
      </PreferencesProvider>
    ))
    return () => screen.getByTestId('tab')
  }

  it('shows a READY terminal as disconnected for as long as its worker is offline', () => {
    const workerOnline = createWorkerOnlineStore()
    const row = renderTab(terminal(TerminalStatus.READY), workerOnline.isOnline)
    const label = () => within(row()).getByText('Terminal Liam')
    expect(row().dataset.terminalStatus).toBe(String(TerminalStatus.READY))
    expect(label()).not.toHaveClass(terminalStatusStyles.disconnected)

    workerOnline.setOnline('w-1', false)
    expect(row().dataset.terminalStatus).toBe(TERMINAL_DISCONNECTED)
    expect(label()).toHaveClass(terminalStatusStyles.disconnected)

    workerOnline.setOnline('w-1', true)
    expect(row().dataset.terminalStatus).toBe(String(TerminalStatus.READY))
    expect(label()).not.toHaveClass(terminalStatusStyles.disconnected)
  })

  it('keeps a STARTING terminal of an offline worker as STARTING', () => {
    const row = renderTab(terminal(TerminalStatus.STARTING), () => false)

    expect(row().dataset.terminalStatus).toBe(String(TerminalStatus.STARTING))
  })

  it('publishes no terminal status for another tab kind', () => {
    const row = renderTab(makeTab(TabType.AGENT, 'a1', 'Agent Olivia'), () => false)

    expect(row().dataset.terminalStatus).toBeUndefined()
  })
})

// The status a process reported (`leapmux tab status set`), beside
// the tab's title.
describe('TabBar tab status', () => {
  function renderTabs(tabs: () => Tab[]) {
    render(() => (
      <PreferencesProvider>
        <TabBar {...defaultProps} tabs={tabs()} />
      </PreferencesProvider>
    ))
  }

  it('shows the status of the tab that has one, and only there', () => {
    renderTabs(() => [
      {
        ...makeTab(TabType.AGENT, 'a1', 'Builder'),
        pinned: true,
        tabStatus: { text: 'Running the tests', progressPercent: 40, tone: 'warning' },
      } as Tab,
      makeTab(TabType.TERMINAL, 't1', 'Shell'),
    ])

    const [builder, shell] = screen.getAllByTestId('tab')
    if (builder === undefined || shell === undefined)
      throw new Error('expected two tab rows')
    expect(within(builder).getByRole('tab')).toHaveAttribute('aria-description', 'Pinned, Running the tests (40%)')
    const status = within(builder).getByTestId('tab-status')
    expect(status).toHaveAttribute('data-tone', 'warning')
    expect(within(status).getByTestId('tab-status-text')).toHaveTextContent('Running the tests')
    const progress = within(status).getByRole('progressbar', { name: 'Running the tests' })
    expect(status).toHaveTextContent('40%')
    expect(progress).toHaveAttribute('aria-valuenow', '40')
    expect(progress).toHaveAttribute('data-tone', 'warning')
    expect(within(shell).queryByTestId('tab-status')).toBeNull()
    expect(within(shell).queryByRole('progressbar')).toBeNull()
  })

  it('follows a status that is set, replaced and cleared on a live row', () => {
    const [status, setStatus] = createSignal<Tab['tabStatus']>(undefined)
    // Rendered here rather than through renderTabs: solid/reactivity rejects an
    // accessor handed to a plain helper.
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={[
            {
              ...makeTab(TabType.AGENT, 'a1', 'Builder'),
              tabStatus: status(),
            } as Tab,
          ]}
        />
      </PreferencesProvider>
    ))
    const row = () => screen.getByTestId('tab')
    expect(within(row()).queryByTestId('tab-status')).toBeNull()

    setStatus({ text: 'Building', progressPercent: undefined, tone: 'neutral' })
    expect(within(row()).getByTestId('tab-status-text')).toHaveTextContent('Building')
    expect(within(row()).queryByRole('progressbar')).toBeNull()

    setStatus({ text: 'Build failed', progressPercent: undefined, tone: 'error' })
    expect(within(row()).getByTestId('tab-status')).toHaveAttribute('data-tone', 'error')

    setStatus(undefined)
    expect(within(row()).queryByTestId('tab-status')).toBeNull()
  })
})

describe('tabBar tooltip mode', () => {
  let origShowPopover: typeof HTMLElement.prototype.showPopover

  beforeEach(() => {
    vi.useFakeTimers()
    origShowPopover = HTMLElement.prototype.showPopover
    HTMLElement.prototype.showPopover = vi.fn()
  })

  afterEach(() => {
    HTMLElement.prototype.showPopover = origShowPopover
    vi.useRealTimers()
  })

  function renderTabs(tabs: Tab[]) {
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={tabs}
          activeTabKey={tabs[0]
            ? tabKey(tabs[0])
            : null}
        />
      </PreferencesProvider>
    ))
  }

  function hoverLabel(text: string) {
    // jsdom reports zero widths, so nothing is ever "clipped" here — which is
    // exactly the condition that used to suppress the PTY title.
    fireEvent.mouseEnter(screen.getByText(text))
    vi.advanceTimersByTime(700)
  }

  it('shows a terminal tooltip carrying the live PTY title even when nothing is clipped', () => {
    const tab = {
      ...makeTab(TabType.TERMINAL, 't1', 'Terminal Liam'),
      ptyTitle: 'vim src/app.ts',
    } as Tab
    renderTabs([tab])

    hoverLabel('Terminal Liam')

    expect(screen.getByRole('tooltip', { hidden: true }).textContent).toContain('vim src/app.ts')
  })

  it('shows the same live details on an unclipped title and its badge', () => {
    const [percent, setPercent] = createSignal(0)
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={[{
            type: TabType.TERMINAL,
            id: 'build',
            workspaceId: 'ws-1',
            title: 'Build',
            ptyTitle: 'make all',
            pinned: true,
            tabStatus: { text: 'Compiling', progressPercent: percent(), tone: 'neutral' },
          }]}
        />
      </PreferencesProvider>
    ))
    const label = screen.getByText('Build')
    const tooltip = hoverForTooltip(label)
    expect(tooltip).toHaveTextContent('Build')
    expect(tooltip).toHaveTextContent('make all')
    expect(tooltip).toHaveTextContent('Compiling (0%)')
    expect(tooltip).toHaveTextContent('Pinned')
    setPercent(100)
    expect(tooltip).toHaveTextContent('Compiling (100%)')
    const updated = tooltip?.textContent
    unhoverTooltip(label)
    expect(hoverForTooltip(screen.getByTestId('tab-status'))?.textContent).toBe(updated)
  })

  it('shows pin or child details on a fitting title without a badge', () => {
    const [children, setChildren] = createSignal(1)
    const tabs = [
      makeTab(TabType.AGENT, 'root', 'Parent'),
      { ...makeTab(TabType.AGENT, 'pinned', 'Review'), pinned: true },
    ]
    render(() => (
      <PreferencesProvider>
        <TabBar {...defaultProps} tabs={tabs} childCount={tab => tab.id === 'root' ? children() : 0} />
      </PreferencesProvider>
    ))
    const parent = screen.getByText('Parent')
    const tooltip = hoverForTooltip(parent)
    expect(tooltip).toHaveTextContent('1 child tab')
    setChildren(2)
    expect(tooltip).toHaveTextContent('2 child tabs')
    unhoverTooltip(parent)
    setChildren(0)
    expect(hoverForTooltip(parent)).toBeNull()
    expect(hoverForTooltip(screen.getByText('Review'))).toHaveTextContent('Pinned')
  })

  it('keeps the clipped-only mode when the tooltip merely repeats the label', () => {
    renderTabs([
      makeTab(TabType.AGENT, 'a1', 'Agent Olivia'),
    ])

    hoverLabel('Agent Olivia')

    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })

  it('shows the full title alone when a plain tab is clipped', () => {
    renderTabs([makeTab(TabType.AGENT, 'a1', 'Review changes')])
    const title = screen.getByText('Review changes')
    stubClipped(title)
    expect(hoverForTooltip(title)?.textContent).toBe('Review changes')
  })

  it('keeps the clipped-only mode for a terminal with no PTY title', () => {
    renderTabs([
      makeTab(TabType.TERMINAL, 't1', 'Terminal Liam'),
    ])

    hoverLabel('Terminal Liam')

    expect(screen.queryByRole('tooltip', { hidden: true })).toBeNull()
  })
})

/**
 * The mobile variant replaces the horizontal strip with a chip that shows the
 * name of the active tab and opens the tab list dropping from the tab bar. The
 * strip itself must not render — a phone viewport cannot fit it, which is the
 * point.
 */
describe('tabBar mobile variant', () => {
  interface MobileOpts {
    tabItemOps?: import('~/stores/tab.types').TabItemOps
    onSelect?: (tab: Tab) => void
    onClose?: (tab: Tab) => void
    onRename?: (tab: Tab, title: string) => void
    onNewAgentAdvanced?: () => void
    onToggleDrawer?: (side: 'left' | 'right') => void
    draftCount?: () => number
    onToggleDrafts?: () => void
    showAddButton?: boolean
    archived?: boolean
    initialOverlay?: MobileOverlay
    closingTabKeys?: () => Set<string>
    navigation?: import('./NavigationControls').NavigationControlsProps
    onOpenSearch?: () => void
  }

  /**
   * Renders the mobile bar with the real overlay state machine, the same
   * contract AppShell's overlay state feeds it.
   */
  function renderMobileTabBar(tabs: Tab[] | (() => Tab[]), activeTabKey: string | null, opts: MobileOpts = {}) {
    const mobileOverlay = createMobileOverlayState()
    if (opts.initialOverlay === 'left' || opts.initialOverlay === 'right')
      mobileOverlay.openDrawer(opts.initialOverlay)
    else if (opts.initialOverlay === 'sheet')
      mobileOverlay.toggleSheet()
    const onToggleSheetSpy = vi.fn(() => mobileOverlay.toggleSheet())
    const view = render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={typeof tabs === 'function'
            ? tabs()
            : tabs}
          activeTabKey={activeTabKey}
          tabItemOps={opts.tabItemOps}
          {...(opts.archived !== undefined
            ? { archived: opts.archived }
            : {})}
          {...(opts.closingTabKeys !== undefined
            ? { closingTabKeys: opts.closingTabKeys() }
            : {})}
          onSelect={opts.onSelect ?? noop}
          onClose={opts.onClose ?? noop}
          onRename={opts.onRename ?? noop}
          newTab={{
            ...defaultProps.newTab,
            ...(opts.showAddButton !== undefined
              ? { showAddButton: opts.showAddButton }
              : {}),
            ...(opts.onNewAgentAdvanced !== undefined
              ? { onNewAgentAdvanced: opts.onNewAgentAdvanced }
              : {}),
          }}
          mobile={{
            overlay: mobileOverlay.overlay,
            onToggleDrawer: (side) => {
              mobileOverlay.toggleDrawer(side)
              opts.onToggleDrawer?.(side)
            },
            onToggleSheet: onToggleSheetSpy,
            onCloseSheet: mobileOverlay.closeSheet,
            ...(opts.draftCount !== undefined
              ? { draftCount: opts.draftCount }
              : {}),
            ...(opts.onToggleDrafts !== undefined
              ? { onToggleDrafts: opts.onToggleDrafts }
              : {}),
            onOpenSearch: opts.onOpenSearch ?? (() => {}),
          }}
          {...(opts.navigation !== undefined
            ? { navigation: opts.navigation }
            : {})}
        />
      </PreferencesProvider>
    ))
    return { view, overlay: mobileOverlay.overlay, onToggleSheetSpy }
  }

  const twoTabs = () => [
    makeTab(TabType.AGENT, 'a1', 'Agent Olivia'),
    makeTab(TabType.TERMINAL, 't1', 'Terminal Liam'),
  ]

  it('mounts only nearby rows and keeps keyboard navigation across thousands of tabs', async () => {
    const tabs = Array.from({ length: 2000 }, (_, i) => makeTab(TabType.AGENT, String(i), `Tab ${i}`))
    const [current, setCurrent] = createSignal(tabs)
    // oxlint-disable-next-line solid/reactivity -- renderMobileTabBar reads the accessor in the tabs prop.
    renderMobileTabBar(current, tabKey(tabs[1000]!), { initialOverlay: 'sheet' })
    expect(screen.getAllByTestId('tab-sheet-row').length).toBeLessThan(60)
    const selected = screen.getByRole('tab', { name: 'Tab 1000' })
    await waitFor(() => expect(selected).toHaveFocus())
    expect(selected).toHaveAttribute('aria-setsize', '2000')
    expect(selected).toHaveAttribute('aria-posinset', '1001')
    fireEvent.keyDown(selected, { key: 'End' })
    const last = screen.getByRole('tab', { name: 'Tab 1999' })
    expect(last).toHaveFocus()
    fireEvent.keyDown(last, { key: 'ArrowDown' })
    expect(screen.getByRole('tab', { name: 'Tab 0' })).toHaveFocus()
    setCurrent(tabs.slice(0, 2))
    expect(screen.getAllByTestId('tab-sheet-row')).toHaveLength(2)
  })

  it('keeps a focused row and a pinned divider during a long scroll without losing scroll height', async () => {
    const tabs = Array.from({ length: 300 }, (_, i) => ({
      ...makeTab(TabType.AGENT, String(i), `Item ${i}`),
      pinned: i < 20,
    }))
    renderMobileTabBar(tabs, tabKey(tabs[0]!), { initialOverlay: 'sheet' })
    const first = screen.getByRole('tab', { name: 'Item 0' })
    await waitFor(() => expect(first).toHaveFocus())
    const list = screen.getByTestId('tab-sheet-list')
    const scroller = list.parentElement!
    Object.defineProperty(scroller, 'clientHeight', { value: 440 })
    list.getBoundingClientRect = () => new DOMRect(0, -scroller.scrollTop, 320, 13200)
    scroller.scrollTop = 44 * 150
    fireEvent.scroll(scroller)
    expect(first).toHaveFocus()
    expect(screen.getByTestId('tab-sheet-pinned-divider').previousElementSibling).toHaveAttribute('data-tab-id', '19')
    expect(screen.getByRole('tab', { name: 'Item 150' })).toBeInTheDocument()
    expect(screen.queryByRole('tab', { name: 'Item 100' })).toBeNull()
    const gaps = Array.from(list.querySelectorAll<HTMLElement>(':scope > [aria-hidden="true"]'))
    const skipped = gaps.reduce((sum, gap) => sum + Number.parseFloat(gap.style.height || '0'), 0)
    expect(skipped + screen.getAllByTestId('tab-sheet-row').length * 44).toBe(tabs.length * 44)
    scroller.scrollTop = -10
    fireEvent.scroll(scroller)
    expect(screen.getByRole('tab', { name: 'Item 1' })).toBeInTheDocument()
    expect(screen.queryByRole('tab', { name: 'Item 150' })).toBeNull()
  })

  it('the sheet header counts tabs, with a singular form for one', () => {
    const two = renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`)
    fireEvent.click(screen.getByTestId('tab-chip'))
    expect(screen.getByTestId('tab-sheet-title')).toHaveTextContent('2 tabs')
    two.view.unmount()

    renderMobileTabBar([
      makeTab(TabType.AGENT, 'a1', 'Agent Olivia'),
    ], `${TabType.AGENT}:a1`)
    fireEvent.click(screen.getByTestId('tab-chip'))
    expect(screen.getByTestId('tab-sheet-title')).toHaveTextContent('1 tab')
  })

  it('renders the chip instead of the strip, with the active tab and the count', () => {
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`)

    expect(screen.queryByTestId('tab-list')).toBeNull()
    const chip = screen.getByTestId('tab-chip')
    expect(chip).toHaveTextContent('Agent Olivia')
    expect(chip).toHaveAttribute('aria-expanded', 'false')
    expect(screen.getByTestId('tab-chip-count')).toHaveTextContent('2')
  })

  it('shows closing feedback on the mobile chip and sheet row without a second spinner on close', () => {
    const [closingKeys, setClosingKeys] = createSignal<Set<string>>(new Set([`${TabType.AGENT}:a1`]))
    const tabs: Tab[] = [
      { ...makeTab(TabType.AGENT, 'a1', 'Agent Olivia'), agentStatus: AgentStatus.ACTIVE } as Tab,
      makeTab(TabType.TERMINAL, 't1', 'Terminal Liam'),
    ]
    renderMobileTabBar(tabs, `${TabType.AGENT}:a1`, {
      initialOverlay: 'sheet',
      closingTabKeys: closingKeys,
    })

    const chip = screen.getByTestId('tab-chip')
    expect(chip).toHaveAttribute('data-closing', 'true')
    expect(within(chip).getByTestId('tab-closing-spinner')).toBeInTheDocument()
    expect(chip.querySelector('[data-working]')).toBeNull()

    const [closingRow, idleRow] = screen.getAllByTestId('tab-sheet-row')
    expect(closingRow).toHaveAttribute('data-closing', 'true')
    expect(within(closingRow!).getByTestId('tab-closing-spinner')).toBeInTheDocument()
    expect(closingRow!.querySelector('[data-working]')).toBeNull()
    const closeBtn = within(closingRow!).getByTestId('tab-close')
    expect(closeBtn).toBeDisabled()
    expect(closeBtn.querySelector('.lucide-loader-circle')).toBeNull()
    expect(idleRow).not.toHaveAttribute('data-closing')
    expect(within(idleRow!).queryByTestId('tab-closing-spinner')).toBeNull()

    setClosingKeys(new Set<string>())
    expect(chip).not.toHaveAttribute('data-closing')
    expect(within(chip).queryByTestId('tab-closing-spinner')).toBeNull()
    expect(closingRow).not.toHaveAttribute('data-closing')
    expect(within(closingRow!).queryByTestId('tab-closing-spinner')).toBeNull()
    expect(closeBtn).not.toBeDisabled()
  })

  it('keeps no sheet rows mounted while the sheet is closed, and none reachable by Tab', () => {
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`)

    // A closed sheet holds no rows: nothing to tab to, no invisible
    // droppables, no per-row drag state for the whole session.
    expect(screen.queryByTestId('tab-sheet-row')).toBeNull()
    expect(screen.queryByTestId('tab-sheet-list')).toBeNull()
    // The empty panel is hidden from assistive tech while closed.
    expect(screen.getByTestId('tab-sheet')).toHaveAttribute('aria-hidden', 'true')
  })

  it('opens the sheet on chip tap, lists every tab, and marks the active one', async () => {
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`)

    fireEvent.click(screen.getByTestId('tab-chip'))
    await flush()

    const rows = screen.getAllByTestId('tab-sheet-row')
    expect(rows).toHaveLength(2)
    expect(rows[0]?.querySelector('[role=tab]')).toHaveAttribute('aria-selected', 'true')
    expect(rows[1]?.querySelector('[role=tab]')).toHaveAttribute('aria-selected', 'false')
    expect(rows[1]).toHaveTextContent('Terminal Liam')
    // The rows sit in a tablist, and the panel is exposed while open.
    expect(screen.getByTestId('tab-sheet-list')).toHaveAttribute('role', 'tablist')
    expect(screen.getByTestId('tab-sheet')).not.toHaveAttribute('aria-hidden')
  })

  it('unmounts the sheet rows after the slide-out, not at the close itself', async () => {
    vi.useFakeTimers()
    try {
      renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`)
      fireEvent.click(screen.getByTestId('tab-chip'))
      await flush()
      expect(screen.getAllByTestId('tab-sheet-row')).toHaveLength(2)

      fireEvent.keyDown(screen.getByTestId('tab-sheet'), { key: 'Escape' })
      await flush()
      // The rows ride out with the panel — the slide needs them mounted.
      expect(screen.getAllByTestId('tab-sheet-row')).toHaveLength(2)

      // Once the slide runs for its whole duration, they are gone: no invisible
      // droppables, nothing left to tab to, and the panel hides from
      // assistive tech again.
      vi.advanceTimersByTime(motion.medium + 100)
      await flush()
      expect(screen.queryByTestId('tab-sheet-row')).toBeNull()
      expect(screen.getByTestId('tab-sheet')).toHaveAttribute('aria-hidden', 'true')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('tapping a sheet row closes the sheet before selecting the tab', () => {
    let readOverlay: (() => MobileOverlay) | undefined
    let overlayDuringSelect: MobileOverlay | undefined
    const onSelect = vi.fn((_tab: Tab) => {
      overlayDuringSelect = readOverlay?.()
    })
    const { overlay } = renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, { onSelect })
    readOverlay = overlay

    fireEvent.click(screen.getByTestId('tab-chip'))
    fireEvent.click(nthOf(screen.getAllByTestId('tab-sheet-row'), 1))

    expect(onSelect).toHaveBeenCalledOnce()
    expect(onSelect.mock.calls[0]?.[0]?.id).toBe('t1')
    expect(overlayDuringSelect).toBe('none')
    expect(screen.getByTestId('tab-sheet')).not.toHaveClass('sheetPanelOpen')
  })

  it('the sheet close button closes the tab without dismissing the sheet first', () => {
    const onClose = vi.fn()
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, { onClose })

    fireEvent.click(screen.getByTestId('tab-chip'))
    fireEvent.click(nthOf(screen.getAllByTestId('tab-close'), 0))

    expect(onClose).toHaveBeenCalledOnce()
    expect(onClose.mock.calls[0]?.[0].id).toBe('a1')
    // The sheet stays up: closing one tab is not a reason to hide the rest.
    expect(screen.getByTestId('tab-sheet')).toHaveClass('sheetPanelOpen')
  })

  it('the chip routes through the overlay owner\'s toggle', () => {
    const onToggleDrawer = vi.fn()
    const { onToggleSheetSpy } = renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, { onToggleDrawer })

    // The chip asks the one owner to swap the sheet in; the drawers close as
    // a property of that state, not as a side effect here.
    const chip = screen.getByTestId('tab-chip')
    fireEvent.click(chip)
    expect(chip).toHaveAttribute('aria-expanded', 'true')
    expect(onToggleSheetSpy).toHaveBeenCalledOnce()

    // The bar's drawer buttons route through the same owner.
    fireEvent.click(screen.getByRole('button', { name: 'Toggle Workspaces' }))
    expect(onToggleDrawer).toHaveBeenCalledWith('left')
    fireEvent.click(screen.getByRole('button', { name: 'Toggle Files' }))
    expect(onToggleDrawer).toHaveBeenCalledWith('right')
    expect(onToggleDrawer).toHaveBeenCalledTimes(2)
  })

  it('shows mobile Drafts trigger pill when count > 0 and routes click to onToggleDrafts', () => {
    const onToggleDrafts = vi.fn()
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, {
      draftCount: () => 2,
      onToggleDrafts,
    })
    const pill = screen.getByTestId('mobile-drafts-trigger-pill')
    expect(screen.getByTestId('drafts-trigger-count')).toHaveTextContent('2')
    fireEvent.click(pill)
    expect(onToggleDrafts).toHaveBeenCalledOnce()
  })

  it('invokes onOpenSearch when the mobile header Search trigger is tapped', () => {
    const onOpenSearch = vi.fn()
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, { onOpenSearch })
    fireEvent.click(screen.getByTestId('mobile-search-trigger'))
    expect(onOpenSearch).toHaveBeenCalledOnce()
  })
  it('the files toggle sits at the right end of the bar, chip or no chip', () => {
    // The chip's `flex: 1` fills the bar's middle, which is what lands the
    // files toggle at the right end. With the chip hidden (no tabs) a spacer
    // holds that flex role — without it the trailing chrome collapses against
    // the head of the bar.
    const barChromeLabels = () =>
      [
        ...screen.getByTestId('tab-bar').querySelectorAll('button'),
      ]
        // The "+" dropdown's menu items render inline (the mock above draws
        // its children in place) -- they are not bar chrome, labelled or not.
        // Each one carries a menu item role; only the controls without one
        // carry the layout.
        .filter(b => !b.getAttribute('role')?.startsWith('menuitem'))
        .map(b => b.getAttribute('aria-label') ?? b.dataset.testid ?? '')
        .filter(label => label !== '')

    const rendered = renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`)
    expect(barChromeLabels()).toEqual([
      'Menu',
      'Toggle Workspaces',
      'tab-chip',
      'New Tab',
      'More Tab Options',
      'Search',
      'Toggle Files',
    ])
    expect(screen.queryByTestId('tab-bar-spacer')).toBeNull()
    rendered.view.unmount()

    const noTabs = renderMobileTabBar([], null)
    expect(barChromeLabels()).toEqual([
      'Menu',
      'Toggle Workspaces',
      'New Tab',
      'More Tab Options',
      'Search',
      'Toggle Files',
    ])
    expect(screen.getByTestId('tab-bar-spacer')).toBeInTheDocument()
    noTabs.view.unmount()

    renderMobileTabBar([], null, { showAddButton: false })
    expect(barChromeLabels()).toEqual(['Menu', 'Toggle Workspaces', 'Search', 'Toggle Files'])
    expect(screen.getByTestId('tab-bar-spacer')).toBeInTheDocument()
    expect(screen.queryByTestId('collapsed-new-tab-button')).toBeNull()
  })

  it('tracks drawer open state on the left and right sidebar toggles', () => {
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`)
    const leftBtn = screen.getByRole('button', { name: 'Toggle Workspaces' })
    const rightBtn = screen.getByRole('button', { name: 'Toggle Files' })

    expect(leftBtn).toHaveAttribute('aria-expanded', 'false')
    expect(rightBtn).toHaveAttribute('aria-expanded', 'false')

    fireEvent.click(leftBtn)
    expect(leftBtn).toHaveAttribute('aria-expanded', 'true')
    expect(rightBtn).toHaveAttribute('aria-expanded', 'false')

    // Opening the opposite drawer closes the first through the shared overlay state.
    fireEvent.click(rightBtn)
    expect(leftBtn).toHaveAttribute('aria-expanded', 'false')
    expect(rightBtn).toHaveAttribute('aria-expanded', 'true')

    fireEvent.click(rightBtn)
    expect(rightBtn).toHaveAttribute('aria-expanded', 'false')
  })

  it('exposes About, Developer tools, Preferences, and Log out in a dedicated app menu instead of the + menu', () => {
    setShowAboutDialog.mockClear()
    openPreferences.mockClear()
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`)

    const trigger = screen.getByTestId('app-menu-trigger')
    expect(trigger).toHaveAttribute('aria-label', 'Menu')
    expect(screen.queryByText('App')).toBeNull()

    const appMenu = within(screen.getByTestId('app-menu'))
    const about = appMenu.getByRole('menuitem', { name: /About/ })
    const attention = devtoolsAttention(menuScope.signal)
    attention.record({
      route: 'desktop',
      label: 'Studio',
      online: true,
      os: 'darwin',
      loading: false,
      status: setupHost('studio', {
        agents: {
          state: SetupCapabilityState.ON,
          notes: [
            { severity: SetupNoteSeverity.ERROR },
          ],
        },
      }),
    })
    const devTools = appMenu.getByRole('menuitem', { name: 'Developer Tools…' })
    expect(devTools).toHaveAttribute('aria-description', 'Developer tools need attention')
    attention.replace([], true)
    expect(devTools).not.toHaveAttribute('aria-description')
    const prefs = appMenu.getByRole('menuitem', { name: /Preferences/ })
    expect(appMenu.getByRole('menuitem', { name: 'Log Out…' })).toBeInTheDocument()
    expect(appMenu.queryByRole('menuitem', { name: /Switch Mode/ })).toBeNull()

    // The "+" menu keeps only new-tab and view items, not UserMenuItems.
    expect(screen.getAllByRole('menuitem', { name: /Preferences/ })).toHaveLength(1)
    expect(screen.getAllByRole('menuitem', { name: 'Log Out…' })).toHaveLength(1)

    fireEvent.click(about)
    expect(setShowAboutDialog).toHaveBeenCalledWith(true)
    fireEvent.click(devTools)
    expect(openPreferences).toHaveBeenCalledWith('devtools')
    openPreferences.mockClear()
    fireEvent.click(prefs)
    // No category: the entry points ask for the dialog, and the dialog's own
    // default decides which section that lands on (DEFAULT_NAV_GROUP_ID).
    // Spelling a section out here is how the menu and the section order came
    // to disagree.
    expect(openPreferences).toHaveBeenCalledWith()
  })

  it('keeps the mobile app menu reachable when there are no workspaces or tabs', () => {
    openPreferences.mockClear()
    renderMobileTabBar([], null, { showAddButton: false })

    expect(screen.queryByTestId('collapsed-new-tab-button')).toBeNull()
    expect(screen.queryByTestId('tab-chip')).toBeNull()
    expect(screen.getByTestId('app-menu-trigger')).toBeInTheDocument()

    const appMenu = within(screen.getByTestId('app-menu'))
    fireEvent.click(appMenu.getByRole('menuitem', { name: /Preferences/ }))
    expect(openPreferences).toHaveBeenCalledWith()
    expect(appMenu.getByRole('menuitem', { name: 'Log Out…' })).toBeInTheDocument()
  })

  it('keeps the mobile app menu reachable in an archived workspace with tabs', () => {
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, { showAddButton: false, archived: true })

    expect(screen.getByTestId('tab-chip')).toBeInTheDocument()
    expect(screen.queryByTestId('collapsed-new-tab-button')).toBeNull()
    expect(screen.getByTestId('app-menu-trigger')).toBeInTheDocument()
    expect(within(screen.getByTestId('app-menu')).getByRole('menuitem', { name: /Preferences/ })).toBeInTheDocument()
  })

  // A credential-free connection holds no session, so there is nothing to log
  // out of: the desktop app's local socket, or a solo hub whose account has no
  // password. A solo hub that HOLDS one hands its callers a real session and
  // keeps the item.
  it('hides Log out from the mobile app menu on a credential-free connection', () => {
    isAutoAuthenticated.value = true
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`)
    const appMenu = within(screen.getByTestId('app-menu'))
    expect(appMenu.getByRole('menuitem', { name: /Preferences/ })).toBeInTheDocument()
    expect(appMenu.queryByRole('menuitem', { name: /Log Out/ })).toBeNull()
  })

  it('offers Switch Mode on the mobile app menu in the desktop app', () => {
    isDesktopApp.value = true
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`)
    const appMenu = within(screen.getByTestId('app-menu'))
    expect(appMenu.getByRole('menuitem', { name: /Switch Mode/ })).toBeInTheDocument()
    expect(appMenu.getByRole('menuitem', { name: /About LeapMux Desktop/ })).toBeInTheDocument()
  })

  it('closing the last tab closes the sheet, whose only bar toggle (the chip) is gone', () => {
    const [tabs, setTabs] = createSignal<Tab[]>([
      makeTab(TabType.AGENT, 'a1', 'Agent Olivia'),
    ])
    // The close handler drops the row the way the real store does, so the
    // prop shrinks from inside the event. Passing the ACCESSOR (not a read)
    // lets the harness prop re-derive per tick; the rule cannot see that.
    // oxlint-disable-next-line solid/reactivity -- accessor passed, never read here
    renderMobileTabBar(tabs, `${TabType.AGENT}:a1`, {
      onClose: () => { setTabs([]) },
    })

    fireEvent.click(screen.getByTestId('tab-chip'))
    expect(screen.getByTestId('tab-sheet')).toHaveClass('sheetPanelOpen')

    // Close the last tab from inside the sheet. The chip unmounts with the
    // last tab, so the sheet must close itself rather than stay open with
    // no bar control left to dismiss it by.
    fireEvent.click(nthOf(screen.getAllByTestId('tab-close'), 0))

    expect(screen.queryByTestId('tab-chip')).toBeNull()
    expect(screen.getByTestId('tab-sheet')).not.toHaveClass('sheetPanelOpen')
  })

  it.each([
    { input: 'keyboard', detail: 0 },
    { input: 'pointer', detail: 1 },
  ])('returns focus to the surviving tab after an accepted $input artifact close', async ({ detail }) => {
    const agent = makeTab(TabType.AGENT, 'a1', 'Agent Olivia')
    const artifact = makeTab(TabType.ARTIFACT, 'viewer', 'Saved report')
    const [tabs, setTabs] = createSignal([artifact, agent])
    const activeKey = () => tabs().length === 2
      ? `${TabType.ARTIFACT}:viewer`
      : `${TabType.AGENT}:a1`
    const closeViewer = async () => {
      await Promise.resolve()
      setTabs([agent])
      return true
    }
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={tabs()}
          activeTabKey={activeKey()}
          onClose={closeViewer}
        />
      </PreferencesProvider>
    ))
    const close = within(screen.getByRole('tab', { name: /Saved report/ }).parentElement!).getByRole('button', { name: 'Close Tab' })
    close.focus()
    fireEvent.click(close, { detail })
    await waitFor(() => expect(screen.getByRole('tab', { name: /Agent Olivia/ })).toHaveFocus())
  })

  it.each([false, true])('handles focus after a refused pointer close when another control takes focus=%s', async (movesFocus) => {
    const artifact = makeTab(TabType.ARTIFACT, 'viewer', 'Saved report')
    const response = deferred<boolean>()
    render(() => (
      <PreferencesProvider>
        <button type="button">Other action</button>
        <TabBar
          {...defaultProps}
          tabs={[artifact]}
          activeTabKey={`${TabType.ARTIFACT}:viewer`}
          onClose={() => response.promise}
        />
      </PreferencesProvider>
    ))
    const close = within(screen.getByRole('tab', { name: /Saved report/ }).parentElement!).getByRole('button', { name: 'Close Tab' })
    const other = screen.getByRole('button', { name: 'Other action' })
    close.focus()
    fireEvent.click(close, { detail: 1 })
    if (movesFocus)
      other.focus()
    else
      close.blur()

    response.resolve(false)
    await response.promise
    expect(movesFocus ? other : close).toHaveFocus()
  })

  it('pressing Escape closes the sheet (the scrim is the layout\'s, covered in MobileLayout)', () => {
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`)

    fireEvent.click(screen.getByTestId('tab-chip'))
    const panel = screen.getByTestId('tab-sheet')
    expect(panel).toHaveClass('sheetPanelOpen')

    fireEvent.keyDown(panel, { key: 'Escape' })
    expect(panel).not.toHaveClass('sheetPanelOpen')
  })

  it('a chip with no tabs is not rendered at all — no "0" chip, no new-tab trigger', () => {
    const onNewAgentAdvanced = vi.fn()
    renderMobileTabBar([], null, { onNewAgentAdvanced })

    // The chip toggles a tab sheet; with nothing to list it would only show
    // a count of 0. The main area's empty-state buttons are the affordance
    // for the first tab instead.
    expect(screen.queryByTestId('tab-chip')).toBeNull()
    expect(screen.queryByTestId('tab-chip-count')).toBeNull()
    expect(onNewAgentAdvanced).not.toHaveBeenCalled()
    expect(screen.getByTestId('tab-sheet')).not.toHaveClass('sheetPanelOpen')
  })

  it('omits grips from the sheet and preserves both rows', () => {
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`)

    fireEvent.click(screen.getByTestId('tab-chip'))
    expect(screen.getAllByTestId('tab-sheet-row')).toHaveLength(2)
    expect(screen.queryByTestId('tab-sheet-drag-handle')).toBeNull()
  })

  it('the sheet row menu\'s Rename item renames the tab through onRename', () => {
    const onRename = vi.fn()
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, { onRename })

    fireEvent.click(screen.getByTestId('tab-chip'))
    const row = nthOf(screen.getAllByTestId('tab-sheet-row'), 1)
    fireEvent.click(within(row).getByTestId('tab-menu-rename'))

    const input = within(row).getByTestId('tab-rename-input') as HTMLInputElement
    expect(input.value).toBe('Terminal Liam')
    fireEvent.input(input, {
      target: { value: 'Terminal Liam II' },
    })
    fireEvent.keyDown(input, { key: 'Enter' })

    expect(onRename).toHaveBeenCalledOnce()
    expect(onRename.mock.calls[0]?.[0].id).toBe('t1')
    expect(onRename.mock.calls[0]?.[1]).toBe('Terminal Liam II')
    // The edit ended: the row shows a label again, not an input.
    expect(within(row).queryByTestId('tab-rename-input')).toBeNull()
  })

  // A blur says the input lost the keyboard; it does not say the user finished.
  // The shell focuses a terminal, a composer or a freshly built editor on its
  // own, and committing on any of those ends the rename mid-typing and sends the
  // next keystrokes somewhere else. Each such path used to need its own guard.
  it('keeps the rename open when something else takes the focus', () => {
    const onRename = vi.fn()
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, { onRename })

    fireEvent.click(screen.getByTestId('tab-chip'))
    const row = nthOf(screen.getAllByTestId('tab-sheet-row'), 1)
    fireEvent.click(within(row).getByTestId('tab-menu-rename'))
    const input = within(row).getByTestId('tab-rename-input') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: 'half-typed' },
    })

    // Exactly what an automatic focus does: the input blurs, and nothing else.
    fireEvent.blur(input)

    expect(onRename).not.toHaveBeenCalled()
    expect(within(row).getByTestId('tab-rename-input')).toBeInTheDocument()
  })

  // The other half: a gesture OUTSIDE the input is the user leaving, and it
  // still commits. Without this the rename would only ever end on Enter.
  it('commits the rename when the user points at something else', () => {
    const onRename = vi.fn()
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, { onRename })

    fireEvent.click(screen.getByTestId('tab-chip'))
    const row = nthOf(screen.getAllByTestId('tab-sheet-row'), 1)
    fireEvent.click(within(row).getByTestId('tab-menu-rename'))
    const input = within(row).getByTestId('tab-rename-input') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: 'Terminal Liam III' },
    })

    fireEvent.pointerDown(document.body)

    expect(onRename).toHaveBeenCalledOnce()
    expect(onRename.mock.calls[0]?.[1]).toBe('Terminal Liam III')
    expect(within(row).queryByTestId('tab-rename-input')).toBeNull()
  })

  // The gesture that OPENS a rename moves the focus itself: the Rename item
  // sits in a popover, and closing that popover hands the focus back to the tab
  // it belongs to. Committing on that focus closed the rename before the input
  // could take the caret, so the tab bar's context-menu Rename did nothing at
  // all.
  it('survives the focus that the opening gesture hands back', () => {
    const onRename = vi.fn()
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, { onRename })

    fireEvent.click(screen.getByTestId('tab-chip'))
    const row = nthOf(screen.getAllByTestId('tab-sheet-row'), 1)
    fireEvent.click(within(row).getByTestId('tab-menu-rename'))
    expect(within(row).getByTestId('tab-rename-input')).toBeInTheDocument()

    // The input has not been focused yet -- the programmatic focus waits a
    // frame -- so this focus belongs to the click that opened the rename.
    fireEvent.focusIn(document.body)

    expect(onRename).not.toHaveBeenCalled()
    expect(within(row).getByTestId('tab-rename-input')).toBeInTheDocument()
  })

  it('commits on a focus change once the input has held the caret', () => {
    const onRename = vi.fn()
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, { onRename })

    fireEvent.click(screen.getByTestId('tab-chip'))
    const row = nthOf(screen.getAllByTestId('tab-sheet-row'), 1)
    fireEvent.click(within(row).getByTestId('tab-menu-rename'))
    const input = within(row).getByTestId('tab-rename-input') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: 'Terminal Liam IV' },
    })

    // The caret arrives, so from here a focus change IS the user leaving.
    fireEvent.focus(input)
    fireEvent.focusIn(document.body)

    expect(onRename).toHaveBeenCalledOnce()
    expect(onRename.mock.calls[0]?.[1]).toBe('Terminal Liam IV')
    expect(within(row).queryByTestId('tab-rename-input')).toBeNull()
  })

  // A pointerdown INSIDE the input is the user placing the caret, not leaving.
  it('does not commit when the gesture lands inside the input', () => {
    const onRename = vi.fn()
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, { onRename })

    fireEvent.click(screen.getByTestId('tab-chip'))
    const row = nthOf(screen.getAllByTestId('tab-sheet-row'), 1)
    fireEvent.click(within(row).getByTestId('tab-menu-rename'))
    const input = within(row).getByTestId('tab-rename-input') as HTMLInputElement
    fireEvent.input(input, {
      target: { value: 'still typing' },
    })

    fireEvent.pointerDown(input)

    expect(onRename).not.toHaveBeenCalled()
    expect(within(row).getByTestId('tab-rename-input')).toBeInTheDocument()
  })

  it('activates mobile sheet rows immediately on single tap without a deferral timer', () => {
    vi.useFakeTimers()
    try {
      const onSelect = vi.fn()
      const onRename = vi.fn()
      renderMobileTabBar(
        [
          ...twoTabs(),
          makeTab(TabType.FILE, 'f1', 'notes.md'),
        ],
        `${TabType.AGENT}:a1`,
        { onSelect, onRename },
      )

      fireEvent.click(screen.getByTestId('tab-chip'))
      const rows = screen.getAllByTestId('tab-sheet-row')
      const terminalRow = nthOf(rows, 1)

      // Single touch tap on a renamable row selects and closes immediately with zero timer.
      dispatchTouchTap(terminalRow, 1)
      expect(onSelect).toHaveBeenCalledOnce()
      expect(onSelect.mock.calls[0]?.[0].id).toBe('t1')
      expect(screen.getByTestId('tab-sheet')).not.toHaveClass('sheetPanelOpen')

      // Reopen sheet: tapping a non-renamable file row selects and closes immediately.
      fireEvent.click(screen.getByTestId('tab-chip'))
      const fileRow = nthOf(screen.getAllByTestId('tab-sheet-row'), 2)
      dispatchTouchTap(fileRow, 2)
      expect(onSelect).toHaveBeenCalledTimes(2)
      expect(onSelect.mock.calls[1]?.[0].id).toBe('f1')
      expect(screen.getByTestId('tab-sheet')).not.toHaveClass('sheetPanelOpen')

      // Reopen sheet: keyboard activation (click with detail === 0) selects and closes immediately.
      fireEvent.click(screen.getByTestId('tab-chip'))
      const agentRow = nthOf(screen.getAllByTestId('tab-sheet-row'), 0)
      fireEvent.click(agentRow, { detail: 0 })
      expect(onSelect).toHaveBeenCalledTimes(3)
      expect(screen.getByTestId('tab-sheet')).not.toHaveClass('sheetPanelOpen')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('activates desktop strip tabs on fine-pointer pointerdown without stealing focus on mousedown', () => {
    const terminalTextarea = document.createElement('textarea')
    document.body.appendChild(terminalTextarea)
    const onSelect = vi.fn((tab: Tab) => {
      if (tab.type === TabType.TERMINAL)
        terminalTextarea.focus()
    })
    const onRename = vi.fn()
    try {
      render(() => (
        <PreferencesProvider>
          <TabBar
            {...defaultProps}
            tabs={twoTabs()}
            activeTabKey={`${TabType.AGENT}:a1`}
            onSelect={onSelect}
            onRename={onRename}
          />
        </PreferencesProvider>
      ))

      const tabs = screen.getAllByTestId('tab')
      const terminalRow = nthOf(tabs, 1)
      const terminalBtn = within(terminalRow).getByRole('tab')

      // Touch pointerdown in desktop strip must NOT activate before click.
      terminalBtn.dispatchEvent(new PointerEvent('pointerdown', {
        bubbles: true,
        cancelable: true,
        isPrimary: true,
        button: 0,
        pointerId: 1,
        pointerType: 'touch',
      }))
      expect(onSelect).not.toHaveBeenCalled()

      // Fine-pointer pointerdown activates immediately and focuses terminal textarea.
      terminalBtn.dispatchEvent(new PointerEvent('pointerdown', {
        bubbles: true,
        cancelable: true,
        isPrimary: true,
        button: 0,
        pointerId: 2,
        pointerType: 'mouse',
      }))
      expect(onSelect).toHaveBeenCalledOnce()
      expect(onSelect.mock.calls[0]?.[0].id).toBe('t1')
      expect(document.activeElement).toBe(terminalTextarea)

      // Primary-button mousedown calls preventDefault() so <button role="tab"> does not steal focus.
      const mouseDown = new MouseEvent('mousedown', { bubbles: true, cancelable: true, button: 0 })
      terminalBtn.dispatchEvent(mouseDown)
      expect(mouseDown.defaultPrevented).toBe(true)
      expect(document.activeElement).toBe(terminalTextarea)

      // Trailing pointerup + click does not double-fire onSelect.
      terminalBtn.dispatchEvent(new PointerEvent('pointerup', {
        bubbles: true,
        cancelable: true,
        isPrimary: true,
        button: 0,
        pointerId: 2,
        pointerType: 'mouse',
      }))
      terminalBtn.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 1 }))
      expect(onSelect).toHaveBeenCalledOnce()

      // Second mouse press + dblclick still opens inline rename.
      terminalBtn.dispatchEvent(new PointerEvent('pointerdown', {
        bubbles: true,
        cancelable: true,
        isPrimary: true,
        button: 0,
        pointerId: 2,
        pointerType: 'mouse',
      }))
      terminalBtn.dispatchEvent(new PointerEvent('pointerup', {
        bubbles: true,
        cancelable: true,
        isPrimary: true,
        button: 0,
        pointerId: 2,
        pointerType: 'mouse',
      }))
      terminalBtn.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true, detail: 2 }))
      fireEvent.dblClick(terminalRow)
      expect(within(terminalRow).getByTestId('tab-rename-input')).toBeInTheDocument()
    }
    finally {
      terminalTextarea.remove()
    }
  })

  it('does not preventDefault mousedown on non-editor/non-terminal tabs so keyboard focus moves to the tab strip', () => {
    const agentTab = makeTab(TabType.AGENT, 'a1', 'Agent 1')
    const fileTab = makeTab(TabType.FILE, 'f1', 'README.md')
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={[agentTab, fileTab]}
          activeTabKey={tabKey(agentTab)}
        />
      </PreferencesProvider>
    ))
    const renderedTabs = screen.getAllByTestId('tab')
    const agentBtn = within(nthOf(renderedTabs, 0)).getByRole('tab')
    const fileBtn = within(nthOf(renderedTabs, 1)).getByRole('tab')
    const fileDown = new MouseEvent('mousedown', { bubbles: true, cancelable: true, button: 0 })
    fileBtn.dispatchEvent(fileDown)
    expect(fileDown.defaultPrevented).toBe(false)

    const agentDown = new MouseEvent('mousedown', { bubbles: true, cancelable: true, button: 0 })
    agentBtn.dispatchEvent(agentDown)
    expect(agentDown.defaultPrevented).toBe(true)
  })

  it('cancels an active sheet rename and clears isEditingRef when the sheet closes programmatically', () => {
    const onRename = vi.fn()
    let isEditing: (() => boolean) | undefined
    const [overlay, setOverlay] = createSignal<MobileOverlay>('sheet')
    render(() => (
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={twoTabs()}
          activeTabKey={`${TabType.AGENT}:a1`}
          onRename={onRename}
          isEditingRef={(fn) => {
            isEditing = fn
            return () => {}
          }}
          mobile={{
            overlay,
            onToggleDrawer: vi.fn(),
            onToggleSheet: () => setOverlay(prev => prev === 'sheet' ? 'none' : 'sheet'),
            onCloseSheet: () => setOverlay('none'),
            onOpenSearch: () => {},
          }}
        />
      </PreferencesProvider>
    ))

    const rows = screen.getAllByTestId('tab-sheet-row')
    fireEvent.dblClick(nthOf(rows, 1))
    const input = screen.getByTestId('tab-rename-input') as HTMLInputElement
    fireEvent.input(input, { target: { value: 'Unsaved Sheet Rename' } })
    expect(isEditing?.()).toBe(true)

    setOverlay('none')
    expect(isEditing?.()).toBe(false)
    expect(onRename).not.toHaveBeenCalled()
  })

  it('opens the sidebar at the current tab and closes the sheet', () => {
    const onLocateTab = vi.fn()
    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, { tabItemOps: { onLocateTab } })
    fireEvent.click(screen.getByTestId('tab-chip'))
    fireEvent.click(screen.getByTestId('tab-sheet-arrange'))
    expect(onLocateTab).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ id: 'a1' }))
    expect(screen.getByTestId('tab-sheet')).not.toHaveClass('sheetPanelOpen')
  })

  it('offers Go Back, Go Forward, and Navigation History in the mobile app menu even with 0 tabs and opens the mobile history popover', () => {
    const onBack = vi.fn()
    const onForward = vi.fn()
    const onJumpToVisit = vi.fn()
    const [popoverReq, setPopoverReq] = createSignal(0)
    const tab = makeTab(TabType.FILE, 'f1', 'auth.go')

    renderMobileTabBar([], null, {
      navigation: {
        canGoBack: () => true,
        canGoForward: () => false,
        backLabel: () => 'auth.go',
        forwardLabel: () => undefined,
        onBack,
        onForward,
        entries: () => ({
          forward: [],
          current: undefined,
          back: [{
            visitId: 'v-1',
            entry: {
              visitId: 'v-1',
              target: { kind: 'tab', tabType: TabType.FILE, tabId: 'f1', workspaceHintId: 'ws-1' },
              recordedAt: 100,
            },
            title: 'auth.go',
            workspaceName: 'Storefront',
            detail: 'Line 142',
            tabType: TabType.FILE,
            tab,
            kind: 'tab',
            section: 'back',
          }],
        }),
        onJumpToVisit,
        popoverOpenRequest: popoverReq,
      },
    })

    // 0 tabs: tab chip is hidden, but app-menu holds Go Back, Go Forward, and Navigation History….
    expect(screen.queryByTestId('tab-chip')).toBeNull()
    const backItem = screen.getByTestId('mobile-nav-back') as HTMLButtonElement
    const forwardItem = screen.getByTestId('mobile-nav-forward') as HTMLButtonElement
    const historyItem = screen.getByTestId('mobile-nav-history') as HTMLButtonElement
    expect(backItem.disabled).toBe(false)
    expect(forwardItem.disabled).toBe(true)
    expect(historyItem.disabled).toBe(false)

    fireEvent.click(backItem)
    expect(onBack).toHaveBeenCalledTimes(1)

    // Clicking Navigation History… opens the mobile NavigationHistoryPopover and jumps on row click.
    fireEvent.click(historyItem)
    const popover = screen.getByTestId('nav-history-popover')
    expect(popover.matches(':popover-open')).toBe(true)
    fireEvent.click(screen.getByTestId('nav-history-item'))
    expect(onJumpToVisit).toHaveBeenCalledWith('v-1')

    // Incrementing popoverOpenRequest opens the mobile popover again.
    setPopoverReq(1)
    expect(popover.matches(':popover-open')).toBe(true)
  })

  it('renders mobile Search trigger alongside mobile navigation menu items and TabSheet Back/Forward arrows', () => {
    const onBack = vi.fn()
    const onForward = vi.fn()
    const onJumpToVisit = vi.fn()
    const onOpenSearch = vi.fn()
    const tab = makeTab(TabType.FILE, 'f1', 'auth.go')

    renderMobileTabBar(twoTabs(), `${TabType.AGENT}:a1`, {
      onOpenSearch,
      navigation: {
        canGoBack: () => true,
        canGoForward: () => true,
        backLabel: () => 'auth.go',
        forwardLabel: () => 'main.ts',
        onBack,
        onForward,
        entries: () => ({
          forward: [],
          current: undefined,
          back: [{
            visitId: 'v-mob-1',
            entry: {
              visitId: 'v-mob-1',
              target: { kind: 'tab', tabType: TabType.FILE, tabId: 'f1', workspaceHintId: 'ws-1' },
              recordedAt: 100,
            },
            title: 'auth.go',
            workspaceName: 'Storefront',
            detail: 'Line 14',
            tabType: TabType.FILE,
            tab,
            kind: 'tab',
            section: 'back',
          }],
        }),
        onJumpToVisit,
      },
    })

    // Mobile Search trigger coexists with app-menu Back/Forward/History controls.
    fireEvent.click(screen.getByTestId('mobile-search-trigger'))
    expect(onOpenSearch).toHaveBeenCalledTimes(1)
    expect(screen.getByTestId('mobile-nav-back')).toBeEnabled()
    expect(screen.getByTestId('mobile-nav-forward')).toBeEnabled()
    expect(screen.getByTestId('mobile-nav-history')).toBeEnabled()

    // Opening the TabSheet reveals Back/Forward navigation arrows alongside the tab list.
    fireEvent.click(screen.getByTestId('tab-chip'))
    fireEvent.click(screen.getByTestId('tab-sheet-back'))
    fireEvent.click(screen.getByTestId('tab-sheet-forward'))
    expect(onBack).toHaveBeenCalledTimes(1)
    expect(onForward).toHaveBeenCalledTimes(1)
  })
})

it.each(['desktop', 'mobile'] as const)('keeps real tabs outside drag registration and activation on %s', async (layout) => {
  const tabs = [makeTab(TabType.AGENT, 'a', 'Agent A'), makeTab(TabType.TERMINAL, 'b', 'Terminal B')]
  const mobile = createMobileOverlayState()
  if (layout === 'mobile')
    mobile.toggleSheet()
  let dragState!: NonNullable<ReturnType<typeof useDragDropContext>>[0]
  let probe!: HTMLElement
  function DragProbe() {
    dragState = useDragDropContext()![0]
    const drag = createGuardedDraggableRow('probe', {}, 'both')
    attachDragActivators(() => probe, drag.bodyActivators, { touch: 'block' })
    return (
      <div
        ref={(el) => {
          probe = el
          el.getBoundingClientRect = () => new DOMRect(0, 100, 100, 20)
          drag.ref(el)
        }}
      />
    )
  }
  render(() => (
    <PreferencesProvider>
      <SectionDragProvider sections={() => []} onMoveSection={noop} onMoveSectionServer={noop}>
        <TabBar
          {...defaultProps}
          tabs={tabs}
          activeTabKey={tabKey(tabs[0]!)}
          {...(layout === 'mobile' && {
            mobile: {
              overlay: mobile.overlay,
              onCloseSheet: mobile.closeSheet,
              onToggleSheet: mobile.toggleSheet,
              onOpenSearch: () => {},
              onToggleDrawer: mobile.toggleDrawer,
            },
          })}
        />
        <DragProbe />
      </SectionDragProvider>
    </PreferencesProvider>
  ))
  await flush()
  const scope = layout === 'mobile' ? within(screen.getByTestId('tab-sheet')) : screen
  const rows = scope.getAllByRole('tab')
  expect(rows).toHaveLength(2)
  expect(Object.keys(dragState.draggables)).toEqual(['probe'])
  expect(Object.keys(dragState.droppables)).toEqual([])
  const hit = vi.spyOn(document, 'elementFromPoint').mockReturnValue(rows[1]!)
  try {
    for (const pointerType of ['mouse', 'touch']) {
      rows[0]!.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 20, pointerType }))
      document.dispatchEvent(pointerEvent('pointermove', { x: 70, y: 20, pointerType }))
      expect(dragState.active.draggable).toBeNull()
      document.dispatchEvent(pointerEvent('pointerup', { x: 70, y: 20, pointerType }))
    }
    probe.dispatchEvent(pointerEvent('pointerdown', { x: 10, y: 110 }))
    document.dispatchEvent(pointerEvent('pointermove', { x: 70, y: 20 }))
    expect(dragState.active.draggable?.id).toBe('probe')
    expect(dragState.active.droppable).toBeNull()
    document.dispatchEvent(pointerEvent('pointerup', { x: 70, y: 20 }))
  }
  finally {
    hit.mockRestore()
  }
})

it('offers arrangement for a selected real tab and opens its drawer after closing the sheet', () => {
  const drafts = createDraftTabStore()
  const tabs = [makeTab(TabType.AGENT, 'agent', 'Agent A')]
  drafts.openDraft({ tileId: 'tile-1', workspaceId: 'ws-1' }, tabs, 'agent')
  const mobile = createMobileOverlayState()
  mobile.toggleSheet()
  const locate = vi.fn(() => {
    expect(mobile.overlay()).toBe('none')
    mobile.openDrawer('left')
  })
  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={tabs}
        activeTabKey={tabKey(tabs[0]!)}
        launcher={{ drafts } as unknown as Launcher}
        tabItemOps={{ onLocateTab: locate }}
        mobile={{
          overlay: mobile.overlay,
          onCloseSheet: mobile.closeSheet,
          onToggleSheet: mobile.toggleSheet,
          onOpenSearch: () => {},
          onToggleDrawer: mobile.toggleDrawer,
        }}
      />
    </PreferencesProvider>
  ))
  expect(screen.queryByTestId('tab-sheet-arrange')).toBeNull()
  drafts.selectReal('tile-1')
  fireEvent.click(screen.getByTestId('tab-sheet-arrange'))
  expect(locate).toHaveBeenCalledExactlyOnceWith(tabs[0])
  expect(mobile.overlay()).toBe('left')
})

it('roves over local and real items without activating or making the draft draggable', () => {
  const drafts = createDraftTabStore()
  const tabs = [
    makeTab(TabType.AGENT, 'a'),
    makeTab(TabType.TERMINAL, 'b'),
  ]
  const draft = drafts.openDraft({ tileId: 'tile-1', workspaceId: 'ws' }, tabs, 'a')
  const close = vi.fn()
  const onSelect = vi.fn()
  const openDraft = vi.fn()
  const openBrowser = vi.fn()
  const launcher = { drafts, close } as unknown as Launcher
  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={tabs}
        activeTabKey={`${TabType.AGENT}:a`}
        launcher={launcher}
        onSelect={onSelect}
        newTab={{ ...defaultProps.newTab, onNewAgentAdvanced: openDraft, onNewBrowser: openBrowser }}
      />
    </PreferencesProvider>
  ))
  const rows = screen.getAllByRole('tab')
  expect(rows).toHaveLength(3)
  expect(rows.map(row => row.tabIndex)).toEqual([-1, 0, -1])
  expect(rows[1]).toHaveTextContent('New Tab')
  expect(screen.getByTestId('draft-tab').querySelector('[data-testid="tab-drag-handle"]')).toBeNull()
  fireEvent.keyDown(rows[1]!, { key: 'ArrowRight' })
  expect(rows[2]).toHaveFocus()
  expect(onSelect).not.toHaveBeenCalled()
  fireEvent.keyDown(rows[2]!, { key: 'Home' })
  expect(rows[0]).toHaveFocus()
  fireEvent.click(rows[0]!)
  expect(onSelect).toHaveBeenCalledExactlyOnceWith(tabs[0])
  fireEvent.click(rows[1]!)
  expect(drafts.selected('tile-1')?.id).toBe(draft.id)
  fireEvent.keyDown(rows[1]!, { key: 'Delete' })
  expect(close).toHaveBeenCalledExactlyOnceWith(draft, expect.any(Function))
  fireEvent.click(screen.getAllByTestId('new-tab-button')[0]!)
  expect(openDraft).toHaveBeenCalledOnce()
  fireEvent.click(screen.getAllByRole('menuitem', { name: /^Browser/ })[0]!)
  expect(openBrowser).toHaveBeenCalledOnce()
})

it('keeps focus inside the open mobile sheet after deleting its selected local draft', async () => {
  const drafts = createDraftTabStore()
  const tabs = [
    makeTab(TabType.AGENT, 'a', 'Agent A'),
    makeTab(TabType.TERMINAL, 'b', 'Terminal B'),
  ]
  const draft = drafts.openDraft({ tileId: 'tile-1', workspaceId: 'ws-1' }, tabs, 'a')
  const [active, setActive] = createSignal(tabKey(tabs[0]!))
  const close = vi.fn((d: typeof draft, onClosed?: () => void) => {
    drafts.closeDraft(d.id, tabs, tab => setActive(tabKey(tab)))
    onClosed?.()
  })
  const workerClose = vi.fn()
  const mobile = createMobileOverlayState()
  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={tabs}
        activeTabKey={active()}
        launcher={{ drafts, close } as unknown as Launcher}
        onClose={workerClose}
        mobile={{
          overlay: mobile.overlay,
          onCloseSheet: mobile.closeSheet,
          onToggleSheet: mobile.toggleSheet,
          onOpenSearch: () => {},
          onToggleDrawer: mobile.toggleDrawer,
        }}
      />
    </PreferencesProvider>
  ))
  fireEvent.click(screen.getByTestId('tab-chip'))
  const sheet = within(screen.getByTestId('tab-sheet'))
  expect(sheet.getByTestId('tab-sheet-title')).toHaveTextContent('3 tabs')
  const row = sheet.getByRole('tab', { name: 'New Tab' })
  await waitFor(() => expect(row).toHaveFocus())
  fireEvent.keyDown(row, { key: 'Delete' })
  await waitFor(() => expect(sheet.getByRole('tab', { name: 'Terminal B' })).toHaveFocus())
  expect(close.mock.calls[0]?.[0]).toBe(draft)
  expect(workerClose).not.toHaveBeenCalled()
  expect(mobile.overlay()).toBe('sheet')
})

it('offers frozen recovery in the mobile sheet with a hidden pending Browser launch', async () => {
  const drafts = createDraftTabStore()
  const draft = drafts.openDraft({
    tileId: 'tile-1',
    workspaceId: 'ws-1',
    mode: 'browser',
    workerId: 'host',
  })
  drafts.edit(draft.id, { url: 'http://example.test/', networkWorkerId: 'route' })
  const retry = vi.fn(async () => false)
  drafts.originFor(draft).onPrepared('published', TabType.BROWSER, 'host', retry)
  drafts.fail(draft.id, 'Connection lost', false)
  drafts.closeDraft(draft.id)
  const mobile = createMobileOverlayState()
  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        launcher={{
          drafts,
          workspaceBlock: () => undefined,
          workspaceLabel: (id: string) => id,
        } as unknown as Launcher}
        mobile={{
          overlay: mobile.overlay,
          onCloseSheet: mobile.closeSheet,
          onToggleSheet: mobile.toggleSheet,
          onOpenSearch: () => {},
          onToggleDrawer: mobile.toggleDrawer,
        }}
      />
    </PreferencesProvider>
  ))
  fireEvent.click(screen.getByTestId('tab-chip'))
  const sheet = within(screen.getByTestId('tab-sheet'))
  expect(sheet.getByTestId('tab-sheet-title')).toHaveTextContent('0 tabs')
  const pending = sheet.getByRole('heading', { name: 'Pending launches 1' })
  expect(pending).toBeVisible()
  expect(pending.querySelector('.badge[data-variant="secondary"]')).toHaveTextContent('1')
  expect(sheet.getByText('http://example.test/')).toBeVisible()
  expect(sheet.getByText(/Host Worker: host/)).toBeVisible()
  expect(sheet.getByText(/Network Worker: route/)).toBeVisible()
  expect(sheet.queryByText('Scratch')).toBeNull()
  fireEvent.click(sheet.getByRole('button', { name: 'Retry Same Launch' }))
  expect(retry).toHaveBeenCalledOnce()
})

it('states the host and the session mode of a pending Computer launch', async () => {
  const drafts = createDraftTabStore()
  const draft = drafts.openDraft({ tileId: 'tile-1', workspaceId: 'ws-1', mode: 'computer', workerId: 'host' })
  drafts.edit(draft.id, { mode: ComputerSessionMode.VIRTUAL })
  drafts.originFor(draft).onPrepared('published', TabType.COMPUTER, 'host', vi.fn(async () => false))
  drafts.fail(draft.id, 'Connection lost', false)
  render(() => (
    <PendingLaunches
      launcher={{
        drafts,
        workspaceBlock: () => undefined,
        workspaceLabel: (id: string) => id,
      } as unknown as Launcher}
    />
  ))
  expect(screen.getByText('Host Worker: host')).toBeVisible()
  expect(screen.getByText('Session mode: Virtual')).toBeVisible()
})

it('restores a surviving mobile control when closing the final draft dismisses the sheet', async () => {
  const drafts = createDraftTabStore()
  drafts.openDraft({ tileId: 'tile-1', workspaceId: 'ws-1' })
  const mobile = createMobileOverlayState()
  const close = (draft: Parameters<Launcher['close']>[0], onClosed?: () => void) => {
    drafts.closeDraft(draft.id)
    onClosed?.()
  }
  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        launcher={{ drafts, close } as unknown as Launcher}
        mobile={{
          overlay: mobile.overlay,
          onCloseSheet: mobile.closeSheet,
          onToggleSheet: mobile.toggleSheet,
          onOpenSearch: () => {},
          onToggleDrawer: mobile.toggleDrawer,
        }}
      />
    </PreferencesProvider>
  ))
  const trigger = screen.getByTestId('tab-chip')
  trigger.focus()
  fireEvent.click(trigger)
  const row = within(screen.getByTestId('tab-sheet')).getByRole('tab', { name: 'New Tab' })
  await waitFor(() => expect(row).toHaveFocus())
  fireEvent.keyDown(row, { key: 'Delete' })
  await waitFor(() => expect(screen.getByTestId('new-tab-button')).toHaveFocus())
  expect(mobile.overlay()).not.toBe('sheet')
  expect(trigger.isConnected).toBe(false)
})

it('gives draft close button data-testid="tab-close" with stopPropagation, closes on middle click, shows dirty dot, and displays dynamic draftTabLabel in mobile chip', () => {
  const drafts = createDraftTabStore()
  const draft = drafts.openDraft({ tileId: 'tile-1', workspaceId: 'ws-1', mode: 'agent' })
  drafts.edit(draft.id, { prompt: 'Fix auth retry backoff' })
  const close = vi.fn()
  const mobile = createMobileOverlayState()
  const parentClick = vi.fn()
  const { unmount } = render(() => (
    <div onClick={parentClick}>
      <PreferencesProvider>
        <TabBar
          {...defaultProps}
          tabs={[]}
          activeTabKey={null}
          launcher={{ drafts, close } as unknown as Launcher}
        />
      </PreferencesProvider>
    </div>
  ))
  const draftRow = screen.getByTestId('draft-tab')
  expect(draftRow).toHaveTextContent('Fix auth retry backoff')
  expect(within(draftRow).getByTestId('draft-dirty-dot')).toBeInTheDocument()
  fireEvent(draftRow, new MouseEvent('auxclick', { bubbles: true, button: 1 }))
  expect(close).toHaveBeenCalledTimes(1)

  const closeBtn = within(draftRow).getByTestId('tab-close')
  fireEvent.click(closeBtn)
  expect(close).toHaveBeenCalledTimes(2)
  expect(parentClick).not.toHaveBeenCalled()
  unmount()

  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={[]}
        activeTabKey={null}
        launcher={{ drafts, close } as unknown as Launcher}
        mobile={{
          overlay: mobile.overlay,
          onCloseSheet: mobile.closeSheet,
          onToggleSheet: mobile.toggleSheet,
          onOpenSearch: () => {},
          onToggleDrawer: mobile.toggleDrawer,
        }}
      />
    </PreferencesProvider>
  ))
  expect(screen.getByTestId('tab-chip')).toHaveTextContent('Fix auth retry backoff')
})

it('renders Reopen Closed Tab in More options, mobile menu, and TabContextMenu, disabling when empty and hiding in archived workspaces', () => {
  activateBindings(WORKSPACE_KEYBINDINGS, 'workspace')
  const onReopen = vi.fn()
  const tab = makeTab(TabType.TERMINAL, 't1', 'Shell')

  // Disabled when stack is empty.
  const { unmount: u1 } = render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={[tab]}
        activeTabKey={tabKey(tab)}
        newTab={{
          ...defaultProps.newTab,
          onReopenClosedTab: onReopen,
          canReopenClosedTab: false,
        }}
      />
    </PreferencesProvider>
  ))
  const menuItemsDisabled = screen.getAllByTestId('menu-reopen-closed-tab')
  expect(menuItemsDisabled.length).toBeGreaterThan(0)
  for (const item of menuItemsDisabled)
    expect(item).toBeDisabled()
  const ctxDisabled = screen.getByTestId('tab-menu-reopen-closed')
  expect(ctxDisabled).toBeDisabled()
  fireEvent.click(menuItemsDisabled[0]!)
  fireEvent.click(ctxDisabled)
  expect(onReopen).not.toHaveBeenCalled()
  u1()

  // Enabled when closed tabs exist; invokes callback from More options and TabContextMenu.
  const { unmount: u2 } = render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={[tab]}
        activeTabKey={tabKey(tab)}
        newTab={{
          ...defaultProps.newTab,
          onReopenClosedTab: onReopen,
          canReopenClosedTab: true,
        }}
      />
    </PreferencesProvider>
  ))
  const menuItemEnabled = screen.getAllByTestId('menu-reopen-closed-tab')[0]!
  expect(menuItemEnabled).not.toBeDisabled()
  fireEvent.click(menuItemEnabled)
  expect(onReopen).toHaveBeenCalledTimes(1)

  const ctxEnabled = screen.getByTestId('tab-menu-reopen-closed')
  expect(ctxEnabled).not.toBeDisabled()
  fireEvent.click(ctxEnabled)
  expect(onReopen).toHaveBeenCalledTimes(2)
  u2()

  // Mobile layout exposes the same menu-reopen-closed-tab action.
  const mobile = createMobileOverlayState()
  const { unmount: u3 } = render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={[tab]}
        activeTabKey={tabKey(tab)}
        newTab={{
          ...defaultProps.newTab,
          onReopenClosedTab: onReopen,
          canReopenClosedTab: true,
        }}
        mobile={{
          overlay: mobile.overlay,
          onCloseSheet: mobile.closeSheet,
          onToggleSheet: mobile.toggleSheet,
          onOpenSearch: () => {},
          onToggleDrawer: mobile.toggleDrawer,
        }}
      />
    </PreferencesProvider>
  ))
  const mobileReopen = screen.getAllByTestId('menu-reopen-closed-tab')[0]!
  expect(mobileReopen).not.toBeDisabled()
  fireEvent.click(mobileReopen)
  expect(onReopen).toHaveBeenCalledTimes(3)
  u3()

  // Archived workspace omits tab-menu-reopen-closed from TabContextMenu.
  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        archived
        tabs={[tab]}
        activeTabKey={tabKey(tab)}
        newTab={{
          ...defaultProps.newTab,
          onReopenClosedTab: onReopen,
          canReopenClosedTab: true,
        }}
      />
    </PreferencesProvider>
  ))
  expect(screen.queryByTestId('tab-menu-reopen-closed')).not.toBeInTheDocument()
})

it('marks working agent and terminal icons in TabBar while keeping attention-only, offline, and archived tabs static', () => {
  const workerOnline = createWorkerOnlineStore()
  const workingAgent: Tab = {
    type: TabType.AGENT,
    id: 'a-work',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Working agent',
    agentProvider: AgentProvider.CLAUDE_CODE,
    agentStatus: AgentStatus.ACTIVE,
    agentActivityState: AgentActivityState.WORKING,
  }
  const attentionAgent: Tab = {
    type: TabType.AGENT,
    id: 'a-attn',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Waiting agent',
    agentProvider: AgentProvider.CODEX,
    agentStatus: AgentStatus.ACTIVE,
    agentActivityState: AgentActivityState.WAITING_FOR_USER,
    hasNotification: true,
  }
  const workingTerminal: Tab = {
    type: TabType.TERMINAL,
    id: 't-work',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Build shell',
    status: TerminalStatus.READY,
    progressState: TerminalProgress_State.NORMAL,
    progressPercent: 50,
  }

  const [archived, setArchived] = createSignal(false)
  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={[workingAgent, attentionAgent, workingTerminal]}
        activeTabKey={tabKey(workingAgent)}
        archived={archived()}
        isWorkerStreamOnline={workerOnline.isOnline}
      />
    </PreferencesProvider>
  ))

  const rows = screen.getAllByTestId('tab')
  expect(rows[0]!.querySelector('[data-working="true"]')).not.toBeNull()
  expect(rows[1]!.querySelector('[data-working="true"]')).toBeNull()
  expect(within(rows[1]!).getByTestId('tab-notification')).toBeInTheDocument()
  expect(rows[2]!.querySelector('[data-working="true"]')).not.toBeNull()

  // Offline worker suppresses working animations.
  workerOnline.setOnline('w1', false)
  expect(rows[0]!.querySelector('[data-working="true"]')).toBeNull()
  expect(rows[2]!.querySelector('[data-working="true"]')).toBeNull()

  // Restoring worker online re-enables them; archiving suppresses them.
  workerOnline.setOnline('w1', true)
  expect(rows[0]!.querySelector('[data-working="true"]')).not.toBeNull()
  setArchived(true)
  expect(rows[0]!.querySelector('[data-working="true"]')).toBeNull()
  expect(rows[2]!.querySelector('[data-working="true"]')).toBeNull()
})

it('marks the active working tab icon in the mobile TabBar chip', () => {
  const mobile = createMobileOverlayState()
  const workingAgent: Tab = {
    type: TabType.AGENT,
    id: 'a-mobile-work',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Mobile working agent',
    agentProvider: AgentProvider.CLAUDE_CODE,
    agentStatus: AgentStatus.ACTIVE,
    agentActivityState: AgentActivityState.WORKING,
  }
  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={[workingAgent]}
        activeTabKey={tabKey(workingAgent)}
        mobile={{
          overlay: mobile.overlay,
          onCloseSheet: mobile.closeSheet,
          onToggleSheet: mobile.toggleSheet,
          onOpenSearch: () => {},
          onToggleDrawer: mobile.toggleDrawer,
        }}
      />
    </PreferencesProvider>
  ))

  const chip = screen.getByTestId('tab-chip')
  expect(chip.querySelector('[data-working="true"]')).not.toBeNull()
})

it('shows one progress badge on the strip, mobile chip and sheet for OSC 9;4 and tabStatus', () => {
  const mobile = createMobileOverlayState()
  const oscTerminal: Tab = {
    type: TabType.TERMINAL,
    id: 't-osc',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Docker push',
    status: TerminalStatus.READY,
    progressState: TerminalProgress_State.PAUSED,
    progressPercent: 75,
  }
  const bothTerminal: Tab = {
    type: TabType.TERMINAL,
    id: 't-both',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Deploy',
    status: TerminalStatus.READY,
    progressState: TerminalProgress_State.NORMAL,
    progressPercent: 90,
    tabStatus: { text: 'Uploading', progressPercent: 35, tone: 'success' },
  }

  const { unmount } = render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={[oscTerminal, bothTerminal]}
        activeTabKey={tabKey(oscTerminal)}
      />
    </PreferencesProvider>
  ))

  const [oscRow, bothRow] = screen.getAllByTestId('tab')
  const oscBar = within(oscRow!).getByRole('progressbar', { name: 'Terminal progress' })
  const badge = within(oscRow!).getByTestId('tab-status')
  expect(badge).toContainElement(oscBar)
  expect(badge).toHaveTextContent('75%')
  expect(oscBar).toHaveAttribute('aria-valuenow', '75')
  expect(oscBar).toHaveAttribute('data-tone', 'warning')

  // Only one progressbar renders when both tabStatus and OSC 9;4 are present,
  // and tabStatus takes precedence.
  const bothBars = within(bothRow!).getAllByRole('progressbar')
  expect(bothBars).toHaveLength(1)
  expect(bothBars[0]).toHaveAttribute('aria-valuenow', '35')
  expect(bothBars[0]).toHaveAttribute('data-tone', 'success')
  unmount()

  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={[oscTerminal]}
        activeTabKey={tabKey(oscTerminal)}
        mobile={{
          overlay: mobile.overlay,
          onCloseSheet: mobile.closeSheet,
          onToggleSheet: mobile.toggleSheet,
          onOpenSearch: () => {},
          onToggleDrawer: mobile.toggleDrawer,
        }}
      />
    </PreferencesProvider>
  ))
  const chipBar = within(screen.getByTestId('tab-chip')).getByRole('progressbar')
  expect(chipBar).toHaveAttribute('aria-valuenow', '75')
  expect(chipBar).toHaveAttribute('data-tone', 'warning')
  expect(within(screen.getByTestId('tab-chip')).getByTestId('tab-status')).toContainElement(chipBar)
  mobile.toggleSheet()
  expect(within(screen.getByTestId('tab-sheet-row')).getByTestId('tab-status')).toHaveTextContent('75%')
})

it('shares the trailing slot between NotificationDot and tab close button on desktop strip tabs', () => {
  const markedAgent: Tab = {
    type: TabType.AGENT,
    id: 'a-marked',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Marked agent',
    agentProvider: AgentProvider.CLAUDE_CODE,
    agentStatus: AgentStatus.ACTIVE,
    hasNotification: true,
  }
  const quietAgent: Tab = {
    type: TabType.AGENT,
    id: 'a-quiet',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Quiet agent',
    agentProvider: AgentProvider.CODEX,
    agentStatus: AgentStatus.ACTIVE,
  }
  const [archived, setArchived] = createSignal(false)
  const [closingKeys, setClosingKeys] = createSignal<Set<string>>(new Set())

  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={[markedAgent, quietAgent]}
        activeTabKey={tabKey(quietAgent)}
        archived={archived()}
        closingTabKeys={closingKeys()}
      />
    </PreferencesProvider>
  ))

  const [markedRow, quietRow] = screen.getAllByTestId('tab')
  const dot = within(markedRow!).getByTestId('tab-notification')
  const closeBtn = within(markedRow!).getByTestId('tab-close')
  const slot = dot.closest(`.${tabBarStyles.tabTrailingSlot}`)
  expect(slot).not.toBeNull()
  expect(closeBtn.closest(`.${tabBarStyles.tabTrailingSlot}`)).toBe(slot)
  expect(dot.className).toContain(tabBarStyles.tabTrailingResting)
  expect(markedRow).not.toHaveAttribute('data-closing')
  expect(closeBtn).not.toHaveAttribute('data-closing')

  // Closing marks the tab row and swaps the leading icon to a spinner without duplicating a spinner in close.
  setClosingKeys(new Set([
    tabKey(markedAgent),
  ]))
  expect(markedRow).toHaveAttribute('data-closing', 'true')
  expect(within(markedRow!).getByTestId('tab-closing-spinner')).toBeInTheDocument()
  expect(closeBtn).toBeDisabled()
  expect(closeBtn).not.toHaveAttribute('data-closing')
  expect(closeBtn.querySelector('.lucide-loader-circle')).toBeNull()
  setClosingKeys(new Set<string>())
  expect(markedRow).not.toHaveAttribute('data-closing')
  expect(within(markedRow!).queryByTestId('tab-closing-spinner')).toBeNull()

  // Quiet tabs still place the close button in the same trailing slot.
  expect(within(quietRow!).queryByTestId('tab-notification')).toBeNull()
  expect(within(quietRow!).getByTestId('tab-close').closest(`.${tabBarStyles.tabTrailingSlot}`)).not.toBeNull()

  // Archived tabs omit the slot when quiet, and keep the dot in the slot when marked.
  setArchived(true)
  expect(within(markedRow!).queryByTestId('tab-close')).toBeNull()
  expect(within(markedRow!).getByTestId('tab-notification').closest(`.${tabBarStyles.tabTrailingSlot}`)).not.toBeNull()
  expect(quietRow!.querySelector(`.${tabBarStyles.tabTrailingSlot}`)).toBeNull()
})

it('shows the terminal Worker and omits the host Worker on Usage and Artifacts Library tabs', () => {
  workerInfoStore.applyIdentity('w-tab-1', { icon: 'os:linux', color: WorkerColor.ORANGE })
  workerInfoStore.applyIdentity('w-tab-2', { icon: 'os:macos', color: WorkerColor.TEAL })
  const registry: WorkerRegistry = {
    workers: () => ['w-tab-1', 'w-tab-2'].map(id => ({ id, online: true }) as unknown as Worker),
    sshGatewayWorkers: () => [],
    loaded: () => true,
    error: () => null,
    refetch: async () => {},
    openRegisterWorker: () => {},
    openConnectSsh: () => {},
  }
  const termTab = { ...makeTab(TabType.TERMINAL, 't-mw', 'zsh'), workerId: 'w-tab-1' }
  const usageTab = { ...makeTab(TabType.USAGE, 'u-mw', 'Usage'), workerId: 'w-tab-1' }
  const libraryTab = { ...makeTab(TabType.ARTIFACTS, 'lib-mw', 'Artifacts Library'), workerId: 'w-tab-2' }

  render(() => (
    <PreferencesProvider>
      <WorkerRegistryProvider registry={registry}>
        <TabBar
          {...defaultProps}
          tabs={[termTab, usageTab, libraryTab]}
          activeTabKey={tabKey(termTab)}
        />
      </WorkerRegistryProvider>
    </PreferencesProvider>
  ))

  const [termRow, usageRow, libraryRow] = screen.getAllByTestId('tab')
  const termIconBox = termRow!.querySelector(`.${tabBarStyles.tabIcon}`)!
  const termSvgs = termIconBox.querySelectorAll('svg')
  expect(termSvgs).toHaveLength(2)
  expect(termSvgs[1]!.getAttribute('data-testid')).toBe('worker-icon')
  expect(termSvgs[1]!.getAttribute('data-worker-icon')).toBe('os:linux')

  expect(usageRow!.querySelector('[data-testid="worker-icon"]')).toBeNull()
  expect(libraryRow!.querySelector('[data-testid="worker-icon"]')).toBeNull()
})

it('renders data-attention-mode and muted/delegated indicators before tab titles on desktop strip tabs and mobile sheet rows', () => {
  const normalAgent: Tab = {
    type: TabType.AGENT,
    id: 'a-normal',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Normal agent',
    attentionMode: TabAttentionMode.NORMAL,
    agentProvider: AgentProvider.CLAUDE_CODE,
    agentStatus: AgentStatus.ACTIVE,
  }
  const delegatedAgent: Tab = {
    type: TabType.AGENT,
    id: 'a-delegated',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Delegated child',
    parentTabId: 'a-normal',
    attentionMode: TabAttentionMode.DELEGATED,
    agentProvider: AgentProvider.CLAUDE_CODE,
    agentStatus: AgentStatus.ACTIVE,
  }
  const mutedAgent: Tab = {
    type: TabType.AGENT,
    id: 'a-muted',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Muted agent',
    attentionMode: TabAttentionMode.MUTED,
    agentProvider: AgentProvider.CODEX,
    agentStatus: AgentStatus.ACTIVE,
  }

  const assertIndicatorBeforeTitle = (row: HTMLElement, mode: 'delegated' | 'muted', title: string) => {
    expect(row).toHaveAttribute('data-attention-mode', mode)
    const tabButton = within(row).getByRole('tab')
    const icon = tabButton.querySelector(`.${tabBarStyles.tabIcon}`)!
    const indicator = within(tabButton).getByTestId('tab-attention-mode')
    const label = within(tabButton).getByText(title)
    expect(icon).toBeTruthy()
    expect(indicator).toHaveAttribute('data-attention-mode', mode)
    expect(indicator.className).toContain(tabBarStyles.attentionModeIndicator)
    expect(indicator.textContent).toBe('')
    expect(icon.compareDocumentPosition(indicator) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(indicator.compareDocumentPosition(label) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  }

  const { unmount } = render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={[normalAgent, delegatedAgent, mutedAgent]}
        activeTabKey={tabKey(normalAgent)}
      />
    </PreferencesProvider>
  ))

  const [normalRow, delegatedRow, mutedRow] = screen.getAllByTestId('tab')
  expect(normalRow).toHaveAttribute('data-attention-mode', 'normal')
  expect(within(normalRow!).queryByTestId('tab-attention-mode')).toBeNull()
  assertIndicatorBeforeTitle(delegatedRow!, 'delegated', 'Delegated child')
  assertIndicatorBeforeTitle(mutedRow!, 'muted', 'Muted agent')
  unmount()

  const mobile = createMobileOverlayState()
  mobile.toggleSheet()
  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={[normalAgent, delegatedAgent, mutedAgent]}
        activeTabKey={tabKey(normalAgent)}
        mobile={{
          overlay: mobile.overlay,
          onCloseSheet: mobile.closeSheet,
          onToggleSheet: mobile.toggleSheet,
          onOpenSearch: () => {},
          onToggleDrawer: mobile.toggleDrawer,
        }}
      />
    </PreferencesProvider>
  ))

  const [sheetNormal, sheetDelegated, sheetMuted] = screen.getAllByTestId('tab-sheet-row')
  expect(sheetNormal).toHaveAttribute('data-attention-mode', 'normal')
  expect(within(sheetNormal!).queryByTestId('tab-attention-mode')).toBeNull()
  assertIndicatorBeforeTitle(sheetDelegated!, 'delegated', 'Delegated child')
  assertIndicatorBeforeTitle(sheetMuted!, 'muted', 'Muted agent')
})

it('renders pinned tabs with pin indicator, divider, disabled close menu item, and close protection', () => {
  const onClose = vi.fn()
  const onTogglePin = vi.fn()
  const initialTabs: Tab[] = [
    {
      type: TabType.AGENT,
      id: 'p-quiet',
      workspaceId: 'ws-1',
      workerId: 'w1',
      title: 'Pinned quiet',
      agentProvider: AgentProvider.CLAUDE_CODE,
      agentStatus: AgentStatus.ACTIVE,
      pinned: true,
    },
    {
      type: TabType.AGENT,
      id: 'p-notify',
      workspaceId: 'ws-1',
      workerId: 'w1',
      title: 'Pinned marked',
      agentProvider: AgentProvider.CODEX,
      agentStatus: AgentStatus.ACTIVE,
      pinned: true,
      hasNotification: true,
    },
    {
      type: TabType.TERMINAL,
      id: 'u-1',
      workspaceId: 'ws-1',
      workerId: 'w1',
      title: 'Shell',
      status: TerminalStatus.READY,
      pinned: false,
    },
  ]
  const [tabs, setTabs] = createSignal<Tab[]>(initialTabs)
  const [archived, setArchived] = createSignal(false)

  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={tabs()}
        activeTabKey={tabKey(initialTabs[0]!)}
        archived={archived()}
        onClose={onClose}
        tabItemOps={{ onTogglePin }}
      />
    </PreferencesProvider>
  ))

  const rows = screen.getAllByTestId('tab')
  expect(rows[0]).toHaveAttribute('data-pinned', 'true')
  expect(rows[1]).toHaveAttribute('data-pinned', 'true')
  expect(rows[2]).not.toHaveAttribute('data-pinned')

  // Pinned tabs show the pin indicator without a close button, and keep the
  // notification dot beside the pin when both are present.
  expect(within(rows[0]!).getByTestId('tab-pin')).toBeInTheDocument()
  expect(within(rows[0]!).getByRole('img', { name: 'Pinned' })).toBeInTheDocument()
  // The focus lands on the tab button, which does not contain the marker.
  expect(within(rows[0]!).getByRole('tab', { name: 'Pinned quiet' })).toHaveAttribute('aria-description', 'Pinned')
  expect(within(rows[2]!).getByRole('tab', { name: 'Shell' })).not.toHaveAttribute('aria-description')
  expect(within(rows[0]!).queryByTestId('tab-close')).toBeNull()
  expect(within(rows[1]!).getByTestId('tab-pin')).toBeInTheDocument()
  expect(within(rows[1]!).getByTestId('tab-notification')).toBeInTheDocument()
  expect(within(rows[1]!).queryByTestId('tab-close')).toBeNull()
  expect(within(rows[2]!).queryByTestId('tab-pin')).toBeNull()
  expect(within(rows[2]!).getByTestId('tab-close')).toBeInTheDocument()

  // Divider renders immediately after the last pinned tab when unpinned tabs follow.
  const divider = screen.getByTestId('tab-pinned-divider')
  expect(divider).toHaveAttribute('aria-hidden', 'true')
  expect(rows[1]!.nextElementSibling).toBe(divider)
  expect(divider.nextElementSibling).toBe(rows[2]!)

  // Middle-click and Delete key do not close pinned tabs, while unpinned tabs still close.
  fireEvent(rows[0]!, new MouseEvent('auxclick', { button: 1, bubbles: true }))
  fireEvent.keyDown(within(rows[0]!).getByRole('tab'), { key: 'Delete' })
  expect(onClose).not.toHaveBeenCalled()

  fireEvent(rows[2]!, new MouseEvent('auxclick', { button: 1, bubbles: true }))
  expect(onClose).toHaveBeenCalledTimes(1)
  expect(onClose).toHaveBeenLastCalledWith(initialTabs[2])

  // TabContextMenu exposes Unpin Tab and a disabled Close item with reason on pinned tabs.
  const pinnedCloseItem = within(rows[0]!).getByTestId('tab-menu-close')
  expect(pinnedCloseItem).toBeDisabled()
  expect(reasonOf(pinnedCloseItem)).toBe('Unpin this tab before closing it')
  fireEvent.click(pinnedCloseItem)
  expect(onClose).toHaveBeenCalledTimes(1)

  const unpinItem = within(rows[0]!).getByTestId('tab-menu-unpin')
  fireEvent.click(unpinItem)
  expect(onTogglePin).toHaveBeenCalledWith(initialTabs[0])

  // Archived workspaces still render the pin indicator even without notifications.
  setArchived(true)
  expect(within(rows[0]!).getByTestId('tab-pin')).toBeInTheDocument()
  expect(within(rows[0]!).queryByTestId('tab-menu-close')).toBeNull()

  // When all tabs are pinned and no unpinned tab follows, omit the divider.
  setArchived(false)
  setTabs(prev => prev.slice(0, 2))
  expect(screen.queryByTestId('tab-pinned-divider')).toBeNull()

  // Reactively toggling pinned on a mounted row swaps pin/close/divider and context menu state in place.
  const [firstRowBeforeToggle, toggledRowBefore] = screen.getAllByTestId('tab')
  setTabs(prev => prev.map((t, idx) => idx === 1
    ? { ...t, pinned: false }
    : t))
  const rowsAfterToggle = screen.getAllByTestId('tab')
  expect(rowsAfterToggle[0]).toBe(firstRowBeforeToggle)
  expect(rowsAfterToggle[1]).toBe(toggledRowBefore)
  expect(rowsAfterToggle[1]).not.toHaveAttribute('data-pinned')
  expect(within(rowsAfterToggle[1]!).queryByTestId('tab-pin')).toBeNull()
  expect(within(rowsAfterToggle[1]!).getByTestId('tab-close')).toBeInTheDocument()
  expect(within(rowsAfterToggle[1]!).getByTestId('tab-menu-close')).not.toBeDisabled()
  expect(screen.getByTestId('tab-pinned-divider')).toBeInTheDocument()
})

it('renders the pinned divider between a pinned tab and a trailing local draft tab', () => {
  const drafts = createDraftTabStore()
  drafts.openDraft({ tileId: 'tile-1', workspaceId: 'ws-1', mode: 'agent' })
  const pinnedTab: Tab = {
    type: TabType.AGENT,
    id: 'p-only',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Pinned only',
    agentProvider: AgentProvider.CLAUDE_CODE,
    agentStatus: AgentStatus.ACTIVE,
    pinned: true,
  }

  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={[pinnedTab]}
        activeTabKey={tabKey(pinnedTab)}
        launcher={{ drafts, close: noop } as unknown as Launcher}
      />
    </PreferencesProvider>
  ))

  const pinnedRow = screen.getByTestId('tab')
  const divider = screen.getByTestId('tab-pinned-divider')
  const draftRow = screen.getByTestId('draft-tab')
  expect(pinnedRow.nextElementSibling).toBe(divider)
  expect(divider.nextElementSibling).toBe(draftRow)
})

it('shows pin indicators in the mobile tab chip and a horizontal divider in the mobile TabSheet', () => {
  const mobile = createMobileOverlayState()
  mobile.toggleSheet()
  const pinnedTab: Tab = {
    type: TabType.AGENT,
    id: 'm-pinned',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Pinned mobile',
    agentProvider: AgentProvider.CLAUDE_CODE,
    agentStatus: AgentStatus.ACTIVE,
    pinned: true,
  }
  const unpinnedTab: Tab = {
    type: TabType.TERMINAL,
    id: 'm-unpinned',
    workspaceId: 'ws-1',
    workerId: 'w1',
    title: 'Unpinned mobile',
    status: TerminalStatus.READY,
    pinned: false,
  }

  render(() => (
    <PreferencesProvider>
      <TabBar
        {...defaultProps}
        tabs={[pinnedTab, unpinnedTab]}
        activeTabKey={tabKey(pinnedTab)}
        mobile={{
          overlay: mobile.overlay,
          onCloseSheet: mobile.closeSheet,
          onToggleSheet: mobile.toggleSheet,
          onOpenSearch: () => {},
          onToggleDrawer: mobile.toggleDrawer,
        }}
      />
    </PreferencesProvider>
  ))

  const chip = screen.getByTestId('tab-chip')
  expect(within(chip).getByTestId('tab-chip-pin')).toHaveAttribute('aria-label', 'Pinned')

  const sheetRows = screen.getAllByTestId('tab-sheet-row')
  expect(sheetRows[0]).toHaveAttribute('data-pinned', 'true')
  expect(within(sheetRows[0]!).getByTestId('tab-pin')).toBeInTheDocument()
  expect(within(sheetRows[0]!).queryByTestId('tab-close')).toBeNull()
  expect(within(sheetRows[1]!).getByTestId('tab-close')).toBeInTheDocument()

  const sheetDivider = screen.getByTestId('tab-sheet-pinned-divider')
  expect(sheetDivider).toHaveAttribute('aria-hidden', 'true')
  expect(sheetRows[0]!.nextElementSibling).toBe(sheetDivider)
  expect(sheetDivider.nextElementSibling).toBe(sheetRows[1]!)
})
