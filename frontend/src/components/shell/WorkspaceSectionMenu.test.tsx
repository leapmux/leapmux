import type { Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { automationFormTarget, closeAutomationForm } from '~/components/automation/automationShell'
import { closeMemory, memoryTarget } from '~/components/memory/memoryShell'
import { isSectionFilterShown, resetWorkspaceListStateForTests, toggleSectionFilter, workspaceSortOrder } from '~/components/workspace/workspaceListState'
import { gitModeStickyKey, rememberStickyGitMode } from '~/components/workspace/workspaceStartPoint'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { SectionSchema, SectionType, Sidebar } from '~/generated/proto/leapmux/v1/section_pb'
import { GitMode } from '~/hooks/useGitModeState'
import { localStorageClearForTests, setStorageAccountForTests } from '~/lib/browserStorage'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { WorkspaceSectionMenu } from './WorkspaceSectionMenu'

const toast = vi.hoisted(() => ({ showWarnToast: vi.fn() }))
vi.mock('~/components/common/Toast', async importOriginal => ({ ...await importOriginal<object>(), ...toast }))

const [device, setDevice] = createSignal<boolean | null>(null)
const [account, setAccount] = createSignal(false)
const indentation = {
  browser: device,
  resolved: () => device() ?? account(),
  setBrowser: vi.fn((value: boolean | null) => {
    setDevice(value)
  }),
  setAccount: vi.fn(async (value: boolean) => {
    setAccount(value)
  }),
}
vi.mock('~/context/PreferencesContext', async importOriginal => ({
  ...await importOriginal<object>(),
  usePreferences: () => ({ compactIndentation: indentation.resolved, dual: { compactIndentation: indentation } }),
}))

/**
 * The REAL `DropdownMenu`. See `WorkspaceContextMenu.test.tsx` for why a mock
 * is worse than useless here: it drops `onToggle`, which is what controls this
 * menu's entire repository list.
 */

function makeSection(name: string, sectionType: SectionType, sidebar = Sidebar.LEFT) {
  return create(SectionSchema, {
    id: `sec-${sectionType}`,
    name,
    position: 'n',
    sectionType,
    sidebar,
  })
}

const IN_PROGRESS = makeSection('Workspaces', SectionType.WORKSPACES_IN_PROGRESS)
const ARCHIVED = makeSection('Archived', SectionType.WORKSPACES_ARCHIVED)

function tabsAndStore(toplevels: readonly string[], workerId = 'w1') {
  const store = createRepoGitStore()
  const tabs: Tab[] = toplevels.map((toplevel, i) => {
    store.upsert(repoKey(workerId, toplevel), { workerId, toplevel, branch: 'main' })
    return {
      id: `t${i}`,
      workspaceId: 'ws-1',
      type: TabType.AGENT,
      workerId,
      gitToplevel: toplevel,
    } as Tab
  })
  return { store, tabs }
}

function noop() {}

function renderMenu(overrides: Partial<Parameters<typeof WorkspaceSectionMenu>[0]> = {}) {
  const { store, tabs } = tabsAndStore([])
  const props = {
    section: IN_PROGRESS,
    canCreate: true,
    getTabs: () => tabs,
    getTabMru: () => undefined,
    getWorkspaceIds: () => ['ws-1'],
    repoGitStore: store,
    hasActiveWorkspace: () => false,
    onLocate: noop,
    hasActiveTab: false,
    onCollapseAll: noop,
    onExpandAll: noop,
    onStartWorkspace: noop as Parameters<typeof WorkspaceSectionMenu>[0]['onStartWorkspace'],
    // The UNFILTERED archive, which is what the two bulk items act on. The
    // default follows `getWorkspaceIds` so a test that overrides one row list
    // still describes a consistent section; the archive tests override it.
    hasArchivedWorkspaces: () => true,
    onToggleFilter: noop,
    onUnarchiveAll: noop,
    onEmptyArchive: noop,
    ...overrides,
  }
  render(() => <WorkspaceSectionMenu {...props} />)
  return props
}

function triggerId(section: typeof IN_PROGRESS): string {
  const slug = section === ARCHIVED
    ? 'workspaces_archived'
    : 'workspaces_in_progress'
  return `sidebar-section-menu-${slug}`
}

function openMenu(section = IN_PROGRESS) {
  fireEvent.click(screen.getByTestId(triggerId(section)))
}

/** The item labels of one popover, in order. `hidden: true` — see the row menu's test. */
function itemsOf(testId: string): string[] {
  return within(screen.getByTestId(testId))
    .queryAllByRole('menuitem', { hidden: true })
    .map(el => el.textContent?.trim() ?? '')
}

function inProgressItems(): string[] {
  return itemsOf('sidebar-section-menu-workspaces_in_progress-popover')
}

describe('WorkspaceSectionMenu', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    setDevice(null)
    setAccount(false)
    localStorageClearForTests()
    setStorageAccountForTests('u-1')
    resetWorkspaceListStateForTests()
  })

  it('labels the trigger after its section, so it is not an unnamed button', () => {
    renderMenu()
    expect(screen.getByTestId(triggerId(IN_PROGRESS))).toHaveAccessibleName('Workspaces Actions')
  })

  it('offers creation and view commands, in that order', () => {
    renderMenu()
    openMenu()

    // `Filter workspaces` is a `menuitemcheckbox` and not a `menuitem`, so it
    // is asserted separately below; this is the command order.
    expect(inProgressItems()).toEqual([
      'New Workspace',
      'New Scratch Agent',
      'New Scratch Terminal',
      'New Automation…',
      'WorkspacesManual',
      'Checkouts and FoldersManual',
      'TabsManual',
      'Collapse All',
      'Expand All',
      'Overview',
      'Memory…',
    ])
  })

  it('opens the form of a new Automation, and not from the archive', () => {
    renderMenu()
    openMenu()
    expect(automationFormTarget()).toBeUndefined()
    fireEvent.click(screen.getByTestId('sidebar-new-automation'))
    expect(automationFormTarget()).toEqual({ kind: 'new' })
    closeAutomationForm()
    cleanup()
    renderMenu({ section: ARCHIVED, canCreate: false })
    openMenu(ARCHIVED)
    expect(screen.queryByTestId('sidebar-new-automation')).toBeNull()
  })

  it('opens the memory view from the section of the workspaces only', () => {
    renderMenu({ hasActiveWorkspace: () => true, hasActiveTab: true })
    openMenu()
    const items = inProgressItems()
    expect(items.slice(-3)).toEqual(['Locate Active Tab', 'Overview', 'Memory…'])
    const item = screen.getByTestId('sidebar-open-memory')
    expect(item.previousElementSibling?.tagName).toBe('HR')
    expect(memoryTarget()).toBeUndefined()
    fireEvent.click(item)
    expect(memoryTarget()).toEqual({})
    closeMemory()
    cleanup()
    renderMenu({ section: ARCHIVED })
    openMenu(ARCHIVED)
    expect(screen.queryByTestId('sidebar-open-memory')).toBeNull()
  })

  // The menu REPORTS the toggle rather than performing it. The filter box lives
  // in the section body, and this menu opens while the section is collapsed --
  // where a hidden input takes no focus. The section def expands first, so it
  // owns the write; the checkbox only mirrors the state.
  it('reports the filter toggle and mirrors whether the box is open', () => {
    const onToggleFilter = vi.fn()
    renderMenu({ onToggleFilter })
    openMenu()

    const toggle = screen.getByTestId('sidebar-filter-workspaces')
    expect(toggle).toHaveAttribute('aria-checked', 'false')
    fireEvent.click(toggle)
    expect(onToggleFilter).toHaveBeenCalledOnce()
    // It did NOT write the state itself.
    expect(isSectionFilterShown(IN_PROGRESS.id)).toBe(false)

    toggleSectionFilter(IN_PROGRESS.id)
    expect(screen.getByTestId('sidebar-filter-workspaces')).toHaveAttribute('aria-checked', 'true')
  })

  describe('Compact Indentation', () => {
    it.each([['the active workspaces', IN_PROGRESS], ['the archive', ARCHIVED]])('changes the setting of the account in the menu of %s', async (_, section) => {
      renderMenu({ section })
      openMenu(section)
      const item = screen.getByTestId('sidebar-compact-indentation')
      expect(item).toHaveTextContent('Compact Indentation')
      expect(item.previousElementSibling).toBe(screen.getByTestId('sidebar-filter-workspaces'))
      expect(item).toHaveAttribute('aria-checked', 'false')
      fireEvent.click(item)
      expect(indentation.setAccount).toHaveBeenCalledExactlyOnceWith(true)
      expect(indentation.setBrowser).not.toHaveBeenCalled()
      expect(item).toHaveAttribute('aria-checked', 'true')
      fireEvent.click(item)
      expect(item).toHaveAttribute('aria-checked', 'false')
    })

    it('changes the value of this device when it has one, as Preferences does', () => {
      setDevice(true)
      renderMenu()
      openMenu()
      const item = screen.getByTestId('sidebar-compact-indentation')
      expect(item).toHaveAttribute('aria-checked', 'true')
      fireEvent.click(item)
      expect(indentation.setBrowser).toHaveBeenCalledExactlyOnceWith(false)
      expect(indentation.setAccount).not.toHaveBeenCalled()
      expect(item).toHaveAttribute('aria-checked', 'false')
    })

    it('says so when the Hub refuses the change', async () => {
      const refusal = new Error('offline')
      indentation.setAccount.mockRejectedValueOnce(refusal)
      renderMenu()
      openMenu()
      fireEvent.click(screen.getByTestId('sidebar-compact-indentation'))
      await vi.waitFor(() => expect(toast.showWarnToast).toHaveBeenCalledExactlyOnceWith('Could not save the indentation.', refusal))
    })
  })

  describe('the Sort By submenu', () => {
    it('keeps grouping and all three choices independent', () => {
      renderMenu()
      openMenu()
      fireEvent.click(screen.getByTestId('sidebar-sort-workspace'))
      fireEvent.click(screen.getByTestId('workspace-group-by-repository'))
      fireEvent.click(screen.getByTestId('workspace-sort-key-created'))
      fireEvent.click(screen.getByTestId('workspace-sort-direction-desc'))
      fireEvent.click(screen.getByTestId('sidebar-sort-location'))
      fireEvent.click(screen.getByTestId('location-sort-key-worker'))
      fireEvent.click(screen.getByTestId('sidebar-sort-tab'))
      fireEvent.click(screen.getByTestId('tab-sort-key-title'))
      expect(screen.getByTestId('sidebar-sort-location')).toHaveTextContent('Worker')
      expect(screen.getByTestId('sidebar-sort-tab')).toHaveTextContent('Title')
      expect(workspaceSortOrder()).toEqual({ key: 'created', direction: 'desc', groupByRepository: true })
    })

    it('uses Back on a phone and restores focus to the chosen sort', async () => {
      const width = window.innerWidth
      try {
        window.innerWidth = 390
        renderMenu()
        openMenu()
        fireEvent.click(screen.getByTestId('sidebar-sort-tab'))
        await Promise.resolve()
        expect(screen.queryByTestId('sidebar-sort-workspace')).toBeNull()
        fireEvent.click(screen.getByTestId('tab-sort-key-title'))
        fireEvent.click(screen.getByText('Back'))
        await Promise.resolve()
        expect(screen.getByTestId('sidebar-sort-tab')).toHaveFocus()
      }
      finally {
        window.innerWidth = width
      }
    })

    it('mounts its items only once it is opened', () => {
      // `DropdownMenu` renders children eagerly and the parent's keyboard
      // navigation queries the whole subtree, so a closed submenu's items would
      // be phantom stops for ArrowDown and type-ahead.
      renderMenu()
      openMenu()
      expect(screen.queryByTestId('workspace-sort-key-name')).not.toBeInTheDocument()

      fireEvent.click(screen.getByTestId('sidebar-sort-workspace'))
      expect(screen.getByTestId('workspace-sort-key-name')).toBeInTheDocument()
    })

    it('carries the criterion and the order as two independent radio groups', () => {
      renderMenu()
      openMenu()
      fireEvent.click(screen.getByTestId('sidebar-sort-workspace'))

      const popover = screen.getByTestId('sidebar-sort-workspace-popover')
      expect(screen.getByTestId('workspace-sort-key-manual')).toHaveAttribute('aria-checked', 'true')
      expect(screen.queryByTestId('workspace-sort-direction-asc')).toBeNull()
      fireEvent.click(screen.getByTestId('workspace-sort-key-recent'))
      expect(workspaceSortOrder()).toEqual({ key: 'recent', direction: 'desc' })
      expect(within(popover).getAllByRole('group', { hidden: true })
        .map(g => g.getAttribute('aria-label'))).toEqual(['Sort By', 'Order'])
    })

    it('picks a criterion WITHOUT closing, so the order is still reachable', () => {
      // The whole reason the submenu is `as="div"`: a `menu` popover dismisses
      // on any click inside it.
      renderMenu()
      openMenu()
      fireEvent.click(screen.getByTestId('sidebar-sort-workspace'))

      fireEvent.click(screen.getByTestId('workspace-sort-key-name'))
      expect(workspaceSortOrder().key).toBe('name')
      expect(screen.getByTestId('workspace-sort-direction-desc')).toBeInTheDocument()

      fireEvent.click(screen.getByTestId('workspace-sort-direction-desc'))
      expect(workspaceSortOrder()).toEqual({ key: 'name', direction: 'desc' })
    })

    it('groups the active workspaces by repository, and keeps the order', () => {
      renderMenu()
      openMenu()
      fireEvent.click(screen.getByTestId('sidebar-sort-workspace'))
      const item = () => screen.getByTestId('workspace-group-by-repository')
      expect(item()).toHaveTextContent('Group by Repository')
      expect(item().previousElementSibling?.tagName).toBe('HR')
      expect(item()).toHaveAttribute('aria-checked', 'false')
      fireEvent.click(item())
      expect(item()).toHaveAttribute('aria-checked', 'true')
      fireEvent.click(screen.getByTestId('workspace-sort-key-name'))
      expect(workspaceSortOrder()).toEqual({ key: 'name', direction: 'asc', groupByRepository: true })
      fireEvent.click(item())
      expect(workspaceSortOrder()).toEqual({ key: 'name', direction: 'asc' })
    })

    it('offers no groups in the archive', () => {
      renderMenu({ section: ARCHIVED })
      openMenu(ARCHIVED)
      fireEvent.click(screen.getByTestId('sidebar-sort-workspace'))
      expect(screen.getByTestId('workspace-sort-key-name')).toBeInTheDocument()
      expect(screen.queryByTestId('workspace-group-by-repository')).toBeNull()
    })

    it('words the order radios for the criterion in force', () => {
      renderMenu()
      openMenu()
      fireEvent.click(screen.getByTestId('sidebar-sort-workspace'))
      fireEvent.click(screen.getByTestId('workspace-sort-key-created'))

      expect(screen.getByTestId('workspace-sort-direction-desc').textContent).toContain('Newest first')
    })
  })

  it('offers Locate Active Workspace only while this section holds it', () => {
    renderMenu({
      hasActiveWorkspace: () => true,
    })
    openMenu()
    expect(inProgressItems()).toContain('Locate Active Workspace')
  })

  it('disables Collapse All and Expand all for an empty section', () => {
    renderMenu({
      getWorkspaceIds: () => [],
    })
    openMenu()

    const popover = screen.getByTestId('sidebar-section-menu-workspaces_in_progress-popover')
    // `queryAllByRole` skips disabled items, so read the buttons directly.
    const labels = [
      ...popover.querySelectorAll('button'),
    ].map(b => `${b.textContent?.trim()}:${b.disabled}`)
    expect(labels).toContain('Collapse All:true')
    expect(labels).toContain('Expand All:true')
  })

  describe('the repository group', () => {
    it('lists nothing until the menu is OPENED', () => {
      // The gate is a memo, not a `<Show>`: a `<Show>` hides the DOM and keeps
      // the subscriptions, so every section's menu would re-scan every tab on
      // every reactive tick while closed.
      const { store, tabs } = tabsAndStore(['/home/me/leapmux'])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
      })

      expect(screen.queryByText('New Workspace In')).not.toBeInTheDocument()

      openMenu()
      expect(screen.getByText('New Workspace In')).toBeInTheDocument()
    })

    it('renders neither the group nor its header when there is no repository', () => {
      renderMenu()
      openMenu()
      expect(screen.queryByText('New Workspace In')).not.toBeInTheDocument()
    })

    it('limits suggestions to eight checkouts', () => {
      const { store, tabs } = tabsAndStore(Array.from({ length: 12 }, (_, index) => `/home/me/repo-${index}`))
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
      })
      openMenu()
      expect(screen.getAllByTestId('sidebar-new-workspace-repo')).toHaveLength(8)
    })

    it('offers one row per repository, and reports its start point', () => {
      const { store, tabs } = tabsAndStore(['/home/me/leapmux', '/home/me/api'])
      const onStartWorkspace = vi.fn()
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
        onStartWorkspace,
      })
      openMenu()

      expect(screen.getAllByTestId('sidebar-new-workspace-repo')).toHaveLength(2)
      expect(screen.getByText('api')).toBeInTheDocument()

      fireEvent.click(screen.getByText('leapmux'))
      expect(onStartWorkspace).toHaveBeenCalledWith({
        startPoint: {
          kind: 'repo',
          workerId: 'w1',
          gitToplevel: '/home/me/leapmux',
          isWorktree: false,
          currentBranch: 'main',
        },
      })
    })

    it.each([
      ['New Workspace', {}],
      ['New Scratch Agent', { mode: 'agent', scratch: true }],
      ['New Scratch Terminal', { mode: 'terminal', scratch: true }],
    ])('starts work for the item %s', (name, args) => {
      const onStartWorkspace = vi.fn()
      renderMenu({ onStartWorkspace })
      openMenu()
      fireEvent.click(screen.getByRole('menuitem', { name, hidden: true }))
      expect(onStartWorkspace).toHaveBeenCalledExactlyOnceWith(args)
    })

    it('shows the remembered git mode as the row detail, in the dialog vocabulary', () => {
      const { store, tabs } = tabsAndStore(['/home/me/leapmux'])
      rememberStickyGitMode(gitModeStickyKey('w1', '/home/me/leapmux'), GitMode.CreateWorktree)
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
      })
      openMenu()

      expect(screen.getByRole('menuitem', { name: /leapmux/, hidden: true }).textContent)
        .toContain('Create New Worktree')
    })

    it('keeps the path in the label without repeating it in the suggestion', () => {
      const { store, tabs } = tabsAndStore(['/home/me/one/api', '/home/me/two/api'])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
      })
      openMenu()
      const entries = screen.getAllByTestId('sidebar-new-workspace-repo')
      expect(entries).toHaveLength(2)
      for (const entry of entries)
        expect(entry.textContent).toContain('Opens with api selected')
      expect(entries[0]?.textContent).not.toBe(entries[1]?.textContent)
    })

    it('describes the selected checkout without implying a launch', () => {
      // A row that says "Use current state" for a repository nobody has started
      // a workspace in states a default as though it were a memory.
      const { store, tabs } = tabsAndStore(['/home/me/leapmux'])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
      })
      openMenu()

      expect(screen.getByRole('menuitem', { name: /leapmux/, hidden: true }).textContent?.trim())
        .toContain('Opens with leapmux selected')
    })

    it('omits a repository whose worker is offline', () => {
      const { store, tabs } = tabsAndStore(['/home/me/leapmux'])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
        isWorkerOnline: () => false,
      })
      openMenu()

      expect(screen.queryByText('New Workspace In')).not.toBeInTheDocument()
    })
  })

  describe('the archived section', () => {
    it('offers no create item at all', () => {
      // A workspace created into Archived is born read-only, which is why
      // `canAddToSection` refuses it.
      const { store, tabs } = tabsAndStore(['/home/me/leapmux'])
      renderMenu({
        section: ARCHIVED,
        canCreate: false,
        getTabs: () => tabs,
        repoGitStore: store,
      })
      openMenu(ARCHIVED)

      // The start of the text, because an item with a shortcut shows it after its label.
      const items = itemsOf('sidebar-section-menu-workspaces_archived-popover')
      expect(items.filter(item => /^New (?:Workspace|Scratch Agent|Scratch Terminal)/.test(item))).toEqual([])
      expect(screen.queryByText('New Workspace In')).not.toBeInTheDocument()
      // And the In-progress-only test ids stay off it, or every Playwright
      // lookup for them fails strict mode.
      for (const id of ['sidebar-new-workspace', 'sidebar-new-scratch-agent', 'sidebar-new-scratch-terminal'])
        expect(screen.queryByTestId(id), id).not.toBeInTheDocument()
    })

    it('offers the bulk operations', () => {
      renderMenu({ section: ARCHIVED, canCreate: false })
      openMenu(ARCHIVED)

      expect(itemsOf('sidebar-section-menu-workspaces_archived-popover')).toEqual([
        'WorkspacesManual',
        'Checkouts and FoldersManual',
        'TabsManual',
        'Collapse All',
        'Expand All',
        'Unarchive All',
        'Empty Archive…',
      ])
    })

    it('hides the bulk operations while the archive is empty', () => {
      renderMenu({
        section: ARCHIVED,
        canCreate: false,
        getWorkspaceIds: () => [],
        hasArchivedWorkspaces: () => false,
      })
      openMenu(ARCHIVED)

      const items = itemsOf('sidebar-section-menu-workspaces_archived-popover')
      expect(items).not.toContain('Unarchive All')
      expect(items).not.toContain('Empty Archive…')
    })

    // The gate reads the UNFILTERED archive, not the rows on screen. Reading
    // the filtered list hid an archive full of workspaces behind a filter that
    // matched none of them -- and, the other way round, offered an
    // irreversible "Empty Archive..." for fifty while the user could see one.
    it('keeps the bulk operations while a filter hides every row', () => {
      renderMenu({
        section: ARCHIVED,
        canCreate: false,
        getWorkspaceIds: () => [],
        hasArchivedWorkspaces: () => true,
      })
      openMenu(ARCHIVED)

      const items = itemsOf('sidebar-section-menu-workspaces_archived-popover')
      expect(items).toContain('Unarchive All')
      expect(items).toContain('Empty Archive…')
    })

    it('offers no rename or delete of the section itself', () => {
      // The hub refuses both for a built-in section, so showing them would be
      // an item that always fails.
      renderMenu({ section: ARCHIVED, canCreate: false })
      openMenu(ARCHIVED)

      const items = itemsOf('sidebar-section-menu-workspaces_archived-popover')
      expect(items).not.toContain('Rename Section…')
      expect(items).not.toContain('Delete Section…')
    })
  })

  it('reports the two bulk view actions', () => {
    const onCollapseAll = vi.fn()
    const onExpandAll = vi.fn()
    renderMenu({ onCollapseAll, onExpandAll })
    openMenu()

    fireEvent.click(screen.getByText('Collapse All'))
    fireEvent.click(screen.getByText('Expand All'))
    expect(onCollapseAll).toHaveBeenCalledOnce()
    expect(onExpandAll).toHaveBeenCalledOnce()
  })
})
