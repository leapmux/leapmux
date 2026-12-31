import { expect } from '@playwright/test'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { openPreferencesDialog, PLATFORM_MOD, tabById } from './helpers/ui'

test('removes one of two keys of a command, and Reset brings it back', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId, agentId } = authenticatedWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const terminal = await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    leapmuxServer.workerId,
    '--title',
    'Second tab',
  ]) as { id: string }
  const agentTab = tabById(page, agentId)
  const terminalTab = tabById(page, terminal.id)
  await expect(terminalTab).toBeVisible()

  const dialog = page.getByRole('dialog', { name: 'Preferences' })
  const row = dialog.locator('tr[data-command="app.nextTab"]')
  const keys = row.getByTestId('keybinding-app.nextTab')

  await openPreferencesDialog(page, 'shortcuts')
  await expect(keys).toHaveCount(2)
  await expect(keys.first()).toContainText(']')
  await row.getByTestId('keybinding-remove-app.nextTab').first().click()
  await expect(keys).toHaveCount(1)
  await expect(keys).toContainText('PageDown')
  await expect(row).toContainText('Custom')

  // The Hub stores the change for the account, so a reload keeps it.
  // Desktop-only bindings (Control+Tab) stay preserved in stored overrides while hidden on Web.
  const storedKeys = async () => (await runCLI(cli, ['settings', 'get', 'keybindings']) as { effective_json: unknown }).effective_json
  await expect.poll(storedKeys).toEqual([
    { key: '$mod+PageDown', command: 'app.nextTab' },
    { key: 'Control+Tab', command: 'app.nextTab', when: 'isDesktop' },
  ])
  await page.reload()
  await expect(keys).toHaveCount(1)
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()

  // The workspace has two tabs. If the removed key still ran, the second key
  // press would come back to the agent tab.
  await agentTab.click()
  await expect(agentTab).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press(`${PLATFORM_MOD}+Shift+BracketRight`)
  await page.keyboard.press(`${PLATFORM_MOD}+PageDown`)
  await expect(terminalTab).toHaveAttribute('aria-selected', 'true')

  await openPreferencesDialog(page, 'shortcuts')
  await row.getByTestId('keybinding-reset-app.nextTab').click()
  await expect(keys).toHaveCount(2)
  await expect(row).toContainText('Default')
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await page.keyboard.press(`${PLATFORM_MOD}+Shift+BracketRight`)
  await expect(agentTab).toHaveAttribute('aria-selected', 'true')
})

test('adds a second key to a command, and both keys run it', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId, agentId } = authenticatedWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const terminal = await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    leapmuxServer.workerId,
    '--title',
    'Second tab',
  ]) as { id: string }
  const agentTab = tabById(page, agentId)
  const terminalTab = tabById(page, terminal.id)
  await expect(terminalTab).toBeVisible()

  const dialog = page.getByRole('dialog', { name: 'Preferences' })
  const row = dialog.locator('tr[data-command="app.nextTab"]')
  const keys = row.getByTestId('keybinding-app.nextTab')

  await openPreferencesDialog(page, 'shortcuts')
  await expect(keys).toHaveCount(2)
  await row.getByRole('button', { name: 'Add Key' }).click()
  await expect(row.getByRole('button', { name: 'Press Keys…' })).toBeFocused()
  await page.keyboard.press('F9')
  await expect(keys).toHaveCount(3)
  await expect(keys.last()).toHaveText('F9')
  await expect(row).toContainText('Custom')

  // The Hub stores the change for the account, so a reload keeps it.
  await page.reload()
  await expect(keys).toHaveCount(3)
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()

  await agentTab.click()
  await expect(agentTab).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press('F9')
  await expect(terminalTab).toHaveAttribute('aria-selected', 'true')
  await page.keyboard.press(`${PLATFORM_MOD}+PageDown`)
  await expect(agentTab).toHaveAttribute('aria-selected', 'true')
})
