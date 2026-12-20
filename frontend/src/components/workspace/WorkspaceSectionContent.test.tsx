import type { JSX } from 'solid-js'
import type { LayoutCommandOutcome } from '~/lib/layout'
import type { CheckoutPinsStore } from '~/stores/checkoutPins.store'
import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { render, screen, within } from '@solidjs/testing-library'
import { createSignal, onCleanup, Show } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { LayoutCommandCommittedSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { KEY_EXPANDED_WORKSPACES, localStorageSet, onStorageAccountChange, resetBrowserStorageForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { CheckoutPinsContext, createCheckoutPinsStore } from '~/stores/checkoutPins.store'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { deferred, settle } from '~/test-support/async'
import { withTestLayoutBridge } from '~/test-support/layoutBridge'
import { sidebarActions } from '../tree/sidebarActions.css'
import { resetExpandedWorkspacesForTests, setWorkspacesExpanded } from './expandedWorkspaces'
import * as listStyles from './workspaceList.css'
import { WorkspaceSectionContent } from './WorkspaceSectionContent'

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
  SortableProvider: (props: { children: JSX.Element }) => <>{props.children}</>,
}))

vi.mock('./WorkspaceContextMenu', () => ({
  WorkspaceContextMenu: () => null,
}))

vi.mock('./WorkspaceTabTree', () => ({
  RolledUpNotificationDot: () => null,
  WorkspaceTabTree: () => null,
}))

function noop() {}

interface RenderOptions {
  pins?: CheckoutPinsStore
  isWorkspaceLoading?: () => boolean
  onSelect?: (workspaceId: string) => void
  renamingWorkspaceId?: string | null
  workspaceIds?: readonly string[]
  activeWorkspaceId?: () => string | null
  replaceOnAccountChange?: boolean
  getTabsForWorkspace?: (workspaceId: string) => Tab[]
}

function renderContent(options: RenderOptions = {}) {
  const workspaces = (options.workspaceIds ?? ['ws-1']).map((id, index) =>
    create(WorkspaceSchema, {
      id,
      title: index === 0
        ? 'Workspace One'
        : `Workspace ${id}`,
    }))
  const activeWorkspaceId = options.activeWorkspaceId ?? (() => null)
  const getTabsForWorkspace = options.getTabsForWorkspace ?? (() => [])

  const content = () => (
    <WorkspaceSectionContent
      workspaces={workspaces}
      sectionId="section-1"
      sectionName="Workspaces"
      activeWorkspaceId={activeWorkspaceId()}
      onSelect={options.onSelect ?? noop}
      onRename={noop}
      onArchive={noop}
      onUnarchive={noop}
      onDelete={noop}
      isArchived={() => false}
      renamingWorkspaceId={options.renamingWorkspaceId ?? null}
      renameValue="Renamed workspace"
      onRenameInput={noop}
      onRenameCommit={noop}
      onRenameCancel={noop}
      isWorkspaceLoading={options.isWorkspaceLoading ?? (() => false)}
      getTabsForWorkspace={getTabsForWorkspace}
      displayedTabKey={null}
      getTileOrderForWorkspace={() => []}
      onTabClick={noop}
      isLocalWorkerFn={() => false}
      isWorkerStreamOnline={() => true}
      repoGitStore={createRepoGitStore()}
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
    screen.getByRole('button', { name: 'Retry pin change' }).click()
    expect(retryPinEdit).toHaveBeenCalledExactlyOnceWith('retained')
    expect(onSelect).not.toHaveBeenCalled()
  }))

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
    const retry = screen.getByRole('button', { name: 'Retry pin change' })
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
    // While loading, the spinner sits in flow inside trailingMeta and the floating menu is omitted.
    expect(row.querySelector(`.${listStyles.trailingMeta}`)).not.toBeNull()
    expect(row.querySelector(`.${sidebarActions}`)).toBeNull()
    setLoaded(true)
    const emptyHint = screen.getByText('Empty', { exact: true })
    expect(emptyHint).toBeInTheDocument()
    expect(emptyHint.closest(`.${listStyles.trailingMeta}`)).not.toBeNull()
    expect(emptyHint.closest(`.${sidebarActions}`)).toBeNull()
    expect(row.querySelector(`.${sidebarActions}`)).not.toBeNull()
    setPin(true)
    const noTabs = screen.getByText('No tabs', { exact: true })
    expect(noTabs).toBeInTheDocument()
    expect(noTabs.closest(`.${listStyles.trailingMeta}`)).not.toBeNull()
    expect(noTabs.closest(`.${sidebarActions}`)).toBeNull()
    expect(screen.getByTestId(`workspace-chevron-${workspaceId}`)).toHaveAttribute('aria-expanded', 'false')
    const title = screen.getByTestId('workspace-title').closest('button')!
    title.focus()
    title.dispatchEvent(new KeyboardEvent('keydown', { key: ' ', bubbles: true, cancelable: true }))
    expect(screen.getByTestId(`workspace-chevron-${workspaceId}`)).toHaveAttribute('aria-expanded', 'true')
    expect(title).toHaveFocus()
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
    expect(within(row).getByText('1').closest(`.${listStyles.trailingMeta}`)).not.toBeNull()
    tabs.replace('ws-1', [
      parent,
      child,
      agentTab('third', 'ws-1'),
    ])
    expect(within(row).getByText('3')).toHaveClass('badge')
    expect(within(row).getByText('3')).toHaveAttribute('data-variant', 'secondary')
    expect(within(screen.getByTestId('workspace-item-ws-2')).getByText('1')).toBeInTheDocument()
    tabs.replace('ws-1', [])
    expect(row.querySelector(`.${listStyles.trailingMeta}`)).toBeNull()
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
      renamingWorkspaceId: 'ws-1',
      getTabsForWorkspace: id => [
        agentTab('a', id),
      ],
    })

    const row = screen.getByTestId('workspace-item-ws-1')
    const chevron = within(row).getByTestId('workspace-chevron-ws-1')
    const input = within(row).getByRole('textbox')
    const grip = within(row).getByTestId('workspace-drag-handle')

    expect(chevron.compareDocumentPosition(input) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
    expect(input.compareDocumentPosition(grip) & Node.DOCUMENT_POSITION_FOLLOWING).not.toBe(0)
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

    // "Collapse all", then the tab's agent reports its startup: a new tab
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
