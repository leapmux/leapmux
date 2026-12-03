import type { Page } from '@playwright/test'
import { createHash } from 'node:crypto'
import { createReadStream } from 'node:fs'
import { lstat, mkdir, readFile, realpath, writeFile } from 'node:fs/promises'
import { dirname, join } from 'node:path'
import process from 'node:process'
import { toBinary } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { InspectSetupResponseSchema, SetupDirectory, SetupShell } from '../../src/generated/proto/leapmux/v1/setup_pb'
import { WorkerSystemService } from '../../src/generated/proto/leapmux/v1/worker_system_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, getTestChannel } from './helpers/api'
import { installDesktopBridgeMock } from './helpers/desktopProxyMock'
import { runDeveloperToolsCLI, startDeveloperToolsWorker, suiteDeveloperToolsHome } from './helpers/developerTools'
import { isInsideDirectory } from './helpers/runRoot'
import { getGlobalState } from './helpers/server'
import { appMenuTrigger, loginViaToken, openWorkspace } from './helpers/ui'

async function fileDigest(path: string) {
  const hash = createHash('sha256')
  for await (const chunk of createReadStream(path))
    hash.update(chunk)
  return hash.digest('hex')
}

async function openDeveloperTools(page: Page) {
  await appMenuTrigger(page).click()
  await page.getByRole('menuitem', { name: 'Developer tools...' }).click()
  return page.getByTestId('developer-tools')
}

test('reviews two real Workers, preserves a changed file and recovers the original batch after a later installation', async ({ page, leapmuxServer }) => {
  const first = await startDeveloperToolsWorker(leapmuxServer, 'Studio')
  try {
    const second = await startDeveloperToolsWorker(leapmuxServer, 'Build')
    try {
      const { hubUrl, adminToken } = leapmuxServer
      const workspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'Developer tools')
      const channel = await getTestChannel(hubUrl, adminToken)
      const inspect = (id: string) => channel.callWorker(id, WorkerSystemService.method.inspectSetup, {})
      const third = await inspect(leapmuxServer.workerId)
      expect(third.home).toBe(suiteDeveloperToolsHome())
      const family = process.platform === 'win32'
        ? SetupShell.POWERSHELL
        : SetupShell.ZSH
      const familyName = process.platform === 'win32'
        ? 'powershell'
        : 'zsh'
      if (process.platform === 'win32') {
        for (const w of [first, second]) {
          const host = await inspect(w.workerId)
          const pwsh = host.installedShells.find(s => s.shell === family && s.isDefault)
          expect(pwsh).toBeDefined()
          const profile = join(w.home, 'Documents', 'SetupFixtureProfile.ps1')
          const confirmed = await runDeveloperToolsCLI(w, [
            'setup',
            'resolve-profile',
            '--shell',
            familyName,
            '--profile-id',
            pwsh!.profileId,
            '--profile-path',
            profile,
            '--yes',
          ])
          expect(confirmed.exitCode, confirmed.stderr).toBe(0)
        }
      }
      const a = await inspect(first.workerId)
      const b = await inspect(second.workerId)
      const shell = a.installedShells.find(s => s.shell === family && s.profileResolved)
      const secondShell = b.installedShells.find(s => s.shell === family && s.profileResolved)
      expect(shell).toBeDefined()
      expect(secondShell).toBeDefined()
      const optOut = await runDeveloperToolsCLI(second.home, [
        'setup',
        '--this-computer',
        '--completion',
        '--shell',
        familyName,
        '--no-startup-file',
        familyName,
        '--yes',
      ])
      expect(optOut.exitCode, optOut.stderr).toBe(0)
      await loginViaToken(page, adminToken)
      await openWorkspace(page, workspace)
      const panel = await openDeveloperTools(page)
      await panel.getByTestId(`setup-destination-${first.workerId}`).check()
      await panel.getByTestId(`setup-destination-${second.workerId}`).check()
      await panel.getByRole('button', { name: 'Review setup' }).click()
      await panel.getByRole('checkbox', {
        name: new RegExp(`^${familyName} `, 'i'),
      }).check()
      const profile = panel.getByRole('checkbox', {
        name: new RegExp(`^Update ${familyName} startup file`, 'i'),
      }).filter({ visible: true }).and(panel.locator('input:enabled'))
      await expect(profile).toBeChecked({ indeterminate: true })
      await profile.focus()
      await page.keyboard.press('Space')
      await expect(profile).toBeChecked()
      await page.keyboard.press('Space')
      await expect(profile).not.toBeChecked()
      const undo = profile.locator('..').locator('..').getByRole('button', { name: 'Undo' })
      await undo.focus()
      await page.keyboard.press('Enter')
      await expect(profile).toBeChecked({ indeterminate: true })
      await expect(profile).toBeFocused()
      await panel.getByRole('button', { name: 'Review changes' }).click()
      const link = b.resources.find(r => r.key?.option.case === 'cliDirectory' && r.key.option.value === SetupDirectory.USER && r.name === 'lmx')!
      const primary = a.resources.find(r => r.key?.option.case === 'cliDirectory' && r.key.option.value === SetupDirectory.USER && r.name === 'leapmux')!
      expect(isInsideDirectory(primary.path, first.home)).toBe(true)
      await expect(panel.getByText(link.path, { exact: true })).toBeVisible()
      expect(isInsideDirectory(link.path, second.home)).toBe(true)
      expect(isInsideDirectory(shell!.interactiveProfile, first.home)).toBe(true)
      expect(isInsideDirectory(secondShell!.interactiveProfile, second.home)).toBe(true)
      await mkdir(dirname(link.path), { recursive: true })
      await writeFile(link.path, 'a local file that appeared after review', { flag: 'wx' })
      await panel.getByRole('button', { name: 'Apply selected' }).click()
      await expect(panel.getByRole('heading', { name: 'Results by destination' })).toBeFocused()
      expect(await readFile(link.path, 'utf8')).toBe('a local file that appeared after review')
      expect(await readFile(shell!.interactiveProfile, 'utf8')).toContain('leapmux')
      await expect(readFile(secondShell!.interactiveProfile, 'utf8')).rejects.toMatchObject({ code: 'ENOENT' })
      const { runRoot, binaryPath } = getGlobalState()
      expect(isInsideDirectory(dirname(primary.path), first.home)).toBe(true)
      expect(isInsideDirectory(binaryPath, runRoot)).toBe(true)
      const entry = await lstat(primary.path)
      if (process.platform === 'win32') {
        expect(entry.isFile()).toBe(true)
        expect(await fileDigest(primary.path)).toBe(await fileDigest(binaryPath))
      }
      else {
        expect(entry.isSymbolicLink()).toBe(true)
        expect(await realpath(primary.path)).toBe(await realpath(binaryPath))
      }
      const unselected = join(first.home, '.agents', 'skills', 'leapmux', 'SKILL.md')
      await expect(readFile(unselected)).rejects.toMatchObject({ code: 'ENOENT' })

      await panel.getByRole('button', { name: 'Current status' }).click()
      await panel.getByTestId(`setup-destination-${second.workerId}`).uncheck()
      await panel.locator('summary').filter({ hasText: 'Agent Skills' }).click()
      await panel.getByRole('button', { name: 'Install Agent Skills' }).click()
      await panel.getByRole('button', { name: 'Review changes' }).click()
      await panel.getByRole('button', { name: 'Apply selected' }).click()
      await expect(panel.getByRole('heading', { name: 'Results by destination' })).toBeVisible()
      expect(await readFile(unselected, 'utf8')).toContain('leapmux')
      await page.reload()
      await panel.getByRole('button', { name: 'Earlier results' }).click()
      await panel.getByRole('button', { name: 'View results for 2 destinations' }).click()
      await expect(panel.getByRole('heading', { name: 'Results by destination' })).toBeVisible()
      await expect(panel.getByText(link.path, { exact: true })).toBeVisible()
      await expect(panel.getByText(primary.path, { exact: true })).toBeVisible()
    }
    finally {
      await second.dispose()
    }
  }
  finally {
    await first.dispose()
  }
})

test('keeps the first agent available beside the Desktop invitation and coalesces the authenticated local Worker', async ({ page, leapmuxServer }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const channel = await getTestChannel(hubUrl, adminToken)
  const inspected = await channel.callWorker(workerId, WorkerSystemService.method.inspectSetup, {})
  expect(inspected.home).toBe(suiteDeveloperToolsHome())
  const workspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'First workspace')
  await installDesktopBridgeMock(page, { sessionBinding: 'fixture-session' })
  const bytes = Array.from(toBinary(InspectSetupResponseSchema, inspected))
  await page.addInitScript(({ bytes }) => {
    const win = window as Window & { __TAURI_INVOKE__?: (cmd: string) => Promise<unknown> }
    let claimed = false
    win.__TAURI_INVOKE__ = async (cmd) => {
      switch (cmd) {
        case 'get_runtime_state': return {
          shellMode: 'solo',
          connected: true,
          hubUrl: window.location.origin,
          localWorkerRunning: false,
          localWorkerId: '',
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
        case 'get_startup_info': return {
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
          const fresh = !claimed
          claimed = true
          return new Uint8Array(fresh
            ? [8, 1]
            : []).buffer
        }
        case 'inspect_setup': return new Uint8Array(bytes).buffer
        case 'check_full_disk_access': return true
        case 'list_external_apps': return []
        case 'list_tunnels': return { tunnels: [], channelEpoch: 'fixture' }
        case 'save_window_geometry': case 'set_desktop_behavior': case 'reset_tunnels': return
        default: throw new Error(`Unexpected Desktop command ${cmd}`)
      }
    }
  }, { bytes })
  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspace)
  const invitation = page.getByRole('complementary', { name: 'Developer tools invitation' })
  await expect(invitation).toBeVisible()
  await page.getByTestId('empty-tile-open-agent').click()
  const agent = page.getByRole('dialog', { name: /New agent/i })
  await expect(agent).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(agent).toBeHidden()
  await invitation.getByRole('button', { name: 'Dismiss' }).click()
  await expect(invitation).toBeHidden()
  const panel = await openDeveloperTools(page)
  await expect(panel.getByTestId('setup-destination-desktop')).toBeChecked()
  await expect(panel.getByTestId(`setup-destination-${workerId}`)).toHaveCount(0)
  await page.setViewportSize({ width: 320, height: 640 })
  await expect(panel.getByRole('button', { name: 'Review setup' })).toBeVisible()
  await expect.poll(() => panel.evaluate(el => el.scrollWidth <= el.clientWidth + 1)).toBe(true)
  await page.keyboard.press('Escape')
  await expect(page.getByRole('dialog', { name: 'Preferences' })).toBeHidden()
  await expect(appMenuTrigger(page)).toBeVisible()
})
