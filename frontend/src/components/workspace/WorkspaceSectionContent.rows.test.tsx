import type { JSX } from 'solid-js'
import type { WorkspaceSectionContentProps } from './WorkspaceSectionContent'
import type { WorkerRegistry } from '~/context/WorkerRegistryContext'
import type { WorkspaceTitle } from '~/lib/workspaceTitle'
import type { CheckoutPinsStore, ResolvedPin } from '~/stores/checkoutPins.store'
import type { Tab } from '~/stores/tab.types'
import type { AutomationInit } from '~/test-support/automations'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal, splitProps } from 'solid-js'
import { beforeEach, describe, expect, it, onTestFinished, vi } from 'vitest'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { AutomationNews, AutomationPauseReason, AutomationRunStatus } from '~/generated/proto/leapmux/v1/automation_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { WorkerColor } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { resetBrowserStorageForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { CheckoutPinsContext } from '~/stores/checkoutPins.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { deferred } from '~/test-support/async'
import { automationSpec } from '~/test-support/automationForm'
import { agent, at, automation, blockingRun, checkState, forgetAutomations, known, sendAutomations, timeState, waitingRun } from '~/test-support/automations'
import { stubBranchRefActions, stubWorkspaceStartActions } from '~/test-support/branchMenu'
import { hoverForTooltip, stubRect } from '~/test-support/clipStub'
import { withPreferences } from '~/test-support/preferencesProvider'
import { reasonOf } from '~/test-support/tooltipReason'
import { fakeTitleOf, titledWorkspace } from '~/test-support/workspaceTitles'
import { rowBadges } from '../tree/sharedTree.css'
import { resetExpandedWorkspacesForTests, setWorkspacesExpanded } from './expandedWorkspaces'
import { LEVEL_VAR } from './workspaceIndent'
import { WorkspaceSectionContent } from './WorkspaceSectionContent'
import { createWorkspaceTabOrder } from './workspaceTabOrder'

// The row, its tab tree, and its menus together. `WorkspaceSectionContent.test.tsx` replaces
// the tree and the menu, and tests what the row does alone.

vi.mock('@thisbeyond/solid-dnd', () => ({
  createDroppable: () => Object.assign((_el: HTMLElement) => {}, { isActiveDroppable: false, ref: undefined }),
  createDraggable: () => ({ ref: () => {}, dragActivators: {}, isActiveDraggable: false, transform: { x: 0, y: 0 } }),
  createSortable: () => ({ ref: () => {}, dragActivators: {}, isActiveDraggable: false, transform: { x: 0, y: 0 } }),
  maybeTransformStyle: () => ({}),
  useDragDropContext: () => null,
  SortableProvider: (props: { children: JSX.Element }) => <>{props.children}</>,
}))

const automationRpc = vi.hoisted(() => ({ changeAutomationState: vi.fn(), getAutomation: vi.fn(), listAutomationRuns: vi.fn(), runAutomation: vi.fn() }))
vi.mock('~/api/workerRpc', async importOriginal => ({
  ...await importOriginal<typeof import('~/api/workerRpc')>(),
  workerAgent: { listAvailableProviders: vi.fn(async () => ({ providers: [], statuses: [] })) },
  workerTerminal: { listAvailableShells: vi.fn(async () => ({ shells: [], defaultShell: '' })) },
  workerAutomation: automationRpc,
}))

function noop() {}

type SectionOptions = Partial<Pick<WorkspaceSectionContentProps, 'scroller' | 'onSelect' | 'onSetPinned' | 'checkoutTabActions' | 'branchActions' | 'getTabsForWorkspace' | 'repoGitStore' | 'startActions' | 'isArchived' | 'isWorkerKnownOnline' | 'titleOf' | 'activeWorkspaceId' | 'reviewDebt' | 'reviewDebtActions' | 'onRename' | 'onTabClick' | 'workspaces' | 'automationOf' | 'renameBlockedReason' | 'onArchive' | 'onDelete' | 'sectionName' | 'tabItemOps'>> & {
  workspaceIds?: readonly string[]
  /** The workspaces that the user pinned. */
  pinned?: readonly string[]
  /** The places that the user pinned in the workspace `ws-1`. */
  places?: readonly ResolvedPin[]
  /** The Workers of the account. */
  workerIds?: () => readonly string[]
}

function renderSection(allOptions: SectionOptions) {
  const [{ workspaceIds = ['ws-1'], pinned = [], places = [], getTabsForWorkspace, workerIds = () => ['w1'] }, options] = splitProps(allOptions, ['workspaceIds', 'pinned', 'places', 'getTabsForWorkspace', 'workerIds'])
  const registry = { workers: () => workerIds().map(id => ({ id, online: true })) } as unknown as WorkerRegistry
  const pins = {
    forWorkspace: (id: string) => id === 'ws-1'
      ? places
      : [],
    known: () => true,
    ready: () => true,
    pendingAddition: () => undefined,
    retryablePinEdits: () => [],
  } as unknown as CheckoutPinsStore
  render(withPreferences(() => (
    <WorkerRegistryProvider registry={registry}>
      <CheckoutPinsContext.Provider value={pins}>
        <WorkspaceSectionContent
          workspaces={workspaceIds.map(id => titledWorkspace(id, `Workspace ${id}`, { pinned: pinned.includes(id) }))}
          titleOf={fakeTitleOf}
          sectionId="section-1"
          sectionName="Workspaces"
          activeWorkspaceId={null}
          onSelect={noop}
          onRename={noop}
          onArchive={noop}
          onUnarchive={noop}
          onDelete={noop}
          onSetPinned={noop}
          isArchived={() => false}
          isWorkspaceLoading={() => false}
          getTabsForWorkspace={getTabsForWorkspace ?? (() => [])}
          getTabMru={() => undefined}
          displayedTabKey={null}
          getWorkspaceTabOrder={id => createWorkspaceTabOrder({ workspaceId: id, get tabs() { return getTabsForWorkspace?.(id) ?? [] }, repoGitStore: options.repoGitStore ?? createRepoGitStore(), isWorkerKnownOnline: options.isWorkerKnownOnline })}
          onTabClick={noop}
          isLocalWorkerFn={() => false}
          isWorkerStreamOnline={() => true}
          repoGitStore={createRepoGitStore()}
          {...options}
        />
      </CheckoutPinsContext.Provider>
    </WorkerRegistryProvider>
  )))
}

function folderTab(id: string, workingDir: string, over: Partial<Tab> = {}): Tab {
  return {
    type: TabType.AGENT,
    id,
    title: id,
    workspaceId: 'ws-1',
    tileId: 'tile-1',
    position: id,
    workerId: 'w1',
    workingDir,
    ...over,
  } as Tab
}

beforeEach(async () => {
  resetExpandedWorkspacesForTests()
  await resetBrowserStorageForTests()
  setStorageAccountForTests('rows')
})

describe('a workspace with one place', () => {
  const place = () => screen.queryByTestId('workspace-place')

  beforeEach(() => {
    setWorkspacesExpanded(['ws-1'], true)
  })

  it('shows the only folder in the row of the workspace, and its tabs directly below', () => {
    renderSection({ getTabsForWorkspace: () => [folderTab('a', '/notes'), folderTab('b', '/notes')] })
    expect(place()).toHaveTextContent('· /notes')
    expect(screen.queryByTestId('tab-tree-directory-group')).toBeNull()
    const leaves = screen.getAllByTestId('tab-tree-leaf')
    expect(leaves).toHaveLength(2)
    expect(leaves[0]!.style.getPropertyValue(LEVEL_VAR)).toBe('0')
  })

  it('calls a scratch folder by what it is, and not by its random name', () => {
    renderSection({ getTabsForWorkspace: () => [folderTab('a', '/data/scratch/V1StGXR8', { scratchId: 'V1StGXR8' } as Partial<Tab>)] })
    expect(place()).toHaveTextContent('· Scratch')
    expect(place()).not.toHaveTextContent('V1StGXR8')
  })

  // The tabs below a checkout do not repeat the Worker of its row. A merged checkout has no row of its own.
  it('shows the Worker of its only place in the row, and not again at its tabs, when the account has several', () => {
    workerInfoStore.applyIdentity('w1', { name: 'GPU Box', icon: 'os:linux', color: WorkerColor.TEAL })
    const [ids, setIds] = createSignal(['w1', 'w2'])
    const [tabs, setTabs] = createSignal<Tab[]>([folderTab('a', '/notes'), folderTab('b', '/notes')])
    renderSection({ getTabsForWorkspace: tabs, workerIds: ids })
    const icons = (element: HTMLElement) => within(element).queryAllByTestId('worker-icon').map(icon => [icon.getAttribute('data-worker-icon'), icon.getAttribute('data-worker-color')])
    const row = screen.getByTestId('workspace-item-ws-1')
    expect(icons(row)).toEqual([['os:linux', 'teal']])
    const worker = within(row).getByTestId('worker-icon')
    const title = within(row).getByTestId('workspace-title')
    expect(worker.compareDocumentPosition(title) & Node.DOCUMENT_POSITION_FOLLOWING, 'the icon stands before the title').toBeTruthy()
    expect(within(row).getByTestId('workspace-chevron-ws-1').compareDocumentPosition(worker) & Node.DOCUMENT_POSITION_FOLLOWING, 'and after the arrow').toBeTruthy()
    expect(screen.getAllByTestId('tab-tree-leaf').flatMap(icons)).toEqual([])
    vi.useFakeTimers()
    try {
      expect(hoverForTooltip(screen.getByTestId('workspace-title').closest('button')!)).toHaveTextContent('/notes (GPU Box)')
    }
    finally {
      vi.useRealTimers()
    }

    setTabs([folderTab('a', '/notes'), folderTab('b', '/notes', { workerId: 'w2' })])
    expect(icons(row), 'each place has a row with its own Worker').toEqual([])
    expect(screen.getAllByTestId('tab-tree-directory-group').map(group => icons(group).length)).toEqual([1, 1])

    setTabs([folderTab('a', '/notes')])
    setIds(['w1'])
    expect(icons(row), 'one Worker needs no icon').toEqual([])
  })

  it('shows both levels with two places, and one again when the second place ends', () => {
    const [tabs, setTabs] = createSignal<Tab[]>([folderTab('a', '/notes'), folderTab('b', '/other')])
    renderSection({ getTabsForWorkspace: tabs })
    expect(place()).toBeNull()
    expect(screen.getAllByTestId('tab-tree-directory-group')).toHaveLength(2)
    setTabs([folderTab('a', '/notes')])
    expect(place()).toHaveTextContent('· /notes')
    expect(screen.queryByTestId('tab-tree-directory-group')).toBeNull()
    expect(screen.getAllByTestId('tab-tree-leaf')).toHaveLength(1)
  })

  it('shows the tabs of a merged place that was collapsed as a group', () => {
    const [tabs, setTabs] = createSignal<Tab[]>([folderTab('a', '/notes'), folderTab('b', '/other')])
    renderSection({ getTabsForWorkspace: tabs })
    fireEvent.click(screen.getAllByRole('button', { name: 'Toggle Group' })[0]!)
    setTabs([folderTab('a', '/notes')])
    expect(screen.getAllByTestId('tab-tree-leaf')).toHaveLength(1)
  })

  it('shows a pinned checkout without a tab, with the changes in it', () => {
    const repoGitStore = createRepoGitStore()
    renderSection({
      repoGitStore,
      places: [{ workerId: 'w1', pinId: 'pin', path: '/repo', gitToplevel: '/repo', repoLabel: 'repo', branchName: 'main', state: 'ready' }],
    })
    expect(place()).toHaveTextContent('· main')
    expect(screen.queryByTestId('git-diff-stats')).toBeNull()
    repoGitStore.upsert(repoKey('w1', '/repo'), { branch: 'main', diffAdded: 3, diffDeleted: 1, gitStatusSeen: true })
    expect(screen.getByTestId('git-diff-stats')).toHaveTextContent('+3 -1')
    // The counts of a failed read can be old.
    repoGitStore.upsert(repoKey('w1', '/repo'), { errorHint: 'The read failed.' })
    expect(screen.queryByTestId('git-diff-stats')).toBeNull()
  })

  it.each<[string, string, string | undefined]>([
    ['the same branch', 'feat/pkce', undefined],
    ['another text', 'Auth PKCE', '· feat/pkce'],
    ['a text that only holds the branch', 'feat/pkce again', '· feat/pkce'],
  ])('shows the branch only when the title does not say it: %s', (_label, title, shown) => {
    const repoGitStore = createRepoGitStore()
    repoGitStore.upsert(repoKey('w1', '/repo'), { workerId: 'w1', toplevel: '/repo', branch: 'feat/pkce', isWorktree: false, diffAdded: 3, gitStatusSeen: true })
    renderSection({ repoGitStore, branchActions: stubBranchRefActions(), titleOf: () => ({ kind: 'known', title, changeId: 'x' }), getTabsForWorkspace: () => [folderTab('a', '/repo', { gitToplevel: '/repo' })] })
    if (shown)
      expect(place()).toHaveTextContent(shown)
    else
      expect(place()).toBeNull()
    // The row is still the row of the checkout: its counts, its menu, and what tests look for.
    const row = screen.getByTestId('workspace-item-ws-1')
    expect(row).toHaveAttribute('data-place-kind', 'checkout')
    expect(within(row).getByTestId('git-diff-stats')).toHaveTextContent('+3')
    fireEvent.click(within(row).getByTestId('workspace-row-menu-trigger'))
    expect(screen.getByTestId('workspace-checkout-menu')).toBeInTheDocument()
    vi.useFakeTimers()
    try {
      const tooltip = hoverForTooltip(screen.getByTestId('workspace-title').closest('button')!)!
      expect(tooltip).toHaveTextContent(title)
      expect(tooltip).toHaveTextContent('/repo')
      expect(within(tooltip).queryAllByTestId('working-tree-name').map(name => name.textContent)).toEqual(shown
        ? ['feat/pkce']
        : [])
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('shows the branch that a checkout changes to, beside a title that says the old one', () => {
    const repoGitStore = createRepoGitStore()
    repoGitStore.upsert(repoKey('w1', '/repo'), { workerId: 'w1', toplevel: '/repo', branch: 'feat/pkce' })
    renderSection({ repoGitStore, titleOf: () => ({ kind: 'known', title: 'feat/pkce', changeId: 'x' }), getTabsForWorkspace: () => [folderTab('a', '/repo', { gitToplevel: '/repo' })] })
    expect(place()).toBeNull()
    vi.useFakeTimers()
    try {
      const tooltip = hoverForTooltip(screen.getByTestId('workspace-title').closest('button')!)!
      const branches = () => within(tooltip).queryAllByTestId('working-tree-name').map(name => name.textContent)
      expect(branches()).toEqual([])
      repoGitStore.upsert(repoKey('w1', '/repo'), { branch: 'fix/refresh' })
      expect(place()).toHaveTextContent('· fix/refresh')
      expect(branches()).toEqual(['fix/refresh'])
      repoGitStore.upsert(repoKey('w1', '/repo'), { branch: 'feat/pkce' })
      expect(place()).toBeNull()
      expect(branches()).toEqual([])
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('shows a folder and a scratch folder only when the title does not say it', () => {
    const [tabs, setTabs] = createSignal<Tab[]>([folderTab('a', '/notes')])
    const [title, setTitle] = createSignal('/notes')
    renderSection({ titleOf: () => ({ kind: 'known', title: title(), changeId: 'x' }), getTabsForWorkspace: tabs })
    expect(place()).toBeNull()
    setTitle('Notes')
    expect(place()).toHaveTextContent('· /notes')
    setTabs([folderTab('a', '/data/scratch/x', { scratchId: 'x' } as Partial<Tab>)])
    expect(place()).toHaveTextContent('· Scratch')
    setTitle('Scratch')
    expect(place()).toBeNull()
  })

  it.each([
    ['a folder', folderTab('a', '/notes'), '/notes'],
    ['a checkout', folderTab('a', '/repo/sub', { gitToplevel: '/repo' }), '/repo'],
    ['a scratch folder', folderTab('a', '/data/scratch/x', { scratchId: 'x' } as Partial<Tab>), '/data/scratch/x'],
  ])('starts a tab in %s from the row of the workspace', (_label, tab, workingDir) => {
    const startActions = stubWorkspaceStartActions()
    const onSelect = vi.fn()
    renderSection({ getTabsForWorkspace: () => [tab], startActions, onSelect })
    fireEvent.click(within(screen.getByTestId('workspace-item-ws-1')).getByRole('button', { name: 'New Tab Here' }))
    expect(startActions.onNewAgentAt).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ workspaceId: 'ws-1', workerId: 'w1', workingDir }))
    // The click is not a click on the row.
    expect(onSelect).not.toHaveBeenCalled()
  })

  it.each([
    ['its Worker is offline', { isWorkerKnownOnline: () => false }],
    ['the workspace is archived', { isArchived: () => true }],
    ['the workspace has two places', { getTabsForWorkspace: () => [folderTab('a', '/notes'), folderTab('b', '/other')] }],
  ] satisfies Array<[string, SectionOptions]>)('offers no new tab in the row of the workspace while %s', (_label, options) => {
    renderSection({ getTabsForWorkspace: () => [folderTab('a', '/notes')], startActions: stubWorkspaceStartActions(), ...options })
    expect(within(screen.getByTestId('workspace-item-ws-1')).queryByRole('button', { name: 'New Tab Here' })).toBeNull()
  })

  it('shows Offline instead of No tabs when the only pinned place of a workspace goes offline', () => {
    const [online, setOnline] = createSignal(true)
    const [tabs, setTabs] = createSignal<Tab[]>([])
    renderSection({
      places: [{ workerId: 'w1', pinId: 'pin', path: '/repo', gitToplevel: '/repo', repoLabel: 'repo', branchName: 'main', state: 'ready' }],
      getTabsForWorkspace: tabs,
      isWorkerKnownOnline: online,
    })
    const row = screen.getByTestId('workspace-item-ws-1')
    expect(within(row).getByText('No tabs', { exact: true })).toBeVisible()
    expect(within(row).queryByText('Offline', { exact: true })).toBeNull()

    setOnline(false)
    expect(within(row).getByText('Offline', { exact: true })).toHaveAttribute('data-variant', 'secondary')
    expect(within(row).queryByText('No tabs', { exact: true })).toBeNull()

    setTabs([folderTab('a', '/repo', { gitToplevel: '/repo' })])
    expect(within(row).getByText('Offline', { exact: true })).toBeVisible()
    expect(within(row).getByText('1', { exact: true })).toBeVisible()

    setOnline(true)
    expect(within(row).queryByText('Offline', { exact: true })).toBeNull()
    expect(within(row).getByText('1', { exact: true })).toBeVisible()
  })

  it('moves the focus from a top tab to the workspace with ArrowLeft', () => {
    renderSection({ getTabsForWorkspace: () => [folderTab('a', '/notes')] })
    const leaf = screen.getByTestId('tab-tree-leaf')
    leaf.focus()
    fireEvent.keyDown(leaf, { key: 'ArrowLeft' })
    expect(screen.getByTestId('workspace-title').closest('button')).toHaveFocus()
  })

  it('offers the actions on all tabs of a checkout only beside another place', async () => {
    const repo = (id: string, gitToplevel: string) => folderTab(id, gitToplevel, { gitToplevel })
    const checkoutTabActions = { onMoveToNewWorkspace: vi.fn(), onArchiveTabs: vi.fn() }
    const [tabs, setTabs] = createSignal<Tab[]>([repo('a', '/repo'), folderTab('b', '/notes')])
    const branchActions = stubBranchRefActions()
    renderSection({ getTabsForWorkspace: tabs, checkoutTabActions, branchActions })
    fireEvent.click(screen.getByTestId('tab-tree-branch-group').querySelector('[data-dropdown-trigger]')!)
    fireEvent.click(screen.getByTestId('branch-move-to-new-workspace'))
    expect(checkoutTabActions.onMoveToNewWorkspace).toHaveBeenCalledExactlyOnceWith('ws-1', expect.objectContaining({ gitToplevel: '/repo' }))

    setTabs([repo('a', '/repo')])
    fireEvent.click(screen.getByTestId('workspace-row-menu-trigger'))
    expect(screen.getByTestId('workspace-checkout-menu')).toBeInTheDocument()
    expect(screen.queryByTestId('branch-move-to-new-workspace')).toBeNull()
  })
})

describe('the groups of a section', () => {
  const rows = () => screen.queryAllByTestId(/^workspace-item-/).map(el => el.dataset.testid)

  it('shows the pinned workspaces in a group of their own', () => {
    const onSetPinned = vi.fn()
    renderSection({ workspaceIds: ['ws-1', 'ws-2', 'ws-3'], pinned: ['ws-2'], onSetPinned })
    const header = screen.getByTestId('workspace-group-pinned')
    expect(header).toHaveTextContent('Pinned')
    expect(rows()).toEqual(['workspace-item-ws-2', 'workspace-item-ws-1', 'workspace-item-ws-3'])
    expect(screen.getByRole('separator').previousElementSibling).toBe(screen.getByTestId('workspace-pinned'))
    expect(header.nextElementSibling).toBe(screen.getByTestId('workspace-item-ws-2'))
    const pinned = screen.getByRole('group', { name: 'Pinned' })
    expect(within(pinned).getAllByTestId(/^workspace-item-/).map(el => el.dataset.testid), 'a screen reader learns it from the group').toEqual(['workspace-item-ws-2'])
    expect(screen.getByTestId('workspace-item-ws-2').querySelector('.lucide-pin'), 'the heading says it').toBeNull()

    fireEvent.click(within(screen.getByTestId('workspace-item-ws-2')).getByTestId('workspace-row-menu-trigger'))
    fireEvent.click(within(screen.getByTestId('workspace-item-ws-2')).getByTestId('workspace-set-pinned'))
    expect(onSetPinned).toHaveBeenCalledExactlyOnceWith('ws-2', false)
  })

  it('shows the workspace list without a group header or divider when there are no pins', () => {
    renderSection({ workspaceIds: [] })
    expect(screen.queryByText('In Progress')).toBeNull()
    expect(screen.queryByTestId('workspace-group-pinned')).toBeNull()
    expect(screen.queryByRole('separator')).toBeNull()
    expect(screen.getByText('No workspaces')).toBeInTheDocument()
  })

  it.each([
    ['the active workspace', 'ws-2', 'ws-2'],
    ['the first workspace, when the active one is elsewhere', 'ws-9', 'ws-1'],
  ])('gives the focus of a notice that ends to the row of %s', async (_label, activeWorkspaceId, focused) => {
    const debt = (ids: string[]) => ({ lines: ids.length, workspaces: ids.map(id => ({ workspace: titledWorkspace(id, id), lines: 1, checkout: repoKey('w1', id) })) })
    const [ids, setIds] = createSignal(['ws-1', 'ws-2', 'ws-3'])
    renderSection({
      workspaceIds: ['ws-1', 'ws-2', 'ws-3'],
      activeWorkspaceId,
      reviewDebtActions: { open: noop, canOpen: () => true },
      get reviewDebt() {
        return debt(ids())
      },
    })
    screen.getByTestId('workspace-review-debt').focus()
    setIds(['ws-1', 'ws-2'])
    await Promise.resolve()
    expect(screen.queryByTestId('workspace-review-debt')).toBeNull()
    expect(within(screen.getByTestId(`workspace-item-${focused}`)).getByTestId('workspace-title').closest('button')).toHaveFocus()
  })

  it('omits the trailing divider when all workspaces are pinned', () => {
    renderSection({ workspaceIds: ['ws-1'], pinned: ['ws-1'] })
    expect(screen.getByRole('group', { name: 'Pinned' })).toContainElement(screen.getByTestId('workspace-item-ws-1'))
    expect(screen.queryByRole('separator')).toBeNull()
  })

  it('has no groups in the archive', () => {
    renderSection({ workspaceIds: ['ws-1', 'ws-2'], pinned: ['ws-2'], isArchived: () => true })
    expect(screen.queryByTestId('workspace-group-pinned')).toBeNull()
    expect(screen.queryByRole('separator')).toBeNull()
    expect(rows()).toEqual(['workspace-item-ws-1', 'workspace-item-ws-2'])
    expect(screen.queryByTestId('workspace-pinned')).toBeNull()
  })
})

describe('the title of a workspace', () => {
  it('has a bar in its place only while a machine connects', () => {
    const [title, setTitle] = createSignal<WorkspaceTitle>({ kind: 'loading' })
    renderSection({ titleOf: title })
    const place = screen.getByTestId('workspace-title')
    expect(within(place).getByRole('img', { name: 'Loading title' })).toBeInTheDocument()
    expect(place).toHaveTextContent(/^$/)
    setTitle({ kind: 'known', title: 'Auth PKCE', changeId: 'x' })
    expect(place).toHaveTextContent('Auth PKCE')
    expect(screen.queryByTestId('title-placeholder')).toBeNull()
    setTitle({ kind: 'known', title: '', changeId: '' })
    expect(place).toHaveTextContent('Untitled workspace')
    expect(screen.queryByTestId('title-placeholder')).toBeNull()
  })

  it('shows the tabs in the place of a title that nobody can give', () => {
    vi.useFakeTimers()
    onTestFinished(() => {
      vi.useRealTimers()
    })
    const [tabs, setTabs] = createSignal([folderTab('a', '/notes'), folderTab('b', '/other')])
    const workspaces = [titledWorkspace('ws-1', undefined, { createdAt: timestampFromDate(new Date('2026-12-20T12:00:00Z')) })]
    renderSection({ workspaces, titleOf: () => ({ kind: 'unavailable' }), getTabsForWorkspace: tabs })
    expect(screen.getByTestId('workspace-title')).toHaveTextContent(/^2 agents$/)
    const button = screen.getByTestId('workspace-title').closest('button')!
    expect(button).toHaveAccessibleName(/^Title unavailable: 2 agents/)
    expect(hoverForTooltip(button)).toHaveTextContent(/Your machines keep this title\. Start one of them\..*Created .*12\/20\/2026/)
    setTabs([])
    expect(screen.getByTestId('workspace-title')).toHaveTextContent('No tabs')
  })
})

describe('the keys and the rename of a workspace', () => {
  const label = () => screen.getByTestId('workspace-title').closest('button')!
  const chevron = () => screen.getByTestId('workspace-chevron-ws-1')
  const tabs = () => [folderTab('a', '/notes'), folderTab('b', '/other')]

  it('replaces the decorative dot with a disclosure only while the workspace has children', () => {
    const [children, setChildren] = createSignal<ReturnType<typeof tabs>>([])
    renderSection({ getTabsForWorkspace: children })
    const dot = () => screen.getByTestId('workspace-item-ws-1').querySelector('.lucide-dot')
    expect(dot()).toBeInTheDocument()
    expect(dot()!.closest('[aria-hidden="true"]')).not.toBeNull()
    expect(dot()!.closest('button')).toBeNull()
    expect(screen.queryByTestId('workspace-chevron-ws-1')).toBeNull()
    setChildren(tabs())
    expect(dot()).toBeNull()
    expect(chevron()).toBeInTheDocument()
    setChildren([])
    expect(dot()).toBeInTheDocument()
  })

  it.each(['click', 'ArrowRight', ' '])('reveals the children that fit after expansion by %s', (input) => {
    const scroller = document.createElement('div')
    renderSection({ getTabsForWorkspace: tabs, scroller: () => scroller })
    const row = screen.getByTestId('workspace-item-ws-1')
    const children = screen.getByTestId('workspace-children-ws-1')
    Object.defineProperty(scroller, 'clientHeight', { value: 100 })
    stubRect(scroller, { top: 10, bottom: 110, height: 100 })
    stubRect(row, { top: 80, bottom: 108 })
    stubRect(children.firstElementChild!, { top: 108, bottom: 164 })
    if (input === 'click')
      fireEvent.click(chevron())
    else
      fireEvent.keyDown(label(), { key: input })
    expect(scroller.scrollTop).toBe(54)
  })

  it('opens the row with ArrowRight, goes to its tabs with the next one, and closes it with ArrowLeft', () => {
    renderSection({ getTabsForWorkspace: tabs })
    label().focus()
    fireEvent.keyDown(label(), { key: 'ArrowLeft' })
    expect(chevron()).toHaveAttribute('aria-expanded', 'false')
    fireEvent.keyDown(label(), { key: 'ArrowRight' })
    expect(chevron()).toHaveAttribute('aria-expanded', 'true')
    expect(label()).toHaveFocus()
    fireEvent.keyDown(label(), { key: 'ArrowRight' })
    expect(screen.getByTestId('workspace-tab-tree')).toContainElement(document.activeElement as HTMLElement)
    label().focus()
    fireEvent.keyDown(label(), { key: 'ArrowLeft' })
    expect(chevron()).toHaveAttribute('aria-expanded', 'false')
  })

  it('leaves the keys alone that it does not use', () => {
    renderSection({ getTabsForWorkspace: tabs })
    // fireEvent answers false when a handler prevented the default action.
    expect(fireEvent.keyDown(label(), { key: 'ArrowDown' })).toBe(true)
    expect(fireEvent.keyDown(label(), { key: 'ArrowRight', altKey: true })).toBe(true)
    expect(fireEvent.keyDown(label(), { key: 'F10' })).toBe(true)
    expect(chevron()).toHaveAttribute('aria-expanded', 'false')
  })

  it('gives the focus to the chevron when the row closes around the focused tab', () => {
    setWorkspacesExpanded(['ws-1'], true)
    renderSection({ getTabsForWorkspace: tabs })
    screen.getAllByTestId('tab-tree-leaf')[0]!.focus()
    setWorkspacesExpanded(['ws-1'], false)
    expect(chevron()).toHaveFocus()
  })

  it.each([
    ['New Tab Here', () => screen.getAllByRole('button', { name: 'New Tab Here' })[0]!],
    ['the arrow', () => chevron()],
    ['the menu', () => screen.getByTestId('workspace-row-menu-trigger')],
  ])('a double click on %s does not rename', (_, button) => {
    const onRename = vi.fn()
    renderSection({ getTabsForWorkspace: tabs, onRename, startActions: stubWorkspaceStartActions() })
    fireEvent.dblClick(button())
    expect(onRename).not.toHaveBeenCalled()
  })

  it('starts the rename with F2 and with a double click, and opens the menu with Shift+F10', () => {
    renderSection({ getTabsForWorkspace: tabs })
    fireEvent.keyDown(label(), { key: 'F2' })
    expect(screen.getByDisplayValue('Workspace ws-1')).toBeInTheDocument()
    fireEvent.keyDown(screen.getByDisplayValue('Workspace ws-1'), { key: 'Escape' })
    expect(screen.queryByRole('textbox')).toBeNull()
    fireEvent.dblClick(screen.getByTestId('workspace-item-ws-1'))
    expect(screen.getByDisplayValue('Workspace ws-1')).toBeInTheDocument()
    fireEvent.keyDown(screen.getByDisplayValue('Workspace ws-1'), { key: 'Escape' })
    const opened = vi.fn()
    screen.getByTestId('workspace-row-menu-trigger').addEventListener('click', opened)
    fireEvent.keyDown(label(), { key: 'F10', shiftKey: true })
    expect(opened).toHaveBeenCalledOnce()
  })

  it('stores the new title with Enter or an outside pointer gesture, and drops it with Escape', () => {
    const [onSelect, onRename] = [vi.fn(), vi.fn()]
    renderSection({ onSelect, onRename })
    fireEvent.dblClick(screen.getByTestId('workspace-item-ws-1'))
    const input = screen.getByDisplayValue('Workspace ws-1')
    fireEvent.click(input)
    expect(onSelect).not.toHaveBeenCalled()
    fireEvent.input(input, { target: { value: 'Beta' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onRename).toHaveBeenCalledExactlyOnceWith('ws-1', 'Beta', { title: 'Workspace ws-1', changeId: 'change-of-Workspace ws-1' })

    fireEvent.dblClick(screen.getByTestId('workspace-item-ws-1'))
    const secondInput = screen.getByDisplayValue('Workspace ws-1')
    fireEvent.input(secondInput, { target: { value: 'Gamma' } })
    fireEvent.keyDown(secondInput, { key: 'Escape' })
    expect(onRename).toHaveBeenCalledTimes(1)

    fireEvent.dblClick(screen.getByTestId('workspace-item-ws-1'))
    const thirdInput = screen.getByDisplayValue('Workspace ws-1')
    fireEvent.input(thirdInput, { target: { value: 'Delta' } })
    document.body.dispatchEvent(new Event('pointerdown', { bubbles: true }))
    expect(onRename).toHaveBeenCalledTimes(2)
    expect(onRename).toHaveBeenLastCalledWith('ws-1', 'Delta', { title: 'Workspace ws-1', changeId: 'change-of-Workspace ws-1' })
  })

  it('starts inline rename when sidebarFocusRequest sets rename for a workspace row', () => {
    const onRename = vi.fn()
    renderSection({
      onRename,
      tabItemOps: {
        sidebarFocusRequest: { workspaceId: 'ws-1', tabKey: null, focus: true, rename: true },
      },
    })
    const input = screen.getByDisplayValue('Workspace ws-1')
    fireEvent.input(input, { target: { value: 'Renamed From Dialog' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onRename).toHaveBeenCalledExactlyOnceWith('ws-1', 'Renamed From Dialog', { title: 'Workspace ws-1', changeId: 'change-of-Workspace ws-1' })
  })

  it.each([
    ['another workspace', null, ['ws-1']],
    ['the active workspace', 'ws-1', []],
  ])('selects the workspace of a clicked tab when it is in %s', (_label, activeWorkspaceId, selected) => {
    const [onSelect, onTabClick] = [vi.fn(), vi.fn()]
    setWorkspacesExpanded(['ws-1'], true)
    renderSection({ getTabsForWorkspace: tabs, activeWorkspaceId, onSelect, onTabClick })
    fireEvent.click(screen.getAllByTestId('tab-tree-leaf')[0]!)
    expect(onTabClick).toHaveBeenCalledExactlyOnceWith(TabType.AGENT, 'a')
    expect(onSelect.mock.calls.map(([id]) => id)).toEqual(selected)
  })
})

describe('the row of an Automation', () => {
  const NOW = new Date(2026, 11, 24, 10, 12)
  const monday = timeState({ nextDueAt: at(new Date(2026, 11, 28, 9, 0).toISOString()) })
  const row = (id = 'ws-1') => screen.getByTestId(`workspace-item-${id}`)
  const state = () => within(row()).queryByTestId('workspace-automation-state')
  const tabs = () => [folderTab('a', '/wt/a')]
  const open = (options: SectionOptions = {}) => renderSection({ automationOf: ({ id }) => ({ automationId: `automation-${id}`, workerId: 'w1' }), ...options })
  const send = (init: AutomationInit = {}) => sendAutomations(known({ automationId: 'automation-ws-1', workspaceId: 'ws-1', ...init }, 'w1'))

  beforeEach(() => {
    vi.useFakeTimers({ now: NOW })
    workerInfoStore.applyIdentity('w1', { name: 'mac-mini' })
    return () => {
      vi.useRealTimers()
      forgetAutomations()
      vi.clearAllMocks()
    }
  })

  it('has a lightning before the icon of its machine, which shows with two machines only, and also without a tab', () => {
    send()
    open()
    const icons = () => [...row().querySelectorAll('svg[data-testid]')].map(icon => icon.getAttribute('data-testid'))
    expect(within(row()).getByRole('img', { name: 'Automation' })).toBeInTheDocument()
    expect(icons()).toEqual(['workspace-automation'])
    document.body.replaceChildren()
    open({ workerIds: () => ['w1', 'w2'] })
    expect(icons()).toEqual(['workspace-automation', 'worker-icon'])
  })

  it('does not repeat the icon of the machine at its tabs', () => {
    setWorkspacesExpanded(['ws-1'], true)
    send()
    open({ workerIds: () => ['w1', 'w2'], getTabsForWorkspace: () => [folderTab('a', '/wt/a'), folderTab('b', '/wt/b')] })
    expect(within(row()).getAllByTestId('worker-icon')).toHaveLength(1)
    expect(within(screen.getByTestId('workspace-children-ws-1')).queryByTestId('worker-icon')).toBeNull()
  })

  it('leaves a workspace of the user as it is', () => {
    open({ automationOf: () => undefined, getTabsForWorkspace: tabs })
    expect(within(row()).queryByTestId('workspace-automation')).toBeNull()
    expect(state()).toBeNull()
    expect(within(row()).getByTestId('workspace-place')).toBeInTheDocument()
  })

  it('shows its first state, at once also "Blocked", and no number of tabs beside it', () => {
    send({ runAlerts: [blockingRun(NOW.toISOString()), waitingRun({ runId: 'run-2' })], pauseReason: AutomationPauseReason.USER, events: [monday] })
    open({ getTabsForWorkspace: tabs })
    expect(state()).toHaveTextContent('Waits for you')
    expect(row().querySelector('[data-tab-count]')).toBeNull()
    send({ runAlerts: [blockingRun(NOW.toISOString())], pauseReason: AutomationPauseReason.USER })
    expect(state()).toHaveTextContent('Blocked')
    expect(state()).toHaveClass('badge', 'compact')
    expect(state()).toHaveAttribute('data-variant', 'warning')
    send({ pauseReason: AutomationPauseReason.USER, events: [monday] })
    expect(state()).toHaveTextContent('Paused')
    send({ events: [monday] })
    expect(state()).toHaveTextContent('Mon, 09:00')
    expect(row().querySelector('[data-tab-count]')).toBeNull()
    send({ events: [timeState(), checkState()] })
    expect(state()).toHaveTextContent('2 events')
    expect(row().querySelector('[data-tab-count]')).toHaveTextContent('1')
  })

  it('keeps notices and the next start beside the title, and leaves the event count inside it', () => {
    send({ runAlerts: [waitingRun()] })
    open()
    const label = () => within(row()).getByTestId('workspace-title').closest('button')!
    expect(label()).not.toContainElement(state())
    expect(state()).not.toHaveClass('badge')
    send({ events: [monday] })
    expect(state()).toHaveClass('badge', 'compact')
    expect(state()).toHaveAttribute('data-variant', 'secondary')
    expect(state()!.closest(`.${rowBadges}`)).not.toBeNull()
    expect(label()).toHaveAccessibleDescription('Mon, 09:00')
    send({ events: [timeState(), checkState()] })
    expect(label()).toContainElement(state())
    expect(state()).not.toHaveClass('badge')
    expect(label()).not.toHaveAttribute('aria-describedby')
  })

  it('stays and says "Offline" without any list of its machine', () => {
    open({ isWorkerKnownOnline: () => false, getTabsForWorkspace: tabs })
    expect(state()).toHaveTextContent('Offline')
    expect(within(row()).getByRole('img', { name: 'Automation' })).toBeInTheDocument()
  })

  it('says nothing before its machine sent the list, and nothing about an empty workspace', () => {
    open()
    expect(state()).toBeNull()
    expect(row()).not.toHaveTextContent(/Empty|No tabs/)
    expect(screen.queryByTestId('workspace-chevron-ws-1')).toBeNull()
  })

  it('says its next start and the number of its events in the tooltip', () => {
    send({ events: [monday, checkState()], pauseReason: AutomationPauseReason.UNSPECIFIED })
    open()
    const lines = () => [...hoverForTooltip(within(row()).getByTestId('workspace-title').closest('button')!)!.querySelectorAll('div')].map(line => line.textContent)
    expect(lines()).toEqual(expect.arrayContaining(['Next time: Monday, December 28, at 09:00', '2 events']))
  })

  it('says in the tooltip which agent paused it, and only "Paused" in the row', () => {
    const tooltip = () => hoverForTooltip(within(row()).getByTestId('workspace-title').closest('button')!)
    send({ pauseReason: AutomationPauseReason.AGENT, news: AutomationNews.CHANGED, newsBy: agent('PKCE verifier') })
    open()
    expect(state()!.textContent).toBe('Paused')
    expect(tooltip()).toHaveTextContent('Paused by PKCE verifier')
    send({ pauseReason: AutomationPauseReason.AGENT })
    expect(tooltip()).toHaveTextContent('Paused by an agent')
  })

  it('moves the next look of a check on while nothing else happens', () => {
    send({ events: [checkState({ nextDueAt: at(new Date(2026, 11, 24, 10, 17).toISOString()) })] })
    open()
    expect(state()).toHaveTextContent('10:17')
    expect(state()).toHaveClass('badge', 'compact')
    vi.advanceTimersByTime(6 * 60_000)
    expect(state()).toHaveTextContent('10:22')
  })

  it('shows no branch beside the name, and no way to start a tab', () => {
    setWorkspacesExpanded(['ws-1'], true)
    send()
    open({ getTabsForWorkspace: () => [folderTab('a', '/wt/a'), folderTab('b', '/wt/b')], startActions: stubWorkspaceStartActions(), branchActions: stubBranchRefActions() })
    expect(within(row()).queryByTestId('workspace-place')).toBeNull()
    expect(screen.queryAllByRole('button', { name: 'New Tab Here' })).toEqual([])
  })

  it('shows a circle while this browser deletes it', async () => {
    const { deleteOnMachines } = await import('~/components/automation/automationActions')
    send({ events: [monday] })
    const answer = deferred<object>()
    automationRpc.changeAutomationState.mockReturnValue(answer.promise)
    open()
    expect(within(row()).getByTestId('workspace-row-menu-trigger')).toBeInTheDocument()
    const done = deleteOnMachines({ automationId: 'automation-ws-1', name: 'x', workerId: 'w1', workspaceId: 'ws-1' })
    expect(within(row()).getByTestId('workspace-deleting')).toHaveAccessibleName('LeapMux deletes this Automation. It waits for its programs.')
    expect(within(row()).queryByTestId('workspace-row-menu-trigger')).toBeNull()
    expect(state(), 'the circle stands in its place').toBeNull()
    answer.resolve({ keptFolders: [] })
    await done
    expect(within(row()).queryByTestId('workspace-deleting')).toBeNull()
    expect(within(row()).getByTestId('workspace-row-menu-trigger')).toBeInTheDocument()
  })

  describe('its menu', () => {
    const items = () => [...screen.getByTestId('workspace-context-menu').querySelectorAll('[role="menuitem"]')].map(each => each.textContent)
    const item = (name: string) => within(screen.getByTestId('workspace-context-menu')).getByText(name, { exact: true })
    const openMenu = async (options: SectionOptions = {}) => {
      open(options)
      fireEvent.click(screen.getByTestId('workspace-row-menu-trigger'))
      await vi.advanceTimersByTimeAsync(0)
    }
    const working = (eventId: string) => {
      automationRpc.listAutomationRuns.mockResolvedValue({ runs: [{ status: AutomationRunStatus.WORKING, eventId }] })
      automationRpc.getAutomation.mockResolvedValue({ automation: automation(), spec: automationSpec({ launch: { workingDir: '/src/api' } }) })
    }

    it('has the actions of an Automation, and none that starts a tab', async () => {
      send()
      await openMenu({ getTabsForWorkspace: tabs, startActions: stubWorkspaceStartActions() })
      expect(items()).toEqual(['Show Runs…', 'Run Now', 'Run Now with Text…', 'Pause', 'Edit…', 'Export…', 'Rename', 'Pin Workspace', 'Archive', 'Delete Automation…'])
      expect(automationRpc.listAutomationRuns, 'no run works, so nothing can stand in the way').not.toHaveBeenCalled()
    })

    it('starts a run, opens the dialog for a text and the form, and resumes a paused one', async () => {
      const { automationDialogTarget, automationFormTarget, closeAutomationDialog, closeAutomationForm } = await import('~/components/automation/automationShell')
      const ref = { automationId: 'automation-ws-1', name: 'Workspace ws-1', workerId: 'w1', workspaceId: 'ws-1' }
      automationRpc.runAutomation.mockResolvedValue({})
      automationRpc.changeAutomationState.mockResolvedValue({ keptFolders: [] })
      send({ pauseReason: AutomationPauseReason.USER })
      await openMenu()
      expect(items()).toContain('Resume')
      fireEvent.click(item('Run Now'))
      expect(automationRpc.runAutomation).toHaveBeenCalledExactlyOnceWith('w1', { automationId: 'automation-ws-1', requestId: expect.any(String), text: '' })
      fireEvent.click(item('Resume'))
      await vi.advanceTimersByTimeAsync(0)
      expect(automationRpc.changeAutomationState).toHaveBeenCalledOnce()
      fireEvent.click(item('Run Now with Text…'))
      expect(automationDialogTarget()).toEqual({ kind: 'text', automation: ref })
      fireEvent.click(item('Edit…'))
      expect(automationFormTarget()).toEqual({ kind: 'edit', ...ref })
      closeAutomationDialog()
      closeAutomationForm()
    })

    it('says why no run can start: a run by hand works, or another one works in the folder', async () => {
      working('')
      send({ workingRuns: 1 })
      await openMenu()
      expect(reasonOf(item('Run Now'))).toBe('A run that you started still works.')
      expect(item('Run Now with Text…')).toBeEnabled()
      document.body.replaceChildren()
      working('e-1')
      await openMenu()
      expect(['Run Now', 'Run Now with Text…'].map(name => reasonOf(item(name)))).toEqual(['Another run works in this folder.', 'Another run works in this folder.'])
      // The run ends while the menu is open.
      send({ workingRuns: 0 })
      expect(item('Run Now')).toBeEnabled()
    })

    it('says that the machine is offline at everything that needs it', async () => {
      const [onArchive, onDelete] = [vi.fn(), vi.fn()]
      send({ workingRuns: 1 })
      await openMenu({ isWorkerKnownOnline: () => false, renameBlockedReason: () => 'mac-mini is offline.', onArchive, onDelete })
      expect(['Run Now', 'Run Now with Text…', 'Pause', 'Edit…', 'Export…', 'Rename'].map(name => reasonOf(item(name)))).toEqual(Array.from({ length: 6 }).fill('mac-mini is offline.'))
      fireEvent.click(item('Archive'))
      fireEvent.click(item('Delete Automation…'))
      expect([onArchive, onDelete].map(call => call.mock.calls)).toEqual([[['ws-1']], [['ws-1']]])
      expect(automationRpc.listAutomationRuns).not.toHaveBeenCalled()
    })

    it('starts nothing from the archive', async () => {
      send()
      await openMenu({ isArchived: () => true })
      expect(items()).toEqual(['Show Runs…', 'Export…', 'Unarchive', 'Delete Automation…'])
    })
  })
})
