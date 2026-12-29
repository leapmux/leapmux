import { randomUUID } from 'node:crypto'
import { expect } from '@playwright/test'
import { SITE_TIPS } from '../../src/generated/tips/tips'
import { test } from './fixtures'
import { deleteWorkspaceViaAPI, listWorkspacesViaAPI } from './helpers/api'
import { dangerToasts } from './helpers/toast'
import { activeWorkspaceId, deleteWorkspaceViaUI, fillWorkspaceTitle, launcherPrompt, openAppAs, openNewWorkspaceDialog, PLATFORM_MOD, reopenEmptyWorkspace, visibleLauncher, waitForWorker, workspaceRow } from './helpers/ui'
import { withTestWorkspace } from './helpers/workspace'

test.describe('workspace navigation', () => {
  test('activates the first workspace on a fresh app load', async ({ page, emptyWorkspace, leapmuxServer }) => {
    // Do not preselect the workspace. A stored selection would hide a broken initial selection.
    await openAppAs(page, leapmuxServer.adminToken)
    await expect(workspaceRow(page, emptyWorkspace.workspaceId)).toHaveAttribute('data-active', 'true')
  })

  test('opens the workspace dialog from the section header', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    await openNewWorkspaceDialog(page)
    await page.keyboard.press('Escape')
    await expect(page.getByRole('heading', { name: 'New Workspace' })).toBeHidden()
  })

  test('shows the Scratch tip and links to the folder instructions', async ({ page, leapmuxServer }) => {
    const url = 'https://leapmux.dev/docs/agents/start-an-agent/#work-without-a-project'
    const index = SITE_TIPS.findIndex(tip => tip.url === url)
    expect(index).toBeGreaterThanOrEqual(0)
    const welcome = await page.context().newPage()
    try {
      await welcome.addInitScript((value) => {
        Math.random = () => value
      }, (index + 0.5) / SITE_TIPS.length)
      await openAppAs(welcome, leapmuxServer.newuserToken)
      const tip = visibleLauncher(welcome).getByTestId('launcher-tip')
      await expect(tip).toBeVisible()
      await expect(tip.getByTestId('launcher-tip-link')).toHaveAttribute('href', url)
      await expect(tip).toContainText('Choose Use Scratch Folder in the folder list to give an agent a new folder for a quick experiment.')
    }
    finally {
      await welcome.close()
    }
  })

  test('shows the New Tab launcher with footer links and switches mode via shortcuts when no workspace exists', async ({ page, leapmuxServer }) => {
    const { hubUrl, newuserToken: cookie } = leapmuxServer
    const title = `Workspace shortcut ${randomUUID()}`
    const createRequests: string[] = []
    const moves: string[] = []
    page.on('request', (request) => {
      if (request.url().endsWith('/leapmux.v1.WorkspaceService/CreateWorkspace'))
        createRequests.push(request.url())
      if (request.url().endsWith('/leapmux.v1.WorkspaceService/MoveWorkspace'))
        moves.push(request.url())
    })
    await openAppAs(page, cookie)
    const emptyState = page.getByTestId('no-workspace-empty-state')
    const launcher = visibleLauncher(page)
    await expect(emptyState).toBeVisible()
    await expect(launcher).toBeVisible()
    await expect(launcherPrompt(launcher)).toBeVisible()

    // Terminal shortcut switches the welcome launcher to Terminal mode in place.
    await page.keyboard.press(`${PLATFORM_MOD}+t`)
    await expect(launcher.getByRole('radio', { name: 'Terminal', exact: true })).toBeChecked()
    expect(createRequests).toEqual([])

    // Tip of the Day sits above the footer and links to the exact documentation section in a new tab.
    const tip = launcher.getByTestId('launcher-tip')
    await expect(tip).toBeVisible()
    const tipLink = tip.getByTestId('launcher-tip-link')
    await expect(tipLink).toHaveAttribute('href', /^https:\/\/leapmux\.dev\/docs\/.+#.+/)
    await expect(tipLink).toHaveAttribute('target', '_blank')
    await expect(tipLink).toHaveAttribute('rel', 'noopener noreferrer')
    // Wrapped lines stay aligned with the first line's text (hanging indent beside the icon).
    const iconBox = await tip.locator('svg').first().boundingBox()
    const bodyBox = await tip.locator('p').boundingBox()
    expect(iconBox).not.toBeNull()
    expect(bodyBox).not.toBeNull()
    expect(iconBox!.x + iconBox!.width).toBeLessThanOrEqual(bodyBox!.x + 1)

    // Footer exposes quick links and the theme chooser.
    const footer = launcher.getByTestId('launcher-footer')
    const tipBox = await tip.boundingBox()
    const footerBox = await footer.boundingBox()
    expect(tipBox).not.toBeNull()
    expect(footerBox).not.toBeNull()
    expect(tipBox!.y + tipBox!.height).toBeLessThanOrEqual(footerBox!.y + 2)
    await expect(footer.getByTestId('theme-chooser')).toBeVisible()
    await footer.getByRole('button', { name: 'Appearance', exact: true }).click()
    await expect(page.getByRole('dialog', { name: 'Preferences' })).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page.getByRole('dialog', { name: 'Preferences' })).toBeHidden()
    await footer.getByRole('button', { name: 'About', exact: true }).click()
    await expect(page.getByRole('dialog', { name: 'About' })).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page.getByRole('dialog', { name: 'About' })).toBeHidden()

    // Explicit New Workspace shortcut still opens the dialog and creates without moving.
    const modal = page.getByRole('dialog', { name: 'New Workspace' })
    try {
      await page.keyboard.press(`${PLATFORM_MOD}+Alt+n`)
      await expect(modal.getByRole('textbox', { name: 'Title' })).toBeFocused()
      await page.keyboard.press('Escape')
      await expect(modal).toBeHidden()
      expect(createRequests).toEqual([])

      await page.keyboard.press(`${PLATFORM_MOD}+Alt+n`)
      await expect(modal.getByLabel('Title')).toBeFocused()
      await fillWorkspaceTitle(page, title)
      await modal.getByRole('button', { name: 'Create', exact: true }).click()
      await expect(page.getByTestId('tab')).toHaveCount(0)
      const workspaceId = await activeWorkspaceId(page)
      await expect(workspaceRow(page, workspaceId)).toHaveAttribute('data-active', 'true')
      // Workspace drafts hide the welcome utility footer while keeping Tip of the Day on roomy tiles.
      await expect(visibleLauncher(page).getByTestId('launcher-footer')).toHaveCount(0)
      await expect(visibleLauncher(page).getByTestId('launcher-tip')).toBeVisible()

      // Narrow workspace tiles (< 560px container width) hide Tip of the Day as well as the footer.
      await page.setViewportSize({ width: 500, height: 680 })
      await expect(visibleLauncher(page).getByTestId('launcher-footer')).toHaveCount(0)
      await expect(visibleLauncher(page).getByTestId('launcher-tip')).toBeHidden()
      await page.setViewportSize({ width: 1280, height: 720 })

      expect(createRequests).toHaveLength(1)
      expect(moves).toEqual([])
      await reopenEmptyWorkspace(page, workspaceId)
    }
    finally {
      for (const row of (await listWorkspacesViaAPI(hubUrl, cookie)).filter(row => row.title === title))
        await deleteWorkspaceViaAPI(hubUrl, cookie, row.id)
    }
  })

  test('auto-creates a workspace with a random three-word slug when launching from the no-workspace New Tab view', async ({ page, leapmuxServer }) => {
    const { hubUrl, adminToken } = leapmuxServer
    const before = new Set((await listWorkspacesViaAPI(hubUrl, adminToken)).map(row => row.id))
    let createdWorkspaceId: string | undefined
    try {
      await openAppAs(page, adminToken)
      await expect(page.getByTestId('no-workspace-empty-state')).toBeVisible()
      const launcher = visibleLauncher(page)
      await waitForWorker(page)
      await launcher.getByRole('radio', { name: 'Terminal', exact: true }).click()
      await launcher.getByTestId('choose-primary').click()
      const pathInput = launcher.getByPlaceholder('Enter path…')
      await expect(pathInput).toBeVisible()
      await pathInput.fill(leapmuxServer.dataDir)
      await pathInput.press('Enter')
      const useFolder = launcher.getByRole('button', { name: 'Use Folder', exact: true })
      await expect(useFolder).toBeEnabled()
      await useFolder.click()
      await expect(launcher.getByTestId('launch-terminal')).toBeEnabled()
      await launcher.getByTestId('launch-terminal').click()

      await expect(page.getByTestId('tab')).toHaveCount(1)
      createdWorkspaceId = await activeWorkspaceId(page)
      expect(before.has(createdWorkspaceId)).toBe(false)
      const rows = await listWorkspacesViaAPI(hubUrl, adminToken)
      const created = rows.find(row => row.id === createdWorkspaceId)
      expect(created).toBeTruthy()
      // Random three-word title-cased slug (e.g. "Bright Cedar Falcon").
      expect(created!.title.trim().split(/\s+/)).toHaveLength(3)
      await expect(workspaceRow(page, createdWorkspaceId)).toHaveAttribute('data-active', 'true')
      expect(await dangerToasts(page)).toEqual([])
    }
    finally {
      if (createdWorkspaceId)
        await deleteWorkspaceViaAPI(hubUrl, adminToken, createdWorkspaceId)
    }
  })

  for (const { trigger, title } of [
    { trigger: 'new-tab-button', title: 'Agent' },
    { trigger: 'new-terminal-button', title: 'Terminal' },
    { trigger: 'new-browser-button', title: 'Browser' },
  ]) {
    test(`opens ${title} from an empty workspace without an error toast`, async ({ page, authenticatedEmptyWorkspace }) => {
      void authenticatedEmptyWorkspace
      await expect(page.getByTestId('tab')).toHaveCount(0)
      await expect(page.getByTestId('tab-launcher')).toBeVisible()
      await expect(page.getByTestId('draft-tab')).toHaveCount(0)
      const btn = page.locator(`[data-testid="${trigger}"]:visible`)
      if (title === 'Browser' && await btn.isDisabled())
        return
      await btn.click()
      await expect(page.getByTestId('draft-tab')).toBeVisible()
      await expect(title === 'Agent'
        ? launcherPrompt(visibleLauncher(page))
        : title === 'Terminal'
          ? page.getByTestId('launch-terminal')
          : page.locator('[data-testid="new-browser-tab-dialog"]:visible')).toBeVisible()
      await page.getByRole('button', { name: 'Close Local Draft' }).click()
      await expect(page.getByTestId('draft-tab')).toHaveCount(0)
      expect(await dangerToasts(page)).toEqual([])
    })
  }

  test('activates the surviving workspace after deleting the active workspace', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
    await withTestWorkspace(leapmuxServer, 'survivor', async (second) => {
      const first = workspaceRow(page, authenticatedEmptyWorkspace.workspaceId)
      const survivor = workspaceRow(page, second.workspaceId)
      await expect(first).toHaveAttribute('data-active', 'true')
      await expect(survivor).toBeVisible()
      await deleteWorkspaceViaUI(page, authenticatedEmptyWorkspace.workspaceId)
      await expect(survivor).toHaveAttribute('data-active', 'true')
    })
  })
})
