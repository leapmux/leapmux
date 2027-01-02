import type { Locator, Page } from '@playwright/test'
import { existsSync } from 'node:fs'
import { lstat, readFile, readlink, unlink, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { TAURI_IPC_HEADER_SESSION_BINDING } from '../../src/generated/contracts/desktop'
import {
  DevtoolsStatusSchema,
  DiffWorkerSkillsResponseSchema,
  GetDevtoolsResponseSchema,
  SetDevtoolsRequestSchema,
  SetDevtoolsResponseSchema,
  SetupCapability,
  SetupCapabilityState,
  SetupCapabilityStatusSchema,
  SetupNoteKind,
  SetupNoteSeverity,
  SetupShell,
} from '../../src/generated/proto/leapmux/v1/setup_pb'
import { TerminalStatus } from '../../src/generated/proto/leapmux/v1/terminal_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, listWorkersViaAPI } from './helpers/api'
import { installDesktopBridgeMock } from './helpers/desktopProxyMock'
import { fixturePath, runDevtoolsCLI, startDevtoolsWorker } from './helpers/devtools'
import { setupFixtureRequired } from './helpers/fixtureRequirements'
import { withExtraClients } from './helpers/multiClient'
import { preferenceScopeChip, setPreferenceScope } from './helpers/preferences'
import { retryUntilPass } from './helpers/retryUntilPass'
import { isInsideDirectory } from './helpers/runRoot'
import { terminalXterm, typeInTerminal, waitForTerminalReady, waitForTerminalText } from './helpers/terminal'
import { appMenuTrigger, expandSidebarSection, getBrowserPrefValue, gotoWorkspace, loginViaToken, openTerminalLauncher, openWorkspace, pickMenuOption, pickPosixShell, preferencesView, setWorkingDir, sidebarSectionHeader, stableBox, tabById, terminalTabs } from './helpers/ui'
import { listTerminalsViaAPI } from './helpers/workerTabs'

async function openDevtools(page: Page) {
  await appMenuTrigger(page).click()
  await page.getByRole('menuitem', { name: 'Developer Tools…' }).click()
  const panel = page.getByTestId('devtools')
  await expect(panel.getByRole('table')).toHaveAttribute('aria-busy', 'false')
  return panel
}

for (const action of ['Review…', 'Remind Me Later', 'Turn Off on This Device', 'Turn Off for Account']) {
  test(`closes the invitation in another client after ${action}`, setupFixtureRequired, async ({ page, browser, leapmuxServer, authenticatedWorkspace }) => {
    await withExtraClients(browser, leapmuxServer, 1, async ([other]) => {
      await gotoWorkspace(other, leapmuxServer.adminToken, authenticatedWorkspace.workspaceId)
      const invitation = page.getByRole('complementary', { name: 'Developer tools invitation' })
      const peer = other.getByRole('complementary', { name: 'Developer tools invitation' })
      await expect(invitation).toBeVisible()
      await expect(peer).toBeVisible()
      if (action === 'Review…') {
        await invitation.getByRole('button', { name: action }).click()
        await expect(page.getByTestId('devtools-detail')).toBeVisible()
      }
      else {
        await invitation.getByRole('button', { name: 'Dismiss' }).click()
        const dialog = page.getByRole('dialog', { name: 'Pause or turn off setup reminders?' })
        await dialog.getByRole('button', { name: 'Cancel' }).click()
        await expect(peer).toBeVisible()
        await invitation.getByRole('button', { name: 'Dismiss' }).click()
        await dialog.getByRole('button', { name: action }).click()
        await expect(invitation).toBeHidden()
      }
      await expect(peer).toBeHidden()
      await openDevtools(other)
      const toggle = other.getByRole('switch', { name: 'Show setup reminders' })
      if (action === 'Turn Off for Account')
        await expect(toggle).not.toBeChecked()
      else
        await expect(toggle).toBeChecked()
      await expect(preferenceScopeChip(other, 'devtools.reminders')).toHaveText(/Account default/)
    })
  })
}

test('pauses reminders on this device for 24 hours across reloads without changing the switch', setupFixtureRequired, async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  void authenticatedWorkspace
  const invitation = page.getByRole('complementary', { name: 'Developer tools invitation' })
  await invitation.getByRole('button', { name: 'Dismiss' }).click()
  const dialog = page.getByRole('dialog', { name: 'Pause or turn off setup reminders?' })
  await expect(dialog).toContainText('24 hours')
  const before = await page.evaluate(() => Date.now())
  await dialog.getByRole('button', { name: 'Remind Me Later' }).click()
  await expect(invitation).toBeHidden()
  const day = 24 * 60 * 60 * 1000
  const after = await page.evaluate(() => Date.now())
  await expect.poll(() => getBrowserPrefValue(page, leapmuxServer.adminUserId, 'devtoolsRemindersPausedUntil')).toBeGreaterThanOrEqual(before + day)
  await page.reload()
  await openDevtools(page)
  await expect(preferenceScopeChip(page, 'devtools.reminders')).toHaveText(/Account default/)
  await expect(page.getByRole('switch', { name: 'Show setup reminders' })).toBeChecked()
  expect(await getBrowserPrefValue(page, leapmuxServer.adminUserId, 'devtoolsRemindersPausedUntil')).toBeLessThanOrEqual(after + day)
  await page.keyboard.press('Escape')
  await expect(page.getByTestId('devtools')).toBeHidden()
  await expect(invitation).toBeHidden()
})

test('confirms account-wide dismissal on mobile and restores setup reminders on the web', setupFixtureRequired, async ({ page, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  const invitation = page.getByRole('complementary', { name: 'Developer tools invitation' })
  await invitation.getByRole('button', { name: 'Review…' }).click()
  await expect(page.getByTestId('devtools-detail')).toBeVisible()
  const toggle = page.getByRole('switch', { name: 'Show setup reminders' })
  await expect(toggle).toBeChecked()
  await page.keyboard.press('Escape')
  await expect(toggle).toBeHidden()

  await page.setViewportSize({ width: 390, height: 844 })
  await expect(invitation).toBeVisible()
  const dismiss = invitation.getByRole('button', { name: 'Dismiss' })
  await dismiss.click()
  const dialog = page.getByRole('dialog', { name: 'Pause or turn off setup reminders?' })
  await expect(dialog.getByRole('button', { name: 'Turn Off on This Device' })).toBeVisible()
  await expect(dialog).toContainText('devices that use the account default')
  await expect(dialog).toContainText('Preferences → Developer Tools → Show setup reminders')
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  await expect(invitation).toBeVisible()
  await dismiss.click()
  const saved = page.waitForResponse(response => response.url().endsWith('/UpdateUserSetting') && response.ok())
  await dialog.getByRole('button', { name: 'Turn Off for Account' }).click()
  await saved
  await expect(invitation).toBeHidden()
  await page.setViewportSize({ width: 1280, height: 800 })
  await page.reload()
  const panel = await openDevtools(page)
  await expect(toggle).not.toBeChecked()
  await expect(invitation).toBeHidden()
  await toggle.click()
  await expect(toggle).toBeChecked()
  await page.keyboard.press('Escape')
  await expect(panel).toBeHidden()
  await expect(invitation).toBeVisible()
})

test('keeps dismissal on this device until the user restores the account default', setupFixtureRequired, async ({ page, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  const invitation = page.getByRole('complementary', { name: 'Developer tools invitation' })
  const toggle = page.getByRole('switch', { name: 'Show setup reminders' })
  const chip = preferenceScopeChip(page, 'devtools.reminders')
  await invitation.getByRole('button', { name: 'Dismiss' }).click()
  const dialog = page.getByRole('dialog', { name: 'Pause or turn off setup reminders?' })
  await expect(dialog.getByRole('button', { name: 'Turn Off for Account' })).toBeVisible()
  await dialog.getByRole('button', { name: 'Turn Off on This Device' }).click()
  await expect(invitation).toBeHidden()
  await page.reload()

  await openDevtools(page)
  await expect(chip).toHaveText(/This device/)
  await expect(toggle).not.toBeChecked()
  await expect(invitation).toBeHidden()
  await setPreferenceScope(page, 'devtools.reminders', 'account')
  await expect(toggle).toBeChecked()
  await page.keyboard.press('Escape')
  await expect(toggle).toBeHidden()
  await expect(invitation).toBeVisible()
})

test('removes an enabled device override when turning off reminders for the account', setupFixtureRequired, async ({ page, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  const invitation = page.getByRole('complementary', { name: 'Developer tools invitation' })
  const toggle = page.getByRole('switch', { name: 'Show setup reminders' })
  await openDevtools(page)
  await setPreferenceScope(page, 'devtools.reminders', 'device')
  await expect(toggle).toBeChecked()
  await page.keyboard.press('Escape')
  await expect(toggle).toBeHidden()

  await invitation.getByRole('button', { name: 'Dismiss' }).click()
  const dialog = page.getByRole('dialog', { name: 'Pause or turn off setup reminders?' })
  await expect(dialog).toContainText('removes the reminder override on this device')
  await dialog.getByRole('button', { name: 'Turn Off for Account' }).click()
  await expect(invitation).toBeHidden()
  await page.reload()
  await openDevtools(page)
  await expect(preferenceScopeChip(page, 'devtools.reminders')).toHaveText(/Account default/)
  await expect(toggle).not.toBeChecked()
})

test('toggles Terminal and Coding agents on a real Worker and preserves edited skills on turn-off', setupFixtureRequired, async ({ page, leapmuxServer, authenticatedWorkspace }) => {
  const windows = process.platform === 'win32'
  const { hubUrl, adminToken } = leapmuxServer
  const worker = await startDevtoolsWorker(leapmuxServer, 'DevBox')
  try {
    const terminalLauncher = await openTerminalLauncher(page)
    await pickMenuOption(terminalLauncher, 'worker-select-menu', worker.workerId)
    await setWorkingDir(page, worker.home)
    if (!windows)
      await pickPosixShell(terminalLauncher)
    await terminalLauncher.getByTestId('launch-terminal').click()
    await expect(terminalTabs(page)).toHaveCount(1)
    const terminalId = (await terminalTabs(page).getAttribute('data-tab-id'))!
    const terminal = tabById(page, terminalId)
    const readWorkerTerminal = async () => (await listTerminalsViaAPI(hubUrl, adminToken, worker.workerId, authenticatedWorkspace.workspaceId))
      .find(entry => entry.id === terminalId)
    await retryUntilPass(async () => {
      expect(await readWorkerTerminal()).toMatchObject({ id: terminalId, status: TerminalStatus.READY })
    })
    await waitForTerminalReady(page)
    await typeInTerminal(page, windows
      ? '$repairMarker = "PRESERVED"; echo "BEFORE_$repairMarker"'
      : 'export REPAIR_MARKER=PRESERVED; echo "BEFORE_$REPAIR_MARKER"')
    await waitForTerminalText(page, 'BEFORE_PRESERVED')

    const panel = await openDevtools(page)
    const row = panel.getByTestId(`devtools-row-${worker.workerId}`)
    await expect(row).toBeVisible()

    const termSwitch = row.getByRole('switch', { name: /Terminal$/ })
    const agentsSwitch = row.getByRole('switch', { name: /Coding agents$/ })
    await expect(termSwitch).not.toBeChecked()
    await expect(agentsSwitch).not.toBeChecked()

    await termSwitch.click()
    await expect(termSwitch).toBeChecked()
    const bin = windows
      ? join(worker.home, 'localdata', 'LeapMux', 'bin')
      : join(worker.home, '.local', 'bin')
    const command = fixturePath(join(bin, windows ? 'leapmux.exe' : 'leapmux'))
    const sibling = fixturePath(join(bin, windows ? 'lmx.exe' : 'lmx'))
    const original = await lstat(sibling, { bigint: true })
    if (!windows)
      expect(await readlink(sibling)).toBe('leapmux')
    const profile = fixturePath(windows
      ? join(worker.home, 'Documents', 'PowerShell', 'profile.ps1')
      : join(worker.home, '.zshrc'))
    const startup = await readFile(profile, 'utf8')
    const refresh = panel.getByRole('button', { name: 'Refresh', exact: true })
    await unlink(command)
    await refresh.click()
    await expect(row.getByRole('button', { name: 'Fix', exact: true })).toBeVisible()
    await panel.getByRole('button', { name: 'Fix All' }).click()
    await expect.poll(() => existsSync(command)).toBe(true)
    expect((await lstat(sibling, { bigint: true })).ino).toBe(original.ino)
    expect(await readFile(profile, 'utf8')).toBe(startup)
    await expect(row.getByRole('button', { name: 'Fix', exact: true })).toHaveCount(0)
    await page.keyboard.press('Escape')
    await expect(preferencesView(page)).toBeHidden()
    await expect(terminal).toHaveAttribute('aria-selected', 'true')
    await expect(terminalXterm(page, terminalId)).toBeVisible()
    await retryUntilPass(async () => {
      expect(await readWorkerTerminal()).toMatchObject({ id: terminalId, status: TerminalStatus.READY })
    })
    await typeInTerminal(page, windows
      ? 'echo "AFTER_$repairMarker"'
      : 'echo "AFTER_$REPAIR_MARKER"')
    await waitForTerminalText(page, 'AFTER_PRESERVED')
    await openDevtools(page)

    const line = startup.trim().split(/\r?\n/).at(-1)!
    const edit = `${line} # user edit\n`
    await writeFile(profile, `${startup + line}\n${edit}`)
    await refresh.click()
    await row.getByRole('button', { name: 'Fix', exact: true }).click()
    await expect.poll(() => readFile(profile, 'utf8')).toBe(startup + edit)
    await agentsSwitch.click()
    await expect(agentsSwitch).toBeChecked()

    const coreSkill = fixturePath(join(worker.home, '.agents', 'skills', 'leapmux', 'SKILL.md'))
    const reviewSkill = fixturePath(join(worker.home, '.agents', 'skills', 'leapmux-review', 'SKILL.md'))
    expect(existsSync(coreSkill)).toBe(true)
    expect(existsSync(reviewSkill)).toBe(true)

    // Reload the page and confirm Preferences reopens on Developer tools with both switches ON.
    await page.reload()
    const reloadedPanel = page.getByTestId('devtools')
    await expect(reloadedPanel).toBeVisible()
    const reloadedRow = reloadedPanel.getByTestId(`devtools-row-${worker.workerId}`)
    await expect(reloadedRow.getByRole('switch', { name: /Terminal$/ })).toBeChecked()
    await expect(reloadedRow.getByRole('switch', { name: /Coding agents$/ })).toBeChecked()

    await reloadedRow.getByRole('switch', { name: /Terminal$/ }).click()
    await expect(reloadedRow.getByRole('switch', { name: /Terminal$/ })).not.toBeChecked()
    expect(await readFile(profile, 'utf8')).toBe(edit)

    // Edit one skill locally, then turn Coding agents OFF.
    await writeFile(reviewSkill, '# Custom local edit\n', 'utf8')
    await reloadedRow.getByRole('switch', { name: /Coding agents$/ }).click()
    await expect(reloadedRow.getByRole('switch', { name: /Coding agents$/ })).not.toBeChecked()

    // Unmodified skill is removed while the locally edited skill is preserved on disk.
    expect(existsSync(coreSkill)).toBe(false)
    expect(existsSync(reviewSkill)).toBe(true)
    expect(await readFile(reviewSkill, 'utf8')).toBe('# Custom local edit\n')

    // Expand the machine row: the SKILL_EDITED note is shown without Reset to bundled (can_resolve: false).
    await reloadedRow.getByRole('button', { name: /DevBox/ }).first().click()
    const detail = reloadedPanel.getByTestId('devtools-detail')
    await expect(detail).toBeVisible()
    await expect(detail).toContainText('leapmux-review')
    await expect(detail.getByRole('button', { name: 'Reset to Bundled' })).toHaveCount(0)
  }
  finally {
    await worker.dispose()
  }
})

test('shows only actionable shell issues on a cached SSH Worker', setupFixtureRequired, async ({ page, leapmuxServer, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  const worker = await startDevtoolsWorker(leapmuxServer, 'Remote', 'ssh-cache')
  try {
    const panel = await openDevtools(page)
    const row = panel.getByTestId(`devtools-row-${worker.workerId}`)
    const terminal = row.getByRole('switch', { name: /Terminal$/ })
    await terminal.click()
    await expect(terminal).toBeChecked()
    await expect(terminal).toBeEnabled()
    await expect(row.getByRole('button', { name: /issues?/ })).toHaveCount(0)
    await expect(row).not.toContainText('temporary location')
    await expect(row.getByRole('img', { name: 'Terminal configured' })).toBeVisible()

    const tab = page.getByTestId('preferences-nav-devtools')
    await expect(tab.getByTestId('devtools-attention')).toHaveCount(0)
    const profile = fixturePath(process.platform === 'win32'
      ? join(worker.home, 'Documents', 'PowerShell', 'profile.ps1')
      : join(worker.home, '.zshrc'))
    const startup = await readFile(profile, 'utf8')
    await writeFile(profile, '')
    await panel.getByRole('button', { name: 'Refresh', exact: true }).click()
    await expect(row.getByRole('button', { name: /^1 issue for .* Terminal$/ })).toBeVisible()
    await expect(tab.getByTestId('devtools-attention')).toBeVisible()
    await row.getByRole('button', { name: 'Fix', exact: true }).click()
    await expect(tab.getByTestId('devtools-attention')).toHaveCount(0)
    await expect(row.getByRole('img', { name: 'Terminal configured' })).toBeVisible()
    expect(await readFile(profile, 'utf8')).toBe(startup)
  }
  finally {
    await worker.dispose()
  }
})

async function expectTrailingDot(item: Locator) {
  // One step reads both edges, because a menu that opens still moves.
  await expect.poll(() => item.evaluate((button) => {
    const dot = button.querySelector('[data-testid="devtools-attention"]')
    const right = button.getBoundingClientRect().right - Number.parseFloat(getComputedStyle(button).paddingRight)
    return dot ? Math.abs(right - dot.getBoundingClientRect().right) : Number.POSITIVE_INFINITY
  })).toBeLessThan(1)
}

test('aligns the Developer Tools dot at the right of the app menu and section picker', setupFixtureRequired, async ({ page, leapmuxServer, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  const worker = await startDevtoolsWorker(leapmuxServer, 'Studio')
  try {
    const panel = await openDevtools(page)
    const row = panel.getByTestId(`devtools-row-${worker.workerId}`)
    const terminal = row.getByRole('switch', { name: /Terminal$/ })
    await terminal.click()
    await expect(terminal).toBeChecked()
    const command = process.platform === 'win32'
      ? join(worker.home, 'localdata', 'LeapMux', 'bin', 'lmx.exe')
      : join(worker.home, '.local', 'bin', 'lmx')
    await unlink(fixturePath(command))
    await panel.getByRole('button', { name: 'Refresh', exact: true }).click()
    await expect(row.getByRole('button', { name: /1 issue/ })).toBeVisible()
    await expectTrailingDot(page.getByTestId('preferences-nav-devtools'))
    await page.keyboard.press('Escape')
    await expect(panel).toBeHidden()

    await page.setViewportSize({ width: 402, height: 874 })
    await appMenuTrigger(page).click()
    const item = page.getByRole('menuitem', { name: 'Developer Tools…' })
    await expectTrailingDot(item)
    await item.click()
    const picker = page.getByTestId('preferences-nav')
    const indicator = await stableBox(picker.getByTestId('devtools-attention'))
    const chevron = await stableBox(picker.locator('svg'))
    const gap = chevron.x - indicator.x - indicator.width
    expect(gap).toBeGreaterThan(0)
    expect(gap).toBeLessThanOrEqual(12)
    expect(Math.abs(chevron.y + chevron.height / 2 - indicator.y - indicator.height / 2)).toBeLessThan(1)
    await picker.click()
    const option = page.getByTestId('preferences-nav-devtools')
    await expect(option.getByTestId('devtools-attention')).toBeVisible()
  }
  finally {
    await worker.dispose()
  }
})

test('manages two Workers in the fleet table, resolves a skill diff inline, and deep-links from Workers sidebar', setupFixtureRequired, async ({ page, leapmuxServer }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const first = await startDevtoolsWorker(leapmuxServer, 'Studio')
  try {
    const second = await startDevtoolsWorker(leapmuxServer, 'Build')
    try {
      const workspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'DevTools Fleet')
      await loginViaToken(page, adminToken)
      await openWorkspace(page, workspace)

      const panel = await openDevtools(page)
      const firstRow = panel.getByTestId(`devtools-row-${first.workerId}`)
      const secondRow = panel.getByTestId(`devtools-row-${second.workerId}`)
      await expect(firstRow).toBeVisible()
      await expect(secondRow).toBeVisible()

      // Use "Turn on for all" in Terminal and Coding agents columns.
      const turnOnButtons = panel.locator('tfoot').getByRole('button', { name: /Turn On .* for All/ })
      await expect(turnOnButtons).toHaveCount(2)
      await turnOnButtons.first().click()
      await expect(firstRow.getByRole('switch', { name: /Terminal$/ })).toBeChecked()
      await expect(secondRow.getByRole('switch', { name: /Terminal$/ })).toBeChecked()

      await panel.locator('tfoot').getByRole('button', { name: /Turn On .* for All/ }).click()
      await expect(firstRow.getByRole('switch', { name: /Coding agents$/ })).toBeChecked()
      await expect(secondRow.getByRole('switch', { name: /Coding agents$/ })).toBeChecked()

      // Expand first Worker row and inspect shell line unconditionally.
      await firstRow.locator('button[aria-expanded]').click()
      const detail = panel.getByTestId('devtools-detail')
      await expect(detail).toBeVisible()
      const showLine = detail.getByRole('button', { name: 'Show Startup Line' }).first()
      await expect(showLine).toBeVisible()
      await showLine.click()
      await expect(detail.getByRole('button', { name: 'Hide Startup Line' }).first()).toBeVisible()
      await expect(detail).toContainText(/init\.(zsh|bash|nu|ps1)|use leapmux/)

      // Edit a skill on Worker 2 so it has a resolvable SKILL_EDITED note.
      const secondReviewSkill = fixturePath(join(second.home, '.agents', 'skills', 'leapmux-review', 'SKILL.md'))
      const originalContent = await readFile(secondReviewSkill, 'utf8')
      await writeFile(secondReviewSkill, '# Local edit on Build\n', 'utf8')

      // Close Preferences and deep-link to Worker 2 via Workers sidebar context menu.
      await page.keyboard.press('Escape')
      await expect(preferencesView(page)).toBeHidden()

      const workersSection = sidebarSectionHeader(page, 'workers')
      await expandSidebarSection(workersSection)
      await expect(workersSection.getByTestId('worker-list')).toBeVisible()
      const workerRow = workersSection
        .locator('[data-testid="worker-row"]:visible')
        .filter({ hasText: 'Build' })
        .first()
      await expect(workerRow).toBeVisible()
      await workerRow.hover()
      await workerRow.locator('button[aria-expanded]').click()
      await page.getByRole('menuitem', { name: 'Developer Tools…' }).click()

      // Preferences -> Developer tools opens with Worker 2 expanded.
      const deepPanel = page.getByTestId('devtools')
      const deepDetail = deepPanel.getByTestId('devtools-detail')
      await expect(deepDetail).toBeVisible()
      await expect(deepDetail).toContainText('Build')

      // View diff inline.
      await deepDetail.getByRole('button', { name: 'View Diff' }).click()
      const diffRegion = deepDetail.getByRole('region', { name: 'File diff for SKILL.md' })
      await expect(diffRegion).toBeVisible()
      await expect(diffRegion).toContainText('Local edit on Build')

      // Reset to bundled via ConfirmButton (two clicks).
      await deepDetail.getByRole('button', { name: 'Reset to Bundled' }).click()
      await deepDetail.getByRole('button', { name: 'Confirm Reset (Saves Backup)' }).click()

      await expect(deepDetail.getByRole('button', { name: 'Reset to Bundled' })).toHaveCount(0)
      expect(await readFile(secondReviewSkill, 'utf8')).toBe(originalContent)

      const changes = deepPanel.getByRole('button', { name: /^Changes \(/ })
      await changes.click()
      await expect(deepPanel.getByRole('button', { name: 'Copy Backup Path' })).toBeVisible()
      const saved = await deepPanel.getByTestId('devtools-backup-path').textContent()
      expect(await readFile(fixturePath(join(saved!, 'SKILL.md')), 'utf8')).toBe('# Local edit on Build\n')

      const copies = [first, second].flatMap(worker => ['leapmux', 'leapmux-review'].map(name => fixturePath(join(worker.home, '.agents', 'skills', name, 'SKILL.md'))))
      const originals = await Promise.all(copies.map(path => readFile(path, 'utf8')))
      const edits = copies.map((_, index) => `local edit ${index}`)
      for (const [i, path] of copies.entries())
        await writeFile(path, edits[i]!)
      const refresh = deepPanel.getByRole('button', { name: 'Refresh', exact: true })
      await refresh.click()
      await expect(secondRow.getByRole('button', { name: 'Fix (2)' })).toBeVisible()
      expect(await secondRow.getByRole('button', { name: /^Build/ }).first().evaluate(el => Array.from(el.querySelectorAll('span')).every(span => span.scrollWidth <= span.clientWidth))).toBe(true)
      const section = deepDetail.getByRole('button', { name: 'Replace All Skills (2)' })
      await section.focus()
      await page.keyboard.press('Enter')
      const confirm = deepDetail.getByRole('button', { name: 'Confirm Fix (Saves Backups)' })
      const sectionCopies = copies.slice(2)
      const sectionEdits = edits.slice(2)
      const readSectionCopies = () => Promise.all(sectionCopies.map(path => readFile(path, 'utf8')))
      await expect(confirm).toBeVisible()
      expect(await readSectionCopies()).toEqual(sectionEdits)
      await page.keyboard.press('Tab')
      await expect(section).toBeVisible()
      expect(await readSectionCopies()).toEqual(sectionEdits)
      await section.click()
      await confirm.click()
      await expect(section).toHaveCount(0)
      expect(await readSectionCopies()).toEqual(originals.slice(2))

      const secondResult = secondRow.locator('xpath=following-sibling::tr[1]')
      const secondChanges = secondResult.getByRole('button', { name: /^Changes \(/ })
      await expect(secondChanges).toHaveText('Changes (2)')
      await expect(secondChanges).toHaveAttribute('aria-expanded', 'false')
      await secondChanges.click()
      const sectionBackups = secondResult.getByRole('button', { name: 'Copy Backup Path', exact: true })
      await expect(sectionBackups).toHaveCount(2)
      const sectionBackupPaths = secondResult.getByTestId('devtools-backup-path')
      const sectionBackupContents = await Promise.all((await sectionBackupPaths.allTextContents()).map((path) => {
        expect(isInsideDirectory(path, second.home, { allowEqual: false }), path).toBe(true)
        return readFile(fixturePath(join(path, 'SKILL.md')), 'utf8')
      }))
      expect(sectionBackupContents.sort()).toEqual(sectionEdits)
      const missingCommand = fixturePath(process.platform === 'win32'
        ? join(first.home, 'localdata', 'LeapMux', 'bin', 'lmx.exe')
        : join(first.home, '.local', 'bin', 'lmx'))
      await unlink(missingCommand)
      await writeFile(copies[2]!, edits[2]!)
      await refresh.click()
      await expect(secondRow.getByRole('button', { name: /1 issue/ })).toBeVisible()
      await firstRow.getByRole('button', { name: /2 issues/ }).click()
      await expect(deepDetail.getByRole('heading', { name: 'Coding agents' })).toBeFocused()
      await deepDetail.getByRole('button', { name: 'Close' }).click()
      await expect(firstRow.getByRole('button', { name: /Studio/ }).first()).toBeFocused()
      const firstResult = firstRow.locator('xpath=following-sibling::tr[1]')
      const firstChanges = firstResult.getByRole('button', { name: /^Changes \(/ })
      const longPath = sectionBackupPaths.first()
      expect((await longPath.textContent())?.length).toBeGreaterThan(100)

      const fixAll = deepPanel.getByRole('button', { name: 'Fix All' })
      const confirmAll = deepPanel.getByRole('button', { name: 'Confirm Fix (Saves Backups)' })
      const pendingEdits = edits.slice(0, 3)
      for (const width of [1280, 390, 320]) {
        await page.setViewportSize({ width, height: 850 })
        await fixAll.focus()
        await page.keyboard.press('Enter')
        await expect(confirmAll).toBeVisible()
        await expect(longPath).toBeVisible()
        expect(existsSync(missingCommand)).toBe(false)
        expect(await Promise.all(copies.map(path => readFile(path, 'utf8')))).toEqual([
          ...pendingEdits,
          originals[3],
        ])
        expect(await deepPanel.evaluate(el => el.scrollWidth <= el.clientWidth && document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
        const panelBox = (await deepPanel.boundingBox())!
        for (const content of [longPath, confirmAll]) {
          const box = (await content.boundingBox())!
          expect(box.x).toBeGreaterThanOrEqual(panelBox.x)
          expect(box.x + box.width).toBeLessThanOrEqual(panelBox.x + panelBox.width)
          expect(await content.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
        }

        if (width === 320) {
          await page.keyboard.press('Enter')
        }
        else {
          await page.keyboard.press('Tab')
          await expect(confirmAll).toBeHidden()
          await expect(fixAll).toBeVisible()
        }
      }
      await expect(fixAll).toHaveCount(0)
      expect(existsSync(missingCommand)).toBe(true)
      expect(await Promise.all(copies.map(path => readFile(path, 'utf8')))).toEqual(originals)
      await expect(firstChanges).toHaveAttribute('aria-expanded', 'false')
      await expect(secondChanges).toHaveAttribute('aria-expanded', 'false')
      await expect(deepPanel.getByRole('button', { name: 'Copy Backup Path' })).toHaveCount(0)
      await firstChanges.click()
      await secondChanges.click()

      await expect(firstResult.getByText('Install lmx', { exact: true })).toBeVisible()
      await expect(firstResult.getByText(missingCommand, { exact: true })).toBeVisible()
      const studioBackups = firstResult.getByRole('button', { name: 'Copy Backup Path', exact: true })
      const buildBackups = secondResult.getByRole('button', { name: 'Copy Backup Path', exact: true })
      await expect(studioBackups).toHaveCount(2)
      await expect(buildBackups).toHaveCount(1)
      const contents = []
      for (const path of await firstResult.getByTestId('devtools-backup-path').allTextContents()) {
        contents.push(await readFile(fixturePath(join(path, 'SKILL.md')), 'utf8'))
      }
      expect(contents.sort()).toEqual(pendingEdits.slice(0, 2))
      const buildBackupPath = await secondResult.getByTestId('devtools-backup-path').textContent()
      expect(await readFile(fixturePath(join(buildBackupPath!, 'SKILL.md')), 'utf8')).toBe(pendingEdits[2])
      expect(await deepPanel.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
      await second.stop()
      await retryUntilPass(async () => {
        expect((await listWorkersViaAPI(hubUrl, adminToken)).find(w => w.id === second.workerId)?.online).toBe(false)
      })
      await refresh.click()
      await expect(secondRow.getByRole('img', { name: 'Offline' })).toHaveCount(1)
      await expect(secondRow.getByRole('switch')).toHaveCount(0)
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    }
    finally {
      await second.dispose()
    }
  }
  finally {
    await first.dispose()
  }
})

test('applies setup in one click from the Desktop invitation banner and deduplicates the local Worker', setupFixtureRequired, async ({ page, leapmuxServer }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const workspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'Desktop Banner')
  await installDesktopBridgeMock(page, { sessionBinding: 'fixture-session' })

  let terminalOn = false
  let agentsOn = false
  let setCalls = 0

  let destinationId = 'desktop-local-dest'
  const buildStatus = () => create(DevtoolsStatusSchema, {
    destinationId,
    workerId,
    hostname: 'local-mac',
    account: 'dev',
    os: 'darwin',
    home: '/Users/dev',
    terminal: create(SetupCapabilityStatusSchema, {
      capability: SetupCapability.TERMINAL,
      state: terminalOn ? SetupCapabilityState.ON : SetupCapabilityState.OFF,
      cliBinDir: '/Users/dev/.local/bin',
      shells: [
        {
          shell: SetupShell.ZSH,
          label: 'zsh',
          profilePath: '/Users/dev/.zshrc',
          includeLine: `[ -f '/Users/dev/.local/share/leapmux/shell/init.zsh' ] && . '/Users/dev/.local/share/leapmux/shell/init.zsh'`,
          configured: terminalOn,
          lineManaged: terminalOn,
        },
      ],
      notes: [
        {
          id: 'external',
          kind: SetupNoteKind.EXTERNAL_CLI,
          severity: SetupNoteSeverity.INFO,
          title: 'Using existing lmx',
        },
      ],
    }),
    agents: create(SetupCapabilityStatusSchema, {
      capability: SetupCapability.AGENTS,
      state: agentsOn ? SetupCapabilityState.ON : SetupCapabilityState.OFF,
      totalSkills: 7,
      skillTargets: ['agents'],
      notes: [],
    }),
  })

  await page.exposeFunction('fixtureDesktopSetupCommand', (cmd: string, args: number[]) => {
    const input = Uint8Array.from(args)
    if (cmd === 'get_developer_tools') {
      return Array.from(toBinary(GetDevtoolsResponseSchema, create(GetDevtoolsResponseSchema, {
        status: buildStatus(),
      })))
    }
    if (cmd === 'set_developer_tools') {
      setCalls++
      const req = fromBinary(SetDevtoolsRequestSchema, input)
      expect(req.expectedDestinationId).toBe('desktop-local-dest')
      if (req.terminal !== undefined)
        terminalOn = req.terminal
      if (req.agents !== undefined)
        agentsOn = req.agents
      return Array.from(toBinary(SetDevtoolsResponseSchema, create(SetDevtoolsResponseSchema, {
        status: buildStatus(),
        terminalConfigured: true,
        warnings: ['Check the Fish folder.'],
      })))
    }
    if (cmd === 'diff_developer_skills') {
      return Array.from(toBinary(DiffWorkerSkillsResponseSchema, create(DiffWorkerSkillsResponseSchema, {
        results: [],
      })))
    }
    throw new Error(`Unexpected fixture command: ${cmd}`)
  })

  await page.addInitScript(({ sessionHeader, localWorkerId }) => {
    const win = window as unknown as Window & {
      __TAURI_INVOKE__?: (cmd: string, args: Uint8Array, options?: { headers?: Record<string, string> }) => Promise<unknown>
      fixtureDesktopSetupCommand: (cmd: string, args: number[]) => Promise<number[]>
    }
    const setupCommands = new Set([
      'get_developer_tools',
      'set_developer_tools',
      'diff_developer_skills',
    ])
    win.__TAURI_INVOKE__ = async (cmd, args, options) => {
      if (setupCommands.has(cmd) && options?.headers?.[sessionHeader] !== 'fixture-session')
        throw new Error('The fixture requires the authenticated Desktop session binding.')
      switch (cmd) {
        case 'get_runtime_state':
          return {
            shellMode: 'solo',
            connected: true,
            hubUrl: window.location.origin,
            localWorkerRunning: true,
            localWorkerId,
            capabilities: {
              mode: 'tauri-desktop-solo',
              tunnels: true,
              localWorker: false,
              appControl: true,
              windowControl: true,
              systemPermissions: true,
              localSolo: true,
            },
          }
        case 'get_startup_info':
          return {
            config: {
              mode: 'solo',
              hub_url: '',
              window_width: 1280,
              window_height: 800,
              window_mode: 'normal',
            },
            build_info: { version: '0.0.0-e2e', branch: 'main' },
            launch_visibility: 'normal',
          }
        case 'get_developer_tools':
        case 'set_developer_tools':
        case 'diff_developer_skills':
          return Uint8Array.from(await win.fixtureDesktopSetupCommand(cmd, Array.from(args))).buffer
        case 'check_full_disk_access':
          return true
        case 'list_external_apps':
          return []
        case 'list_tunnels':
          return { tunnels: [], channelEpoch: 'fixture' }
        case 'save_window_geometry':
        case 'set_desktop_behavior':
        case 'reset_tunnels':
          return
        default:
          throw new Error(`Unexpected Desktop command ${cmd}`)
      }
    }
  }, { sessionHeader: TAURI_IPC_HEADER_SESSION_BINDING, localWorkerId: workerId })

  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspace)

  // Verify missing session binding is rejected by Tauri IPC.
  const refused = await page.evaluate(async () => {
    const bridge = (window as unknown as { __TAURI_INTERNALS__: { invoke: (c: string, d: Uint8Array) => Promise<unknown> } }).__TAURI_INTERNALS__
    try {
      await bridge.invoke('get_developer_tools', new Uint8Array())
      return false
    }
    catch {
      return true
    }
  })
  expect(refused).toBe(true)

  const invitation = page.getByRole('complementary', { name: 'Developer tools invitation' })
  await expect(invitation).toBeVisible()
  await expect(invitation).toContainText('Use lmx and bundled skills outside LeapMux')

  // 1-click apply transitions banner inline to a short result with Details.
  await invitation.getByRole('button', { name: 'Set Up' }).click()
  await expect(invitation).toContainText('Developer tools set up.')
  await expect(invitation.getByRole('button', { name: 'Details' })).toBeVisible()
  await expect(invitation.getByRole('button', { name: 'Undo' })).toHaveCount(0)
  await expect(invitation).toContainText('Open a new terminal')
  await expect(invitation).toContainText('Check the Fish folder.')
  expect(setCalls).toBe(1)

  // Clicking Details opens Preferences -> Developer tools with single deduplicated "This computer" row.
  await invitation.getByRole('button', { name: 'Details' }).click()
  const panel = page.getByTestId('devtools')
  await expect(panel).toBeVisible()
  await expect(panel.getByTestId('devtools-row-desktop')).toBeVisible()
  await expect(panel.getByTestId(`devtools-row-${workerId}`)).toHaveCount(0)
  await expect(panel.getByTestId('devtools-detail')).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(panel).toBeHidden()
  await expect(invitation).toBeHidden()

  // The local installation is healthy. Only a connected Worker can trigger the reminder now.
  const remote = await startDevtoolsWorker(leapmuxServer, 'Remote')
  try {
    await expect(invitation.getByRole('button', { name: 'Review…' })).toBeVisible()
    // A separately registered Worker can share the Desktop account. On
    // reload, Desktop reports a healthy setup and the Worker still reports off.
    const result = await runDevtoolsCLI(remote, ['setup', 'status', '--json'])
    expect(result.exitCode, result.stderr).toBe(0)
    destinationId = JSON.parse(result.stdout).data.destinations[0].status.status.destination_id
    expect(destinationId).toBeTruthy()
    await page.reload()
    await openWorkspace(page, workspace)
    const other = await startDevtoolsWorker(leapmuxServer, 'Other')
    try {
      await invitation.getByRole('button', { name: 'Review…' }).click()
      await expect(panel.getByTestId('devtools-detail')).toContainText('Other')
      await expect(panel.getByTestId(`devtools-row-${remote.workerId}`)).toHaveCount(0)
      await page.keyboard.press('Escape')
      await other.stop()
      await expect(invitation).toBeHidden()
    }
    finally {
      await other.dispose()
    }
  }
  finally {
    await remote.dispose()
  }
})

test('delivers a real mouse click on a Developer Tools control after Run in Terminal opens a floating window beside Preferences', setupFixtureRequired, async ({ page, leapmuxServer, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  const worker = await startDevtoolsWorker(leapmuxServer, 'DevBox')
  try {
    // Open a tab so the workspace has a tile for Preferences -> Run in Terminal.
    const terminalLauncher = await openTerminalLauncher(page)
    await pickMenuOption(terminalLauncher, 'worker-select-menu', worker.workerId)
    await setWorkingDir(page, worker.home)
    await terminalLauncher.getByTestId('launch-terminal').click()
    await expect(terminalTabs(page)).toHaveCount(1)

    const panel = await openDevtools(page)
    const row = panel.getByTestId(`devtools-row-${worker.workerId}`)
    await expect(row).toBeVisible()
    await row.getByRole('button', { name: /DevBox/ }).first().click()
    const detail = panel.getByTestId('devtools-detail')
    await expect(detail).toBeVisible()

    // Run in Terminal opens a floating window beside Preferences without closing Preferences.
    await detail.getByRole('button', { name: 'Run in Terminal' }).click()
    const floatWin = page.getByTestId('floating-window').filter({ has: page.locator('[data-testid="terminal-view"], .xterm') })
    await expect(floatWin).toHaveCount(1)
    await expect(floatWin).toBeVisible()
    await expect(detail).toBeVisible()
    await expect(floatWin.locator('textarea')).toBeFocused()

    // Click into the floating terminal so focus lives outside Preferences, and wait until the row is idle.
    await floatWin.locator('.xterm').click()
    await expect(floatWin.locator('textarea')).toBeFocused()
    const termSwitch = row.getByRole('switch', { name: /Terminal$/ })
    await expect(termSwitch).toBeVisible()
    await expect(termSwitch).not.toBeChecked()

    // Click once with a real mouse on the Terminal switch, which machine.loading removes while checking.
    // The click must still toggle the switch, rather than being swallowed by a premature focusin check.
    await termSwitch.click()
    await expect(termSwitch).toBeChecked()

    // Remove the installed command outside LeapMux, click into the terminal, then click back into
    // Preferences to verify returning focus triggers a refresh once and detects the missing binary.
    const windows = process.platform === 'win32'
    const bin = windows
      ? join(worker.home, 'localdata', 'LeapMux', 'bin')
      : join(worker.home, '.local', 'bin')
    await unlink(fixturePath(join(bin, windows ? 'leapmux.exe' : 'leapmux')))
    await floatWin.locator('.xterm').click()
    await expect(floatWin.locator('textarea')).toBeFocused()
    await detail.getByRole('heading', { name: 'Terminal' }).click()
    await expect(row.getByRole('button', { name: 'Fix', exact: true })).toBeVisible()
  }
  finally {
    await worker.dispose()
  }
})
