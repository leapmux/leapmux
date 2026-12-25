/**
 * End-to-end coverage of `leapmux control tab reveal`.
 *
 * Go tests cover the request and the Worker's refusal of a tab that it does not
 * host. This spec runs the CLI against the real Hub and Worker, and observes
 * the browser switch to another workspace and activate the tab there, as a
 * click on the tab in the sidebar does.
 */

import { expect } from '@playwright/test'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { openLocalDraft } from './helpers/localDraft'
import { withExtraClients } from './helpers/multiClient'
import { activeWorkspaceId, archiveWorkspaceViaUI, loginViaToken, openWorkspace, sidebarLeafIds, sidebarSectionHeader, tabById, workspaceRow } from './helpers/ui'
import { withTestWorkspace } from './helpers/workspace'

/** The result of `terminal open`. */
interface OpenedTerminal {
  id: string
}

test.describe('control CLI tab reveal', () => {
  test('brings a tab of another workspace into view, and back', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const home = authenticatedWorkspace.workspaceId

    await withTestWorkspace(leapmuxServer, 'reveal', async ({ workspaceId: other }) => {
      const opened = await runCLI(cli, [
        'terminal',
        'open',
        '--workspace',
        other,
        '--worker',
        leapmuxServer.workerId,
      ]) as OpenedTerminal

      // A window ignores a reveal of a tab that it does not know yet, so the
      // tab must reach this window first. The window stays on its own
      // workspace meanwhile.
      await expect.poll(() => sidebarLeafIds(page, other), { message: 'the sidebar lists the new terminal' }).toContain(opened.id)
      expect(await activeWorkspaceId(page)).toBe(home)

      const local = await openLocalDraft(page, 'Keep text during CLI reveal')
      await runCLI(cli, ['tab', 'reveal', opened.id])

      await expect(workspaceRow(page, other)).toHaveAttribute('data-active', 'true')
      await expect(tabById(page, opened.id)).toBeVisible()
      await expect(tabById(page, opened.id)).toHaveAttribute('aria-selected', 'true')

      // And back: the agent tab of the first workspace becomes active again.
      await runCLI(cli, ['tab', 'reveal', authenticatedWorkspace.agentId])

      await expect(workspaceRow(page, home)).toHaveAttribute('data-active', 'true')
      await expect(tabById(page, authenticatedWorkspace.agentId)).toHaveAttribute('aria-selected', 'true')

      // Revealing the same stored real key must clear an active draft override.
      await local.getByRole('tab').click()
      await expect(local.getByRole('tab')).toHaveAttribute('aria-selected', 'true')
      await runCLI(cli, ['tab', 'reveal', authenticatedWorkspace.agentId])
      await expect(tabById(page, authenticatedWorkspace.agentId)).toHaveAttribute('aria-selected', 'true')
      await expect(local.getByRole('tab')).toHaveAttribute('aria-selected', 'false')

      // Negative guard: revealing an unknown tab ID must fail cleanly without changing active selection.
      await expect(runCLI(cli, ['tab', 'reveal', 'nonexistent-tab-id-e2e'])).rejects.toMatchObject({ code: 'not_found' })
      await expect(workspaceRow(page, home)).toHaveAttribute('data-active', 'true')
      await expect(tabById(page, authenticatedWorkspace.agentId)).toHaveAttribute('aria-selected', 'true')
    })
  })

  // The Hub sends no archived workspace to a window, so the window of this test does not know the tab.
  test('brings a tab of an archived workspace into a window that never opened Archived', async ({ page, browser, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)

    await withTestWorkspace(leapmuxServer, 'archived', async ({ workspaceId: archived }) => {
      const opened = await runCLI(cli, [
        'terminal',
        'open',
        '--workspace',
        archived,
        '--worker',
        leapmuxServer.workerId,
      ]) as OpenedTerminal
      await archiveWorkspaceViaUI(page, archived)

      await withExtraClients(browser, leapmuxServer, 1, async ([fresh]) => {
        await loginViaToken(fresh, leapmuxServer.adminToken)
        await openWorkspace(fresh, authenticatedWorkspace.workspaceId)
        await expect(tabById(fresh, authenticatedWorkspace.agentId)).toHaveAttribute('aria-selected', 'true')
        await expect(sidebarSectionHeader(fresh, 'workspaces_archived')).toHaveAttribute('data-closed')

        await runCLI(cli, ['tab', 'reveal', opened.id])
        await expect(tabById(fresh, opened.id)).toHaveAttribute('aria-selected', 'true')
      })
    })
  })
})
