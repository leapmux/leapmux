import type { Locator, Page } from '@playwright/test'
import type { ListSectionsResponse } from '../../src/generated/proto/leapmux/v1/section_pb'
import { basename } from 'node:path'
import { expect } from '@playwright/test'
import { deferred } from '~/test-support/async'
import { frontendRoot } from '~/test-support/sourceTree'
import { test } from './fixtures'
import { callHub, openAgentViaAPI, trackCreatedWorkspaces } from './helpers/api'
import { withCleanup } from './helpers/cleanup'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { retryUntilPass } from './helpers/retryUntilPass'
import { activeWorkspaceId, activeWorkspaceRow, archiveWorkspaceViaUI, clickRowMenuItem, expectPrimaryDirectory, openRowMenu, openStartLauncher, setWorkingDir, sidebarSectionHeader, visibleLauncher, visibleOnly, waitForWorker, waitForWorkspaceReady, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { createUserEventsHold } from './helpers/userEventsHold'
import { listTabsForWorkspace } from './helpers/workerTabs'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'
import { createGitRepo } from './helpers/worktree'

/**
 * The menu in the section header.
 *
 * The item SET is unit-tested in `WorkspaceSectionMenu.test.tsx`. What needs a
 * real browser is what jsdom cannot answer: that the trigger renders while the
 * section is COLLAPSED (the archived section ships closed, and its menu is the
 * only route to the bulk operations), that a repository row really pre-fills
 * the launcher against a live worker, and that Collapse All touches one section's
 * rows and no other's.
 *
 * Fixed-label menu lookups use `exact`. The creation item accepts its shortcut
 * suffix through a label-prefix expression. Playwright matches an
 * accessible name by SUBSTRING otherwise, and this menu holds items whose names
 * contain one another ("Unarchive all" inside "Archive", "New Workspace"
 * beside a repository row).
 */

function sectionMenuTrigger(page: Page, slug: string): Locator {
  return page.locator(`[data-testid="sidebar-section-menu-${slug}"]:visible`).first()
}

function sectionMenuPopover(page: Page, slug: string): Locator {
  return page.locator(`[data-testid="sidebar-section-menu-${slug}-popover"]`)
}

/**
 * Open one section's menu, idempotently.
 *
 * Through the shared `openRowMenu`, which already retries the open as one unit
 * because the sidebar re-renders on workspace, worker and todo changes. It
 * takes `null` for the row: a section header's trigger is always painted, so
 * there is nothing to hover first.
 */
async function openSectionMenu(page: Page, slug: string, anyItem: string | Locator): Promise<Locator> {
  const popover = sectionMenuPopover(page, slug)
  const item = typeof anyItem === 'string'
    ? popover.getByRole('menuitem', { name: anyItem, exact: true })
    : anyItem
  await openRowMenu(null, sectionMenuTrigger(page, slug), item)
  return popover
}

/** Open a section's menu and click one of its items, retried TOGETHER. */
async function clickSectionMenuItem(page: Page, slug: string, itemName: string) {
  const item = sectionMenuPopover(page, slug).getByRole('menuitem', { name: itemName, exact: true })
  await clickRowMenuItem(null, sectionMenuTrigger(page, slug), item)
}

test.describe('sidebar section menu', () => {
  test('a repository row opens the launcher without a workspace at its checkout', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const repo = createGitRepo(leapmuxServer.dataDir, 'start-here')
    const workspaces = await trackCreatedWorkspaces(leapmuxServer.hubUrl, leapmuxServer.adminToken)
    // An agent in a repository, so the section's tabs carry a git toplevel the menu can offer.
    await openAgentViaAPI(leapmuxServer, authenticatedWorkspace.workspaceId, repo)
    await page.reload()
    await expect(workspaceRow(page, authenticatedWorkspace.workspaceId)).toBeVisible()

    const repoRow = sectionMenuPopover(page, 'workspaces_in_progress')
      .getByTestId('sidebar-new-workspace-repo')
      .filter({ hasText: 'start-here' })
    // Open and click as one retried unit -- the repository group appears only
    // once the tab's git state lands, so the first opens can find no row.
    await expect(async () => {
      await openSectionMenu(page, 'workspaces_in_progress', repoRow)
      await repoRow.click()
    }).toPass()

    const launcher = visibleLauncher(page)
    await expect(launcher.getByTestId('launcher-new-workspace-note')).toBeVisible()
    await waitForWorker(page)
    await expectPrimaryDirectory(launcher, repo)
    await expect(launcher.getByTestId('git-mode-trigger')).toContainText('Use Current State')
    expect(await workspaces.created()).toEqual([])
  })

  for (const delay of ['receipt', 'projection'] as const) {
    test(`opens the first tab in the new workspace after the selection changes during the ${delay} delay`, async ({ page, authenticatedWorkspace, leapmuxServer }) => {
      void authenticatedWorkspace
      const { hubUrl, adminToken: cookie, dataDir } = leapmuxServer
      const other = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Intervening workspace')
      const workspaces = await trackCreatedWorkspaces(hubUrl, cookie)
      const releaseReceipt = deferred<void>()
      const userEvents = await createUserEventsHold(page)
      if (delay === 'receipt') {
        await page.route('**/leapmux.v1.WorkspaceService/CreateWorkspace', async (route) => {
          const response = await route.fetch()
          await releaseReceipt.promise
          await route.fulfill({ response })
        })
      }
      await page.reload()
      await waitForWorkspaceReady(page)
      const launcher = await openStartLauncher(page)
      await waitForWorker(page)
      await launcher.getByRole('radio', { name: 'Terminal', exact: true }).click()
      await setWorkingDir(page, dataDir)
      const launch = launcher.getByTestId('launch-terminal')
      await expect(launch).toBeEnabled()

      try {
        if (delay === 'projection')
          userEvents.hold()
        await launch.click()
        const id = await retryUntilPass(async () => {
          const created = await workspaces.created()
          expect(created).toHaveLength(1)
          return created[0]!
        })
        if (delay === 'projection')
          await expect(workspaceRow(page, id)).toHaveAttribute('data-active', 'true')
        await workspaceRowTitle(page, other.workspaceId).click()
        await expect(workspaceRow(page, other.workspaceId)).toHaveAttribute('data-active', 'true')
        releaseReceipt.resolve()
        userEvents.release()

        await retryUntilPass(async () => expect(await listTabsForWorkspace(hubUrl, cookie, id)).toHaveLength(1))
        await expect(workspaceRow(page, id)).toBeVisible()
        await expect(workspaceRow(page, other.workspaceId)).toHaveAttribute('data-active', 'true')
        expect(await workspaces.created()).toEqual([id])
      }
      finally {
        releaseReceipt.resolve()
        userEvents.release()
        await workspaces.deleteAll()
      }
    })
  }

  async function archiveAndCollapse(page: Page, workspaceId: string) {
    await archiveWorkspaceViaUI(page, workspaceId)
    const section = sidebarSectionHeader(page, 'workspaces_archived')
    // The header can appear before the move finishes. The row menu replaces
    // the loading spinner after the archive callback expands the section.
    await expect(section.getByTestId(`workspace-item-${workspaceId}`).getByTestId('workspace-row-menu-trigger')).toBeAttached()
    await expect(section).not.toHaveAttribute('data-closed', '')
    await section.getByTestId('section-header-workspaces_archived-summary').click()
    await expect(section).toHaveAttribute('data-closed', '')
    return section
  }

  test('the archived section menu opens while the section is COLLAPSED', async ({ page, authenticatedWorkspace }) => {
    await archiveAndCollapse(page, authenticatedWorkspace.workspaceId)

    const popover = await openSectionMenu(page, 'workspaces_archived', 'Unarchive All')
    await expect(popover.getByRole('menuitem', { name: 'Empty Archive…', exact: true })).toBeVisible()
    // No create items: a workspace created into Archived is born read-only.
    for (const id of ['sidebar-new-workspace', 'sidebar-new-scratch-agent', 'sidebar-new-scratch-terminal'])
      await expect(popover.getByTestId(id)).toHaveCount(0)
  })

  // The filter box lives in the section BODY, and this menu opens while the
  // section is collapsed -- where a hidden input takes no focus and the
  // checkbox would report itself checked for a control nobody can see. The
  // section def expands first, the same rule "Locate Active Tab"
  // follows. jsdom cannot show this: a collapsed body is `visibility: hidden`
  // inside a zero-height row, which only a real layout produces.
  test('Filter workspaces expands the section it belongs to', async ({ page, authenticatedWorkspace }) => {
    const section = await archiveAndCollapse(page, authenticatedWorkspace.workspaceId)

    // By its test id, not by role: this row is a `menuitemcheckbox`, so the
    // `menuitem` lookup the other items use never matches it.
    const toggle = sectionMenuPopover(page, 'workspaces_archived').getByTestId('sidebar-filter-workspaces')
    await clickRowMenuItem(null, sectionMenuTrigger(page, 'workspaces_archived'), toggle)

    // The section opened, and the box it opened for takes text. Without the
    // expand-first rule the input mounts inside a `visibility: hidden` body,
    // so it is never `:visible` and never focusable.
    await expect(section).not.toHaveAttribute('data-closed', '')
    const filter = page.locator('[data-testid^="workspace-filter-"]:visible').first()
    await expect(filter).toBeVisible()
    await filter.fill('no-such-workspace')
    await expect(workspaceRow(page, authenticatedWorkspace.workspaceId)).toHaveCount(0)
  })

  test('keeps a workspace restored while Empty Archive is in flight', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { workspaceId } = authenticatedWorkspace
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    await archiveWorkspaceViaUI(page, workspaceId)
    const route = '**/leapmux.v1.WorkspaceService/DeleteWorkspace'
    const restored = deferred<void>()
    await page.route(route, async (request) => {
      try {
        await runCLI(cli, ['workspace', 'unarchive', workspaceId])
        restored.resolve()
        await request.continue()
      }
      catch (err) {
        restored.reject(err)
        await request.abort()
      }
    }, { times: 1 })
    await clickSectionMenuItem(page, 'workspaces_archived', 'Empty Archive…')
    const dialog = page.getByRole('dialog', { name: 'Empty Archive' })
    await dialog.getByRole('button', { name: 'Delete All', exact: true }).click()
    const response = page.waitForResponse(resp => resp.url().endsWith('.WorkspaceService/DeleteWorkspace'))
    await dialog.getByRole('button', { name: 'Confirm?', exact: true }).click()
    await restored.promise
    expect(await (await response).json()).toMatchObject({ code: 'failed_precondition' })
    await expect(sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId(`workspace-item-${workspaceId}`)).toBeVisible()
    await expect(page.getByTestId('new-terminal-button').filter({ visible: true }).first()).toBeVisible()
  })

  test('Unarchive all empties the archive back into Workspaces', async ({ page, authenticatedWorkspace }) => {
    await archiveWorkspaceViaUI(page, authenticatedWorkspace.workspaceId)

    await clickSectionMenuItem(page, 'workspaces_archived', 'Unarchive All')

    // The row is back, and the archive offers no bulk operations any more.
    await expect(workspaceRow(page, authenticatedWorkspace.workspaceId)).toBeVisible()
    const reopened = await openSectionMenu(page, 'workspaces_archived', sectionMenuPopover(page, 'workspaces_archived').getByTestId('sidebar-sort-workspace').filter({ visible: true }))
    await expect(reopened.getByRole('menuitem', { name: 'Unarchive All', exact: true })).toHaveCount(0)
  })

  test('Collapse All collapses the rows of THAT section', async ({ page, authenticatedWorkspace }) => {
    const workspaceItem = workspaceRow(page, authenticatedWorkspace.workspaceId)
    // The active workspace auto-expands once it has a tab.
    await expect(workspaceItem).toHaveAttribute('data-expanded', 'true')

    await clickSectionMenuItem(page, 'workspaces_in_progress', 'Collapse All')

    // `workspaceRow` is `:visible`-scoped on purpose: a sidebar collapsed to
    // its rail keeps its rows mounted under `display: none`, so an unscoped
    // lookup can match a row nobody can see.
    await expect(workspaceItem).toHaveAttribute('data-expanded', 'false')

    await clickSectionMenuItem(page, 'workspaces_in_progress', 'Expand All')
    await expect(workspaceItem).toHaveAttribute('data-expanded', 'true')
  })

  // The isolation the header comment promises, which the single-section case
  // above cannot show: "Collapse All" is a SET operation over one section's
  // ids, and a regression to writing the whole set back would still pass a
  // test that owns every row on screen.
  test('Collapse All leaves ANOTHER section\'s rows expanded', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { workspaceId: second } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'second-ws', { workingDir: frontendRoot })
    await page.reload()

    const first = workspaceRow(page, authenticatedWorkspace.workspaceId)
    const other = workspaceRow(page, second)
    await expect(other).toBeVisible()

    // Archive the second so the two sit in DIFFERENT sections, then expand
    // it. The helper waits for the archived section. The first is active, so
    // the app expanded it.
    await archiveWorkspaceViaUI(page, second)
    // The app loads the tabs of an archived workspace when the user opens it, and then expands its row.
    await workspaceRowTitle(page, second).click()
    await expect(other).toHaveAttribute('data-expanded', 'true')
    await workspaceRowTitle(page, authenticatedWorkspace.workspaceId).click()
    await expect(first).toHaveAttribute('data-expanded', 'true')

    await clickSectionMenuItem(page, 'workspaces_in_progress', 'Collapse All')

    await expect(first).toHaveAttribute('data-expanded', 'false')
    await expect(other).toHaveAttribute('data-expanded', 'true')
  })

  test('locates the active tab through a filter and a collapsed workspace', async ({ page, authenticatedWorkspace }) => {
    const id = authenticatedWorkspace.workspaceId
    const section = sidebarSectionHeader(page, 'workspaces_in_progress')
    await expect(section.getByTestId('section-header-workspaces_in_progress-summary').locator(':scope > span', { hasText: /^Workspaces$/ })).toBeVisible()
    const filterItem = sectionMenuPopover(page, 'workspaces_in_progress').getByTestId('sidebar-filter-workspaces')
    await clickRowMenuItem(null, sectionMenuTrigger(page, 'workspaces_in_progress'), filterItem)
    const filter = section.getByRole('textbox', { name: 'Filter Workspaces' })
    await filter.fill('does-not-match-any-workspace')
    await expect(workspaceRow(page, id)).toHaveCount(0)
    await section.getByTestId('section-header-workspaces_in_progress-summary').locator(':scope > span', { hasText: /^Workspaces$/ }).click()
    await section.getByTestId('workspace-locate').click()
    await expect(filter).toHaveValue('')
    const leaf = section.locator('[data-testid="tab-tree-leaf"][aria-current="true"]:visible')
    await expect(leaf).toBeFocused()
    await expect(leaf).toBeInViewport({ ratio: 0.99 })
    await filter.fill((await workspaceRowTitle(page, id).textContent())!.slice(0, 3))
    const query = await filter.inputValue()
    await clickSectionMenuItem(page, 'workspaces_in_progress', 'Collapse All')
    await clickSectionMenuItem(page, 'workspaces_in_progress', 'Locate Active Tab')
    await expect(leaf).toBeFocused()
    await expect(filter).toHaveValue(query)
  })
})

test('retries and reveals a workspace that a launch creates from a collapsed filtered section', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { hubUrl, adminToken: cookie, dataDir } = leapmuxServer
  const query = 'different-workspace'
  const { promise: sectionsReleased, resolve: releaseSections } = deferred<void>()
  let holdSections = false
  /** The reads of the sections that still pass while `holdSections` is set. */
  let passingSections = 0
  const requestedIds: string[] = []
  const moves: string[] = []
  const workspaces = await trackCreatedWorkspaces(hubUrl, cookie)
  const userEvents = await createUserEventsHold(page)
  await page.route('**/leapmux.v1.SectionService/ListSections', async (route) => {
    if (holdSections && passingSections-- <= 0)
      await sectionsReleased
    await route.continue()
  })
  await page.route('**/leapmux.v1.WorkspaceService/CreateWorkspace', async (route) => {
    requestedIds.push((route.request().postDataJSON() as { workspaceId: string }).workspaceId)
    if (requestedIds.length === 1) {
      const response = await route.fetch()
      expect(response.ok()).toBe(true)
      await route.abort('connectionreset')
    }
    else {
      await route.continue()
    }
  })
  page.on('request', (request) => {
    if (request.url().endsWith('/leapmux.v1.WorkspaceService/MoveWorkspace'))
      moves.push(request.url())
  })

  await withCleanup(async () => {
    // The authenticated fixture already has a socket. Reconnect through
    // the route installed by createUserEventsHold before testing the hold.
    await page.reload()
    await expect(workspaceRow(page, authenticatedWorkspace.workspaceId)).toBeVisible()
    const initial = await callHub<ListSectionsResponse>(hubUrl, 'SectionService/ListSections', {}, { cookie, operation: 'find Workspaces' })
    const sectionId = initial.sections.find(section => section.name === 'Workspaces')?.id
    expect(sectionId).toBeTruthy()
    const section = sidebarSectionHeader(page, 'workspaces_in_progress')
    const trigger = section.getByTestId('sidebar-section-menu-workspaces_in_progress')
    const popover = page.locator('[data-testid="sidebar-section-menu-workspaces_in_progress-popover"]:visible').first()
    await clickRowMenuItem(null, trigger, popover.getByTestId('sidebar-filter-workspaces'))
    const filter = page.getByTestId(`workspace-filter-${sectionId}`).filter({ visible: true })
    await filter.fill(query)
    await section.getByTestId('section-header-workspaces_in_progress-summary').locator(':scope > span', { hasText: /^Workspaces$/ }).click()
    await expect(section).toHaveAttribute('data-closed', '')
    await clickRowMenuItem(null, trigger, popover.getByTestId('sidebar-new-workspace'))
    const launcher = visibleLauncher(page)
    await waitForWorker(page)
    await launcher.getByRole('radio', { name: 'Terminal', exact: true }).click()
    await setWorkingDir(page, dataDir)
    const launch = launcher.getByTestId('launch-terminal')
    await expect(launch).toBeEnabled()
    userEvents.hold()
    await launch.evaluate((button: HTMLButtonElement) => {
      button.click()
      button.click()
    })
    // The Hub created the workspace, but its answer is lost. The launcher keeps the launch.
    await expect.poll(() => requestedIds.length).toBe(1)
    await expect(launcher.getByRole('alert')).toBeVisible()
    await expect(launch).toBeEnabled()
    const [workspaceId] = await workspaces.created()
    expect(requestedIds).toEqual([workspaceId])

    // The retry reads the sections once, because the workspace of the lost answer can be in another one.
    passingSections = 1
    holdSections = true
    await launch.click()
    await expect(page.getByRole('button', { name: 'Retry Load' })).toBeVisible()
    expect(requestedIds).toEqual([workspaceId, workspaceId])
    expect(await workspaces.created()).toEqual([workspaceId])
    const snapshot = await callHub<ListSectionsResponse>(hubUrl, 'SectionService/ListSections', {}, { cookie, operation: 'check the first workspace assignment' })
    expect(snapshot.items.find(item => item.workspaceId === workspaceId)?.sectionId).toBe(sectionId)
    // While both UserEvents and ListSections are held, the Workspaces section stays closed.
    await expect(section).toHaveAttribute('data-closed', '')

    // Releasing UserEvents delivers the authoritative LayoutDelta + WorkspacesDelta
    // + SectionsDelta atomically, so the workspace reveals immediately without waiting
    // on the held ListSections RPC.
    userEvents.release()
    const notice = page.getByRole('status').filter({ hasText: 'The section filter hides the new workspace.' })
    await expect(notice).toBeVisible()
    await expect(section).not.toHaveAttribute('data-closed', '')

    holdSections = false
    releaseSections()
    await expect(filter).toHaveValue(query)
    await expect(workspaceRow(page, workspaceId!)).toHaveCount(0)
    await notice.getByRole('button', { name: 'Reveal' }).click()
    await expect(filter).toHaveValue('')
    await expect(workspaceRow(page, workspaceId!)).toHaveAttribute('data-active', 'true')
    await expect(workspaceRowTitle(page, workspaceId!)).toHaveText(basename(dataDir))
    await expect(visibleOnly(page.getByTestId('tab'))).toHaveCount(1)
    expect(moves).toEqual([])

    await page.reload()
    await waitForWorkspaceReady(page)
    expect(await activeWorkspaceId(page)).toBe(workspaceId)
    await expect(activeWorkspaceRow(page)).toContainText(basename(dataDir))
    await expect(visibleOnly(page.getByTestId('tab'))).toHaveCount(1)
  }, async () => {
    userEvents.release()
    releaseSections()
    await workspaces.deleteAll()
  })
})
