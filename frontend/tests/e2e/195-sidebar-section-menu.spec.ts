import type { APIResponse, Locator, Page } from '@playwright/test'
import type { ListSectionsResponse } from '../../src/generated/proto/leapmux/v1/section_pb'
import { randomUUID } from 'node:crypto'
import { renameSync } from 'node:fs'
import { expect } from '@playwright/test'
import { deferred } from '~/test-support/async'
import { frontendRoot } from '~/test-support/sourceTree'
import { WS_USER_EVENTS_ROUTE } from '../../src/generated/contracts/wire'
import { test } from './fixtures'
import { callHub, deleteWorkspaceViaAPI, listWorkspacesViaAPI, openAgentViaAPI } from './helpers/api'
import { withCleanup } from './helpers/cleanup'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { retryUntilPass } from './helpers/retryUntilPass'
import { activeWorkspaceId, activeWorkspaceRow, archiveWorkspaceViaUI, branchGroupRow, clickRowMenuItem, clickWorkspaceMenuItem, expandWorkspaceRow, fillWorkspaceTitle, openRowMenu, sidebarSectionHeader, submitNewWorkspaceDialog, visibleLauncher, waitForWorker, waitForWorkspaceReady, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'
import { createGitRepo } from './helpers/worktree'

/**
 * The section header's menu, which replaced the `+`.
 *
 * The item SET is unit-tested in `WorkspaceSectionMenu.test.tsx`. What needs a
 * real browser is what jsdom cannot answer: that the trigger renders while the
 * section is COLLAPSED (the archived section ships closed, and its menu is the
 * only route to the bulk operations), that a repository row really pre-fills
 * the dialog against a live worker, and that Collapse all touches one section's
 * rows and no other's.
 *
 * Fixed-label menu lookups use `exact`. The creation item accepts its shortcut
 * suffix through a label-prefix expression. Playwright matches an
 * accessible name by SUBSTRING otherwise, and this menu holds items whose names
 * contain one another ("Unarchive all" inside "Archive", "New workspace..."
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
  test('a repository row pre-fills the New workspace dialog', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    // A second agent in this repository's own checkout, so the section's tabs
    // carry a git toplevel the menu can offer.
    await openAgentViaAPI({ hubUrl, adminToken, workerId }, authenticatedWorkspace.workspaceId, frontendRoot)
    await page.reload()
    await expect(workspaceRow(page, authenticatedWorkspace.workspaceId)).toBeVisible()

    // Addressed by its test id, not by a name: the row's LABEL is the formatted
    // origin URL for a repository that has one, which this spec would otherwise
    // have to predict.
    const repoRow = sectionMenuPopover(page, 'workspaces_in_progress')
      .getByTestId('sidebar-new-workspace-repo')
      .first()
    // Open and click as one retried unit -- the repository group appears only
    // once the tab's git state lands, so the first opens can find no row.
    await expect(async () => {
      await openSectionMenu(page, 'workspaces_in_progress', repoRow)
      await repoRow.click()
    }).toPass()

    const confirmation = page.getByRole('dialog', { name: 'New workspace' })
    await expect(confirmation.getByLabel('Pin this checkout')).not.toBeChecked()
    await fillWorkspaceTitle(page, 'Repository seed')
    await submitNewWorkspaceDialog(page, 'Repository seed')
    await waitForWorker(page)
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await expect(page.getByTestId('git-mode-trigger')).toContainText('Use current state')
  })

  test('retries a definite checkout pin refusal without creating another workspace or opening a tab', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { hubUrl, adminToken: cookie, dataDir } = leapmuxServer
    const repo = createGitRepo(dataDir, 'retry-pin')
    const title = `Retry pin ${randomUUID()}`
    await openAgentViaAPI(leapmuxServer, authenticatedWorkspace.workspaceId, repo)
    await page.reload()
    const repoRow = sectionMenuPopover(page, 'workspaces_in_progress')
      .getByTestId('sidebar-new-workspace-repo')
      .filter({ hasText: 'retry-pin' })
    await expect(async () => {
      await openSectionMenu(page, 'workspaces_in_progress', repoRow)
      await repoRow.click()
    }).toPass()
    const confirmation = page.getByRole('dialog', { name: 'New workspace' })
    await confirmation.getByLabel('Pin this checkout').check()
    await fillWorkspaceTitle(page, title)
    const matching = async () => (await listWorkspacesViaAPI(hubUrl, cookie)).filter(row => row.title === title)
    await withCleanup(async () => {
      renameSync(repo, `${repo}-temporarily-missing`)
      const retry = page.getByRole('button', { name: 'Retry pin', exact: true })
      try {
        await submitNewWorkspaceDialog(page, title)
        await expect(retry).toBeVisible()
      }
      finally {
        renameSync(`${repo}-temporarily-missing`, repo)
      }
      const workspaceId = await activeWorkspaceId(page)
      await expect(page.getByTestId('tab')).toHaveCount(0)
      await retry.click()
      await expect(branchGroupRow(page).getByLabel('Pinned')).toBeVisible()
      expect((await matching()).map(row => row.id)).toEqual([workspaceId])
      await expect(page.getByTestId('tab')).toHaveCount(0)
    }, async () => {
      for (const row of await matching())
        await deleteWorkspaceViaAPI(hubUrl, cookie, row.id)
    })
  })

  for (const delay of ['receipt', 'projection'] as const) {
    test(`pins a new workspace after selection changes during the ${delay} delay`, async ({ page, authenticatedWorkspace, leapmuxServer }) => {
      const { hubUrl, adminToken: cookie, dataDir, workerId } = leapmuxServer
      const repoName = `pin-selection-${delay}`
      const repo = createGitRepo(dataDir, repoName)
      await openAgentViaAPI(leapmuxServer, authenticatedWorkspace.workspaceId, repo)
      const other = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Intervening workspace')
      const cli = delay === 'receipt'
        ? await mintCLITokenForAdmin(leapmuxServer)
        : undefined
      const releaseReceipt = deferred<void>()
      let holdProjection = false
      const held: Array<() => void> = []
      await page.routeWebSocket(url => url.pathname === WS_USER_EVENTS_ROUTE, (client) => {
        const hub = client.connectToServer()
        hub.onMessage((message) => {
          if (holdProjection)
            held.push(() => client.send(message))
          else
            client.send(message)
        })
      })
      if (delay === 'receipt') {
        await page.route('**/leapmux.v1.WorkspaceService/CreateWorkspace', async (route) => {
          const response = await route.fetch()
          await releaseReceipt.promise
          await route.fulfill({ response })
        })
      }
      await page.reload()
      await waitForWorkspaceReady(page)

      const title = `Keep the pin ${randomUUID()}`
      const matching = async () => (await listWorkspacesViaAPI(hubUrl, cookie)).filter(row => row.title === title)
      const repoRow = sectionMenuPopover(page, 'workspaces_in_progress')
        .getByTestId('sidebar-new-workspace-repo')
        .filter({ hasText: repoName })

      try {
        await expect(async () => {
          await openSectionMenu(page, 'workspaces_in_progress', repoRow)
          await repoRow.click()
        }).toPass()
        const dialog = page.getByRole('dialog', { name: 'New workspace' })
        await dialog.getByLabel('Pin this checkout').check()
        await fillWorkspaceTitle(page, title)
        holdProjection = delay === 'projection'
        await dialog.getByRole('button', { name: 'Create', exact: true }).click()
        const id = await retryUntilPass(async () => {
          const rows = await matching()
          expect(rows).toHaveLength(1)
          return rows[0]!.id
        })

        if (cli) {
          await expect(dialog).toBeVisible()
          await runCLI(cli, ['tab', 'reveal', other.agentIds[0]!])
        }
        else {
          await expect(dialog).toBeHidden()
          await expect(workspaceRow(page, id)).toHaveAttribute('data-active', 'true')
          await expect(visibleLauncher(page)).toHaveCount(0)
          await workspaceRowTitle(page, other.workspaceId).click()
        }
        await expect(workspaceRow(page, other.workspaceId)).toHaveAttribute('data-active', 'true')
        releaseReceipt.resolve()
        holdProjection = false
        for (const deliver of held.splice(0))
          deliver()
        await expect(dialog).toBeHidden()

        const contents = () => callHub<{
          snapshot?: {
            tabs?: Array<{ tabId?: string }>
            workspaces?: Array<{ workspaceId?: string, pins?: Array<{ workerId?: string }> }>
          }
        }>(hubUrl, 'LayoutService/GetLayoutSnapshot', {
          workspaceIds: [id],
        }, { cookie, operation: 'verify the confirmed checkout pin' })
        const confirmed = await retryUntilPass(async () => {
          const { snapshot } = await contents()
          const ws = snapshot?.workspaces?.find(item => item.workspaceId === id)
          expect((ws?.pins ?? []).map(pin => pin.workerId)).toEqual([workerId])
          return snapshot
        })
        expect(confirmed?.tabs ?? []).toEqual([])
        expect((await matching()).map(row => row.id)).toEqual([id])
        await expect(workspaceRow(page, other.workspaceId)).toHaveAttribute('data-active', 'true')
      }
      finally {
        releaseReceipt.resolve()
        holdProjection = false
        for (const deliver of held)
          deliver()
        for (const row of await matching())
          await deleteWorkspaceViaAPI(hubUrl, cookie, row.id)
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

    const popover = await openSectionMenu(page, 'workspaces_archived', 'Unarchive all')
    await expect(popover.getByRole('menuitem', { name: 'Empty archive...', exact: true })).toBeVisible()
    // No create items: a workspace created into Archived is born read-only.
    await expect(popover.getByRole('menuitem', { name: /^New workspace\.\.\./ })).toHaveCount(0)
  })

  // The filter box lives in the section BODY, and this menu opens while the
  // section is collapsed -- where a hidden input takes no focus and the
  // checkbox would report itself checked for a control nobody can see. The
  // section def expands first, the same rule "Reveal active workspace"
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

  test('Unarchive all empties the archive back into In progress', async ({ page, authenticatedWorkspace }) => {
    await archiveWorkspaceViaUI(page, authenticatedWorkspace.workspaceId)

    await clickSectionMenuItem(page, 'workspaces_archived', 'Unarchive all')

    // The row is back, and the archive offers no bulk operations any more.
    await expect(workspaceRow(page, authenticatedWorkspace.workspaceId)).toBeVisible()
    const reopened = await openSectionMenu(page, 'workspaces_archived', 'New section...')
    await expect(reopened.getByRole('menuitem', { name: 'Unarchive all', exact: true })).toHaveCount(0)
  })

  test('Collapse all collapses the rows of THAT section', async ({ page, authenticatedWorkspace }) => {
    const workspaceItem = workspaceRow(page, authenticatedWorkspace.workspaceId)
    // The active workspace auto-expands once it has a tab.
    await expect(workspaceItem).toHaveAttribute('data-expanded', 'true')

    await clickSectionMenuItem(page, 'workspaces_in_progress', 'Collapse all')

    // `workspaceRow` is `:visible`-scoped on purpose: a sidebar collapsed to
    // its rail keeps its rows mounted under `display: none`, so an unscoped
    // lookup can match a row nobody can see.
    await expect(workspaceItem).toHaveAttribute('data-expanded', 'false')

    await clickSectionMenuItem(page, 'workspaces_in_progress', 'Expand all')
    await expect(workspaceItem).toHaveAttribute('data-expanded', 'true')
  })

  // The isolation the header comment promises, which the single-section case
  // above cannot show: "Collapse all" is a SET operation over one section's
  // ids, and a regression to writing the whole set back would still pass a
  // test that owns every row on screen.
  test('Collapse all leaves ANOTHER section\'s rows expanded', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { workspaceId: second } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'second-ws', { workingDir: frontendRoot })
    await page.reload()

    const first = workspaceRow(page, authenticatedWorkspace.workspaceId)
    const other = workspaceRow(page, second)
    await expect(other).toBeVisible()

    // Archive the second so the two sit in DIFFERENT sections, then expand
    // it. The helper waits for the archived section. The first is active, so
    // the app expanded it.
    await archiveWorkspaceViaUI(page, second)
    await expandWorkspaceRow(page, second)
    await expect(first).toHaveAttribute('data-expanded', 'true')

    await clickSectionMenuItem(page, 'workspaces_in_progress', 'Collapse all')

    await expect(first).toHaveAttribute('data-expanded', 'false')
    await expect(other).toHaveAttribute('data-expanded', 'true')
  })

  test('a custom section can be created, renamed and deleted from the menu', async ({ page, authenticatedWorkspace }) => {
    await expect(workspaceRow(page, authenticatedWorkspace.workspaceId)).toBeVisible()

    await clickSectionMenuItem(page, 'workspaces_in_progress', 'New section...')

    const dialog = page.locator('[data-testid="section-name-dialog"]')
    await expect(dialog).toBeVisible()
    await dialog.getByTestId('title-input').fill('Reviews')
    await dialog.getByRole('button', { name: 'Create' }).click()

    const custom = sidebarSectionHeader(page, 'workspaces_custom')
    await expect(custom).toBeVisible()
    await expect(custom).toContainText('Reviews')

    // Rename. Only a CUSTOM section offers this -- the hub refuses a built-in.
    await clickSectionMenuItem(page, 'workspaces_custom', 'Rename section...')
    await expect(dialog).toBeVisible()
    await dialog.getByTestId('title-input').fill('Code review')
    await dialog.getByRole('button', { name: 'Rename' }).click()
    await expect(custom).toContainText('Code review')

    // With a second workspace section on screen, the row menu offers Move to --
    // and this is the ONLY place in the suite that opens a `SubMenu` in a real
    // browser. Every item behind one (Move to, a repository's own submenu, and
    // the `Open in ...` list inside it) is otherwise covered only under vitest,
    // where `showPopover`/`hidePopover` are stubbed, so a nested popover that
    // never opens would pass everything.
    await clickWorkspaceMenuItem(page, authenticatedWorkspace.workspaceId, 'Move to')
    const moveTo = page.locator('[data-testid="workspace-move-to-popover"]')
    await expect(moveTo.getByRole('menuitem', { name: 'Code review', exact: true })).toBeVisible()
    // `isMoveTargetSection` keeps a workspace out of a section it cannot live
    // in, which is what 014 claimed to cover and could not.
    await expect(moveTo.getByRole('menuitem', { name: 'Files', exact: true })).toHaveCount(0)
    await expect(moveTo.getByRole('menuitem', { name: 'Goals & To-dos', exact: true })).toHaveCount(0)

    await moveTo.getByRole('menuitem', { name: 'Code review', exact: true }).click()
    await expect(custom.locator('..').locator(`[data-testid="workspace-item-${authenticatedWorkspace.workspaceId}"]`))
      .toHaveCount(1)

    // Delete, through the confirm that states where the workspaces go.
    await clickSectionMenuItem(page, 'workspaces_custom', 'Delete section...')
    const confirm = page.locator('dialog:visible')
    await expect(confirm).toContainText('Its workspaces move to In progress')
    await confirm.getByRole('button', { name: 'Delete' }).click()
    await confirm.getByRole('button', { name: 'Confirm?' }).click()

    await expect(custom).toHaveCount(0)
  })
})

test('retries and reveals a workspace created from a collapsed filtered section', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { hubUrl, adminToken: cookie } = leapmuxServer
  const sectionName = 'Creation publication'
  const title = `Published section ${randomUUID()}`
  const query = 'different-workspace'
  let sectionId: string | undefined
  let staleList: APIResponse | undefined
  let serveStaleList = false
  let holdProjection = false
  const { promise: sectionsReleased, resolve: releaseSections } = deferred<void>()
  let holdSections = false
  const pendingProjection: Array<() => void> = []
  const releaseProjection = () => {
    holdProjection = false
    for (const deliver of pendingProjection.splice(0))
      deliver()
  }
  const requests: Uint8Array[] = []
  const moves: string[] = []
  const listRoute = '**/leapmux.v1.WorkspaceService/ListWorkspaces'
  const sectionRoute = '**/leapmux.v1.SectionService/ListSections'
  await page.routeWebSocket(url => url.pathname === WS_USER_EVENTS_ROUTE, (client) => {
    const hub = client.connectToServer()
    hub.onMessage((message) => {
      if (holdProjection)
        pendingProjection.push(() => client.send(message))
      else
        client.send(message)
    })
  })
  await page.route(listRoute, async (route) => {
    if (serveStaleList && staleList) {
      serveStaleList = false
      await route.fulfill({ response: staleList })
    }
    else if (!requests.length) {
      const response = await route.fetch()
      staleList = response
      await route.fulfill({ response })
    }
    else {
      await route.continue()
    }
  })
  await page.route(sectionRoute, async (route) => {
    if (holdSections)
      await sectionsReleased
    await route.continue()
  })
  await page.route('**/leapmux.v1.WorkspaceService/CreateWorkspace', async (route) => {
    requests.push(route.request().postDataBuffer()!)
    if (requests.length === 1) {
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
    const created = await callHub<{ section?: { id?: string } }>(hubUrl, 'SectionService/CreateSection', { name: sectionName, sidebar: 'SIDEBAR_LEFT' }, { cookie, operation: 'create a section for publication acceptance' })
    sectionId = created.section?.id
    if (!sectionId)
      throw new Error('The Hub returned no section identity.')
    await page.reload()
    await expect(workspaceRow(page, authenticatedWorkspace.workspaceId)).toBeVisible()
    const custom = page.locator('[data-testid="section-header-workspaces_custom"]:visible').filter({ hasText: sectionName }).first()
    await expect(custom).toBeVisible()
    const trigger = custom.getByTestId('sidebar-section-menu-workspaces_custom')
    const popover = page.locator('[data-testid="sidebar-section-menu-workspaces_custom-popover"]:visible').first()
    await clickRowMenuItem(null, trigger, popover.getByTestId('sidebar-filter-workspaces'))
    const filter = page.getByTestId(`workspace-filter-${sectionId}`).filter({ visible: true })
    await filter.fill(query)
    await custom.getByTestId('section-header-workspaces_custom-summary').click()
    await expect(custom).toHaveAttribute('data-closed', '')
    await clickRowMenuItem(null, trigger, popover.getByRole('menuitem', { name: /^New workspace\.\.\./ }))
    await fillWorkspaceTitle(page, title)
    holdProjection = true
    const dialog = page.getByRole('dialog', { name: 'New workspace' })
    await dialog.locator('form').evaluate((form: HTMLFormElement) => {
      form.requestSubmit()
      form.requestSubmit()
    })
    const retry = dialog.getByRole('button', { name: 'Retry same creation' })
    await expect(retry).toBeVisible()
    expect(requests).toHaveLength(1)
    expect(staleList).toBeDefined()
    serveStaleList = true
    await Promise.all([
      page.waitForResponse(response => response.url().endsWith('/leapmux.v1.WorkspaceService/ListWorkspaces')),
      page.waitForResponse(response => response.url().endsWith('/leapmux.v1.SectionService/ListSections')),
      dialog.getByRole('button', { name: 'Refresh list' }).click(),
    ])
    await expect(retry).toBeVisible()
    holdSections = true
    await retry.click()
    await expect(dialog).toBeHidden()
    expect(requests).toHaveLength(2)
    expect(requests[1]).toEqual(requests[0])
    await expect(page.getByRole('button', { name: 'Retry load' })).toBeVisible()

    const rows = (await listWorkspacesViaAPI(hubUrl, cookie)).filter(row => row.title === title)
    expect(rows).toHaveLength(1)
    const workspaceId = rows[0]!.id
    const snapshot = await callHub<ListSectionsResponse>(hubUrl, 'SectionService/ListSections', {}, { cookie, operation: 'check the first workspace assignment' })
    expect(snapshot.items.find(item => item.workspaceId === workspaceId)?.sectionId).toBe(sectionId)
    // While both UserEvents and ListSections are held, the custom section stays closed.
    await expect(custom).toHaveAttribute('data-closed', '')

    // Releasing UserEvents delivers the authoritative LayoutDelta + WorkspacesDelta
    // + SectionsDelta atomically, so the workspace reveals immediately without waiting
    // on the held ListSections RPC.
    releaseProjection()
    await expect(visibleLauncher(page)).toBeVisible()
    const notice = page.getByRole('status').filter({ hasText: 'The section filter hides the new workspace.' })
    await expect(notice).toBeVisible()
    await expect(custom).not.toHaveAttribute('data-closed', '')

    holdSections = false
    releaseSections()
    await expect(filter).toHaveValue(query)
    await expect(workspaceRow(page, workspaceId)).toHaveCount(0)
    await notice.getByRole('button', { name: 'Reveal' }).click()
    await expect(filter).toHaveValue('')
    await expect(workspaceRow(page, workspaceId)).toHaveAttribute('data-active', 'true')
    await expect(custom.locator('..')).toContainText(title)
    await expect(page.getByTestId('tab')).toHaveCount(0)
    expect(moves).toEqual([])

    await page.reload()
    await waitForWorkspaceReady(page)
    expect(await activeWorkspaceId(page)).toBe(workspaceId)
    await expect(custom.locator('..')).toContainText(title)
    await expect(activeWorkspaceRow(page)).toContainText(title)
    await expect(page.getByTestId('tab')).toHaveCount(0)
  }, async () => {
    releaseProjection()
    releaseSections()
    for (const row of (await listWorkspacesViaAPI(hubUrl, cookie)).filter(row => row.title === title))
      await deleteWorkspaceViaAPI(hubUrl, cookie, row.id)
    if (sectionId)
      await callHub(hubUrl, 'SectionService/DeleteSection', { sectionId }, { cookie, operation: 'delete the publication acceptance section' })
  })
})
