import type { JSX } from 'solid-js'
import type { WorkspaceSectionContentProps } from './WorkspaceSectionContent'
import type { WorkspaceTitle } from '~/lib/workspaceTitle'
import type { CheckoutPinsStore, ResolvedPin } from '~/stores/checkoutPins.store'
import type { Tab } from '~/stores/tab.types'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal, splitProps } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { resetBrowserStorageForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { CheckoutPinsContext } from '~/stores/checkoutPins.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { stubBranchRefActions, stubWorkspaceStartActions } from '~/test-support/branchMenu'
import { hoverForTooltip } from '~/test-support/clipStub'
import { withPreferences } from '~/test-support/preferencesProvider'
import { fakeTitleOf, titledWorkspace } from '~/test-support/workspaceTitles'
import { resetExpandedWorkspacesForTests, setWorkspacesExpanded } from './expandedWorkspaces'
import { LEVEL_VAR } from './workspaceIndent'
import { WorkspaceSectionContent } from './WorkspaceSectionContent'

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

vi.mock('~/api/workerRpc', async importOriginal => ({
  ...await importOriginal<typeof import('~/api/workerRpc')>(),
  workerAgent: { listAvailableProviders: vi.fn(async () => ({ providers: [], statuses: [] })) },
  workerTerminal: { listAvailableShells: vi.fn(async () => ({ shells: [], defaultShell: '' })) },
}))

function noop() {}

type SectionOptions = Partial<Pick<WorkspaceSectionContentProps, 'onSelect' | 'onSetPinned' | 'newWorkspaceActions' | 'checkoutTabActions' | 'branchActions' | 'getTabsForWorkspace' | 'repoGitStore' | 'startActions' | 'isArchived' | 'isWorkerKnownOnline' | 'titleOf' | 'activeWorkspaceId' | 'reviewDebt' | 'reviewDebtActions' | 'onRename' | 'renamingWorkspaceId' | 'renameValue' | 'onRenameInput' | 'onRenameCommit' | 'onRenameCancel' | 'onTabClick' | 'workspaces'>> & {
  workspaceIds?: readonly string[]
  /** The workspaces that the user pinned. */
  pinned?: readonly string[]
  /** The places that the user pinned in the workspace `ws-1`. */
  places?: readonly ResolvedPin[]
}

function renderSection(allOptions: SectionOptions) {
  const [{ workspaceIds = ['ws-1'], pinned = [], places = [], getTabsForWorkspace }, options] = splitProps(allOptions, ['workspaceIds', 'pinned', 'places', 'getTabsForWorkspace'])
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
        renamingWorkspaceId={null}
        renameValue=""
        onRenameInput={noop}
        onRenameCommit={noop}
        onRenameCancel={noop}
        isWorkspaceLoading={() => false}
        getTabsForWorkspace={getTabsForWorkspace ?? (() => [])}
        displayedTabKey={null}
        getTileOrderForWorkspace={() => []}
        onTabClick={noop}
        isLocalWorkerFn={() => false}
        isWorkerStreamOnline={() => true}
        repoGitStore={createRepoGitStore()}
        {...options}
      />
    </CheckoutPinsContext.Provider>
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
  const actions = () => ({ onNewScratch: vi.fn(), onNewWorkspace: vi.fn() })
  const rows = () => screen.queryAllByTestId(/^workspace-item-/).map(el => el.dataset.testid)

  it('shows the pinned workspaces in a group of their own', () => {
    const onSetPinned = vi.fn()
    renderSection({ workspaceIds: ['ws-1', 'ws-2', 'ws-3'], pinned: ['ws-2'], newWorkspaceActions: actions(), onSetPinned })
    const header = screen.getByTestId('workspace-group-pinned')
    expect(header).toHaveTextContent('Pinned')
    expect(rows()).toEqual(['workspace-item-ws-2', 'workspace-item-ws-1', 'workspace-item-ws-3'])
    expect(header.nextElementSibling).toBe(screen.getByTestId('workspace-item-ws-2'))
    expect(within(screen.getByTestId('workspace-item-ws-2')).getByTestId('workspace-pinned')).toBeInTheDocument()
    expect(within(screen.getByTestId('workspace-item-ws-1')).queryByTestId('workspace-pinned')).toBeNull()

    fireEvent.click(within(screen.getByTestId('workspace-item-ws-2')).getByTestId('workspace-row-menu-trigger'))
    fireEvent.click(within(screen.getByTestId('workspace-item-ws-2')).getByTestId('workspace-set-pinned'))
    expect(onSetPinned).toHaveBeenCalledExactlyOnceWith('ws-2', false)
  })

  it('always shows In Progress with both buttons, also without a workspace', () => {
    const newWorkspaceActions = actions()
    renderSection({ workspaceIds: [], newWorkspaceActions })
    expect(screen.queryByTestId('workspace-group-pinned')).toBeNull()
    expect(screen.getByTestId('workspace-group-in-progress')).toHaveTextContent('In Progress')
    fireEvent.click(screen.getByRole('button', { name: 'New Scratch Agent' }))
    fireEvent.click(screen.getByRole('button', { name: 'New Workspace' }))
    expect(newWorkspaceActions.onNewScratch).toHaveBeenCalledOnce()
    expect(newWorkspaceActions.onNewWorkspace).toHaveBeenCalledOnce()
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
      newWorkspaceActions: actions(),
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

  it('has no groups and no buttons in the archive', () => {
    renderSection({ workspaceIds: ['ws-1', 'ws-2'], pinned: ['ws-2'] })
    expect(screen.queryByTestId('workspace-group-pinned')).toBeNull()
    expect(screen.queryByTestId('workspace-group-in-progress')).toBeNull()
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

  it('starts the rename with F2 and with a double click, and opens the menu with Shift+F10', () => {
    const onRename = vi.fn()
    renderSection({ getTabsForWorkspace: tabs, onRename })
    fireEvent.keyDown(label(), { key: 'F2' })
    fireEvent.dblClick(screen.getByTestId('workspace-item-ws-1'))
    expect(onRename.mock.calls.map(([workspace]) => workspace.id)).toEqual(['ws-1', 'ws-1'])
    const opened = vi.fn()
    screen.getByTestId('workspace-row-menu-trigger').addEventListener('click', opened)
    fireEvent.keyDown(label(), { key: 'F10', shiftKey: true })
    expect(opened).toHaveBeenCalledOnce()
  })

  it('stores the new title with Enter or a click elsewhere, and drops it with Escape', () => {
    const [onSelect, onRenameInput, onRenameCommit, onRenameCancel] = [vi.fn(), vi.fn(), vi.fn(), vi.fn()]
    renderSection({ renamingWorkspaceId: 'ws-1', renameValue: 'Alpha', onSelect, onRenameInput, onRenameCommit, onRenameCancel })
    const input = screen.getByDisplayValue('Alpha')
    fireEvent.input(input, { target: { value: 'Beta' } })
    expect(onRenameInput).toHaveBeenCalledExactlyOnceWith('Beta')
    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onRenameCommit).toHaveBeenCalledOnce()
    fireEvent.blur(input)
    expect(onRenameCommit).toHaveBeenCalledTimes(2)
    expect(onRenameCancel).not.toHaveBeenCalled()
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(onRenameCancel).toHaveBeenCalledOnce()
    fireEvent.click(input)
    expect(onSelect).not.toHaveBeenCalled()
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
