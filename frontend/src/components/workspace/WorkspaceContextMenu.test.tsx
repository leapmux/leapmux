import type { PlaceActions } from './placeMenus'
import type { PendingReason } from './workspaceTabTree.model'
import type { CheckoutPinsStore } from '~/stores/checkoutPins.store'
import type { Tab } from '~/stores/tab.types'
import { cleanup, fireEvent, render, screen, within } from '@solidjs/testing-library'
import { describe, expect, it, vi } from 'vitest'
import { WorkspaceContextMenu } from '~/components/workspace/WorkspaceContextMenu'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { CheckoutPinsContext } from '~/stores/checkoutPins.store'
import { repoKey } from '~/stores/repoGit'
import { createRepoGitStore } from '~/stores/repoGit.store'
import { stubBranchRefActions, stubWorkspaceStartActions } from '~/test-support/branchMenu'
import { withPreferences } from '~/test-support/preferencesProvider'
import { checkoutPlaceKey, formatGitOriginUrl } from './branchKeys'
import { PlaceActionsContext } from './placeMenus'
import { createWorkspaceTabOrder } from './workspaceTabOrder'
import { isWorkspaceTreeRowCollapsed, workspaceTreeCollapsed } from './workspaceTabTreeCollapse'

const copyTextMock = vi.hoisted(() => vi.fn())
vi.mock('~/lib/clipboard', async importOriginal => ({
  ...await importOriginal<typeof import('~/lib/clipboard')>(),
  copyTextToClipboard: (...args: unknown[]) => copyTextMock(...args),
}))

/**
 * The REAL `DropdownMenu`, not a mock.
 *
 * `vitest.setup.ts` stubs `showPopover` / `hidePopover` / `:popover-open`, and
 * `DropdownMenu.test.tsx` drives 40+ open/close tests against those stubs -- so
 * the "jsdom lacks the popover API" mock this file used to carry was obsolete.
 * It also actively hid three things: it dropped `onToggle` on the floor, so a
 * missing `onToggle={setMenuOpen}` (the likeliest bug in a menu whose whole
 * content depends on it) passed green; it FLATTENED every submenu into the
 * parent's item list, so an order assertion could not fail on a nesting
 * mistake; and it nulled out the item-content components this menu needs.
 */

interface RepoSeed {
  workerId?: string
  toplevel: string
  originUrl?: string
}

function tabsAndStore(seeds: readonly RepoSeed[]) {
  const store = createRepoGitStore()
  const tabs: Tab[] = []
  seeds.forEach((seed, i) => {
    const workerId = seed.workerId ?? 'w1'
    store.upsert(repoKey(workerId, seed.toplevel), {
      workerId,
      toplevel: seed.toplevel,
      branch: 'main',
      originUrl: seed.originUrl ?? '',
      repositoryKey: formatGitOriginUrl(seed.originUrl ?? '').toLowerCase(),
    })
    tabs.push({
      id: `t${i}`,
      workspaceId: 'ws-1',
      type: TabType.AGENT,
      workerId,
      gitToplevel: seed.toplevel,
    } as Tab)
  })
  return { store, tabs }
}

function noop() {}

interface MenuOptions extends Partial<Parameters<typeof WorkspaceContextMenu>[0]>, Partial<Pick<PlaceActions, 'branchActions'>> {
  resolvePendingReason?: (workerId: string) => PendingReason
}

function renderMenu({ resolvePendingReason, branchActions, ...overrides }: MenuOptions = {}, pins?: CheckoutPinsStore) {
  const { store, tabs } = tabsAndStore([])
  const props = {
    workspaceId: 'ws-1',
    workspaceTitle: 'gentle-amber-fox',
    sectionName: 'Workspaces',
    isArchived: false,
    getTabs: () => tabs,
    getTabMru: () => undefined,
    repoGitStore: store,
    // Remote by default: the locality-dependent rows are the subject of a few
    // tests, and every other test should not have to think about them.
    isLocalWorkerFn: () => false,
    onRename: noop,
    onArchive: noop,
    onUnarchive: noop,
    onDelete: noop,
    isPinned: false,
    onSetPinned: noop,
    ...overrides,
  }
  // The row supplies the places and the actions on them, as `WorkspaceSectionContent` does.
  const Row = () => {
    const tree = overrides.tree
      ? () => overrides.tree!
      : createWorkspaceTabOrder({
        workspaceId: props.workspaceId,
        tabs: props.getTabs(),
        repoGitStore: props.repoGitStore,
        workerInfoFn: overrides.workerInfoFn,
        isWorkerKnownOnline: overrides.isWorkerOnline,
        resolvePendingReason,
      }).tree
    const actions: PlaceActions = {
      workspaceId: () => props.workspaceId,
      archived: () => props.isArchived,
      tabs: props.getTabs,
      repoGitStore: createRepoGitStore(),
      isLocalWorker: props.isLocalWorkerFn,
      isWorkerKnownOnline: overrides.isWorkerOnline,
      startActions: overrides.startActions,
      branchActions,
    }
    return (
      <PlaceActionsContext.Provider value={actions}>
        <WorkspaceContextMenu {...props} tree={tree()} />
      </PlaceActionsContext.Provider>
    )
  }
  render(withPreferences(() => pins
    ? <CheckoutPinsContext.Provider value={pins}><Row /></CheckoutPinsContext.Provider>
    : <Row />))
  return props
}

/** Open the menu, as a user does. Every item below depends on it. */
function openMenu() {
  fireEvent.click(screen.getByTestId('workspace-row-menu-trigger'))
}

/**
 * The item labels of ONE popover, in order. Submenus are not flattened in.
 *
 * `hidden: true` because a closed popover is outside the accessibility tree,
 * and the stubs in `vitest.setup.ts` toggle a data attribute rather than the
 * real popover state -- so jsdom keeps applying the UA `display: none`. The
 * info block is dropped: it is a `menuitem` (deliberately -- see
 * `MenuInfoButton`), but it is a block of rows and not a command.
 */
function itemsOf(testId: string): string[] {
  return within(screen.getByTestId(testId))
    .queryAllByRole('menuitem', { hidden: true })
    .filter(el => el.dataset.testid !== 'workspace-info-button')
    .map(el => el.textContent?.trim() ?? '')
}

describe('WorkspaceContextMenu', () => {
  it('reads no tab of any workspace until it is OPENED', () => {
    // `DropdownMenu` renders children eagerly, so the items are in the DOM
    // either way -- what `onToggle` controls is the WORK. One of these mounts per
    // workspace row, and it serves the right-click menu too, so an ungated
    // build walks every tab of every workspace on every reactive tick.
    //
    // The repository-derived label is the observable half of that gate, and a
    // dropped `onToggle` leaves it stuck on the no-repository shape forever.
    const { store, tabs } = tabsAndStore([
      { toplevel: '/home/me/leapmux' },
    ])
    renderMenu({
      getTabs: () => tabs,
      repoGitStore: store,
    })

    // No repository resolved yet, so the menu shows the no-target shape.
    expect(screen.getByTestId('workspace-new-agent').textContent).toBe('New Agent…')
    expect(screen.queryByTestId('workspace-info-button')).not.toBeInTheDocument()

    openMenu()

    // Now it has one, so the no-target items are gone and the repository's
    // own block replaces them.
    expect(screen.queryByTestId('workspace-new-agent')).not.toBeInTheDocument()
    expect(itemsOf('workspace-context-menu')).toContain('Copy Repository Path')
    expect(screen.getByTestId('workspace-info-button')).toBeInTheDocument()
  })

  it('offers pin, rename, archive and delete on a live workspace, in that order', () => {
    renderMenu()
    openMenu()

    expect(itemsOf('workspace-context-menu')).toEqual([
      'New Agent…',
      'New Terminal…',
      'New Browser…',
      'Pin Workspace',
      'Rename',
      'Archive',
      'Delete',
    ])
  })

  // Repository FIRST, then the actions on it. The previous shape asked for the
  // action first, which split one repository's actions across three submenus.
  it('puts one repository\'s every action in one flat block, in order', () => {
    const { store, tabs } = tabsAndStore([
      { toplevel: '/home/me/leapmux', originUrl: 'https://example.com/o/r.git' },
    ])
    renderMenu({
      getTabs: () => tabs,
      repoGitStore: store,
      isLocalWorkerFn: () => false,
    })
    openMenu()

    // The flat shape names the repository in the item, because nothing else on
    // screen does -- and that is the label this menu already carried.
    expect(itemsOf('workspace-context-menu')).toEqual([
      'New Agent in example.com/o/r…',
      'New Terminal in example.com/o/r…',
      'New Browser in example.com/o/r…',
      'Copy Repository URL',
      'Copy Repository Path',
      'Pin Workspace',
      'Rename',
      'Archive',
      'Delete',
    ])
  })

  it('names the repository for each tab with a folder, and not for a Computer tab', () => {
    const { store, tabs } = tabsAndStore([
      { toplevel: '/home/me/leapmux', originUrl: 'https://example.com/o/r.git' },
    ])
    renderMenu({ getTabs: () => tabs, repoGitStore: store, isLocalWorkerFn: () => false, startActions: stubWorkspaceStartActions() })
    openMenu()
    expect(itemsOf('workspace-context-menu').filter(item => item.startsWith('New '))).toEqual([
      'New Agent in example.com/o/r…',
      'New Terminal in example.com/o/r…',
      'New Browser in example.com/o/r…',
      'New Computer…',
    ])
  })

  it('hides rename on an archived workspace', () => {
    // `isWorkspaceMutatable` says archival is the one thing that blocks
    // mutation, and the tab bar already routes the sibling operation through
    // `canRenameTab(archived, tab)`. This row was the one surface ignoring it.
    renderMenu({
      isArchived: true,
    })
    openMenu()

    const items = itemsOf('workspace-context-menu')
    expect(items).not.toContain('Rename')
    expect(items).toContain('Delete')
  })

  it('hides the tab-creation items on an archived workspace', () => {
    renderMenu({
      isArchived: true,
    })
    openMenu()

    const items = itemsOf('workspace-context-menu')
    expect(items.some(i => i.startsWith('New Agent'))).toBe(false)
    expect(items.some(i => i.startsWith('New Terminal'))).toBe(false)
    expect(items.some(i => i.startsWith('New Browser'))).toBe(false)
  })

  it('swaps Archive for Unarchive once archived', () => {
    renderMenu({
      isArchived: true,
    })
    openMenu()

    const items = itemsOf('workspace-context-menu')
    expect(items).toContain('Unarchive')
    expect(items).not.toContain('Archive')
  })

  it('omits the section picker from the consolidated workspace list', () => {
    renderMenu()
    openMenu()
    expect(screen.queryByTestId('workspace-move-to')).not.toBeInTheDocument()
  })

  describe('tab creation, by repository count', () => {
    it('offers a bare item, with no target, for a workspace with no repository', () => {
      // The row that most needs a way in: a freshly created workspace has no
      // tabs at all.
      const startActions = stubWorkspaceStartActions()
      renderMenu({ startActions })
      openMenu()
      fireEvent.click(screen.getByTestId('workspace-new-agent'))

      expect(screen.getByTestId('workspace-new-agent').textContent).toBe('New Agent…')
      expect(startActions.onNewAgentAt).toHaveBeenCalledWith({ workspaceId: 'ws-1', workerId: '', workingDir: '' })
    })

    it('renders FLAT for one repository, with no submenu to click through', () => {
      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/leapmux' },
      ])
      const startActions = stubWorkspaceStartActions()
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
        startActions,
      })
      openMenu()

      expect(screen.queryByTestId('workspace-repository-leapmux')).not.toBeInTheDocument()

      // No origin on this fixture, so the label falls back to the directory
      // name -- which is what `repoKeyAndLabel` does for a local-only clone.
      fireEvent.click(screen.getByRole('menuitem', { name: 'New Agent in leapmux…', hidden: true }))
      expect(startActions.onNewAgentAt).toHaveBeenCalledWith({
        workspaceId: 'ws-1',
        workerId: 'w1',
        workingDir: '/home/me/leapmux',
      })
    })

    it('renders one submenu per repository for two repositories', () => {
      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/alpha' },
        { toplevel: '/home/me/beta' },
      ])
      const startActions = stubWorkspaceStartActions()
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
        startActions,
      })
      openMenu()

      expect(itemsOf('workspace-context-menu').toSorted())
        .toEqual([
          'Archive',
          'Collapse All Groups',
          'Delete',
          'Expand All Groups',
          'Pin Workspace',
          'Rename',
          'alpha',
          'beta',
        ])

      fireEvent.click(screen.getByTestId('workspace-repository-beta'))
      fireEvent.click(
        within(screen.getByTestId('workspace-repository-beta-popover'))
          .getByRole('menuitem', { name: 'New Terminal…', hidden: true }),
      )
      expect(startActions.onNewTerminalAt).toHaveBeenCalledWith({
        workspaceId: 'ws-1',
        workerId: 'w1',
        workingDir: '/home/me/beta',
      })
    })

    // Every repository's actions now live together, so the two blocks a
    // submenu holds are the tab-creation pair and the shared repository block.
    it('gives each repository submenu the same block the flat shape has', () => {
      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/alpha', originUrl: 'https://example.com/o/a.git' },
        { toplevel: '/home/me/beta' },
      ])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
        isLocalWorkerFn: () => false,
      })
      openMenu()
      // Labelled by the formatted origin, which is what `repoKeyAndLabel`
      // prefers over the directory name once a repository has a remote.
      fireEvent.click(screen.getByTestId('workspace-repository-example-com-o-a'))

      expect(itemsOf('workspace-repository-example-com-o-a-popover')).toEqual([
        'New Agent…',
        'New Terminal…',
        'New Browser…',
        'Copy Repository URL',
        'Copy Repository Path',
      ])
    })

    // "No checkout" and "no REACHABLE checkout" are different states, and the
    // no-target item is only right for the first. It means "follow the current
    // tab context", so offering it for the second started an agent somewhere
    // else entirely -- a machine the user never picked.
    // An offline repository is DISABLED, not hidden. It used to vanish from
    // the tab-creation submenu while still appearing under Repository, so one
    // repository was in one menu and not the other.
    it('disables only the tab-creation items when the repository\'s worker is offline', () => {
      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/leapmux', originUrl: 'https://example.com/o/r.git' },
      ])
      const startActions = stubWorkspaceStartActions()
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
        isWorkerOnline: () => false,
        isLocalWorkerFn: () => false,
        startActions,
      })
      openMenu()

      const newAgent = screen.getByRole('menuitem', { name: 'New Agent in example.com/o/r…', hidden: true })
      expect(newAgent).toBeDisabled()
      // The repository block stays usable: it copies text the browser already
      // holds, which needs no Worker at all. Read before the click below,
      // because a click on any item dismisses the whole menu.
      expect(screen.getByRole('menuitem', { name: 'Copy Repository Path', hidden: true })).not.toBeDisabled()
      expect(screen.getByRole('menuitem', { name: 'Copy Repository URL', hidden: true })).not.toBeDisabled()

      fireEvent.click(newAgent)
      expect(startActions.onNewAgentAt).not.toHaveBeenCalled()
    })

    // The no-target item means "follow the current tab context", so a
    // workspace that HAS a repository must never fall back to it: it would
    // start an agent on a machine the user never picked.
    it('never offers the no-target item once a repository exists', () => {
      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/leapmux' },
      ])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
        isWorkerOnline: () => false,
      })
      openMenu()

      expect(screen.queryByTestId('workspace-new-agent')).not.toBeInTheDocument()
      expect(screen.queryByTestId('workspace-new-terminal')).not.toBeInTheDocument()
      expect(screen.queryByTestId('workspace-new-browser')).not.toBeInTheDocument()
    })

    // The flat shape is the one repository a workspace has, rendered without a
    // submenu. It carried no stable selector after the menu was reorganized
    // around the repository, so every lookup fell back to a localized label.
    it('gives the flat repository items a stable selector of their own', () => {
      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/leapmux' },
      ])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
      })
      openMenu()

      expect(screen.getByTestId('workspace-repo-new-agent')).toBeInTheDocument()
      expect(screen.getByTestId('workspace-repo-new-terminal')).toBeInTheDocument()
      expect(screen.getByTestId('workspace-repo-new-browser')).toBeInTheDocument()
    })

    // Inside a `<For>` the id would be one per repository, which is a selector
    // nobody can predict; the submenu's own id is the way in there.
    it('drops that selector once the items move into per-repository submenus', () => {
      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/alpha' },
        { toplevel: '/home/me/beta' },
      ])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
      })
      openMenu()

      expect(screen.queryByTestId('workspace-repo-new-agent')).not.toBeInTheDocument()
    })

    // The other half: a workspace with NO checkout at all keeps the no-target
    // item, because a freshly created workspace has no tabs and that row most
    // needs a way in.
    it('keeps the no-target item for a workspace with no checkout', () => {
      const startActions = stubWorkspaceStartActions()
      renderMenu({
        isWorkerOnline: () => false,
        startActions,
      })
      openMenu()

      const item = screen.getByTestId('workspace-new-agent') as HTMLButtonElement
      expect(item.textContent).toBe('New Agent…')
      expect(item).not.toBeDisabled()
      fireEvent.click(item)
      expect(startActions.onNewAgentAt).toHaveBeenCalledWith({
        workspaceId: 'ws-1',
        workerId: '',
        workingDir: '',
      })
    })

    it('offers New Browser in both empty-workspace and per-repository menus', () => {
      const emptyActions = stubWorkspaceStartActions()
      renderMenu({ startActions: emptyActions })
      openMenu()
      const emptyBrowser = screen.getByTestId('workspace-new-browser')
      expect(emptyBrowser.textContent).toBe('New Browser…')
      fireEvent.click(emptyBrowser)
      expect(emptyActions.onNewBrowserAt).toHaveBeenCalledWith({
        workspaceId: 'ws-1',
        workerId: '',
        workingDir: '',
      })
      cleanup()

      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/leapmux', originUrl: 'https://example.com/o/r.git' },
      ])
      const repoActions = stubWorkspaceStartActions()
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
        startActions: repoActions,
      })
      openMenu()
      const repoBrowser = screen.getByTestId('workspace-repo-new-browser')
      expect(repoBrowser.textContent).toBe('New Browser in example.com/o/r…')
      fireEvent.click(repoBrowser)
      expect(repoActions.onNewBrowserAt).toHaveBeenCalledWith({
        workspaceId: 'ws-1',
        workerId: 'w1',
        workingDir: '/home/me/leapmux',
      })
    })
  })

  describe('the Repository block', () => {
    it('offers Copy repository URL only for a repository that has an origin', () => {
      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/leapmux' },
      ])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
        isLocalWorkerFn: () => false,
      })
      openMenu()

      const items = itemsOf('workspace-context-menu')
      expect(items).not.toContain('Copy Repository URL')
      expect(items).toContain('Copy Repository Path')
    })

    // Reveal opens the LOCAL file manager, so a remote worker's absolute path
    // either does not exist here or -- worse -- exists and is a different
    // directory. The PATH is still worth copying: pasting it into an ssh
    // session on the machine that has it is exactly the use.
    it('offers Reveal in file manager only for a LOCAL worker', () => {
      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/leapmux' },
      ])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
        isLocalWorkerFn: () => false,
      })
      openMenu()
      expect(itemsOf('workspace-context-menu')).not.toContain('Reveal in File Manager')

      cleanup()
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
        isLocalWorkerFn: () => true,
      })
      openMenu()
      expect(itemsOf('workspace-context-menu')).toContain('Reveal in File Manager')
    })

    it('copies the checkout path, not the origin URL, from Copy repository path', async () => {
      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/leapmux', originUrl: 'https://example.com/o/r.git' },
      ])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
        isLocalWorkerFn: () => false,
      })
      openMenu()
      fireEvent.click(screen.getByRole('menuitem', { name: 'Copy Repository Path', hidden: true }))

      await vi.waitFor(() => expect(copyTextMock).toHaveBeenCalledWith('/home/me/leapmux'))
    })

    it('stays available on an ARCHIVED workspace, because it mutates nothing', () => {
      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/leapmux', originUrl: 'https://example.com/o/r.git' },
      ])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
        isArchived: true,
        isLocalWorkerFn: () => false,
      })
      openMenu()

      // The read-only rows survive; the two that open a tab do not.
      const items = itemsOf('workspace-context-menu')
      expect(items).toContain('Copy Repository URL')
      expect(items).toContain('Copy Repository Path')
      expect(items).not.toContain('New Agent…')
      expect(items).not.toContain('New Terminal…')
      expect(items).not.toContain('New Browser…')
    })
  })

  describe('the info block', () => {
    it('reports the workspace, its section and its tab count', () => {
      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/leapmux' },
      ])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
      })
      openMenu()

      const info = screen.getByTestId('workspace-info-button')
      expect(info.textContent).toContain('gentle-amber-fox')
      expect(info.textContent).toContain('Workspaces')
      expect(info.textContent).toContain('leapmux')
    })

    it('omits the repository row when the workspace spans more than one', () => {
      const { store, tabs } = tabsAndStore([
        { toplevel: '/home/me/alpha' },
        { toplevel: '/home/me/beta' },
      ])
      renderMenu({
        getTabs: () => tabs,
        repoGitStore: store,
      })
      openMenu()

      expect(screen.getByTestId('workspace-info-button').textContent).not.toContain('Repository')
    })
  })

  // One representative for the six row menus. The other five wrappers forward
  // the same prop through the same two lines, and `DropdownMenu` owns
  // everything after -- covered in ~/components/common/DropdownMenu.test.tsx.
  it('opens from a right-click on the row it is given', () => {
    const row = document.createElement('div')
    document.body.append(row)
    renderMenu({
      contextMenuFor: () => row,
    })

    // Fake timers because the gesture defers the open by a tick -- see
    // `attachContextMenuGesture`, which opens after the platform's own
    // `contextmenu` so light-dismiss cannot eat the menu it just opened.
    vi.useFakeTimers()
    try {
      // The info block is the content that depends on the open state, so its presence is what says
      // the menu really opened rather than merely being mounted.
      expect(screen.queryByTestId('workspace-info-button')).not.toBeInTheDocument()
      row.dispatchEvent(new MouseEvent('contextmenu', {
        clientX: 10,
        clientY: 10,
        bubbles: true,
        cancelable: true,
      }))
      vi.runAllTimers()
      expect(screen.getByTestId('workspace-info-button')).toBeInTheDocument()
    }
    finally {
      vi.useRealTimers()
      row.remove()
    }
  })

  it('toggles Collapse All groups and Expand all groups when the workspace has places', () => {
    const { store, tabs } = tabsAndStore([
      { toplevel: '/home/me/alpha' },
      { toplevel: '/home/me/beta' },
    ])
    renderMenu({
      workspaceId: 'ws-collapse-toggle',
      getTabs: () => tabs,
      repoGitStore: store,
    })
    openMenu()

    const collapseBtn = screen.getByTestId('workspace-collapse-all-groups') as HTMLButtonElement
    const expandBtn = screen.getByTestId('workspace-expand-all-groups') as HTMLButtonElement
    expect(collapseBtn).not.toBeDisabled()
    expect(expandBtn).toBeDisabled()

    fireEvent.click(collapseBtn)
    openMenu()
    expect(screen.getByTestId('workspace-collapse-all-groups')).toBeDisabled()
    expect(screen.getByTestId('workspace-expand-all-groups')).not.toBeDisabled()

    fireEvent.click(screen.getByTestId('workspace-expand-all-groups'))
    openMenu()
    expect(screen.getByTestId('workspace-collapse-all-groups')).not.toBeDisabled()
    expect(screen.getByTestId('workspace-expand-all-groups')).toBeDisabled()
  })

  it('changes collapse state only for places with tabs when the workspace also has pinned places', () => {
    const path = '/checkout'
    const workspaceId = 'ws-mixed-pins'
    const { store, tabs } = tabsAndStore([
      { workerId: 'live-worker', toplevel: path },
    ])
    const pins = {
      forWorkspace: () => [
        {
          pinId: 'live-pin',
          workerId: 'live-worker',
          path,
          gitToplevel: path,
          state: 'ready',
        },
        {
          pinId: 'other-pin',
          workerId: 'other-worker',
          path,
          gitToplevel: path,
          state: 'ready',
        },
        {
          pinId: 'missing-pin',
          workerId: 'live-worker',
          path: '/missing',
          state: 'missing',
        },
      ],
    } as unknown as CheckoutPinsStore
    renderMenu({
      workspaceId,
      getTabs: () => tabs,
      repoGitStore: store,
    }, pins)
    openMenu()
    fireEvent.click(screen.getByTestId('workspace-collapse-all-groups'))
    expect(workspaceTreeCollapsed(workspaceId)).toEqual({ [checkoutPlaceKey('live-worker', path)]: true })
    openMenu()
    fireEvent.click(screen.getByTestId('workspace-expand-all-groups'))
    expect(workspaceTreeCollapsed(workspaceId)).toEqual({ [checkoutPlaceKey('live-worker', path)]: false })
  })

  it('targets offline worker pending place keys when toggling Collapse All groups', () => {
    const store = createRepoGitStore()
    const offlinePendingTab = {
      type: TabType.AGENT,
      id: 'pending-offline-1',
      title: 'Offline agent',
      workerId: 'w-offline',
      tileId: 'tile-1',
      position: '0',
    } as Tab
    renderMenu({
      workspaceId: 'ws-offline-collapse',
      getTabs: () => [offlinePendingTab],
      repoGitStore: store,
      isWorkerOnline: () => false,
    })
    openMenu()

    fireEvent.click(screen.getByTestId('workspace-collapse-all-groups'))
    expect(isWorkspaceTreeRowCollapsed('ws-offline-collapse', 'pending\0offline\0w-offline')).toBe(true)
  })

  it('targets diagnostic pending place keys when resolvePendingReason is provided', () => {
    const store = createRepoGitStore()
    const mismatchTab = {
      type: TabType.AGENT,
      id: 'pending-mismatch-1',
      title: 'Outdated agent',
      workerId: 'w-outdated',
      tileId: 'tile-1',
      position: '0',
    } as Tab
    renderMenu({
      workspaceId: 'ws-diag-collapse',
      getTabs: () => [mismatchTab],
      repoGitStore: store,
      isWorkerOnline: () => true,
      resolvePendingReason: () => 'version_mismatch',
    })
    openMenu()

    fireEvent.click(screen.getByTestId('workspace-collapse-all-groups'))
    expect(isWorkspaceTreeRowCollapsed('ws-diag-collapse', 'pending\0version_mismatch\0w-outdated')).toBe(true)
  })

  it.each([
    [false, 'Pin Workspace', true],
    [true, 'Unpin Workspace', false],
  ])('changes the pin of a workspace (pinned: %s)', (isPinned, label, next) => {
    const onSetPinned = vi.fn()
    renderMenu({ isPinned, onSetPinned })
    openMenu()
    expect(screen.getByTestId('workspace-set-pinned')).toHaveTextContent(label)
    fireEvent.click(screen.getByTestId('workspace-set-pinned'))
    expect(onSetPinned).toHaveBeenCalledExactlyOnceWith(next)
  })

  it('offers no pin in the archive', () => {
    renderMenu({ isArchived: true })
    openMenu()
    expect(screen.queryByTestId('workspace-set-pinned')).toBeNull()
  })

  describe('a workspace that shares its row with its only place', () => {
    it('has the whole menu of the checkout in a submenu, and no group items', () => {
      const { store, tabs } = tabsAndStore([{ toplevel: '/home/me/leapmux' }])
      const branchActions = stubBranchRefActions()
      renderMenu({ getTabs: () => tabs, repoGitStore: store, branchActions, startActions: stubWorkspaceStartActions() })
      expect(screen.queryByTestId('workspace-checkout-menu')).toBeNull()
      openMenu()
      expect(screen.queryByTestId('workspace-collapse-all-groups')).toBeNull()
      expect(screen.queryByTestId('workspace-expand-all-groups')).toBeNull()
      expect(screen.queryByTestId('workspace-folder-menu')).toBeNull()
      const labels = itemsOf('workspace-context-menu')
      const checkout = labels.indexOf('Checkout')
      expect(checkout).toBeGreaterThan(labels.indexOf('Copy Repository Path'))
      expect(labels.indexOf('Pin Workspace')).toBeGreaterThan(checkout)

      fireEvent.click(screen.getByTestId('workspace-checkout-menu'))
      expect(labels).toEqual(expect.arrayContaining(['Switch to Branch…', 'Create New Branch…', 'Create New Worktree…', 'Delete Branch…']))
      // The checkout is the only place, so there is nothing to move it away from.
      expect(labels).not.toContain('Move Checkout to New Workspace')
      fireEvent.click(screen.getByText('Switch to Branch…'))
      expect(branchActions.onChangeBranch).toHaveBeenCalledWith(expect.objectContaining({ workspaceId: 'ws-1', gitToplevel: '/home/me/leapmux' }), expect.anything())
    })

    it.each([
      ['Pin Checkout', undefined],
      ['Unpin', 'pin-1'],
    ])('offers %s and the repository in the submenu of the checkout', (label, pinId) => {
      const path = '/home/me/leapmux'
      const { store, tabs } = tabsAndStore([{ toplevel: path }])
      const preparePin = vi.fn(async () => ({ kind: 'committed' }))
      const pins = {
        forWorkspace: () => pinId
          ? [{ pinId, workerId: 'w1', path, gitToplevel: path, state: 'ready' }]
          : [],
        ready: () => true,
        captureAccount: () => () => true,
        preparePin,
      } as unknown as CheckoutPinsStore
      renderMenu({ getTabs: () => tabs, repoGitStore: store, branchActions: stubBranchRefActions(), startActions: stubWorkspaceStartActions() }, pins)
      openMenu()
      fireEvent.click(screen.getByTestId('workspace-checkout-menu'))
      // Only the submenu, because the menu around it has a block for the repository also.
      const labels = itemsOf('branch-context-menu')
      expect(labels).toContain(label)
      expect(labels).toContain('Copy Repository Path')
      if (!pinId) {
        fireEvent.click(screen.getByText(label))
        expect(preparePin).toHaveBeenCalledExactlyOnceWith('ws-1', 'w1', path)
      }
    })

    it('has the menu of a pinned checkout without a tab', () => {
      const path = '/home/me/leapmux'
      const { store } = tabsAndStore([])
      const pins = {
        forWorkspace: () => [{ pinId: 'pin-1', workerId: 'w1', path, gitToplevel: path, branchName: 'main', state: 'ready' }],
        ready: () => true,
      } as unknown as CheckoutPinsStore
      renderMenu({ getTabs: () => [], repoGitStore: store, branchActions: stubBranchRefActions(), startActions: stubWorkspaceStartActions() }, pins)
      openMenu()
      fireEvent.click(screen.getByTestId('workspace-checkout-menu'))
      expect(itemsOf('branch-context-menu')).toEqual(expect.arrayContaining(['New Tab Here', 'Inspect Changes', 'Unpin', 'Switch to Branch…', 'Copy Repository Path']))
    })

    it('has the menu of the folder for a folder without a repository, also in the archive', () => {
      const folder = [{ id: 'a', type: TabType.AGENT, workspaceId: 'ws-1', workerId: 'w1', workingDir: '/data/scratch/x', scratchId: 'x' } as Tab]
      renderMenu({ getTabs: () => folder, isArchived: true })
      openMenu()
      expect(screen.queryByTestId('workspace-checkout-menu')).toBeNull()
      fireEvent.click(screen.getByTestId('workspace-folder-menu'))
      fireEvent.click(screen.getByTestId('folder-copy-path'))
      expect(copyTextMock).toHaveBeenCalledWith('/data/scratch/x')
    })

    it('has no submenu with two places', () => {
      const { store, tabs } = tabsAndStore([{ toplevel: '/home/me/a' }, { toplevel: '/home/me/b' }])
      renderMenu({ getTabs: () => tabs, repoGitStore: store, branchActions: stubBranchRefActions() })
      openMenu()
      expect(screen.queryByTestId('workspace-checkout-menu')).toBeNull()
      expect(screen.queryByTestId('workspace-folder-menu')).toBeNull()
      expect(screen.getByTestId('workspace-collapse-all-groups')).toBeInTheDocument()
    })
  })
})
