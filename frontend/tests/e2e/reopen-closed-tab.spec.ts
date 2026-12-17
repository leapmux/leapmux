import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createTestDirectory } from './helpers/runDirectory'
import { typeInTerminal, waitForTerminalReady, waitForTerminalText } from './helpers/terminal'
import { agentTabs, assistantBubbles, expectAgentTabCount, openTerminalViaUI, sendMessage, terminalTabs, treeRow, userBubbles, visibleOnly, waitForActiveTabContext, waitForAgentIdle, waitForAgentStarted } from './helpers/ui'
import { showWorkspaceWithAgents } from './helpers/workspace'

test.describe('Reopen Closed Tab', () => {
  test('reopens closed File and Terminal tabs via Undo toast and right-click context menu, then disables when stack is empty', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('reopen-closed-tab')
    writeFileSync(join(dir, 'notes.md'), '# Reopen Notes\n')
    await showWorkspaceWithAgents(page, leapmuxServer, 'Reopen Closed Tabs', { workingDir: dir })

    // Open a Terminal tab and verify live shell output.
    await openTerminalViaUI(page)
    await waitForTerminalReady(page)
    const termTab = visibleOnly(terminalTabs(page)).first()
    await expect(termTab).toBeVisible()

    // Open a File tab from the sidebar tree.
    await treeRow(page, 'notes.md').click()
    const fileTab = page.locator('[data-testid="tab"][data-tab-type="file"]')
    await expect(fileTab).toHaveCount(1)

    // Close the Terminal tab first, then the File tab (LIFO stack: [Terminal, File]).
    await termTab.getByTestId('tab-close').click()
    await expect(terminalTabs(page)).toHaveCount(0)

    await fileTab.getByTestId('tab-close').click()
    await expect(fileTab).toHaveCount(0)

    // Routine close toast offers Undo for the most recently closed tab (File).
    const fileUndoToast = page.locator('output:not([data-exiting])').filter({ hasText: 'Closed notes.md' })
    await expect(fileUndoToast).toBeVisible()
    await fileUndoToast.locator('[data-toast-action]').filter({ hasText: 'Undo' }).click()
    await expect(fileTab).toHaveCount(1)
    await expect(fileUndoToast).toHaveCount(0)

    // Right-click the open File tab in TabBar; Reopen closed tab is enabled and restores the Terminal tab.
    await fileTab.click({ button: 'right' })
    const openContextMenu = page.locator('menu[popover]:visible')
    const contextReopen = openContextMenu.getByTestId('tab-menu-reopen-closed')
    await expect(contextReopen).toBeEnabled()
    await contextReopen.click()

    await expect(terminalTabs(page)).toHaveCount(1)
    await waitForTerminalReady(page)
    await typeInTerminal(page, 'echo REOPEN_SHELL_""OK')
    await waitForTerminalText(page, 'REOPEN_SHELL_OK')

    // Right-click an open tab again; stack is now empty so Reopen closed tab is disabled.
    await visibleOnly(terminalTabs(page)).first().click({ button: 'right' })
    const emptyMenu = page.locator('menu[popover]:visible')
    await expect(emptyMenu.getByTestId('tab-menu-reopen-closed')).toBeDisabled()
  })

  test('persists a closed Terminal tab across page reload and reopens it from the More options menu', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await waitForActiveTabContext(page)

    await openTerminalViaUI(page)
    await waitForTerminalReady(page)
    const termTab = visibleOnly(terminalTabs(page)).first()
    await termTab.getByTestId('tab-close').click()
    await expect(terminalTabs(page)).toHaveCount(0)

    // Reload the page; pagehide flushes the closed-tab stack to IndexedDB.
    await page.reload()
    await waitForActiveTabContext(page)
    await expect(terminalTabs(page)).toHaveCount(0)

    // Open TabBar More options menu and click Reopen closed tab.
    await page.locator('[data-testid="tab-more-menu"]:visible').first().click()
    const openMenu = page.locator('menu[popover]:visible')
    const reopenItem = openMenu.getByTestId('menu-reopen-closed-tab')
    await expect(reopenItem).toBeEnabled()
    await reopenItem.click()

    await expect(terminalTabs(page)).toHaveCount(1)
    await waitForTerminalReady(page)
    await typeInTerminal(page, 'echo RELOADED_SHELL_""OK')
    await waitForTerminalText(page, 'RELOADED_SHELL_OK')
  })

  test('reopens a closed Agent tab with its prior transcript restored', async ({ page, authenticatedWorkspace, modelScript }) => {
    const originalAgentId = authenticatedWorkspace.agentId
    await waitForActiveTabContext(page)
    await waitForAgentStarted(page)

    const priorPrompt = 'Remember this reopen check prompt'
    const priorAnswer = 'Prior turn answer for reopen verification.'
    const step = await modelScript.queue({ text: priorAnswer })
    await sendMessage(page, modelScript.prompt(priorPrompt))
    await modelScript.waitForSteps(step + 1)

    await expect(userBubbles(page).filter({ hasText: priorPrompt })).toHaveCount(1)
    await expect(assistantBubbles(page).filter({ hasText: priorAnswer })).toHaveCount(1)
    await waitForAgentIdle(page)

    // Close the Agent tab.
    const agentTab = visibleOnly(agentTabs(page)).first()
    await agentTab.getByTestId('tab-close').click()
    await expectAgentTabCount(page, 0)

    // Reopen via TabBar More options menu (or Undo toast).
    await page.locator('[data-testid="tab-more-menu"]:visible').first().click()
    const openMenu = page.locator('menu[popover]:visible')
    const reopenItem = openMenu.getByTestId('menu-reopen-closed-tab')
    await expect(reopenItem).toBeEnabled()
    await reopenItem.click()

    await expectAgentTabCount(page, 1)
    await expect.poll(async () => visibleOnly(agentTabs(page)).first().getAttribute('data-tab-id')).not.toBe(originalAgentId)
    await expect(userBubbles(page).filter({ hasText: priorPrompt })).toHaveCount(1)
    await expect(assistantBubbles(page).filter({ hasText: priorAnswer })).toHaveCount(1)
  })
})
