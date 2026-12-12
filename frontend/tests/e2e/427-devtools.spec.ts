import type { Page } from '@playwright/test'
import { existsSync } from 'node:fs'
import { lstat, readFile, unlink, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import process from 'node:process'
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
import { test } from './fixtures'
import { createWorkspaceViaAPI, listWorkersViaAPI } from './helpers/api'
import { finishCleanup } from './helpers/cleanup'
import { installDesktopBridgeMock } from './helpers/desktopProxyMock'
import { fixturePath, startDevtoolsWorker } from './helpers/devtools'
import { setupFixtureRequired } from './helpers/fixtureRequirements'
import { appMenuTrigger, expandSidebarSection, loginViaToken, openTerminalViaUI, openWorkspace, sidebarSectionHeader, terminalTabs } from './helpers/ui'

async function openDevtools(page: Page) {
  await appMenuTrigger(page).click()
  await page.getByRole('menuitem', { name: 'Developer tools...' }).click()
  const panel = page.getByTestId('devtools')
  await expect(panel.getByRole('table')).toHaveAttribute('aria-busy', 'false')
  return panel
}

test('toggles Terminal and Coding agents on a real Worker and preserves edited skills on turn-off', setupFixtureRequired, async ({ page, leapmuxServer, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  const worker = await startDevtoolsWorker(leapmuxServer, 'DevBox')
  try {
    const terminalId = await openTerminalViaUI(page)
    const panel = await openDevtools(page)
    const row = panel.getByTestId(`devtools-row-${worker.workerId}`)
    await expect(row).toBeVisible()

    const termSwitch = row.getByRole('switch', { name: /Terminal$/ })
    const agentsSwitch = row.getByRole('switch', { name: /Coding agents$/ })
    await expect(termSwitch).not.toBeChecked()
    await expect(agentsSwitch).not.toBeChecked()

    await termSwitch.click()
    await expect(termSwitch).toBeChecked()
    const windows = process.platform === 'win32'
    const bin = windows
      ? join(worker.home, 'localdata', 'LeapMux', 'bin')
      : join(worker.home, '.local', 'bin')
    const command = fixturePath(join(bin, windows ? 'leapmux.exe' : 'leapmux'))
    const sibling = fixturePath(join(bin, windows ? 'lmx.exe' : 'lmx'))
    const original = await lstat(sibling)
    const profile = fixturePath(windows
      ? join(worker.home, 'Documents', 'PowerShell', 'profile.ps1')
      : join(worker.home, '.zshrc'))
    const startup = await readFile(profile, 'utf8')
    const refresh = panel.getByRole('button', { name: 'Refresh', exact: true })
    await unlink(command)
    await refresh.click()
    await expect(row.getByRole('button', { name: 'Fix', exact: true })).toBeVisible()
    await panel.getByRole('button', { name: 'Fix all' }).click()
    await expect.poll(() => existsSync(command)).toBe(true)
    expect((await lstat(sibling)).ino).toBe(original.ino)
    expect(await readFile(profile, 'utf8')).toBe(startup)
    await expect(terminalTabs(page).and(page.locator(`[data-tab-id="${terminalId}"]`))).toHaveCount(1)
    await expect(row.getByRole('button', { name: 'Fix', exact: true })).toHaveCount(0)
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
    await expect(detail.getByRole('button', { name: 'Reset to bundled' })).toHaveCount(0)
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
      const turnOnButtons = panel.locator('tfoot').getByRole('button', { name: /Turn on .* for all/ })
      await expect(turnOnButtons).toHaveCount(2)
      await turnOnButtons.first().click()
      await expect(firstRow.getByRole('switch', { name: /Terminal$/ })).toBeChecked()
      await expect(secondRow.getByRole('switch', { name: /Terminal$/ })).toBeChecked()

      await panel.locator('tfoot').getByRole('button', { name: /Turn on .* for all/ }).click()
      await expect(firstRow.getByRole('switch', { name: /Coding agents$/ })).toBeChecked()
      await expect(secondRow.getByRole('switch', { name: /Coding agents$/ })).toBeChecked()

      // Expand first Worker row and inspect shell line unconditionally.
      await firstRow.locator('button[aria-expanded]').click()
      const detail = panel.getByTestId('devtools-detail')
      await expect(detail).toBeVisible()
      const showLine = detail.getByRole('button', { name: 'Show startup line' }).first()
      await expect(showLine).toBeVisible()
      await showLine.click()
      await expect(detail.getByRole('button', { name: 'Hide startup line' }).first()).toBeVisible()
      await expect(detail).toContainText(/init\.(zsh|bash|nu|ps1)|use leapmux/)

      // Edit a skill on Worker 2 so it has a resolvable SKILL_EDITED note.
      const secondReviewSkill = fixturePath(join(second.home, '.agents', 'skills', 'leapmux-review', 'SKILL.md'))
      const originalContent = await readFile(secondReviewSkill, 'utf8')
      await writeFile(secondReviewSkill, '# Local edit on Build\n', 'utf8')

      // Close Preferences and deep-link to Worker 2 via Workers sidebar context menu.
      await page.keyboard.press('Escape')
      await expect(page.getByRole('dialog', { name: 'Preferences' })).toBeHidden()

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
      await page.getByRole('menuitem', { name: 'Developer tools…' }).click()

      // Preferences -> Developer tools opens with Worker 2 expanded.
      const deepPanel = page.getByTestId('devtools')
      const deepDetail = deepPanel.getByTestId('devtools-detail')
      await expect(deepDetail).toBeVisible()
      await expect(deepDetail).toContainText('Build')

      // View diff inline.
      await deepDetail.getByRole('button', { name: 'View diff' }).click()
      const diffRegion = deepDetail.getByRole('region', { name: 'File diff for SKILL.md' })
      await expect(diffRegion).toBeVisible()
      await expect(diffRegion).toContainText('Local edit on Build')

      // Reset to bundled via ConfirmButton (two clicks).
      await deepDetail.getByRole('button', { name: 'Reset to bundled' }).click()
      await deepDetail.getByRole('button', { name: 'Confirm reset (saves backup)' }).click()

      await expect(deepDetail.getByRole('button', { name: 'Reset to bundled' })).toHaveCount(0)
      expect(await readFile(secondReviewSkill, 'utf8')).toBe(originalContent)

      const changes = deepPanel.getByRole('button', { name: /^Changes \(/ })
      await changes.click()
      const saved = await deepPanel.getByRole('button', { name: 'Copy backup path' }).locator('..').locator('code').textContent()
      expect(await readFile(fixturePath(join(saved!, 'SKILL.md')), 'utf8')).toBe('# Local edit on Build\n')

      const copies = [first, second].flatMap(worker => ['leapmux', 'leapmux-review'].map(name => fixturePath(join(worker.home, '.agents', 'skills', name, 'SKILL.md'))))
      const originals = await Promise.all(copies.map(path => readFile(path, 'utf8')))
      for (const [i, path] of copies.entries())
        await writeFile(path, `local edit ${i}`)
      const refresh = deepPanel.getByRole('button', { name: 'Refresh', exact: true })
      await refresh.click()
      await expect(secondRow.getByRole('button', { name: 'Fix (2)' })).toBeVisible()
      expect(await secondRow.getByRole('button', { name: /^Build/ }).first().evaluate(el => Array.from(el.querySelectorAll('span')).every(span => span.scrollWidth <= span.clientWidth))).toBe(true)
      const section = deepDetail.getByRole('button', { name: 'Replace all skills (2)' })
      await section.focus()
      await page.keyboard.press('Enter')
      const confirm = deepDetail.getByRole('button', { name: 'Confirm fix (saves backups)' })
      await expect(confirm).toBeVisible()
      expect(await readFile(copies[2]!, 'utf8')).toBe('local edit 2')
      await page.keyboard.press('Tab')
      await expect(section).toBeVisible()
      await section.click()
      await confirm.click()
      await expect(section).toHaveCount(0)
      expect(await readFile(copies[2]!, 'utf8')).toBe(originals[2])
      expect(await readFile(copies[3]!, 'utf8')).toBe(originals[3])
      const missingCommand = fixturePath(process.platform === 'win32'
        ? join(first.home, 'localdata', 'LeapMux', 'bin', 'lmx.exe')
        : join(first.home, '.local', 'bin', 'lmx'))
      await unlink(missingCommand)
      await writeFile(copies[2]!, 'local edit 2')
      await refresh.click()
      await expect(secondRow.getByRole('button', { name: /1 issue/ })).toBeVisible()
      await firstRow.getByRole('button', { name: /2 issues/ }).click()
      await expect(deepDetail.getByRole('heading', { name: 'Coding agents' })).toBeFocused()
      await deepDetail.getByRole('button', { name: 'Close' }).click()
      await expect(firstRow.getByRole('button', { name: /Studio/ }).first()).toBeFocused()
      const fixAll = deepPanel.getByRole('button', { name: 'Fix all' })
      for (const width of [1280, 390, 320]) {
        await page.setViewportSize({ width, height: 850 })
        await fixAll.focus()
        await page.keyboard.press('Enter')
        const confirmAll = deepPanel.getByRole('button', { name: 'Confirm fix (saves backups)' })
        await expect(confirmAll).toBeVisible()
        expect(await readFile(copies[0]!, 'utf8')).toBe('local edit 0')
        expect(await deepPanel.evaluate(el => el.scrollWidth <= el.clientWidth && document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
        await page.keyboard.press(width === 320
          ? 'Enter'
          : 'Tab')
      }
      await expect(fixAll).toHaveCount(0)
      expect(existsSync(missingCommand)).toBe(true)
      for (const [index, path] of copies.entries())
        expect(await readFile(path, 'utf8')).toBe(originals[index])
      for (const button of await changes.all())
        await button.click()
      const backups = deepPanel.getByRole('button', { name: 'Copy backup path' })
      await expect(backups).toHaveCount(3)
      const contents = []
      for (const button of await backups.all()) {
        const path = await button.locator('..').locator('code').textContent()
        contents.push(await readFile(fixturePath(join(path!, 'SKILL.md')), 'utf8'))
      }
      expect(contents.sort()).toEqual(['local edit 0', 'local edit 1', 'local edit 2'])
      expect(await deepPanel.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
      await second.stop()
      await expect.poll(async () => (await listWorkersViaAPI(hubUrl, adminToken)).find(w => w.id === second.workerId)?.online).toBe(false)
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
  let claimCalls = 0
  let setCalls = 0

  const buildStatus = () => create(DevtoolsStatusSchema, {
    destinationId: 'desktop-local-dest',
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
      installedSkills: agentsOn ? 7 : 0,
      totalSkills: 7,
      skillTargets: ['agents'],
      notes: [],
    }),
  })

  await page.exposeFunction('claimFixtureSetupSuggestion', () => {
    claimCalls++
    return claimCalls === 1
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
      claimFixtureSetupSuggestion: () => Promise<boolean>
      fixtureDesktopSetupCommand: (cmd: string, args: number[]) => Promise<number[]>
    }
    const setupCommands = new Set([
      'claim_setup_suggestion',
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
        case 'claim_setup_suggestion': {
          const claimed = await win.claimFixtureSetupSuggestion()
          return new Uint8Array(claimed
            ? [8, 1]
            : []).buffer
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
  await invitation.getByRole('button', { name: 'Set up' }).click()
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

  await finishCleanup([])
})
