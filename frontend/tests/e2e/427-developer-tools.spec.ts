import type { Page } from '@playwright/test'
import { existsSync } from 'node:fs'
import { readdir, readFile, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import process from 'node:process'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { TAURI_IPC_HEADER_SESSION_BINDING } from '../../src/generated/contracts/desktop'
import {
  DeveloperToolsStatusSchema,
  DiffWorkerSkillsResponseSchema,
  GetDeveloperToolsResponseSchema,
  SetDeveloperToolsRequestSchema,
  SetDeveloperToolsResponseSchema,
  SetupCapability,
  SetupCapabilityState,
  SetupCapabilityStatusSchema,
  SetupShell,
} from '../../src/generated/proto/leapmux/v1/setup_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { finishCleanup } from './helpers/cleanup'
import { installDesktopBridgeMock } from './helpers/desktopProxyMock'
import { startDeveloperToolsWorker } from './helpers/developerTools'
import { setupFixtureRequired } from './helpers/fixtureRequirements'
import { appMenuTrigger, expandSidebarSection, loginViaToken, openWorkspace, sidebarSectionHeader } from './helpers/ui'

async function openDeveloperTools(page: Page) {
  await appMenuTrigger(page).click()
  await page.getByRole('menuitem', { name: 'Developer tools...' }).click()
  return page.getByTestId('developer-tools')
}

test('toggles Terminal and Coding agents on a real Worker and preserves edited skills on turn-off', setupFixtureRequired, async ({ page, leapmuxServer }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const worker = await startDeveloperToolsWorker(leapmuxServer, 'DevBox')
  try {
    const workspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'DevTools Toggle')
    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspace)

    const panel = await openDeveloperTools(page)
    const row = panel.getByTestId(`developer-tools-row-${worker.workerId}`)
    await expect(row).toBeVisible()

    const termSwitch = row.getByRole('switch', { name: /Terminal$/ })
    const agentsSwitch = row.getByRole('switch', { name: /Coding agents$/ })
    await expect(termSwitch).toHaveAttribute('aria-checked', 'false')
    await expect(agentsSwitch).toHaveAttribute('aria-checked', 'false')

    await termSwitch.click()
    await expect(termSwitch).toHaveAttribute('aria-checked', 'true')
    await agentsSwitch.click()
    await expect(agentsSwitch).toHaveAttribute('aria-checked', 'true')

    const coreSkill = join(worker.home, '.agents', 'skills', 'leapmux', 'SKILL.md')
    const reviewSkill = join(worker.home, '.agents', 'skills', 'leapmux-review', 'SKILL.md')
    expect(existsSync(coreSkill)).toBe(true)
    expect(existsSync(reviewSkill)).toBe(true)

    // Reload the page and confirm Preferences reopens on Developer tools with both switches ON.
    await page.reload()
    const reloadedPanel = page.getByTestId('developer-tools')
    await expect(reloadedPanel).toBeVisible()
    const reloadedRow = reloadedPanel.getByTestId(`developer-tools-row-${worker.workerId}`)
    await expect(reloadedRow.getByRole('switch', { name: /Terminal$/ })).toHaveAttribute('aria-checked', 'true')
    await expect(reloadedRow.getByRole('switch', { name: /Coding agents$/ })).toHaveAttribute('aria-checked', 'true')

    // Edit one skill locally, then turn Coding agents OFF.
    await writeFile(reviewSkill, '# Custom local edit\n', 'utf8')
    await reloadedRow.getByRole('switch', { name: /Coding agents$/ }).click()
    await expect(reloadedRow.getByRole('switch', { name: /Coding agents$/ })).toHaveAttribute('aria-checked', 'false')

    // Unmodified skill is removed while the locally edited skill is preserved on disk.
    expect(existsSync(coreSkill)).toBe(false)
    expect(existsSync(reviewSkill)).toBe(true)
    expect(await readFile(reviewSkill, 'utf8')).toBe('# Custom local edit\n')

    // Expand the machine row: the SKILL_EDITED note is shown without Restore original (can_resolve: false).
    await reloadedRow.locator('button[aria-expanded]').click()
    const detail = reloadedPanel.getByTestId('developer-tools-detail')
    await expect(detail).toBeVisible()
    await expect(detail).toContainText('leapmux-review')
    await expect(detail.getByRole('button', { name: 'Restore original' })).toHaveCount(0)
  }
  finally {
    await worker.dispose()
  }
})

test('manages two Workers in the fleet table, resolves a skill diff inline, and deep-links from Workers sidebar', setupFixtureRequired, async ({ page, leapmuxServer }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const first = await startDeveloperToolsWorker(leapmuxServer, 'Studio')
  try {
    const second = await startDeveloperToolsWorker(leapmuxServer, 'Build')
    try {
      const workspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'DevTools Fleet')
      await loginViaToken(page, adminToken)
      await openWorkspace(page, workspace)

      const panel = await openDeveloperTools(page)
      const firstRow = panel.getByTestId(`developer-tools-row-${first.workerId}`)
      const secondRow = panel.getByTestId(`developer-tools-row-${second.workerId}`)
      await expect(firstRow).toBeVisible()
      await expect(secondRow).toBeVisible()

      // Use "Turn on for all" in Terminal and Coding agents columns.
      const turnOnButtons = panel.locator('tfoot').getByRole('button', { name: 'Turn on for all' })
      await expect(turnOnButtons).toHaveCount(2)
      await turnOnButtons.first().click()
      await expect(firstRow.getByRole('switch', { name: /Terminal$/ })).toHaveAttribute('aria-checked', 'true')
      await expect(secondRow.getByRole('switch', { name: /Terminal$/ })).toHaveAttribute('aria-checked', 'true')

      await panel.locator('tfoot').getByRole('button', { name: 'Turn on for all' }).click()
      await expect(firstRow.getByRole('switch', { name: /Coding agents$/ })).toHaveAttribute('aria-checked', 'true')
      await expect(secondRow.getByRole('switch', { name: /Coding agents$/ })).toHaveAttribute('aria-checked', 'true')

      // Expand first Worker row and inspect shell line unconditionally.
      await firstRow.locator('button[aria-expanded]').click()
      const detail = panel.getByTestId('developer-tools-detail')
      await expect(detail).toBeVisible()
      const showLine = detail.getByRole('button', { name: 'Show line' }).first()
      await expect(showLine).toBeVisible()
      await showLine.click()
      await expect(detail.getByRole('button', { name: 'Hide line' }).first()).toBeVisible()
      await expect(detail).toContainText(/init\.(zsh|bash|nu|ps1)|use leapmux/)

      // Edit a skill on Worker 2 so it has a resolvable SKILL_EDITED note.
      const secondReviewSkill = join(second.home, '.agents', 'skills', 'leapmux-review', 'SKILL.md')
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
      const deepPanel = page.getByTestId('developer-tools')
      const deepDetail = deepPanel.getByTestId('developer-tools-detail')
      await expect(deepDetail).toBeVisible()
      await expect(deepDetail).toContainText('Build')

      // View diff inline.
      await deepDetail.getByRole('button', { name: 'View diff' }).click()
      const diffRegion = deepDetail.getByRole('region', { name: 'File diff' })
      await expect(diffRegion).toBeVisible()
      await expect(diffRegion).toContainText('Local edit on Build')

      // Restore original via ConfirmButton (two clicks).
      await deepDetail.getByRole('button', { name: 'Restore original' }).click()
      await deepDetail.getByRole('button', { name: 'Confirm restore (keeps backup)' }).click()

      await expect(deepDetail.getByRole('button', { name: 'Restore original' })).toHaveCount(0)
      expect(await readFile(secondReviewSkill, 'utf8')).toBe(originalContent)

      // Confirm Restore original saved a timestamped backup containing the local edit.
      const devToolsStateRoot = process.platform === 'win32'
        ? join(second.home, 'localdata', 'LeapMux', 'developer-tools')
        : join(second.home, '.local', 'state', 'leapmux', 'developer-tools')
      async function findFiles(dir: string): Promise<string[]> {
        const entries = await readdir(dir, { withFileTypes: true })
        const out: string[] = []
        for (const entry of entries) {
          const full = join(dir, entry.name)
          if (entry.isDirectory())
            out.push(...await findFiles(full))
          else if (entry.isFile())
            out.push(full)
        }
        return out
      }
      const stateFiles = await findFiles(devToolsStateRoot)
      const backupSkillFiles = stateFiles.filter(p => p.includes(`${join('backups', '')}`) && p.endsWith('SKILL.md'))
      expect(backupSkillFiles.length).toBeGreaterThanOrEqual(1)
      const backupContents = await Promise.all(backupSkillFiles.map(p => readFile(p, 'utf8')))
      expect(backupContents).toContain('# Local edit on Build\n')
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

  const buildStatus = () => create(DeveloperToolsStatusSchema, {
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
      notes: [],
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
      return Array.from(toBinary(GetDeveloperToolsResponseSchema, create(GetDeveloperToolsResponseSchema, {
        status: buildStatus(),
      })))
    }
    if (cmd === 'set_developer_tools') {
      setCalls++
      const req = fromBinary(SetDeveloperToolsRequestSchema, input)
      if (req.terminal !== undefined)
        terminalOn = req.terminal
      if (req.agents !== undefined)
        agentsOn = req.agents
      return Array.from(toBinary(SetDeveloperToolsResponseSchema, create(SetDeveloperToolsResponseSchema, {
        status: buildStatus(),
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
  await expect(invitation).toContainText('Let your coding agents drive LeapMux')

  // 1-click apply transitions banner inline to Done · Details · Undo.
  await invitation.getByRole('button', { name: 'Set up' }).click()
  await expect(invitation).toContainText('Developer tools set up.')
  await expect(invitation.getByRole('button', { name: 'Details' })).toBeVisible()
  await expect(invitation.getByRole('button', { name: 'Undo' })).toBeVisible()
  expect(setCalls).toBe(1)

  // Clicking Details opens Preferences -> Developer tools with single deduplicated "This computer" row.
  await invitation.getByRole('button', { name: 'Details' }).click()
  const panel = page.getByTestId('developer-tools')
  await expect(panel).toBeVisible()
  await expect(panel.getByTestId('developer-tools-row-desktop')).toBeVisible()
  await expect(panel.getByTestId(`developer-tools-row-${workerId}`)).toHaveCount(0)
  await expect(panel.getByTestId('developer-tools-detail')).toBeVisible()

  await finishCleanup([])
})
