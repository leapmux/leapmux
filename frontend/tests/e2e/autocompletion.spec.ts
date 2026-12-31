import process from 'node:process'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { composerEditor, focusComposer, messageBubbles, platformModifier, tabById, waitForAgentIdle } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { commitFile, createGitRepo } from './helpers/worktree'

test.describe('Autocompletion and Command Palette skills', () => {
  test('completes skills, file mentions as chips, emoji/entity auto-replace with 1-Backspace revert, and Command Palette / skills', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const { workspaceId } = authenticatedEmptyWorkspace
    const repo = createGitRepo(dataDir, 'autocompletion-e2e')
    commitFile(repo, 'src/retryInvoice.ts', 'export function retryInvoice() { return true }\n', 'Add retryInvoice')
    commitFile(repo, 'src/billing.ts', 'export const billing = 1\n', 'Add billing')

    const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
    await tabById(page, agentId).click()
    await waitForAgentIdle(page)

    const editor = await focusComposer(page)

    // 1. Slash skill completion opens and inserts on Tab.
    await page.keyboard.type('/comp')
    const popover = page.getByTestId('completion-popover')
    await expect(popover).toBeVisible()
    await expect(popover.getByRole('option', { name: /\/compact/ })).toBeVisible()
    await page.keyboard.press('Tab')
    await expect(popover).toBeHidden()
    await expect(editor).toContainText('/compact')

    // Clear composer for emoji Tab & auto-replace checks.
    await page.keyboard.press(`${platformModifier(process.platform)}+A`)
    await page.keyboard.press('Backspace')

    // 2. Emoji Tab completion, closing-delimiter auto-replace + 1-Backspace atomic revert, and invisible entity guard.
    await page.keyboard.type(':laugh')
    await expect(popover).toBeVisible()
    await page.keyboard.press('Tab')
    await expect(popover).toBeHidden()
    await expect(editor).toContainText('😆')

    await page.keyboard.press(`${platformModifier(process.platform)}+A`)
    await page.keyboard.press('Backspace')

    await page.keyboard.type(':laugh:')
    await expect(editor).toContainText('😆')
    await page.keyboard.press('Backspace')
    await expect(editor).toContainText(':laugh:')

    await page.keyboard.type(' &middot;')
    await expect(editor).toContainText('·')
    await page.keyboard.press('Backspace')
    await expect(editor).toContainText('&middot;')

    // Invisible entity `&nbsp;` never auto-replaces.
    await page.keyboard.type(' &nbsp;')
    await expect(editor).toContainText('&nbsp;')

    // Clear composer for passive Enter check on `:` popup.
    await page.keyboard.press(`${platformModifier(process.platform)}+A`)
    await page.keyboard.press('Backspace')

    // 3. Passive Enter on `:` sends in enter-sends mode when un-arrowed instead of accepting a popup item.
    await page.getByTestId('composer-plus-trigger').click()
    await page.getByTestId('composer-plus-popover').getByRole('menuitemcheckbox', { name: /^Send with / }).click()
    await focusComposer(page)
    await modelScript.queue({ text: 'Passive enter acknowledged.' })
    await page.keyboard.type(`${modelScript.prompt('Note').replace(/\n+/g, ' ')} :sm`)
    await expect(popover).toBeVisible()
    await page.keyboard.press('Enter')
    await modelScript.waitForSteps()
    await waitForAgentIdle(page)
    await expect(messageBubbles(page).filter({ hasText: ':sm' }).first()).toBeVisible()
    await expect(messageBubbles(page).filter({ hasText: 'Passive enter acknowledged.' }).first()).toBeVisible()
    // Restore default cmd-enter-sends mode.
    await page.getByTestId('composer-plus-trigger').click()
    await page.getByTestId('composer-plus-popover').getByRole('menuitemcheckbox', { name: /^Send with / }).click()

    // 4. `@` file mention inserts an atomic inline mention chip with Open/Remove actions,
    //    and renders clickable file + skill mention chips in the chat transcript.
    await focusComposer(page)
    await page.keyboard.type('@retryInv')
    await expect(popover).toBeVisible()
    await expect(popover.getByRole('option', { name: /retryInvoice\.ts/ }).first()).toBeVisible()
    await page.keyboard.press('Enter')
    await expect(popover).toBeHidden()

    const editorChip = editor.locator('[data-leapmux-mention="file"]')
    await expect(editorChip).toHaveCount(1)
    await expect(editorChip).toContainText('retryInvoice.ts')

    // Click the inline chip to open the Open/Remove action strip, then click Remove.
    await editorChip.click()
    const chipToolbar = page.getByRole('toolbar', { name: 'Mention actions' })
    await expect(chipToolbar).toBeVisible()
    await expect(chipToolbar.getByRole('button', { name: 'Open' })).toBeVisible()
    await chipToolbar.getByRole('button', { name: 'Remove' }).click()
    await expect(editorChip).toHaveCount(0)

    // Re-insert `@retryInv` and send to verify rendered file chip + read-only skill chip popover.
    await modelScript.queue({ text: 'Checked [src/retryInvoice.ts](leapmux:file/src/retryInvoice.ts) and [compact](leapmux:skill/compact).' })
    await focusComposer(page)
    await page.keyboard.type(`${modelScript.prompt('Check')} @retryInv`)
    await expect(popover).toBeVisible()
    await expect(popover.getByRole('option', { name: /retryInvoice\.ts/ }).first()).toBeVisible()
    await page.keyboard.press('Enter')
    await expect(popover).toBeHidden()

    await page.keyboard.press(`${platformModifier(process.platform)}+Enter`)
    await modelScript.waitForSteps()
    await waitForAgentIdle(page)

    const transcriptFileChips = messageBubbles(page).locator('[data-leapmux-mention="file"]')
    await expect(transcriptFileChips.first()).toBeVisible()
    await expect(transcriptFileChips.first()).toContainText('retryInvoice.ts')

    const skillChip = messageBubbles(page).locator('[data-leapmux-mention="skill"]').first()
    await expect(skillChip).toBeVisible()
    await skillChip.click()
    const skillPopover = page.getByTestId('skill-mention-info-popover')
    await expect(skillPopover).toBeVisible()
    await skillPopover.getByRole('button', { name: 'Insert into Composer' }).click()
    await expect(skillPopover).toBeHidden()
    await expect(composerEditor(page)).toContainText('/compact')

    // 5. Command Palette `/` skill mode prepares `/btw ` at composer start preserving existing draft text.
    await focusComposer(page)
    await page.keyboard.press(`${platformModifier(process.platform)}+A`)
    await page.keyboard.press('Backspace')
    await page.keyboard.type('check billing')

    await page.keyboard.press(`${platformModifier(process.platform)}+Shift+P`)
    const palette = page.getByTestId('command-palette')
    await expect(palette).toBeVisible()
    const search = page.getByTestId('command-palette-search')
    await search.fill('/btw')
    await expect(page.getByTestId('command-palette-skill-target')).toBeVisible()
    await expect(page.getByTestId('command-palette-skill-preview')).toContainText('/btw')
    await page.keyboard.press('Enter')
    await expect(palette).toBeHidden()
    await expect(composerEditor(page)).toContainText('/btw')
    await expect(composerEditor(page)).toContainText('check billing')

    // 6. Draft tab view: opening a new draft tab offers predicted skills on `/`.
    await page.getByTestId('new-tab-button').first().click()
    const launcherEditor = page.locator('[data-testid="launcher-editor"] .ProseMirror')
    await expect(launcherEditor).toBeVisible()
    await launcherEditor.click()
    await page.keyboard.type('/comp')
    const launcherPopover = page.getByTestId('launcher-box').getByTestId('completion-popover')
    await expect(launcherPopover).toBeVisible()
    await expect(launcherPopover.getByRole('option', { name: /\/compact/ })).toBeVisible()
  })

  test('renders touch-friendly docked completion sheet on a narrow mobile viewport (390x844)', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const { workspaceId } = authenticatedEmptyWorkspace
    const repo = createGitRepo(dataDir, 'autocompletion-mobile-e2e')
    commitFile(repo, 'src/mobile.ts', 'export const mobile = true\n', 'Add mobile')

    const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

    await tabById(page, agentId).click()
    await waitForAgentIdle(page)
    await page.setViewportSize({ width: 390, height: 844 })

    await focusComposer(page)
    await page.keyboard.type(':sm')
    const popover = page.getByTestId('completion-popover')
    await expect(popover).toBeVisible()

    const box = await popover.boundingBox()
    expect(box).not.toBeNull()
    expect(box!.x).toBeGreaterThanOrEqual(0)
    expect(box!.x + box!.width).toBeLessThanOrEqual(391)

    const firstRow = popover.getByRole('option').first()
    await expect(firstRow).toBeVisible()
    const rowBox = await firstRow.boundingBox()
    expect(rowBox).not.toBeNull()
    expect(rowBox!.height).toBeGreaterThanOrEqual(40)
  })
})
