import type { CheckoutTabActions } from './BranchContextMenu'
import type { WorkerBrowserInfo } from '~/stores/workerBrowserInfo.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workerAgent, workerTerminal } from '~/api/workerRpc'
import { ContextSelectionComposer } from '~/components/common/ContextSelectionActions'
import { WorkerRegistryProvider } from '~/context/WorkerRegistryContext'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { WorkerSchema } from '~/generated/proto/leapmux/v1/worker_pb'
import { AvailableProvidersContext, createAvailableProvidersStore } from '~/hooks/useAvailableProviders'
import { GitMode } from '~/hooks/useGitModeState'
import { stubBranchMenuActions } from '~/test-support/branchMenu'
import { withPreferences } from '~/test-support/preferencesProvider'
import { availableProvidersResponse } from '~/test-support/workerRpcMocks'
import { BranchContextMenu } from './BranchContextMenu'

// Children contract: BranchContextMenu wraps a DropdownMenu with the three
// change items, the delete item, and the shared new-tab sections. DropdownMenu
// owns the popover open/close lifecycle; each item click closes the menu
// via DropdownMenu's own onClick → hidePopover wiring.

vi.mock('~/api/workerRpc', () => ({
  workerAgent: {
    listAvailableProviders: vi.fn(async () => availableProvidersResponse([AgentProvider.CLAUDE_CODE, AgentProvider.CODEX])),
  },
  workerTerminal: {
    listAvailableShells: vi.fn(async () => ({
      shells: ['/bin/zsh', '/bin/bash'],
      defaultShell: '/bin/zsh',
    })),
  },
}))

const browserInfoById = vi.hoisted(() => new Map<string, WorkerBrowserInfo>())
const readBrowserInfo = vi.hoisted(() => vi.fn((workerId: string) => browserInfoById.get(workerId)))
vi.mock('~/stores/workerBrowserInfo.store', () => ({
  workerBrowserInfoStore: { browserInfo: readBrowserInfo },
}))

const listProviders = workerAgent.listAvailableProviders as unknown as ReturnType<typeof vi.fn>
const listShells = workerTerminal.listAvailableShells as unknown as ReturnType<typeof vi.fn>

// The Popover API stubs come from `vitest.setup.ts`, and this suite needs THOSE
// rather than bare `vi.fn()` replacements: they dispatch the `toggle` event and
// answer `:popover-open`, which is how the menu learns that it opened -- and the
// two worker-list fetches below depend on exactly that.

beforeEach(() => {
  vi.clearAllMocks()
  browserInfoById.clear()
})

function renderMenu(disabledReason?: string, isWorktree = false) {
  const actions = stubBranchMenuActions()
  const result = render(() => (
    <BranchContextMenu
      isWorktree={isWorktree}
      workerId="w-1"
      actions={actions}
      newTabActions={actions}
      {...(disabledReason !== undefined
        ? { disabledReason }
        : {})}
    />
  ))
  // Before the menu opens, the only button rendered is the trigger.
  const trigger = screen.getByRole('button')
  return { actions, trigger, ...result }
}

/**
 * The `<button>` of the item labelled `label`.
 *
 * Not `getByText` alone: the two dialog items wrap their label in
 * `DropdownMenuItemContent`'s clipping span, and a shell item wraps its path in
 * `<code>`, so the text node's own element is not the control.
 */
function menuItem(label: string): HTMLElement {
  const el = screen.getByText(label).closest('button')
  expect(el).not.toBeNull()
  return el!
}

/** Open the menu and let the two on-open list fetches settle. */
/**
 * Click one item, reopening the menu first when a previous click dismissed it.
 *
 * The items mount only while the menu is open, so a test that picks several in
 * a row has to reopen between them -- which is what a user does too.
 */
async function clickItem(trigger: HTMLElement, label: string) {
  if (!screen.queryByText(label))
    await fireEvent.click(trigger)
  await fireEvent.click(screen.getByText(label))
}

async function openMenu(trigger: HTMLElement) {
  await fireEvent.click(trigger)
  // Both list hooks resolve on a microtask; flush it so the provider row and
  // the shell items are in the DOM before the assertions run.
  await Promise.resolve()
  await Promise.resolve()
}

describe('BranchContextMenu', () => {
  describe('the tabs of the checkout', () => {
    function renderTabActions(tabActions?: CheckoutTabActions) {
      render(() => <BranchContextMenu isWorktree workerId="w-1" actions={stubBranchMenuActions()} tabActions={tabActions} />)
      fireEvent.click(screen.getByRole('button'))
    }

    it('can move to a new workspace or be archived', () => {
      const tabActions = { onMoveToNewWorkspace: vi.fn(), onArchiveTabs: vi.fn() }
      renderTabActions(tabActions)
      fireEvent.click(menuItem('Move Checkout to New Workspace'))
      expect(tabActions.onMoveToNewWorkspace).toHaveBeenCalledOnce()
      fireEvent.click(menuItem('Archive Checkout Tabs…'))
      expect(tabActions.onArchiveTabs).toHaveBeenCalledOnce()
    })

    it('have no such item when the workspace holds nothing else', () => {
      renderTabActions()
      expect(screen.queryByTestId('branch-move-to-new-workspace')).toBeNull()
      expect(screen.queryByTestId('branch-archive-tabs')).toBeNull()
    })

    it('stay where they are while this browser cannot create a workspace', () => {
      const tabActions = { onMoveToNewWorkspace: vi.fn(), onArchiveTabs: vi.fn(), blockedReason: 'No key.' }
      renderTabActions(tabActions)
      expect(menuItem('Move Checkout to New Workspace')).toBeDisabled()
      expect(menuItem('Archive Checkout Tabs…')).toBeDisabled()
    })
  })

  it('mounts provider buttons only while the branch menu is open', async () => {
    render(() => {
      const store = createAvailableProvidersStore()
      void store.refresh('w-1')
      const actions = stubBranchMenuActions()
      return (
        <AvailableProvidersContext.Provider value={store}>
          <BranchContextMenu workerId="w-1" isWorktree={false} actions={actions} newTabActions={actions} />
        </AvailableProvidersContext.Provider>
      )
    })
    await waitFor(() => expect(listProviders).toHaveBeenCalledOnce())
    const trigger = screen.getByRole('button')
    const providerButton = () => screen.queryByTestId(`menu-new-agent-${AgentProvider.CODEX}`)
    expect(providerButton()).toBeNull()
    await openMenu(trigger)
    expect(providerButton()).toBeInTheDocument()
    await fireEvent.click(trigger)
    expect(providerButton()).toBeNull()
  })

  // One item per git mode, so the label the user picks states the radio they
  // then see. A single "Change Branch..." made the mode invisible until the
  // dialog opened.
  describe('the three change items', () => {
    const cases = [
      ['Switch to Branch…', GitMode.SwitchBranch],
      ['Create New Branch…', GitMode.CreateBranch],
      ['Create New Worktree…', GitMode.CreateWorktree],
    ] as const

    for (const [label, mode] of cases) {
      it(`fires onChangeBranch with its own mode from ${label}`, async () => {
        const { actions, trigger } = renderMenu()
        await fireEvent.click(trigger)
        await fireEvent.click(screen.getByText(label))
        expect(actions.onChangeBranch).toHaveBeenCalledTimes(1)
        expect(actions.onChangeBranch).toHaveBeenCalledWith(mode)
        expect(actions.onDeleteBranch).not.toHaveBeenCalled()
      })
    }

    it('offers no undifferentiated "Change Branch..." item', async () => {
      const { trigger } = renderMenu()
      await fireEvent.click(trigger)
      expect(screen.queryByText('Change Branch...')).toBeNull()
    })
  })

  it('fires onDeleteBranch when Delete Branch... is clicked', async () => {
    const { actions, trigger } = renderMenu()
    await fireEvent.click(trigger)
    await fireEvent.click(screen.getByText('Delete Branch…'))
    expect(actions.onDeleteBranch).toHaveBeenCalledTimes(1)
    expect(actions.onChangeBranch).not.toHaveBeenCalled()
  })

  // The DELETE item states what it destroys. On a worktree row it removes a
  // whole directory, and "Delete Branch..." there is how a user destroys a
  // directory they meant to keep. The CHANGE items keep their names on both,
  // because a worktree has a branch checked out and the dialog still changes
  // that branch.
  describe('on a worktree row', () => {
    it.each([
      { isWorktree: true, deleteKind: 'Worktree', text: 'Worktree @../retry (branch retry\\_update)' },
      { isWorktree: false, deleteKind: 'Branch', text: 'Branch retry\\_update at @../retry' },
    ])('separates Mention from creation and deletion for a $deleteKind', async ({ isWorktree, deleteKind, text }) => {
      const insert = vi.fn(() => true)
      const resolve = vi.fn(() => ({
        title: 'Checkout agent',
        insert,
        formatSourcePath: () => '../retry',
      }))
      const actions = stubBranchMenuActions()
      const { container } = render(withPreferences(() => (
        <ContextSelectionComposer.Provider value={resolve}>
          <BranchContextMenu
            workerId="w-1"
            branchName="retry_update"
            checkoutPath="/checkouts/retry"
            isWorktree={isWorktree}
            actions={actions}
            newTabActions={actions}
            repository={() => ({
              workerId: 'w-1',
              gitToplevel: '/checkouts/retry',
              originUrl: '',
              isLocal: false,
            })}
          />
        </ContextSelectionComposer.Provider>
      )))
      await openMenu(screen.getByRole('button'))

      const items = Array.from(container.querySelector('menu')!.children, item =>
        item.tagName === 'HR'
          ? 'divider'
          : item.textContent?.trim())
      expect(items.slice(0, 7)).toEqual([
        'Switch to Branch…',
        'Create New Branch…',
        'Create New Worktree…',
        'divider',
        'Mention in Chat',
        'divider',
        `Delete ${deleteKind}…`,
      ])
      expect(items.some(item => /^(?:Quote|Copy|Paste) (?:branch|worktree) reference$/.test(item ?? ''))).toBe(false)
      const repositoryHeading = items.indexOf('Repository')
      expect(repositoryHeading).toBeGreaterThanOrEqual(0)
      expect(items.slice(repositoryHeading, repositoryHeading + 3)).toEqual([
        'Repository',
        'Mention in Chat',
        'Copy Repository Path',
      ])
      expect(items.filter(item => item === 'Mention in Chat')).toHaveLength(2)
      fireEvent.click(screen.getByTestId('branch-mention-button'))
      expect(resolve).toHaveBeenCalledWith({ workerId: 'w-1', gitToplevel: '/checkouts/retry' })
      expect(insert).toHaveBeenCalledExactlyOnceWith(text, 'inline')

      await openMenu(screen.getByRole('button'))
      fireEvent.click(screen.getByTestId('repository-mention-button'))
      expect(insert).toHaveBeenNthCalledWith(2, 'Repository @../retry', 'inline')
    })

    it('labels the delete item after the worktree', async () => {
      const { trigger } = renderMenu(undefined, true)
      await fireEvent.click(trigger)

      expect(screen.getByText('Delete Worktree…')).toBeInTheDocument()
      expect(screen.queryByText('Delete Branch…')).toBeNull()
      expect(screen.getByText('Switch to Branch…')).toBeInTheDocument()
      expect(screen.getByText('Create New Worktree…')).toBeInTheDocument()
    })

    it('fires onDeleteBranch from the renamed item', async () => {
      const { actions, trigger } = renderMenu(undefined, true)
      await fireEvent.click(trigger)
      await fireEvent.click(screen.getByText('Delete Worktree…'))

      expect(actions.onDeleteBranch).toHaveBeenCalledTimes(1)
      expect(actions.onChangeBranch).not.toHaveBeenCalled()
    })

    it('still disables every item when the worker is offline', async () => {
      const { trigger } = renderMenu('Worker "mac-mini" is offline', true)
      await openMenu(trigger)

      for (const label of [
        'Switch to Branch…',
        'Create New Branch…',
        'Create New Worktree…',
        'Delete Worktree…',
        'New Agent…',
        'New Terminal…',
      ])
        expect(menuItem(label)).toBeDisabled()
    })
  })

  // The new-tab sections open an agent or a terminal on THIS branch's checkout.
  // They are the same block the tab bar renders, so the two menus cannot offer
  // different actions.
  describe('the Agents and Terminals sections', () => {
    it('asks for nothing until the menu opens', () => {
      renderMenu()
      expect(listProviders).not.toHaveBeenCalled()
      expect(listShells).not.toHaveBeenCalled()
    })

    it('lists the BRANCH worker\'s providers and shells once it opens', async () => {
      const { trigger } = renderMenu()
      await openMenu(trigger)

      expect(listProviders).toHaveBeenCalledWith('w-1', {}, expect.anything())
      expect(listShells).toHaveBeenCalledWith('w-1')
      expect(screen.getByTestId(`menu-new-agent-${AgentProvider.CLAUDE_CODE}`)).toBeInTheDocument()
      expect(screen.getByText('/bin/zsh')).toBeInTheDocument()
      expect(screen.getByText('/bin/bash')).toBeInTheDocument()
    })

    // The two halves of this menu do different kinds of thing -- one changes
    // branch state, the other opens a tab -- so a rule divides them. Asserted
    // on the ORDER rather than on a count of `<hr>`, because the block below
    // carries a rule of its own between Agents and Terminals.
    it('divides the branch actions from the new-tab sections with one rule', async () => {
      const { trigger } = renderMenu()
      await openMenu(trigger)

      const header = screen.getByText('Agents')
      const rows = Array.from(header.parentElement!.children)
      const deleteIdx = rows.findIndex(el => el.contains(menuItem('Delete Branch…')))
      const headerIdx = rows.indexOf(header)
      expect(deleteIdx).toBeGreaterThanOrEqual(0)
      expect(rows.slice(deleteIdx + 1, headerIdx).map(el => el.tagName)).toEqual(['HR'])
    })

    it('opens the clicked provider immediately', async () => {
      const { actions, trigger } = renderMenu()
      await openMenu(trigger)
      await fireEvent.click(screen.getByTestId(`menu-new-agent-${AgentProvider.CODEX}`))

      expect(actions.onNewAgent).toHaveBeenCalledTimes(1)
      expect(actions.onNewAgent).toHaveBeenCalledWith(AgentProvider.CODEX)
      expect(actions.onNewAgentAdvanced).not.toHaveBeenCalled()
    })

    it('opens the clicked shell immediately', async () => {
      const { actions, trigger } = renderMenu()
      await openMenu(trigger)
      await fireEvent.click(screen.getByText('/bin/bash'))

      expect(actions.onNewTerminalWithShell).toHaveBeenCalledTimes(1)
      expect(actions.onNewTerminalWithShell).toHaveBeenCalledWith('/bin/bash')
    })

    it('routes the two dialog items to their own actions', async () => {
      const { actions, trigger } = renderMenu()
      await openMenu(trigger)
      await clickItem(trigger, 'New Agent…')
      await clickItem(trigger, 'New Terminal…')

      expect(actions.onNewAgentAdvanced).toHaveBeenCalledTimes(1)
      expect(actions.onNewTerminalAdvanced).toHaveBeenCalledTimes(1)
    })

    // The shortcut opens a dialog for the CURRENT tab context, not for this
    // branch, so stating a key here would state one that does something else.
    it('shows no keyboard-shortcut hint on the dialog items', async () => {
      const { trigger } = renderMenu()
      await openMenu(trigger)

      const item = screen.getByText('New Agent…').closest('button')
      expect(item?.textContent).toBe('New Agent…')
    })
  })

  describe('the Browser section', () => {
    it('opens a Browser tab through the action bound to this branch', async () => {
      const { actions, trigger } = renderMenu()
      await openMenu(trigger)
      await fireEvent.click(screen.getByTestId('menu-new-browser'))

      expect(actions.onNewBrowser).toHaveBeenCalledTimes(1)
      expect(actions.onNewAgentAdvanced).not.toHaveBeenCalled()
    })

    // The menu states whether the BRANCH's Worker can run a browser, which is
    // a different machine from the active tab's whenever the row is elsewhere.
    it('disables the item with the reason that the branch Worker reports', async () => {
      browserInfoById.set('w-1', { browserAvailable: false, browserEnabled: true, browserReason: 'No browser on w-1.' })
      browserInfoById.set('w-2', { browserAvailable: true, browserEnabled: true })
      const { actions, trigger } = renderMenu()
      await openMenu(trigger)

      const item = screen.getByTestId('menu-new-browser')
      expect(item).toBeDisabled()
      expect(document.getElementById(item.getAttribute('aria-describedby')!)?.textContent).toBe('No browser on w-1.')
      await fireEvent.click(item)
      expect(actions.onNewBrowser).not.toHaveBeenCalled()
    })

    it('reads no system info until the menu opens', () => {
      renderMenu()
      expect(readBrowserInfo).not.toHaveBeenCalled()
    })

    it('keeps the Browser item enabled when another online Worker can host a browser', async () => {
      browserInfoById.set('w-1', { browserAvailable: false, browserEnabled: true, browserReason: 'No browser on w-1.' })
      browserInfoById.set('w-2', { browserAvailable: true, browserEnabled: true })
      const actions = stubBranchMenuActions()
      const workers = [
        create(WorkerSchema, { id: 'w-1', online: true }),
        create(WorkerSchema, { id: 'w-2', online: true }),
      ]
      render(() => (
        <WorkerRegistryProvider
          registry={{
            workers: () => workers,
            sshGatewayWorkers: () => [],
            loaded: () => true,
            error: () => null,
            refetch: async () => {},
            openRegisterWorker: () => {},
            openConnectSsh: () => {},
          }}
        >
          <BranchContextMenu
            isWorktree={false}
            workerId="w-1"
            actions={actions}
            newTabActions={actions}
          />
        </WorkerRegistryProvider>
      ))
      await openMenu(screen.getByRole('button'))
      const item = screen.getByTestId('menu-new-browser')
      expect(item).toBeEnabled()
      await fireEvent.click(item)
      expect(actions.onNewBrowser).toHaveBeenCalledTimes(1)
    })
  })

  // The offline restriction. Every item stays VISIBLE and disabled rather than
  // disappearing, because a row that silently loses its menu reads as a bug while
  // a dimmed item that states a reason says which machine to bring back.
  //
  // Native `disabled` is deliberate: the dimming and not-allowed cursor come from
  // oat's global `:disabled` rule, which every other menu in the app relies on.
  // The cost is that a disabled button leaves the focus order, so the tooltip
  // opens only under a pointer -- see the note on disabledReason.
  describe('when the worker is offline', () => {
    const reason = 'Worker "mac-mini" is offline'

    it('disables every item and describes it with the reason', async () => {
      const { trigger } = renderMenu(reason)
      await openMenu(trigger)
      for (const label of [
        'Switch to Branch…',
        'Create New Branch…',
        'Create New Worktree…',
        'Delete Branch…',
        'New Agent…',
        'New Terminal…',
        '/bin/zsh',
      ]) {
        const item = menuItem(label)
        expect(item).toBeDisabled()
        // Through the Tooltip's offscreen description, not `title`. A reason
        // this long on `title` BECAME the item's accessible name, so a screen
        // reader announced it in place of "Switch to branch...".
        expect(item).not.toHaveAttribute('title')
        const describedBy = item.getAttribute('aria-describedby')
        expect(describedBy).toBeTruthy()
        expect(document.getElementById(describedBy!)?.textContent).toBe(reason)
      }
    })

    it('disables the provider glyphs too', async () => {
      const { trigger } = renderMenu(reason)
      await openMenu(trigger)
      expect(screen.getByTestId(`menu-new-agent-${AgentProvider.CLAUDE_CODE}`)).toBeDisabled()
    })

    it('disables the Browser item with the same reason', async () => {
      browserInfoById.set('w-1', { browserAvailable: true, browserEnabled: true })
      const { trigger } = renderMenu(reason)
      await openMenu(trigger)
      const item = screen.getByTestId('menu-new-browser')
      expect(item).toBeDisabled()
      expect(document.getElementById(item.getAttribute('aria-describedby')!)?.textContent).toBe(reason)
    })

    it('fires no action while disabled', async () => {
      const { actions, trigger } = renderMenu(reason)
      await openMenu(trigger)
      await clickItem(trigger, 'Switch to Branch…')
      await clickItem(trigger, 'Delete Branch…')
      await clickItem(trigger, 'New Agent…')
      if (!screen.queryByTestId(`menu-new-agent-${AgentProvider.CODEX}`))
        await fireEvent.click(trigger)
      await fireEvent.click(screen.getByTestId(`menu-new-agent-${AgentProvider.CODEX}`))
      expect(actions.onChangeBranch).not.toHaveBeenCalled()
      expect(actions.onDeleteBranch).not.toHaveBeenCalled()
      expect(actions.onNewAgentAdvanced).not.toHaveBeenCalled()
      expect(actions.onNewAgent).not.toHaveBeenCalled()
    })

    it('leaves every item enabled when no reason is given', async () => {
      const { trigger } = renderMenu()
      await openMenu(trigger)
      for (const label of [
        'Switch to Branch…',
        'Create New Branch…',
        'Create New Worktree…',
        'Delete Branch…',
        'New Agent…',
        'New Terminal…',
      ])
        expect(menuItem(label)).toBeEnabled()
    })

    it('disables only branch mutations when branchMutationDisabledReason is set', async () => {
      const actions = stubBranchMenuActions()
      render(withPreferences(() => (
        <BranchContextMenu
          workerId="w-1"
          isWorktree={false}
          branchMutationDisabledReason="Repository has no commits yet"
          actions={actions}
          newTabActions={actions}
          repository={() => ({
            workerId: 'w-1',
            gitToplevel: '/checkouts/empty-repo',
            originUrl: '',
            isLocal: false,
          })}
        />
      )))
      await openMenu(screen.getByRole('button'))

      for (const label of [
        'Switch to Branch…',
        'Create New Branch…',
        'Create New Worktree…',
        'Delete Branch…',
      ])
        expect(menuItem(label)).toBeDisabled()

      for (const label of [
        'New Agent…',
        'New Terminal…',
        'Copy Repository Path',
      ])
        expect(menuItem(label)).toBeEnabled()
    })
  })

  describe('with a custom trigger', () => {
    it('renders the custom trigger instead of the kebab', () => {
      render(() => (
        <BranchContextMenu
          isWorktree={false}
          workerId="w-1"
          actions={stubBranchMenuActions()}
          trigger={triggerProps => (
            <button data-testid="custom-trigger" {...triggerProps}>
              main
            </button>
          )}
        />
      ))

      // The custom trigger renders, not the kebab.
      expect(screen.getByTestId('custom-trigger')).toBeInTheDocument()
      expect(screen.getByText('main')).toBeInTheDocument()
    })

    it('fires onChangeBranch via the custom trigger opening the menu', async () => {
      const actions = stubBranchMenuActions()
      render(() => (
        <BranchContextMenu
          isWorktree={false}
          workerId="w-1"
          actions={actions}
          trigger={triggerProps => (
            <button data-testid="custom-trigger" {...triggerProps}>
              main
            </button>
          )}
        />
      ))

      await fireEvent.click(screen.getByTestId('custom-trigger'))
      await fireEvent.click(screen.getByText('Switch to Branch…'))
      expect(actions.onChangeBranch).toHaveBeenCalledWith(GitMode.SwitchBranch)
    })
  })
})

// The `Repository` section acts on the checkout the branch sits in. It is the
// same block the workspace row menu and the repository row menu render, so a
// user learns it once and knows all three.
describe('BranchContextMenu repository section', () => {
  function renderWithRepository(overrides: Partial<{ isLocal: boolean, originUrl: string, disabledReason: string }> = {}) {
    const actions = stubBranchMenuActions()
    const result = render(withPreferences(() => (
      <BranchContextMenu
        isWorktree={false}
        workerId="w-1"
        actions={actions}
        newTabActions={actions}
        {...(overrides.disabledReason !== undefined
          ? { disabledReason: overrides.disabledReason }
          : {})}
        repository={() => ({
          gitToplevel: '/home/me/leapmux',
          originUrl: overrides.originUrl ?? 'https://example.com/o/r.git',
          isLocal: overrides.isLocal ?? false,
        })}
      />
    )))
    return {
      ...result,
      trigger: screen.getByRole('button'),
    }
  }

  it('is absent until the menu opens', () => {
    renderWithRepository()

    expect(screen.queryByText('Repository')).not.toBeInTheDocument()
  })

  it('appears AFTER the Browser section, so nothing above it moved', async () => {
    const { trigger } = renderWithRepository()
    await openMenu(trigger)

    // The headers alone: the Browser ITEM spells its section's name too.
    const headers = screen.getAllByText(/^(?:Agents|Terminals|Browser|Repository)$/, { selector: 'li' }).map(el => el.textContent)
    expect(headers).toEqual([
      'Agents',
      'Terminals',
      'Browser',
      'Repository',
    ])
  })

  // Every item of it either copies text the browser already holds or acts on
  // THIS machine, so an offline Worker leaves all of it usable while it
  // disables everything above.
  it('stays usable while an offline Worker disables the rest', async () => {
    const { trigger } = renderWithRepository({ disabledReason: 'Worker "mac-mini" is offline' })
    await openMenu(trigger)

    expect(menuItem('New Agent…')).toBeDisabled()
    expect(menuItem('Copy Repository Path')).not.toBeDisabled()
    expect(menuItem('Copy Repository URL')).not.toBeDisabled()
  })

  it('offers the local-only rows only for a checkout on THIS machine', async () => {
    const { trigger, unmount } = renderWithRepository({ isLocal: false })
    await openMenu(trigger)
    expect(screen.queryByText('Reveal in File Manager')).not.toBeInTheDocument()
    unmount()

    const local = renderWithRepository({ isLocal: true })
    await openMenu(local.trigger)
    expect(screen.getByText('Reveal in File Manager')).toBeInTheDocument()
  })

  // The two composer surfaces render this menu with a branch and a Worker but
  // no repository, and neither should have to stand up a preference store to
  // show a branch menu.
  it('renders no section at all when no repository is supplied', async () => {
    const actions = stubBranchMenuActions()
    render(() => (
      <BranchContextMenu isWorktree={false} workerId="w-1" actions={actions} newTabActions={actions} />
    ))
    await openMenu(screen.getByRole('button'))

    expect(screen.queryByText('Repository')).not.toBeInTheDocument()
    expect(screen.getByText('Agents')).toBeInTheDocument()
  })
})
