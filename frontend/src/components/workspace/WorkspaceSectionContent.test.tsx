import type { JSX } from 'solid-js'
import type { CurrentTabRevealOptions } from './revealCurrentTabOnLoad'
import type { ReviewDebt } from './reviewDebt'
import type { PendingReason } from './workspaceTabTree.model'
import type { LayoutCommandOutcome } from '~/lib/layout'
import type { CheckoutPinsStore, ResolvedPin } from '~/stores/checkoutPins.store'
import type { Tab, TabItemOps } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createEffect, createRoot, createSignal, For, onCleanup, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { LayoutCommandCommittedSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { KEY_EXPANDED_WORKSPACES, localStorageSet, onStorageAccountChange, resetBrowserStorageForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { CheckoutPinsContext, createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { tabKey } from '~/stores/tab.helpers'
import { deferred, settle } from '~/test-support/async'
import { withTestLayoutBridge } from '~/test-support/layoutBridge'
import { createManualFrames } from '~/test-support/manualFrames'
import { fakeTitleOf, titledWorkspace } from '~/test-support/workspaceTitles'
import { rowBadges } from '../tree/sharedTree.css'
import { sidebarActions } from '../tree/sidebarActions.css'
import { resetExpandedWorkspacesForTests, setWorkspacesExpanded } from './expandedWorkspaces'
import { WorkspaceSectionContent } from './WorkspaceSectionContent'
import { createWorkspaceTabOrder } from './workspaceTabOrder'

const showWarnToast = vi.hoisted(() => vi.fn())
vi.mock('~/components/common/Toast', async importOriginal => ({
  ...await importOriginal<typeof import('~/components/common/Toast')>(),
  showWarnToast,
}))

vi.mock('@thisbeyond/solid-dnd', () => ({
  createDroppable: () => Object.assign((_el: HTMLElement) => {}, {
    isActiveDroppable: false,
    ref: undefined,
  }),
  createSortable: () => ({
    ref: () => {},
    dragActivators: {},
    isActiveDraggable: false,
    transform: { x: 0, y: 0 },
  }),
  maybeTransformStyle: () => ({}),
  useDragDropContext: () => null,
  SortableProvider: (props: { children: JSX.Element }) => <>{props.children}</>,
}))

vi.mock('./WorkspaceContextMenu', () => ({
  WorkspaceContextMenu: () => null,
}))

vi.mock('./WorkspaceTabTree', () => ({
  CheckoutTooltipRows: () => null,
  RolledUpNotificationDot: () => null,
  WorkspaceTabTree: (props: {
    tabs?: readonly Tab[]
    largeSection: boolean
    activeTabKey: string | null
    onTabClick?: (type: TabType, id: string) => void
  }) => (
    <>
      <Show when={props.largeSection}><span data-testid="windowed-tree" /></Show>
      <Show when={props.activeTabKey}>
        {key => <div data-tab-key={key()} aria-current="true" />}
      </Show>
      <For each={props.tabs ?? []}>
        {tab => (
          <button
            type="button"
            data-testid={`mock-tab-${tab.id}`}
            onClick={() => props.onTabClick?.(tab.type, tab.id)}
          >
            {tab.id}
          </button>
        )}
      </For>
    </>
  ),
}))

const revealOnLoad = vi.hoisted(() => vi.fn<(options: CurrentTabRevealOptions) => void>())
vi.mock('./revealCurrentTabOnLoad', () => ({ revealCurrentTabOnLoad: revealOnLoad }))

function noop() {}

interface RenderOptions {
  pins?: CheckoutPinsStore
  isWorkspaceLoading?: () => boolean
  onSelect?: (workspaceId: string) => void
  onTabClick?: (type: TabType, tabId: string) => void
  onRename?: (workspaceId: string, title: string) => void
  isArchived?: (workspaceId: string) => boolean
  tabItemOps?: TabItemOps
  workspaceIds?: readonly string[]
  activeWorkspaceId?: () => string | null
  replaceOnAccountChange?: boolean
  getTabsForWorkspace?: (workspaceId: string) => Tab[]
  displayedTabKey?: string | (() => string | null)
  isSynced?: () => boolean
  resolvePendingReason?: (workerId: string) => PendingReason
  scroller?: () => HTMLElement | undefined
  repoGitStore?: ReturnType<typeof createRepoGitStore>
  reviewDebt?: ReviewDebt
}

function renderContent(options: RenderOptions = {}) {
  const workspaces = (options.workspaceIds ?? ['ws-1']).map((id, index) =>
    titledWorkspace(id, index === 0
      ? 'Workspace One'
      : `Workspace ${id}`))
  const activeWorkspaceId = options.activeWorkspaceId ?? (() => null)
  const getTabsForWorkspace = options.getTabsForWorkspace ?? (() => [])

  const content = () => (
    <WorkspaceSectionContent
      workspaces={workspaces}
      titleOf={fakeTitleOf}
      sectionId="section-1"
      sectionName="Workspaces"
      activeWorkspaceId={activeWorkspaceId()}
      onSelect={options.onSelect ?? noop}
      onRename={options.onRename ?? noop}
      onArchive={noop}
      onUnarchive={noop}
      onDelete={noop}
      onSetPinned={noop}
      isArchived={options.isArchived ?? (() => false)}
      isWorkspaceLoading={options.isWorkspaceLoading ?? (() => false)}
      getTabsForWorkspace={getTabsForWorkspace}
      getTabMru={() => undefined}
      displayedTabKey={typeof options.displayedTabKey === 'function'
        ? options.displayedTabKey()
        : options.displayedTabKey ?? null}
      isSynced={options.isSynced?.() ?? true}
      {...(options.tabItemOps !== undefined
        ? { tabItemOps: options.tabItemOps }
        : {})}
      reviewDebt={options.reviewDebt}
      {...(options.resolvePendingReason !== undefined
        ? { resolvePendingReason: options.resolvePendingReason }
        : {})}
      {...(options.scroller !== undefined
        ? { scroller: options.scroller }
        : {})}
      getWorkspaceTabOrder={id => createWorkspaceTabOrder({ workspaceId: id, get tabs() { return getTabsForWorkspace(id) }, repoGitStore: options.repoGitStore ?? createRepoGitStore(), resolvePendingReason: options.resolvePendingReason })}
      onTabClick={options.onTabClick ?? noop}
      isLocalWorkerFn={() => false}
      isWorkerStreamOnline={() => true}
      repoGitStore={options.repoGitStore ?? createRepoGitStore()}
    />
  )
  render(() => {
    if (!options.pins)
      return content()
    const pins = options.pins
    if (!options.replaceOnAccountChange)
      return <CheckoutPinsContext.Provider value={pins}>{content()}</CheckoutPinsContext.Provider>
    const [originalAccount, setOriginalAccount] = createSignal(true)
    onCleanup(onStorageAccountChange(() => {
      pins.clearAccount()
      setOriginalAccount(false)
    }))
    return (
      <CheckoutPinsContext.Provider value={pins}>
        <Show when={originalAccount()} fallback={<button type="button">Next account</button>}>
          {content()}
        </Show>
      </CheckoutPinsContext.Provider>
    )
  })
}

describe('WorkspaceSectionContent', () => {
  it('binds an unresolved edit to its workspace and its exact batch', () => withTestLayoutBridge(() => {
    const retryPinEdit = vi.fn(async () => ({
      kind: 'committed' as const,
      value: create(LayoutCommandCommittedSchema, { rev: 1n }),
    }))
    const pins = createCheckoutPinsStore({
      online: () => false,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryPinEdit,
      retryablePinEdits: () => [
        { workspaceId: 'ws-1', idempotencyKey: 'retained' },
        { workspaceId: 'ws-2', idempotencyKey: 'sibling' },
      ],
    })
    const onSelect = vi.fn()
    renderContent({ pins, onSelect })
    screen.getByRole('button', { name: 'Retry Pin Change' }).click()
    expect(retryPinEdit).toHaveBeenCalledExactlyOnceWith('retained')
    expect(onSelect).not.toHaveBeenCalled()
  }))

  it('says from three workspaces on that changes wait for a review', () => {
    const debt = (ids: string[], lines: number): ReviewDebt => ({ lines, workspaces: ids.map(id => ({ workspace: titledWorkspace(id, id), lines: 1, checkout: repoKey('w1', id) })) })
    renderContent({ reviewDebt: debt(['a', 'b'], 500) })
    expect(screen.queryByTestId('workspace-review-debt')).toBeNull()
    renderContent({ reviewDebt: debt(['a', 'b', 'c'], 318) })
    expect(screen.getByTestId('workspace-review-debt')).toHaveTextContent('318 unreviewed lines in 3 workspaces')
    expect(screen.getByText('318 unreviewed lines').tagName).toBe('STRONG')
  })

  it('reports a current pin retry failure but drops the last account’s warning', () => withTestLayoutBridge(async () => {
    setStorageAccountForTests('retry-owner')
    showWarnToast.mockClear()
    const previousAccount = deferred<LayoutCommandOutcome>()
    const retryPinEdit = vi.fn<(id: string) => Promise<LayoutCommandOutcome>>()
      .mockResolvedValueOnce({ kind: 'unknown', idempotencyKey: 'retained' })
      .mockReturnValueOnce(previousAccount.promise)
    const pins = createCheckoutPinsStore({
      online: () => false,
      visible: () => true,
      repoGit: createRepoGitStore(),
      retryPinEdit,
      retryablePinEdits: () => [
        { workspaceId: 'ws-1', idempotencyKey: 'retained' },
      ],
    })
    renderContent({ pins, replaceOnAccountChange: true })
    const retry = screen.getByRole('button', { name: 'Retry Pin Change' })
    retry.click()
    await settle()
    expect(showWarnToast).toHaveBeenCalledExactlyOnceWith('The Hub did not confirm this pin change.')
    showWarnToast.mockClear()

    retry.click()
    setStorageAccountForTests('retry-successor')
    expect(retry).not.toBeInTheDocument()
    const nextAccount = screen.getByRole('button', { name: 'Next account' })
    nextAccount.focus()
    previousAccount.resolve({ kind: 'unknown', idempotencyKey: 'retained' })
    await settle()
    expect(showWarnToast).not.toHaveBeenCalled()
    expect(nextAccount).toHaveFocus()
  }))

  it('limits a pin-only window even when the workspace has no tabs', () => {
    const scroller = document.createElement('div')
    Object.defineProperty(scroller, 'clientHeight', { value: 200 })
    const places = Array.from({ length: 100 }, (_, i) => ({
      workerId: 'worker',
      pinId: String(i),
      path: `/repo/${i}`,
      state: 'ready' as const,
    }))
    const pins = {
      ...createCheckoutPinsStore({
        online: () => true,
        visible: () => true,
        repoGit: createRepoGitStore(),
        retryPinEdit: vi.fn(),
        retryablePinEdits: () => [],
      }),
      forWorkspace: () => places,
      known: () => true,
    }
    setWorkspacesExpanded(['pin-only'], true)
    renderContent({ workspaceIds: ['pin-only'], pins, scroller: () => scroller })
    expect(screen.queryByTestId('windowed-tree')).toBeInTheDocument()
  })

  it('updates disclosure and the title from loading to empty to pin-only', () => {
    const [loaded, setLoaded] = createSignal(false)
    const [pin, setPin] = createSignal(false)
    const pins = {
      known: loaded,
      pendingAddition: () => false,
      retryablePinEdits: () => [],
      forWorkspace: () => pin()
        ? [
            {
              workerId: 'worker',
              pinId: 'pin',
              path: '/checkout',
              state: 'ready',
            },
          ]
        : [],
    } as unknown as CheckoutPinsStore
    const workspaceId = 'pin-disclosure'
    renderContent({
      pins,
      isWorkspaceLoading: () => !loaded(),
      workspaceIds: [workspaceId],
    })
    const row = screen.getByTestId(`workspace-item-${workspaceId}`)
    expect(screen.queryByText('Empty', { exact: true })).not.toBeInTheDocument()
    expect(screen.queryByTestId(`workspace-chevron-${workspaceId}`)).not.toBeInTheDocument()
    // While loading, the spinner sits in flow beside the badges and the floating menu is omitted.
    expect(row.querySelector(`.${rowBadges}`)).not.toBeNull()
    expect(row.querySelector(`.${sidebarActions}`)).toBeNull()
    setLoaded(true)
    const emptyHint = screen.getByText('Empty', { exact: true })
    expect(emptyHint).toHaveClass('badge', 'compact')
    expect(emptyHint).toHaveAttribute('data-variant', 'secondary')
    expect(emptyHint.closest(`.${rowBadges}`)).not.toBeNull()
    expect(emptyHint.closest(`.${sidebarActions}`)).toBeNull()
    expect(row.querySelector(`.${sidebarActions}`)).not.toBeNull()
    setPin(true)
    const noTabs = screen.getByText('No tabs', { exact: true })
    expect(noTabs).toHaveClass('badge', 'compact')
    expect(noTabs).toHaveAttribute('data-variant', 'secondary')
    expect(noTabs.closest(`.${rowBadges}`)).not.toBeNull()
    expect(noTabs.closest(`.${sidebarActions}`)).toBeNull()
    // The only pinned folder shares the row, so nothing is left to disclose.
    expect(screen.getByTestId('workspace-place')).toHaveTextContent('· /checkout')
    expect(screen.queryByTestId(`workspace-chevron-${workspaceId}`)).not.toBeInTheDocument()
  })

  it('skips collapsed trees when many small workspaces share the section', () => {
    const workspaceIds = Array.from({ length: 20 }, (_, i) => `ws-${i}`)
    renderContent({
      workspaceIds,
      getTabsForWorkspace: id => Array.from({ length: 10 }, (_, i) => agentTab(`${id}-${i}`, id)),
      activeWorkspaceId: () => 'ws-0',
    })
    expect(screen.queryAllByTestId(/^mock-tab-/)).toHaveLength(10)
    fireEvent.click(screen.getByTestId('workspace-chevron-ws-1'))
    expect(screen.getByTestId('mock-tab-ws-1-9')).toBeInTheDocument()
    expect(screen.queryAllByTestId(/^mock-tab-/)).toHaveLength(20)
    const toggle = screen.getByTestId('workspace-chevron-ws-1')
    screen.getByTestId('mock-tab-ws-1-9').focus()
    fireEvent.click(toggle)
    expect(toggle).toHaveFocus()
    expect(screen.queryAllByTestId(/^mock-tab-/)).toHaveLength(10)
  })

  it('counts all tabs per workspace even when collapsed and clears the count on last close', () => {
    const parent = agentTab('parent', 'ws-1')
    const child = {
      ...agentTab('child', 'ws-1'),
      parentTabId: parent.id,
    }
    const other = agentTab('other', 'ws-2')
    const tabs = createTabStore({
      'ws-1': [parent],
      'ws-2': [other],
    })
    renderContent({
      workspaceIds: ['ws-1', 'ws-2'],
      getTabsForWorkspace: tabs.getTabsForWorkspace,
    })
    const row = screen.getByTestId('workspace-item-ws-1')
    expect(row).toHaveAttribute('data-expanded', 'false')
    expect(within(row).getByText('1').closest(`.${rowBadges}`)).not.toBeNull()
    tabs.replace('ws-1', [
      parent,
      child,
      agentTab('third', 'ws-1'),
    ])
    expect(within(row).getByText('3')).toHaveClass('badge')
    expect(within(row).getByText('3')).toHaveAttribute('data-variant', 'secondary')
    expect(within(screen.getByTestId('workspace-item-ws-2')).getByText('1')).toBeInTheDocument()
    tabs.replace('ws-1', [])
    expect(row.querySelector(`.${rowBadges}`)).toBeNull()
  })

  it('reserves an empty disclosure column without a false control', () => {
    renderContent()
    expect(screen.queryByTestId('workspace-chevron-ws-1')).toBeNull()
    expect(screen.getByTestId('workspace-title').closest('button')).not.toBeNull()
  })

  it('keeps the chevron at the indent edge and puts the drag grip after the title', () => {
    renderContent({
      getTabsForWorkspace: id => [
        agentTab('a', id),
      ],
    })

    const row = screen.getByTestId('workspace-item-ws-1')
    const chevron = within(row).getByTestId('workspace-chevron-ws-1')
    const title = within(row).getByText('Workspace One')
    const grip = within(row).getByTestId('workspace-drag-handle')

    expect(chevron.compareDocumentPosition(title) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(title.compareDocumentPosition(grip) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
  })

  it('toggles disclosure with Space on a title without selecting the workspace', () => {
    const onSelect = vi.fn()
    renderContent({
      onSelect,
      getTabsForWorkspace: id => [
        agentTab('agent', id),
      ],
    })
    const label = screen.getByTestId('workspace-title').closest('button')!
    const toggle = screen.getByTestId('workspace-chevron-ws-1')
    for (const state of ['true', 'false']) {
      const key = new KeyboardEvent('keydown', { key: ' ', bubbles: true, cancelable: true })
      label.dispatchEvent(key)
      expect(key.defaultPrevented).toBe(true)
      expect(toggle).toHaveAttribute('aria-expanded', state)
    }
    expect(onSelect).not.toHaveBeenCalled()
  })

  it('selects the workspace through a click on its title, which carries the title test id', () => {
    const onSelect = vi.fn()
    renderContent({ onSelect })

    const title = within(screen.getByTestId('workspace-item-ws-1')).getByTestId('workspace-title')
    expect(title.textContent).toBe('Workspace One')
    title.click()
    expect(onSelect).toHaveBeenCalledExactlyOnceWith('ws-1')
  })

  it('keeps the drag grip after the rename input', () => {
    renderContent({
      getTabsForWorkspace: id => [
        agentTab('a', id),
      ],
    })

    const row = screen.getByTestId('workspace-item-ws-1')
    fireEvent.dblClick(row)
    const chevron = within(row).getByTestId('workspace-chevron-ws-1')
    const input = within(row).getByRole('textbox')
    const grip = within(row).getByTestId('workspace-drag-handle')

    expect(chevron.compareDocumentPosition(input) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(input.compareDocumentPosition(grip) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
  })

  it('registers editing, ignores bare blur, and commits inline workspace rename on Enter or outside pointerdown', () => {
    const onRename = vi.fn()
    let registeredCheck: (() => boolean) | undefined
    renderContent({
      onRename,
      tabItemOps: {
        registerEditing: (fn: () => boolean) => {
          registeredCheck = fn
          return () => {
            if (registeredCheck === fn)
              registeredCheck = undefined
          }
        },
      } as unknown as TabItemOps,
    })

    const row = screen.getByTestId('workspace-item-ws-1')
    expect(registeredCheck?.()).toBe(false)
    fireEvent.dblClick(row)
    const input = within(row).getByRole('textbox') as HTMLInputElement
    expect(registeredCheck?.()).toBe(true)

    fireEvent.input(input, { target: { value: 'Renamed One' } })
    // Bare blur (e.g. automatic terminal/composer focus steal) must not commit early.
    fireEvent.blur(input)
    expect(onRename).not.toHaveBeenCalled()
    expect(within(row).getByRole('textbox')).toBe(input)

    // Outside user gesture commits cleanly.
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    expect(onRename).toHaveBeenCalledExactlyOnceWith('ws-1', 'Renamed One', { title: 'Workspace One', changeId: 'change-of-Workspace One' })
    expect(registeredCheck?.()).toBe(false)
  })

  it('activates workspace rows immediately on touch tap in the mobile drawer and cancels active rename on drawer close', () => {
    const onSelect = vi.fn()
    const [drawerOpen, setDrawerOpen] = createSignal(true)
    const tabItemOps = {
      get mobileDrawerOpen() { return drawerOpen() },
    } as unknown as TabItemOps

    renderContent({ onSelect, tabItemOps })
    const row = screen.getByTestId('workspace-item-ws-1')

    // Single touch tap selects synchronously without waiting on a timer.
    row.dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, pointerId: 1, pointerType: 'touch', clientX: 20, clientY: 20, isPrimary: true }))
    row.dispatchEvent(new PointerEvent('pointerup', { bubbles: true, pointerId: 1, pointerType: 'touch', clientX: 20, clientY: 20, isPrimary: true }))
    fireEvent.click(row, { detail: 1, clientX: 20, clientY: 20 })
    expect(onSelect).toHaveBeenCalledExactlyOnceWith('ws-1')

    // Closing the mobile drawer cancels an active inline rename.
    fireEvent.dblClick(row)
    expect(within(row).getByRole('textbox')).toBeInTheDocument()
    setDrawerOpen(false)
    expect(within(row).queryByRole('textbox')).toBeNull()
  })

  it('refuses inline rename for archived workspaces', () => {
    renderContent({ isArchived: () => true })
    const row = screen.getByTestId('workspace-item-ws-1')
    fireEvent.dblClick(row)
    expect(within(row).queryByRole('textbox')).toBeNull()
  })
})

function agentTab(id: string, workspaceId: string, title = id): Tab {
  return {
    type: TabType.AGENT,
    id,
    workspaceId,
    title,
  }
}

/**
 * The tabs of every workspace in ONE signal, as the tab view holds them.
 *
 * `tabView.forWorkspace` reads one memo for all workspaces, so a change to any
 * tab notifies every reader of any workspace's list. A per-workspace signal
 * here would hide exactly the notification that matters.
 */
function createTabStore(initial: Record<string, Tab[]>) {
  const [tabs, setTabs] = createSignal<Record<string, Tab[]>>(initial)
  return {
    getTabsForWorkspace: (workspaceId: string) => tabs()[workspaceId] ?? [],
    replace: (workspaceId: string, next: Tab[]) => setTabs(prev => ({ ...prev, [workspaceId]: next })),
  }
}

function expandedState(workspaceId: string): string | null {
  return screen.getByTestId(`workspace-item-${workspaceId}`).getAttribute('data-expanded')
}

describe('WorkspaceSectionContent active workspace expansion', () => {
  beforeEach(() => {
    resetBrowserStorageForTests()
    setStorageAccountForTests('u-1')
    resetExpandedWorkspacesForTests()
  })

  afterEach(() => {
    resetExpandedWorkspacesForTests()
  })

  it('expands the active workspace once it has a tab', () => {
    const store = createTabStore({
      'ws-1': [
        agentTab('a-1', 'ws-1'),
      ],
    })
    renderContent({
      activeWorkspaceId: () => 'ws-1',
      getTabsForWorkspace: store.getTabsForWorkspace,
    })

    expect(expandedState('ws-1')).toBe('true')
  })

  it('leaves an active workspace with no tab collapsed', () => {
    const store = createTabStore({})
    renderContent({
      activeWorkspaceId: () => 'ws-1',
      getTabsForWorkspace: store.getTabsForWorkspace,
    })

    expect(expandedState('ws-1')).toBe('false')
  })

  it('keeps a collapsed active workspace collapsed when one of its tabs changes', () => {
    const store = createTabStore({
      'ws-1': [
        agentTab('a-1', 'ws-1'),
      ],
    })
    renderContent({
      activeWorkspaceId: () => 'ws-1',
      getTabsForWorkspace: store.getTabsForWorkspace,
    })
    expect(expandedState('ws-1')).toBe('true')

    // "Collapse All", then the tab's agent reports its startup: a new tab
    // object in a new list of the same length.
    setWorkspacesExpanded(['ws-1'], false)
    expect(expandedState('ws-1')).toBe('false')
    store.replace('ws-1', [
      agentTab('a-1', 'ws-1', 'Agent started'),
    ])

    expect(expandedState('ws-1')).toBe('false')
  })

  it('keeps a collapsed active workspace collapsed when it gains a second tab', () => {
    const store = createTabStore({
      'ws-1': [
        agentTab('a-1', 'ws-1'),
      ],
    })
    renderContent({
      activeWorkspaceId: () => 'ws-1',
      getTabsForWorkspace: store.getTabsForWorkspace,
    })

    setWorkspacesExpanded(['ws-1'], false)
    store.replace('ws-1', [
      agentTab('a-1', 'ws-1'),
      agentTab('a-2', 'ws-1'),
    ])

    expect(expandedState('ws-1')).toBe('false')
  })

  it('keeps a collapsed active workspace collapsed when a tab of another workspace changes', () => {
    const store = createTabStore({
      'ws-1': [
        agentTab('a-1', 'ws-1'),
      ],
      'ws-2': [
        agentTab('b-1', 'ws-2'),
      ],
    })
    renderContent({
      workspaceIds: ['ws-1', 'ws-2'],
      activeWorkspaceId: () => 'ws-1',
      getTabsForWorkspace: store.getTabsForWorkspace,
    })

    setWorkspacesExpanded(['ws-1'], false)
    store.replace('ws-2', [
      agentTab('b-1', 'ws-2', 'Renamed'),
    ])

    expect(expandedState('ws-1')).toBe('false')
  })

  it('expands the active workspace when it gains its first tab', () => {
    const store = createTabStore({})
    renderContent({
      activeWorkspaceId: () => 'ws-1',
      getTabsForWorkspace: store.getTabsForWorkspace,
    })
    expect(expandedState('ws-1')).toBe('false')

    store.replace('ws-1', [
      agentTab('a-1', 'ws-1'),
    ])

    expect(expandedState('ws-1')).toBe('true')
  })

  it('expands the active workspace again after it lost every tab and gained a new one', () => {
    const store = createTabStore({
      'ws-1': [
        agentTab('a-1', 'ws-1'),
      ],
    })
    renderContent({
      activeWorkspaceId: () => 'ws-1',
      getTabsForWorkspace: store.getTabsForWorkspace,
    })

    setWorkspacesExpanded(['ws-1'], false)
    store.replace('ws-1', [])
    store.replace('ws-1', [
      agentTab('a-2', 'ws-1'),
    ])

    expect(expandedState('ws-1')).toBe('true')
  })

  it('expands each workspace that becomes active, and leaves the previous one as it was', () => {
    const store = createTabStore({
      'ws-1': [
        agentTab('a-1', 'ws-1'),
      ],
      'ws-2': [
        agentTab('b-1', 'ws-2'),
      ],
    })
    const [active, setActive] = createSignal<string | null>('ws-1')
    renderContent({
      workspaceIds: ['ws-1', 'ws-2'],
      activeWorkspaceId: active,
      getTabsForWorkspace: store.getTabsForWorkspace,
    })
    setWorkspacesExpanded(['ws-1'], false)

    setActive('ws-2')
    expect(expandedState('ws-2')).toBe('true')
    expect(expandedState('ws-1')).toBe('false')

    // Returning to a workspace is a change of the active workspace, so it
    // expands again.
    setActive('ws-1')
    expect(expandedState('ws-1')).toBe('true')
  })

  it('keeps an already-expanded non-active workspace expanded when the active workspace mounts', () => {
    localStorageSet(KEY_EXPANDED_WORKSPACES, ['ws-1', 'ws-2'])
    resetExpandedWorkspacesForTests()
    const store = createTabStore({
      'ws-1': [
        agentTab('a-1', 'ws-1'),
      ],
      'ws-2': [
        agentTab('b-1', 'ws-2'),
      ],
    })
    renderContent({
      workspaceIds: ['ws-1', 'ws-2'],
      activeWorkspaceId: () => 'ws-1',
      getTabsForWorkspace: store.getTabsForWorkspace,
    })

    expect(expandedState('ws-1')).toBe('true')
    expect(expandedState('ws-2')).toBe('true')
  })

  it('expands nothing when no workspace is active', () => {
    const store = createTabStore({
      'ws-1': [
        agentTab('a-1', 'ws-1'),
      ],
    })
    renderContent({
      activeWorkspaceId: () => null,
      getTabsForWorkspace: store.getTabsForWorkspace,
    })

    expect(expandedState('ws-1')).toBe('false')
  })
})

describe('WorkspaceSectionContent current tab on load', () => {
  beforeEach(() => {
    resetBrowserStorageForTests()
    setStorageAccountForTests('u-1')
    resetExpandedWorkspacesForTests()
    revealOnLoad.mockClear()
  })

  afterEach(() => {
    resetExpandedWorkspacesForTests()
  })

  const options = () => revealOnLoad.mock.calls[0]![0]
  const workerTab = (id: string, workspaceId: string, workingDir?: string): Tab => ({
    ...agentTab(id, workspaceId),
    workerId: `worker-of-${workspaceId}`,
    ...(workingDir !== undefined
      ? { workingDir }
      : {}),
  })

  it('is loaded only when the Hub answered and no Worker of an expanded workspace still connects', () => {
    const store = createTabStore({
      'ws-1': [
        workerTab('a-1', 'ws-1'),
      ],
      'ws-2': [
        workerTab('a-2', 'ws-2'),
      ],
    })
    const [synced, setSynced] = createSignal(false)
    const [reasons, setReasons] = createSignal<Record<string, PendingReason>>({
      'worker-of-ws-1': 'loading',
      'worker-of-ws-2': 'loading',
    })
    renderContent({
      workspaceIds: ['ws-1', 'ws-2'],
      activeWorkspaceId: () => 'ws-1',
      getTabsForWorkspace: store.getTabsForWorkspace,
      isSynced: synced,
      resolvePendingReason: workerId => reasons()[workerId] ?? 'offline',
    })
    expect(options().loaded()).toBe(false)
    setSynced(true)
    expect(options().loaded()).toBe(false)

    // The folder of the tab arrives. ws-2 is collapsed, so its rows move nothing.
    store.replace('ws-1', [
      workerTab('a-1', 'ws-1', '/repo'),
    ])
    expect(options().loaded()).toBe(true)

    setWorkspacesExpanded(['ws-2'], true)
    expect(options().loaded()).toBe(false)
    // An offline Worker sends nothing more, so the load must not wait for it.
    setReasons(prev => ({ ...prev, 'worker-of-ws-2': 'offline' }))
    expect(options().loaded()).toBe(true)
    setSynced(false)
    expect(options().loaded()).toBe(false)
  })

  it('is not loaded while the Worker of a pinned folder still resolves it', () => {
    const [state, setState] = createSignal<ResolvedPin['state']>('loading')
    const pins: CheckoutPinsStore = {
      ...createCheckoutPinsStore({
        online: () => true,
        visible: () => true,
        repoGit: createRepoGitStore(),
        retryPinEdit: vi.fn(),
        retryablePinEdits: () => [],
      }),
      forWorkspace: () => [
        {
          pinId: 'pin',
          workerId: 'worker',
          path: '/repo',
          state: state(),
        },
      ],
    }
    renderContent({
      pins,
      activeWorkspaceId: () => 'ws-1',
    })
    expect(options().loaded()).toBe(false)
    setState('unknown')
    expect(options().loaded()).toBe(true)
  })

  it('is not loaded before a workspace is active', () => {
    renderContent({
      activeWorkspaceId: () => null,
    })
    expect(options().loaded()).toBe(false)
    expect(options().currentRow()).toBeUndefined()
  })

  it('points at the row of the current tab, and at the workspace row when that row is hidden or absent', () => {
    const [activeWorkspaceId, setActiveWorkspaceId] = createSignal<string | null>('ws-1')
    renderContent({
      workspaceIds: ['ws-1', 'ws-2'],
      activeWorkspaceId,
      displayedTabKey: 'tab-key',
      getTabsForWorkspace: id => id === 'ws-1'
        ? [
            agentTab('a-1', id),
          ]
        : [],
    })
    expect(options().currentRow()).toHaveAttribute('data-tab-key', 'tab-key')

    setWorkspacesExpanded(['ws-1'], false)
    expect(options().currentRow()).toBe(screen.getByTestId('workspace-item-ws-1'))

    setActiveWorkspaceId('ws-2')
    expect(options().currentRow()).toBe(screen.getByTestId('workspace-item-ws-2'))

    // Another section holds the active workspace.
    setActiveWorkspaceId('ws-archived')
    expect(options().currentRow()).toBeUndefined()
  })
})

describe('WorkspaceSectionContent created tab reveal', () => {
  beforeEach(() => {
    resetBrowserStorageForTests()
    setStorageAccountForTests('u-1')
    resetExpandedWorkspacesForTests()
  })

  afterEach(() => {
    resetExpandedWorkspacesForTests()
    vi.unstubAllGlobals()
  })

  it('scrolls the scroller to a newly created worktree tab and re-centers it when git metadata arrives', () => {
    const frames = createManualFrames()
    vi.stubGlobal('requestAnimationFrame', frames.requestFrame)
    vi.stubGlobal('cancelAnimationFrame', frames.cancelFrame)

    const scroller = document.createElement('div')
    Object.defineProperty(scroller, 'clientHeight', { value: 100 })
    scroller.getBoundingClientRect = () => new DOMRect(0, 0, 200, 100)

    const initialTab: Tab = {
      type: TabType.AGENT,
      id: 'wt-1',
      workspaceId: 'ws-1',
      title: 'Worktree Agent',
      workerId: 'w1',
      workingDir: '/repo-worktrees/alpha',
      agentStatus: AgentStatus.STARTING,
    }
    const key = tabKey(initialTab)
    const store = createTabStore({ 'ws-1': [initialTab] })
    const [reveal, setReveal] = createSignal<TabItemOps['sidebarTabReveal']>()
    const onHandled = vi.fn((revision: number) => {
      setReveal(prev => (prev?.revision === revision
        ? undefined
        : prev))
    })

    renderContent({
      workspaceIds: ['ws-1'],
      activeWorkspaceId: () => 'ws-1',
      displayedTabKey: () => key,
      getTabsForWorkspace: store.getTabsForWorkspace,
      resolvePendingReason: () => 'loading',
      scroller: () => scroller,
      tabItemOps: {
        get sidebarTabReveal() { return reveal() },
        onSidebarTabRevealHandled: onHandled,
      },
    })

    const row = document.querySelector<HTMLElement>(`[data-tab-key="${key}"]`)!
    let rowTop = 600
    row.getBoundingClientRect = () => new DOMRect(0, rowTop - scroller.scrollTop, 200, 20)

    setReveal({ workspaceId: 'ws-1', tabKey: key, revision: 1 })
    frames.runFrames()
    // Centered at initial DirectoryPlace position while worktree creation is still running.
    expect(scroller.scrollTop).toBe(560)
    expect(onHandled).not.toHaveBeenCalled()

    // Git status arrives and moves the tab into its alphabetical CheckoutPlace near the top.
    rowTop = 30
    store.replace('ws-1', [
      {
        ...initialTab,
        gitToplevel: '/repo-worktrees/alpha',
      },
    ])
    frames.runFrames()
    expect(scroller.scrollTop).toBe(-10)
    expect(onHandled).toHaveBeenCalledExactlyOnceWith(1)
  })

  it('batches cross-workspace tab selection and workspace switch into one reactive flush', () => {
    const [activeWorkspaceId, setActiveWorkspaceId] = createSignal<string | null>('ws-1')
    const [selectedTab, setSelectedTab] = createSignal<string>('a-1')
    const observerRuns = vi.fn()
    const tabB = agentTab('b-1', 'ws-2')

    renderContent({
      workspaceIds: ['ws-1', 'ws-2'],
      activeWorkspaceId,
      getTabsForWorkspace: id => id === 'ws-2' ? [tabB] : [agentTab('a-1', 'ws-1')],
      onSelect: (wsId) => { setActiveWorkspaceId(wsId) },
      onTabClick: (_type, tabId) => { setSelectedTab(tabId) },
    })

    const dispose = createRoot((d) => {
      createEffect(() => {
        observerRuns(activeWorkspaceId(), selectedTab())
      })
      return d
    })
    try {
      observerRuns.mockClear()
      fireEvent.click(screen.getByTestId('mock-tab-b-1'))
      expect(observerRuns).toHaveBeenCalledTimes(1)
      expect(observerRuns).toHaveBeenLastCalledWith('ws-2', 'b-1')
    }
    finally {
      dispose()
    }
  })
})
