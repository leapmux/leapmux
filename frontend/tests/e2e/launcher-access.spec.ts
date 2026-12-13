import type { Locator, Page } from '@playwright/test'
import type { SafeInsets } from './helpers/safeArea'
import { expect } from '@playwright/test'
import { NAME_BYTE_LIMIT } from '../../src/generated/contracts/validate'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { holdWorkerReplies } from './helpers/holdWorkerReplies'
import { withExtraClients } from './helpers/multiClient'
import { applySimulatedSafeArea } from './helpers/safeArea'
import { activeXterm } from './helpers/terminal'
import { activeWorkspaceId, expandWorkspaceRow, loginViaToken, openAgentLauncher, openWorkspace, PLATFORM_MOD, sidebarLeaves, tabById, tiles, userBubbles, visibleLauncher, waitForActiveTabContext, waitForWorker, workspaceRow } from './helpers/ui'
import { listAgentsViaAPI, listTerminalsViaAPI } from './helpers/workerTabs'

for (const colorScheme of ['dark', 'light'] as const) {
  test(`keeps IME text and controls reachable at a 320px viewport in ${colorScheme}`, async ({ page, authenticatedEmptyWorkspace }) => {
    void authenticatedEmptyWorkspace
    await page.emulateMedia({ colorScheme })
    await page.setViewportSize({ width: 320, height: 650 })
    const launcher = visibleLauncher(page)
    const prompt = launcher.locator('[data-testid="launcher-editor"] .ProseMirror')
    await expect(prompt).toBeVisible()
    await waitForWorker(page)
    await expect(page.getByTestId('draft-tab')).toHaveCount(0)
    const before = await prompt.elementHandle()
    await prompt.focus()
    await prompt.dispatchEvent('compositionstart', { data: 'ㅎ' })
    await prompt.fill('한국어')
    await prompt.press(`${PLATFORM_MOD}+Enter`)
    await prompt.dispatchEvent('compositionend', { data: '한국어' })
    await expect(prompt).toHaveText('한국어')
    expect(await prompt.evaluate((current, previous) => current === previous, before)).toBe(true)
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await expect(page.getByTestId('tab-chip-count')).toHaveText('1')
    await page.getByTestId('tab-chip').click()
    const draft = page.getByTestId('draft-tab')
    await expect(draft).toHaveCount(1)
    await draft.getByRole('tab', { selected: true }).press('Enter')
    await expect(prompt).toHaveText('한국어')
    await launcher.getByRole('button', { name: 'Scratch', exact: true }).click()

    const send = launcher.getByRole('button', { name: 'Send', exact: true })
    await expect(send).toBeEnabled()
    // Observe Send activation without submitting this draft to the Worker.
    await send.evaluate((button) => {
      button.addEventListener('click', (event) => {
        event.preventDefault()
        button.dataset.sendActivated = 'true'
      })
    })
    await prompt.focus()
    await prompt.dispatchEvent('compositionstart', { data: 'ㅇ' })
    await prompt.fill('한국어 입력')
    await prompt.press(`${PLATFORM_MOD}+Enter`)
    await expect(send).not.toHaveAttribute('data-send-activated')
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await prompt.dispatchEvent('compositionend', { data: '한국어 입력' })
    await prompt.press(`${PLATFORM_MOD}+Enter`)
    await expect(send).toHaveAttribute('data-send-activated', 'true')

    await prompt.focus()
    await prompt.press('End')
    await prompt.press('Enter')
    await page.keyboard.type('둘째 줄')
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
  await launcher.getByTestId('choose-primary').click()
  const cancel = launcher.getByRole('button', { name: 'Cancel selection' })
  await expect(cancel).toBeVisible()
  await send.evaluate((el) => {
    el.addEventListener('click', (e) => {
      e.preventDefault()
      el.dataset.clicked = 'yes'
    })
  })
  await prompt.press(`${PLATFORM_MOD}+Enter`)
  await expect(send).not.toHaveAttribute('data-clicked')
  await prompt.press('Escape')
  await expect(cancel).toBeHidden()
  await expect(prompt).toHaveText('keep this local')
  await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
})

test('creates, navigates and discards with the keyboard and leaves the original tab untouched', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId, agentId } = authenticatedWorkspace
  await waitForActiveTabContext(page)
  const row = workspaceRow(page, workspaceId)
  const label = row.getByTestId('workspace-title').locator('..')
  await label.focus()
  await expect(label).toBeFocused()
  await page.keyboard.press('ArrowLeft')
  await expect(row).toHaveAttribute('data-expanded', 'false')
  await page.keyboard.press('Space')
  await expect(row).toHaveAttribute('data-expanded', 'true')
  await page.keyboard.press('ArrowRight')
  await expect(label).not.toBeFocused()
  await page.keyboard.press('ArrowLeft')
  await expect(label).toBeFocused()
  await page.keyboard.press('Shift+F10')
  await expect(page.getByTestId('workspace-context-menu').filter({ visible: true })).toBeVisible()
  await page.keyboard.press('Escape')
  await page.keyboard.press(`${PLATFORM_MOD}+Alt+n`)
  const title = page.getByRole('dialog', { name: 'New workspace' }).getByTestId('title-input')
  await expect(title).toBeFocused()
  await page.keyboard.type('Keyboard creation')
  await page.keyboard.press('Enter')
  await expect(title).toBeHidden()
  await expect(visibleLauncher(page)).toBeVisible()
  const created = await activeWorkspaceId(page)
  expect(created).not.toBe(workspaceId)
  try {
    const target = workspaceRow(page, created).getByTestId('workspace-title').locator('..')
    await target.press('Shift+F10')
    await workspaceRow(page, created)
      .getByRole('menuitem', { name: 'New agent...', exact: true })
      .press('Enter')
    const prompt = visibleLauncher(page).locator('[data-testid="launcher-editor"] .ProseMirror')
    await expect(prompt).toBeFocused()
    await page.keyboard.type('discard this')
    await page.keyboard.press('Escape')
    const discard = page.getByRole('dialog', { name: 'Confirm draft change' })
    await expect(discard).toBeVisible()
    await discard.getByRole('button', { name: 'Continue' }).press('Enter')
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
    await page.keyboard.press(`${PLATFORM_MOD}+Shift+t`)
    const launcher = visibleLauncher(page)
    const worker = launcher.getByTestId('worker-select-menu-trigger')
    await expect(worker).toBeFocused()
    await worker.press('Escape')
    await expect(launcher).toHaveCount(0)

    const label = workspaceRow(page, workspaceId).getByTestId('workspace-title').locator('..')
    await label.press('Shift+F10')
    await page.getByRole('menuitem', { name: 'New terminal...', exact: true }).press('Enter')
    await expect(worker).toBeFocused()
    await launcher.getByTestId('choose-primary').press('Enter')
    const root = launcher.getByRole('tree', { name: 'Directory tree' }).getByTestId('tree-root-node')
    await root.press('Enter')
    await expect(root).toHaveAttribute('aria-selected', 'true')
    await launcher.getByRole('button', { name: 'Use folder' }).press('Enter')
    const open = launcher.getByTestId('launch-terminal')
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
    const source = sidebarLeaves(page, workspaceId).filter({ visible: true }).and(page.locator(`[data-tab-id="${agentId}"]`))
    await source.press('Shift+F10')
    await source.getByRole('menuitem', { name: 'New child tab…' }).press('Enter')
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
    const open = launcher.getByRole('button', { name: 'Open file', exact: true })
    await expect(open).toBeDisabled()
    await launcher.getByRole('button', { name: 'Choose parent tab' }).press('Enter')
    const search = page.getByRole('searchbox', { name: 'Filter tabs' })
    await expect(search).toBeFocused()
    await page.keyboard.type('Replacement parent')
    await page.keyboard.press('ArrowDown')
    await page.keyboard.press('Enter')
    await expect(open).toBeEnabled()
    await open.press('Enter')
    const file = page.getByRole('dialog', { name: 'Open file' })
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

  test('opens Browser from stacked actions above the software keyboard after rotation', async ({ page, authenticatedEmptyWorkspace }) => {
    void authenticatedEmptyWorkspace
    const launcher = visibleLauncher(page)
    await waitForWorker(page)
    await launcher.getByRole('radio', { name: 'Browser' }).press('Space')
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
    const cancel = launcher.getByRole('button', { name: 'Cancel', exact: true })
    await simulateKeyboard(page, 139, 7, portrait)
    await expectActionInsideViewport(open, 320, 139, 7, portrait)
    expect(await cancel.evaluate(el => el.parentElement && getComputedStyle(el.parentElement).flexDirection)).toBe('column')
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
    await launcher.getByTestId('agent-provider-selector-trigger').press('Enter')
    await owner.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).press('Enter')
    await launcher.getByRole('button', { name: 'Scratch', exact: true }).press('Enter')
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
      await expect(pending).toContainText(workspaceTitle)
      const retry = pending.getByRole('button', { name: 'Retry same launch' })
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
  await page.getByTestId('make-grid').first().click()
  await page.getByTestId('grid-size-cell-1-2').click()
  await expect(tiles(page)).toHaveCount(6)

  const crampedTile = tiles(page).nth(1)
  await crampedTile.click()
  const tileLauncher = crampedTile.getByTestId('tab-launcher')
  await expect(tileLauncher).toHaveAttribute('data-full', 'false')
  await expect(tileLauncher.getByTestId('launcher-compact')).toBeVisible()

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

  // Full view covers only the center area: the left sidebar remains visible and outside the overlay.
  const overlayBox = await overlay.boundingBox()
  const sidebarBox = await workspaceRow(page, workspaceId).boundingBox()
  expect(overlayBox).not.toBeNull()
  expect(sidebarBox).not.toBeNull()
  expect(overlayBox!.x).toBeGreaterThanOrEqual(sidebarBox!.x + sidebarBox!.width - 2)

  // Top-right close (X) collapses Full view back to the compact card in the tile.
  await overlay.getByTestId('launcher-full-view-close').click()
  await expect(crampedTile.getByTestId('launcher-compact')).toBeVisible()
  await expect(overlay).toHaveCount(0)

  // Opening a fresh explicit draft in a cramped tile opens Full view automatically.
  const otherCrampedTile = tiles(page).nth(2)
  await otherCrampedTile.click()
  await expect(otherCrampedTile.getByTestId('launcher-compact')).toBeVisible()
  const newTab = otherCrampedTile.locator('[data-testid="new-tab-button"]:visible')
  if (await newTab.count()) {
    await newTab.first().click()
  }
  else {
    await otherCrampedTile.getByTestId('collapsed-overflow-button').click()
    await page.getByRole('menuitem', { name: 'New agent...', exact: true }).click()
  }
  await expect(overlay).toHaveAttribute('data-launcher-overlay-open', 'true')

  // Clicking an existing tab in the left sidebar auto-dismisses Full view.
  await expandWorkspaceRow(page, workspaceId)
  await sidebarLeaves(page, workspaceId).first().click()
  await expect(overlay).toHaveCount(0)
  await expect(tabById(page, agentId)).toBeVisible()
})
