import type { Locator, Page } from '@playwright/test'
import type { SafeInsets } from './helpers/safeArea'
import { realpathSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { NAME_BYTE_LIMIT } from '../../src/generated/contracts/validate'
import { AgentProvider, AgentStatus } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { accountStorageKey, PREFIX_LAUNCH_DIRECTORY, storageAccountFor } from '../../src/lib/browserStorage'
import { test } from './fixtures'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { holdWorkerReplies } from './helpers/holdWorkerReplies'
import { withExtraClients } from './helpers/multiClient'
import { createTestDirectory } from './helpers/runDirectory'
import { applySimulatedSafeArea } from './helpers/safeArea'
import { readEntry } from './helpers/storage'
import { tabIdSelector } from './helpers/tabSelectors'
import { activeXterm, waitForTerminalReady, waitForTerminalText } from './helpers/terminal'
import { activeWorkspaceId, branchGroupRow, chooseGitMode, clickBranchMenuItem, closeDraftTab, createEmptyWorkspace, directoryGroupRow, expandWorkspaceRow, expectPrimaryDirectory, launcherForTile, loginViaToken, openAgentLauncher, openFileInDiffMode, openWorkspace, PLATFORM_MOD, selectScratchFolder, setInitialBrowserPref, setWorkingDir, sidebarLeaves, tabById, tiles, userBubbles, visibleLauncher, waitForActiveTabContext, waitForWorker, workspaceRow } from './helpers/ui'
import { listAgentsViaAPI, listTerminalsViaAPI, waitForAgentStatusViaAPI } from './helpers/workerTabs'
import { showWorkspaceWithAgents } from './helpers/workspace'
import { commitFile, createGitRepo, initGitRepo, managedWorktreePath } from './helpers/worktree'

/** The button of a workspace row, which holds the title and takes the focus. */
const rowButton = (row: Locator) => row.getByTestId('workspace-title').locator('xpath=ancestor::button[1]')

for (const colorScheme of ['dark', 'light'] as const) {
  test(`keeps IME text and controls reachable at a 320px viewport in ${colorScheme}`, async ({ page, authenticatedEmptyWorkspace, modelScript }) => {
    void authenticatedEmptyWorkspace
    await modelScript.queue({ text: 'Korean prompt received.' })
    await page.emulateMedia({ colorScheme })
    await page.setViewportSize({ width: 320, height: 650 })
    const launcher = visibleLauncher(page)
    const prompt = launcher.locator('[data-testid="launcher-editor"] .ProseMirror')
    await expect(prompt).toBeVisible()
    await waitForWorker(page)
    await expect(page.getByTestId('draft-tab')).toHaveCount(0)
    const greeting = launcher.getByTestId('draft-greeting')
    await expect(greeting).toBeInViewport({ ratio: 1 })
    const initialGreeting = await greeting.textContent()
    await test.info().attach(`phone-greeting-${colorScheme}`, { body: await launcher.screenshot(), contentType: 'image/png' })
    const before = await prompt.elementHandle()
    await prompt.focus()
    await prompt.dispatchEvent('compositionstart', { data: 'ㅎ' })
    await prompt.fill('한국어')
    await prompt.press(`${PLATFORM_MOD}+Enter`)
    await prompt.dispatchEvent('compositionend', { data: '한국어' })
    await expect(prompt).toHaveText('한국어')
    await expect(greeting).toHaveText(initialGreeting!)
    expect(await prompt.evaluate((current, previous) => current === previous, before)).toBe(true)
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await expect(page.getByTestId('tab-chip-count')).toHaveText('1')
    await page.getByTestId('tab-chip').click()
    const draft = page.getByTestId('draft-tab')
    await expect(draft).toHaveCount(1)
    await draft.getByRole('tab', { selected: true }).press('Enter')
    await expect(prompt).toHaveText('한국어')
    await selectScratchFolder(launcher)

    const send = launcher.getByTestId('launch-agent')
    await expect(send).toBeEnabled()
    await prompt.focus()
    await prompt.dispatchEvent('compositionstart', { data: 'ㅇ' })
    await prompt.fill('한국어 입력')
    await prompt.press(`${PLATFORM_MOD}+Enter`)
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await prompt.dispatchEvent('compositionend', { data: '한국어 입력' })

    await prompt.focus()
    await prompt.press('End')
    await prompt.press('Enter')
    await page.keyboard.type(modelScript.prompt('둘째 줄'))
    await expect(prompt).toContainText('한국어 입력')
    await expect(prompt).toContainText('둘째 줄')
    await page.setViewportSize({ width: 650, height: 320 })
    await expect(prompt).toContainText('둘째 줄')
    await page.setViewportSize({ width: 320, height: 375 })
    await send.scrollIntoViewIfNeeded()
    await expect(send).toBeInViewport()
    expect(await launcher.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    await launcher.getByRole('radio', { name: 'Terminal', exact: true }).click()
    await expect(launcher.getByTestId('launch-terminal')).toBeVisible()
    await launcher.getByRole('radio', { name: 'Browser', exact: true }).click()
    await launcher.getByLabel('URL', { exact: true }).fill('localhost:5173')
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await launcher.getByRole('radio', { name: 'Agent', exact: true }).click()
    await expect(prompt).toContainText('한국어 입력')
    await expect(prompt).toContainText('둘째 줄')

    // After composition ended, $mod+Enter submits immediately without a modal and saves the unused Browser draft.
    await prompt.focus()
    await prompt.press(`${PLATFORM_MOD}+Enter`)
    await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
    await expect(page.getByRole('status').filter({ hasText: 'Saved unused Browser draft: localhost:5173' })).toBeVisible()
    await expect(page.getByTestId('tab-chip-count')).toHaveText('1')
    await expect(visibleLauncher(page)).toHaveCount(0)
    await modelScript.waitForSteps(1)
  })
}

test('keeps the launch local while the folder picker is open', async ({ page, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  await waitForActiveTabContext(page)
  const launcher = await openAgentLauncher(page)
  const prompt = launcher.locator('[data-testid="launcher-editor"] .ProseMirror')
  await prompt.fill('keep this local')
  const send = launcher.getByTestId('launch-agent')
  await expect(send).toBeEnabled()
  const choosePrimary = launcher.getByTestId('choose-primary')
  if (!await choosePrimary.isVisible())
    await launcher.getByTestId('primary-directory').click()
  await choosePrimary.click()
  const cancel = launcher.getByRole('button', { name: /^Cancel(?: selection)?$/ })
  await expect(cancel).toBeVisible()
  await page.keyboard.press(`${PLATFORM_MOD}+Enter`)
  await expect(page.getByTestId('tab')).toHaveCount(1)
  await page.keyboard.press('Escape')
  await expect(cancel).toBeHidden()
  await expect(prompt).toHaveText('keep this local')
  await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
})

test('creates, navigates and discards with the keyboard and leaves the original tab untouched', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId, agentId } = authenticatedWorkspace
  await waitForActiveTabContext(page)
  // The pending group disappears when the Worker reports the directory.
  // Moving focus into that temporary row loses it before ArrowLeft.
  const row = workspaceRow(page, workspaceId)
  await expect(directoryGroupRow(page, workspaceId)).toBeVisible()
  const label = rowButton(row)
  await label.focus()
  await expect(label).toBeFocused()
  await page.keyboard.press('ArrowLeft')
  await expect(row).toHaveAttribute('data-expanded', 'false')
  await page.keyboard.press('Space')
  await expect(row).toHaveAttribute('data-expanded', 'true')
  // The only folder of the workspace shares its row, so the tabs come next.
  await page.keyboard.press('ArrowRight')
  await expect(sidebarLeaves(page, workspaceId).first()).toBeFocused()
  await page.keyboard.press('ArrowLeft')
  await expect(label).toBeFocused()
  await page.keyboard.press('Shift+F10')
  await expect(page.getByTestId('workspace-context-menu').filter({ visible: true })).toBeVisible()
  await page.keyboard.press('Escape')
  await page.keyboard.press(`${PLATFORM_MOD}+Alt+n`)
  const launcher = visibleLauncher(page)
  const prompt = launcher.locator('[data-testid="launcher-editor"] .ProseMirror')
  await expect(launcher.getByTestId('launcher-new-workspace-note')).toBeVisible()
  await expect(prompt).toBeFocused()
  await page.keyboard.type('keep this for later')
  // The keyboard opens the workspace again, and the launcher keeps the text for the next start.
  await label.press('Enter')
  await expect(row).toHaveAttribute('data-active', 'true')
  await expect(launcher).toHaveCount(0)
  await page.keyboard.press(`${PLATFORM_MOD}+Alt+n`)
  await expect(prompt).toHaveText('keep this for later')

  const created = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'Keyboard target')
  try {
    const target = rowButton(workspaceRow(page, created))
    await target.press('Shift+F10')
    await workspaceRow(page, created)
      .getByRole('menuitem', { name: 'New Agent…', exact: true })
      .press('Enter')
    await expect(workspaceRow(page, created)).toHaveAttribute('data-active', 'true')
    await expect(prompt).toBeFocused()
    await page.keyboard.type('discard this')
    await page.keyboard.press('Escape')
    await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
    await expect(page.getByTestId('draft-tab')).toHaveCount(0)
    await expect(prompt).toHaveText('')
    await label.press('Enter')
    await expect(page.getByTestId('tab')).toHaveAttribute('data-tab-id', agentId)
  }
  finally { await deleteWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, created) }
})

test('focuses Terminal configuration from both keyboard entry points and selects a folder in the tree', async ({ browser, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId, agentId } = authenticatedWorkspace
  await withExtraClients(browser, leapmuxServer, 1, async ([page]) => {
    const replies = await holdWorkerReplies(page)
    await loginViaToken(page, leapmuxServer.adminToken)
    await openWorkspace(page, workspaceId)
    await waitForActiveTabContext(page)
    await page.keyboard.press(`${PLATFORM_MOD}+t`)
    const launcher = visibleLauncher(page)
    const commandInput = launcher.getByTestId('terminal-initial-command')
    const open = launcher.getByTestId('launch-terminal')
    await expect(open).toBeEnabled()
    await expect(commandInput).toBeFocused()
    await commandInput.press('Escape')
    await expect(launcher).toHaveCount(0)

    const label = rowButton(workspaceRow(page, workspaceId))
    await label.press('Shift+F10')
    await page.getByRole('menuitem', { name: 'New Terminal…', exact: true }).press('Enter')
    // With a default Worker home directory (or remembered directory), the
    // terminal launcher is immediately ready and focuses the initial command input.
    await expect(open).toBeEnabled()
    await expect(commandInput).toBeFocused()
    const pathInput = launcher.getByPlaceholder('Enter path…')
    if (!await pathInput.isVisible()) {
      const choosePrimary = launcher.getByTestId('choose-primary')
      if (!await choosePrimary.isVisible())
        await launcher.getByTestId('primary-directory').press('Enter')
      await choosePrimary.press('Enter')
    }
    const root = launcher.getByRole('tree', { name: 'Directory tree' }).getByTestId('tree-root-node')
    await root.press('Enter')
    await expect(root).toHaveAttribute('aria-selected', 'true')
    await launcher.getByRole('button', { name: 'Use Folder' }).press('Enter')
    await expect(open).toBeEnabled()
    const terminal = page.locator('[data-testid="tab"][data-tab-type="terminal"]')
    replies.hold()
    try {
      await open.press('Enter')
      await expect.poll(replies.count).toBeGreaterThan(0)
      await expect(terminal).toHaveCount(1)
      // Early publication activates the terminal and lets xterm take focus
      // before the Worker acknowledges the request.
      await expect(activeXterm(page).locator('textarea')).toBeFocused()
    }
    finally {
      replies.release()
    }
    await expect(page.getByTestId('terminal-startup-overlay')).toHaveCount(0)
    await expect(terminal).toHaveAttribute('aria-selected', 'true')
    await expect(tabById(page, agentId)).toBeVisible()
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const terminals = await listTerminalsViaAPI(hubUrl, adminToken, workerId, workspaceId)
    expect(terminals.map(tab => tab.id)).toEqual([await terminal.getAttribute('data-tab-id')])

    // Typing an initial command in the Terminal draft highlights syntax, honors
    // backslash continuation on bare Enter, and runs the completed command in the shell.
    await tabById(page, agentId).click()
    await expect(tabById(page, agentId)).toHaveAttribute('aria-selected', 'true')
    await page.keyboard.press(`${PLATFORM_MOD}+t`)
    await expect(commandInput).toBeFocused()
    await expect(launcher.getByTestId('terminal-command-box')).toHaveAttribute('data-theme', /^(light|dark)$/)
    const marker = 'LMX_INIT_CMD_OK'
    await commandInput.fill('echo \\')
    await expect(launcher.getByTestId('terminal-send-hint')).toContainText('for a new line')
    await commandInput.press('Enter')
    await expect(terminal).toHaveCount(1)
    await expect(commandInput).toHaveValue('echo \\\n')
    await commandInput.pressSequentially(`"${marker}"`)
    await expect(launcher.locator('[data-testid="terminal-command-highlight"] span[data-syntax-token]').first()).toBeVisible()
    await expect(launcher.getByTestId('terminal-command-cursor')).toHaveAttribute('data-cursor-state', 'blinking')
    await expect(open).toHaveText('Run in Terminal')
    await commandInput.press('Enter')
    await expect(terminal).toHaveCount(2)
    await waitForTerminalReady(page)
    await waitForTerminalText(page, marker)
  })
})

test('corrects the File parent with the keyboard after it moves to another workspace', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId, agentId, workingDir } = authenticatedWorkspace
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const destination = await createWorkspaceViaAPI(hubUrl, adminToken, 'Moved parent destination')
  try {
    await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      workspaceId,
      '--worker',
      workerId,
      '--dir',
      workingDir ?? leapmuxServer.dataDir,
      '--title',
      'Replacement parent',
    ])
    await waitForActiveTabContext(page)
    await expandWorkspaceRow(page, workspaceId)
    const source = sidebarLeaves(page, workspaceId).filter({ visible: true }).and(page.locator(tabIdSelector(agentId)))
    await source.press('Shift+F10')
    await source.getByRole('menuitem', { name: 'New Child Tab…' }).press('Enter')
    const launcher = visibleLauncher(page)
    await expect(launcher.getByRole('radio', { name: 'Browser' })).toHaveCount(0)
    await runCLI(cli, [
      'tab',
      'move',
      agentId,
      '--workspace',
      destination,
    ])
    const unavailable = launcher.getByText('The selected parent is unavailable.', { exact: false })
    await expect(unavailable).toBeVisible()
    await launcher.getByRole('radio', { name: 'File' }).press('Space')
    await expect(unavailable).toBeVisible()
    const open = launcher.getByRole('button', { name: 'Open File', exact: true })
    await expect(open).toBeDisabled()
    await launcher.getByRole('button', { name: 'Choose Parent Tab' }).press('Enter')
    const search = page.getByRole('combobox', { name: 'Filter tabs' })
    await expect(search).toBeFocused()
    await page.keyboard.type('Replacement parent')
    await page.keyboard.press('ArrowDown')
    await page.keyboard.press('Enter')
    await expect(open).toBeEnabled()
    await open.press('Enter')
    const file = page.getByRole('dialog', { name: 'Open File' })
    await expect(file.getByRole('button', { name: 'Parent tab, Replacement parent' })).toBeVisible()
    await file.getByRole('button', { name: 'Cancel' }).press('Enter')
  }
  finally { await deleteWorkspaceViaAPI(hubUrl, adminToken, destination) }
})

async function simulateKeyboard(page: Page, height: number, shift: number, insets: SafeInsets) {
  await applySimulatedSafeArea(page, insets)
  // Focusing the action runs the viewport hook again. Keep the simulated values
  // in effect while Chromium still reports its unoccluded viewport.
  await page.addStyleTag({ content: `html { --vvh: ${height}px !important; --vv-shift: ${shift}px !important; }` })
}

async function expectActionInsideViewport(action: Locator, width: number, height: number, shift: number, insets: SafeInsets) {
  await expect(action).toBeEnabled()
  await action.focus()
  await expect(action).toBeFocused()
  await expect.poll(async () => {
    const box = await action.boundingBox()
    if (!box)
      return ['The focused action has no bounding box.']
    return [
      box.y < shift + insets.top && `top ${box.y} < ${shift + insets.top}`,
      box.y + box.height > shift + height - insets.bottom && `bottom ${box.y + box.height} > ${shift + height - insets.bottom}`,
      box.x < insets.left && `left ${box.x} < ${insets.left}`,
      box.x + box.width > width - insets.right && `right ${box.x + box.width} > ${width - insets.right}`,
    ].filter(Boolean)
  }).toEqual([])
}

// A 1280 × 800 display at 400% browser zoom exposes 320 × 200 CSS pixels.
test.describe('launcher reflow at four physical pixels per CSS pixel', () => {
  test.use({
    viewport: { width: 320, height: 200 },
    deviceScaleFactor: 4,
  })

  test('opens Browser from stacked actions above the software keyboard after rotation', async ({ page, emptyWorkspace, leapmuxServer }) => {
    // At this zoom the setup banner leaves less height than a single action.
    await loginViaToken(page, leapmuxServer.adminToken)
    await page.goto('/icons/leapmux-icon-16.png')
    await setInitialBrowserPref(page, leapmuxServer.adminUserId, 'showDevtoolsReminders', false)
    await openWorkspace(page, emptyWorkspace.workspaceId)
    const launcher = visibleLauncher(page)
    await waitForWorker(page)
    const browser = launcher.getByRole('radio', { name: 'Browser' })
    await browser.press('Space')
    await expect(browser).toBeChecked()
    const portrait = {
      top: 9,
      right: 12,
      bottom: 11,
      left: 13,
    }
    const landscape = {
      top: 0,
      right: 24,
      bottom: 8,
      left: 24,
    }
    const open = launcher.getByRole('button', { name: 'Open', exact: true })
    await simulateKeyboard(page, 139, 7, portrait)
    await expectActionInsideViewport(open, 320, 139, 7, portrait)
    expect(await open.evaluate(el => el.parentElement && getComputedStyle(el.parentElement).flexDirection)).toBe('column')
    expect(await launcher.evaluate(el => [window.devicePixelRatio, window.innerWidth, el.scrollWidth <= el.clientWidth])).toEqual([4, 320, true])
    await page.setViewportSize({ width: 480, height: 180 })
    await simulateKeyboard(page, 122, 4, landscape)
    await open.blur()
    await expectActionInsideViewport(open, 480, 122, 4, landscape)
    await open.press('Enter')
    await expect(page.getByTestId('tab-chip-count')).toHaveText('1')
    await expect(page.locator('[data-testid="browser-url"]:visible')).toBeVisible()
  })
})

test('sends an Agent launch by keyboard and retries its lost Worker reply inside the visible viewport', async ({ browser, page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  const { adminToken, hubUrl, workerId } = leapmuxServer
  const workspaceTitle = 'Recovery for '.padEnd(NAME_BYTE_LIMIT, 'PendingWorkspaceTitle')
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await runCLI(cli, [
    'workspace',
    'rename',
    workspaceId,
    workspaceTitle,
  ])
  await withExtraClients(browser, leapmuxServer, 1, async ([owner]) => {
    const replies = await holdWorkerReplies(owner)
    await loginViaToken(owner, adminToken)
    await openWorkspace(owner, workspaceId)
    await waitForWorker(owner)
    const launcher = visibleLauncher(owner)
    await launcher.getByTestId('launcher-model-picker-trigger').press('Enter')
    await owner.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).press('Enter')
    await selectScratchFolder(launcher, { viaKeyboard: true })
    await modelScript.queue({ text: 'One keyboard launch received.' })
    const prompt = launcher.locator('[data-testid="launcher-editor"] .ProseMirror')
    await prompt.focus()
    await owner.keyboard.type(modelScript.prompt('Only one keyboard launch.'))
    const send = launcher.getByTestId('launch-agent')
    await expect(send).toBeEnabled()
    replies.hold()
    try {
      await prompt.press(`${PLATFORM_MOD}+Enter`)
      await expect.poll(replies.count).toBeGreaterThan(0)
      await expect(page.getByTestId('tab')).toHaveCount(1)
      await expect(owner.getByTestId('tab')).toHaveCount(1)
      const original = await page.getByTestId('tab').getAttribute('data-tab-id')
      if (!original)
        throw new Error('The published Agent tab has no ID.')
      await expect(tabById(owner, original)).toHaveAttribute('aria-selected', 'true')
      await expect(launcher).toHaveCount(0)
      await replies.disconnect()

      await owner.setViewportSize({ width: 320, height: 375 })
      const chip = owner.getByTestId('tab-chip')
      await chip.press('Enter')
      await expect(chip).toHaveAttribute('aria-expanded', 'true')
      const sheet = owner.getByRole('dialog', { name: 'Switch tab' })
      const pending = sheet.getByRole('region', { name: 'Pending launches' })
      await expect(pending).toBeVisible()
      await expect(pending.getByRole('heading').locator('.badge[data-variant="secondary"]')).toHaveText('1')
      await expect(pending).toContainText(workspaceTitle)
      const retry = pending.getByRole('button', { name: 'Retry Same Launch' })
      const insets = {
        top: 20,
        right: 8,
        bottom: 16,
        left: 8,
      }
      await simulateKeyboard(owner, 228, 8, insets)
      const content = sheet.getByTestId('tab-sheet-list').locator('..')
      await expect.poll(() => content.evaluate(el => ({
        scrollsVertically: el.scrollHeight > el.clientHeight,
        scrollsHorizontally: el.scrollWidth > el.clientWidth,
      }))).toEqual({ scrollsVertically: true, scrollsHorizontally: false })
      await expectActionInsideViewport(retry, 320, 228, 8, insets)
      await expect(retry).toBeInViewport({ ratio: 1 })
      await retry.press('Enter')
      await expect(pending).toHaveCount(0)
      await expect(sheet).toBeVisible()
      await modelScript.waitForSteps(1)
      await expect(userBubbles(page).filter({ hasText: 'Only one keyboard launch.' })).toHaveCount(1)
      expect((await listAgentsViaAPI(hubUrl, adminToken, workerId, workspaceId)).map(agent => agent.id)).toEqual([original])
    }
    finally { replies.release() }
  })
})

test('shows a compact launcher card in cramped grid tiles and opens center-area Full view with top-right close and auto-dismiss on navigation', async ({ page, authenticatedWorkspace }) => {
  const { workspaceId, agentId } = authenticatedWorkspace
  await page.setViewportSize({ width: 1280, height: 720 })

  // 2x2 grid tiles (~515x320 at 1280x720) are below CRAMPED_MIN_HEIGHT_PX=420 and show compact cards.
  await page.getByTestId('make-grid').first().click()
  await page.getByTestId('grid-size-cell-1-1').click()
  await expect(tiles(page)).toHaveCount(4)
  await tiles(page).nth(1).click()
  await expect((await launcherForTile(tiles(page).nth(1))).getByTestId('launcher-compact')).toBeVisible()
  await page.getByTestId('close-grid').click()
  const closeTabs = page.getByRole('dialog', { name: 'Close Tabs' })
  await expect(closeTabs).toBeVisible()
  await closeTabs.getByRole('button', { name: 'Move Tabs' }).click()
  await expect(tiles(page)).toHaveCount(1)

  // 3x2 grid tiles show compact cards and support Full view expand/close/auto-dismiss.
  await page.getByTestId('make-grid').first().click()
  await page.getByTestId('grid-size-cell-1-2').click()
  await expect(tiles(page)).toHaveCount(6)

  const crampedTile = tiles(page).nth(1)
  await crampedTile.click()
  const tileLauncher = await launcherForTile(crampedTile)
  await expect(tileLauncher).toHaveAttribute('data-full', 'false')
  await expect(tileLauncher.getByTestId('launcher-compact')).toBeVisible()

  const compactGreeting = tileLauncher.getByTestId('draft-greeting')
  await expect(compactGreeting).toBeInViewport({ ratio: 1 })
  const greeting = await compactGreeting.textContent()
  await test.info().attach('compact-greeting', { body: await tileLauncher.screenshot(), contentType: 'image/png' })

  // Compact launcher content stays vertically centered in the tile (no Oat tabpanel top-padding offset).
  const compactCenterDelta = await tileLauncher.evaluate((panel) => {
    const compact = panel.querySelector('[data-testid="launcher-compact"]')!
    const kids = Array.from(compact.children)
    const panelRect = panel.getBoundingClientRect()
    const top = Math.min(...kids.map(k => k.getBoundingClientRect().top))
    const bottom = Math.max(...kids.map(k => k.getBoundingClientRect().bottom))
    return Math.abs(((top + bottom) / 2) - ((panelRect.top + panelRect.bottom) / 2))
  })
  expect(compactCenterDelta).toBeLessThanOrEqual(2)

  // Clicking a quick-start button switches mode and opens the center-area Full view overlay.
  await tileLauncher.getByTestId('launcher-quick-terminal').click()
  const overlay = page.getByTestId('launcher-full-view')
  await expect(overlay).toHaveAttribute('data-launcher-overlay-open', 'true')
  await expect(overlay.getByRole('radio', { name: 'Terminal', exact: true })).toBeChecked()
  await expect(overlay.getByTestId('draft-greeting')).toHaveText(greeting!)

  // Full view covers only the center area: the left sidebar remains visible and outside the overlay.
  const overlayBox = await overlay.boundingBox()
  const sidebarBox = await workspaceRow(page, workspaceId).boundingBox()
  expect(overlayBox).not.toBeNull()
  expect(sidebarBox).not.toBeNull()
  expect(overlayBox!.x).toBeGreaterThanOrEqual(sidebarBox!.x + sidebarBox!.width - 2)

  // Top-right "Exit full view" collapses Full view back to the compact card in the tile.
  await expect(overlay.getByTestId('launcher-full-view-close')).toContainText('Exit Full View')
  await overlay.getByTestId('launcher-full-view-close').click()
  await expect((await launcherForTile(crampedTile)).getByTestId('launcher-compact')).toBeVisible()
  await expect(overlay).toHaveCount(0)

  // Opening a fresh explicit draft in a cramped tile opens Full view automatically.
  const otherCrampedTile = tiles(page).nth(2)
  await otherCrampedTile.click()
  await expect((await launcherForTile(otherCrampedTile)).getByTestId('launcher-compact')).toBeVisible()
  const newTab = otherCrampedTile.locator('[data-testid="new-tab-button"]:visible')
  if (await newTab.count()) {
    await newTab.first().click()
  }
  else {
    await otherCrampedTile.getByTestId('collapsed-overflow-button').click()
    await page.getByRole('menuitem', { name: 'New Agent…', exact: true }).click()
  }
  await expect(overlay).toHaveAttribute('data-launcher-overlay-open', 'true')

  // Collapsing an explicit draft shows the compact card with a Close button.
  await overlay.getByTestId('launcher-full-view-close').click()
  await expect((await launcherForTile(otherCrampedTile)).getByTestId('launcher-compact').getByRole('button', { name: 'Close', exact: true })).toBeVisible()

  // Re-expanding and clicking an existing tab in the left sidebar auto-dismisses Full view.
  await (await launcherForTile(otherCrampedTile)).getByTestId('launcher-open-full').click()
  await expect(overlay).toHaveAttribute('data-launcher-overlay-open', 'true')
  await expandWorkspaceRow(page, workspaceId)
  await sidebarLeaves(page, workspaceId).first().click()
  await expect(overlay).toHaveCount(0)
  await expect(tabById(page, agentId)).toBeVisible()
})

/** Whether a click on the centre of `target` reaches it, and nothing that covers it. */
async function takesClicks(target: Locator): Promise<boolean> {
  return target.evaluate((el) => {
    const { left, top, width, height } = el.getBoundingClientRect()
    return el.contains(document.elementFromPoint(left + width / 2, top + height / 2))
  })
}

test('covers the floating toolbar of a file in another tile with the center-area Full view', async ({ page, leapmuxServer }) => {
  const dir = createTestDirectory('leapmux-e2e-full-view-')
  try {
    initGitRepo(dir)
    commitFile(dir, 'notes.txt', 'original\n', 'initial')
    writeFileSync(join(dir, 'notes.txt'), 'changed\n')
    await page.setViewportSize({ width: 1280, height: 720 })
    await showWorkspaceWithAgents(page, leapmuxServer, 'Full View Cover', { workingDir: dir })
    await openFileInDiffMode(page, 'changed', 'notes.txt')

    await page.getByTestId('make-grid').first().click()
    await page.getByTestId('grid-size-cell-1-1').click()
    await expect(tiles(page)).toHaveCount(4)
    const headButton = tiles(page).first().getByTestId('diff-mode-head')
    await expect(headButton).toBeVisible()
    await expect.poll(() => takesClicks(headButton)).toBe(true)

    const crampedTile = tiles(page).nth(1)
    await crampedTile.click()
    await (await launcherForTile(crampedTile)).getByTestId('launcher-quick-terminal').click()
    const overlay = page.getByTestId('launcher-full-view')
    await expect(overlay).toHaveAttribute('data-launcher-overlay-open', 'true')
    await expect.poll(() => takesClicks(headButton)).toBe(false)
    // The controls of the Full view itself stay on top.
    const exit = overlay.getByTestId('launcher-full-view-close')
    await expect.poll(() => takesClicks(exit)).toBe(true)

    await exit.click()
    await expect(overlay).toHaveCount(0)
    await expect.poll(() => takesClicks(headButton)).toBe(true)
  }
  finally {
    rmSync(dir, { recursive: true, force: true })
  }
})

test('degrades narrow launcher to icon-only mode pills and overflow menu while keeping Terminal Enter launch working', async ({ page, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  await waitForActiveTabContext(page)
  await page.setViewportSize({ width: 340, height: 680 })
  await page.locator('[data-testid="new-tab-button"]:visible').first().click()
  const launcher = visibleLauncher(page)
  await waitForWorker(page)

  // Select Claude Code (which exposes Effort + Mode) so overflow collapse into [...] is exercised deterministically.
  await launcher.getByTestId('launcher-model-picker-trigger').click()
  await page.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()

  // Mode pills render icon-only with accessible names at <= 460px width.
  const agentPill = launcher.getByRole('radio', { name: 'Agent', exact: true })
  await expect(agentPill).toBeVisible()
  expect(await agentPill.evaluate(el => el.textContent?.trim() ?? '')).toBe('')

  // Composer footer collapses Effort and Mode into the [...] menu while keeping both clickable.
  const footer = launcher.getByTestId('launcher-composer-footer')
  await expect(footer).toHaveAttribute('data-overflow-tier', /[23]/)
  const moreTrigger = launcher.getByTestId('launcher-more-options-trigger')
  await expect(moreTrigger).toBeVisible()
  await moreTrigger.click()
  const moreMenu = page.getByTestId('launcher-more-options-menu')
  await expect(moreMenu).toBeVisible()
  const collapsedEffort = moreMenu.getByTestId('launcher-effort-trigger')
  const collapsedMode = moreMenu.getByTestId('launcher-mode-trigger')
  await expect(collapsedEffort).toBeVisible()
  await expect(collapsedMode).toBeVisible()
  await collapsedEffort.click()
  const effortPopover = page.getByTestId('launcher-effort-popover')
  await expect(effortPopover).toBeVisible()
  await effortPopover.getByRole('menuitemradio').first().click()
  await expect(effortPopover).toBeHidden()
  await expect(moreMenu).toBeHidden()

  // Switching to Terminal focuses the initial command input so bare Enter launches directly.
  await launcher.getByRole('radio', { name: 'Terminal', exact: true }).click()
  const openTerm = launcher.getByTestId('launch-terminal')
  const commandInput = launcher.getByTestId('terminal-initial-command')
  await expect(openTerm).toBeEnabled()
  await expect(commandInput).toBeFocused()
  await page.keyboard.press('Enter')
  // Editing Effort in Agent mode is configuration only, so launching Terminal proceeds immediately with zero modal.
  await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
  await expect(activeXterm(page)).toBeVisible()
  await expect(page.getByTestId('tab-chip-count')).toHaveText('2')
})

test('shows Pinned and Recent inline when no folder is selected and inside the folder chip popover once selected', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId } = authenticatedWorkspace
  const { dataDir } = leapmuxServer
  const repoDir = createGitRepo(dataDir, 'chip-popover-pin')
  const gitAgentId = await openAgentViaAPI(leapmuxServer, workspaceId, repoDir)
  await expect(tabById(page, gitAgentId)).toBeVisible()
  await tabById(page, gitAgentId).getByRole('tab').click()
  await waitForActiveTabContext(page)

  // Pin the git checkout so the workspace has a Pinned folder in addition to Recent folders.
  await expandWorkspaceRow(page, workspaceId)
  const branchRow = branchGroupRow(page, workspaceId)
  await clickBranchMenuItem(branchRow, 'Pin Checkout')
  await expect(branchRow.getByLabel('Pinned')).toBeVisible()

  // New agent starts in the folder of the active tab, so Pinned/Recent live inside the folder chip popover.
  await page.locator('[data-testid="new-tab-button"]:visible').first().click()
  const launcher = visibleLauncher(page)
  await waitForWorker(page)
  await expect(launcher.getByTestId('primary-directory')).toBeVisible()
  await expect(launcher.getByTestId('launcher-quick-folders')).not.toBeVisible()
  await launcher.getByTestId('primary-directory').click()
  await expect(launcher.getByTestId('launcher-quick-folders')).toBeVisible()
  await expect(launcher.getByTestId('launcher-pinned-folders')).toBeVisible()
  await launcher.getByTestId('launcher-pinned-folders').getByRole('button').first().click()
  await expect(launcher.getByTestId('launcher-quick-folders')).not.toBeVisible()

  // Removing the selected folder clears the chip and expands Pinned/Recent inline below the chip bar.
  await launcher.getByTestId('choose-primary').click()
  await launcher.getByRole('button', { name: 'Remove', exact: true }).click()
  await expect(launcher.getByTestId('primary-directory')).toHaveCount(0)
  await expect(launcher.getByTestId('launcher-quick-folders')).toBeVisible()
  await expect(launcher.getByTestId('launcher-pinned-folders')).toBeVisible()
})

test('starts New Agent and New Terminal in the folder of the active tab', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId } = authenticatedWorkspace
  const { dataDir } = leapmuxServer
  const folders = [
    createGitRepo(dataDir, 'active-folder-one'),
    createGitRepo(dataDir, 'active-folder-two'),
  ]
  const agents: { id: string, folder: string }[] = []
  for (const folder of folders)
    agents.push({ id: await openAgentViaAPI(leapmuxServer, workspaceId, folder), folder })
  const launcher = visibleLauncher(page)
  const show = async ({ id, folder }: { id: string, folder: string }) => {
    await tabById(page, id).getByRole('tab').click()
    await expect(page.locator('[data-working-dir]:visible').first()).toHaveAttribute('data-working-dir', folder)
  }

  // The button of the tab bar. An untouched launcher moves to the folder of the other tab.
  for (const agent of [...agents, agents[0]!]) {
    await show(agent)
    await page.locator('[data-testid="new-tab-button"]:visible').first().click()
    await expectPrimaryDirectory(launcher, agent.folder)
    await expect(launcher.getByTestId('git-mode-trigger')).toContainText('Use Current State')
    await expect(page.getByTestId('draft-tab')).toHaveCount(1)
  }
  await closeDraftTab(page)

  // The item of the arrow menu and the shortcut.
  await show(agents[1]!)
  await expectPrimaryDirectory(await openAgentLauncher(page), agents[1]!.folder)
  await closeDraftTab(page)
  await show(agents[0]!)
  await page.keyboard.press(`${PLATFORM_MOD}+t`)
  await expect(launcher.getByTestId('launch-terminal')).toBeVisible()
  await expectPrimaryDirectory(launcher, agents[0]!.folder)

  // A folder that the user chose stays in its launcher.
  await setWorkingDir(page, agents[1]!.folder)
  await show(agents[0]!)
  await page.locator('[data-testid="new-terminal-button"]:visible').first().click()
  await expectPrimaryDirectory(launcher, agents[0]!.folder)
  await expect(page.getByTestId('draft-tab')).toHaveCount(2)
  await page.getByTestId('draft-tab').getByRole('tab', { selected: false }).click()
  await expectPrimaryDirectory(launcher, agents[1]!.folder)
})

test('falls back to the home folder when the folder of the active tab is gone', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  test.skip(process.platform === 'win32', 'Windows does not remove the working directory of a running agent')
  const { workspaceId } = authenticatedWorkspace
  const folder = createTestDirectory('leapmux-e2e-gone-folder-')
  try {
    const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, folder)
    await tabById(page, agentId).getByRole('tab').click()
    await expect(page.locator('[data-working-dir]:visible').first()).toHaveAttribute('data-working-dir', folder)
    // The launcher waits for the folder of a tab that starts, because the start can create it.
    await waitForAgentStatusViaAPI(leapmuxServer, workspaceId, agentId, AgentStatus.ACTIVE)
    rmSync(folder, { recursive: true, force: true })
    const home = realpathSync(leapmuxServer.agentEnv.HOME!)
    await page.locator('[data-testid="new-tab-button"]:visible').first().click()
    await expectPrimaryDirectory(visibleLauncher(page), home)
    await closeDraftTab(page)

    // A draft closes to its next neighbor, which may belong to a different folder.
    await tabById(page, agentId).getByRole('tab').click()
    await expect(page.locator('[data-working-dir]:visible').first()).toHaveAttribute('data-working-dir', folder)
    // The icons of the arrow menu open the launcher instead of a tab that fails.
    const tabs = await page.getByTestId('tab').count()
    await page.locator('[data-testid="tab-more-menu"]:visible, [data-testid="collapsed-new-tab-button"]:visible').first().click()
    await page.locator('menu[popover]:visible [data-testid="menu-new-terminal-shell"]').first().click()
    await expect(visibleLauncher(page).getByTestId('launch-terminal')).toBeVisible()
    await expectPrimaryDirectory(visibleLauncher(page), home)
    await expect(page.getByTestId('tab')).toHaveCount(tabs)
  }
  finally {
    rmSync(folder, { recursive: true, force: true })
  }
})

test('defaults an untargeted launcher to the home folder, starts in the worktree of the active tab, and remembers only a chosen folder', async ({ page, leapmuxServer, authenticatedEmptyWorkspace }) => {
  void authenticatedEmptyWorkspace
  const repoDir = createGitRepo(leapmuxServer.dataDir, 'issue-773-repo')
  const launcher = visibleLauncher(page)
  await waitForWorker(page)

  // 1. With no remembered directory, untargeted launcher selects the Worker user's home directory.
  await expectPrimaryDirectory(launcher, realpathSync(leapmuxServer.agentEnv.HOME!))

  // 2. Select a Git repo, choose "Create new worktree", and launch an Agent.
  await setWorkingDir(page, repoDir)
  await chooseGitMode(page, 'Create New Worktree')
  const branch = 'feat-773'
  await launcher.getByPlaceholder('feature-branch').fill(branch)
  await launcher.getByTestId('launch-agent').click()
  await expect(launcher).toHaveCount(0)
  await waitForActiveTabContext(page)

  // Verify IndexedDB remembered the selected repo (not the created worktree path).
  const account = storageAccountFor(new URL(leapmuxServer.hubUrl).origin, leapmuxServer.adminUserId)
  const storedKey = accountStorageKey(account, `${PREFIX_LAUNCH_DIRECTORY}${leapmuxServer.workerId}`)
  await expect.poll(async () => (await readEntry(page, storedKey))?.v).toBe(repoDir)

  // 3. Reopen the launcher untargeted while on the worktree tab: it starts in
  //    that worktree with "Use Current State", without a remap to `repoDir`.
  const worktreeDir = managedWorktreePath(repoDir, branch)
  const reopened = await openAgentLauncher(page)
  await expectPrimaryDirectory(reopened, worktreeDir)
  await expect(reopened.getByTestId('git-mode-trigger')).toContainText('Use Current State')

  // 4. A start in the folder of the active tab keeps the remembered folder,
  //    which an empty workspace then suggests.
  await reopened.getByTestId('launch-agent').click()
  await expect(launcher).toHaveCount(0)
  await expect(page.getByTestId('tab')).toHaveCount(2)
  await createEmptyWorkspace(page, 'Remembered folder')
  const created = await activeWorkspaceId(page)
  try {
    await waitForWorker(page)
    await expectPrimaryDirectory(launcher, repoDir)
    expect((await readEntry(page, storedKey))?.v).toBe(repoDir)
  }
  finally {
    await deleteWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, created)
  }
})
