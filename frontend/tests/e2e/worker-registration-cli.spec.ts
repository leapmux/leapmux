import type { ChildProcess } from 'node:child_process'
import { copyFileSync, existsSync, rmSync } from 'node:fs'
import { delimiter, join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { spawnWindowsCommandJob } from '../../scripts/windowsCommandJob'
import { deferred } from '../../src/test-support/async'
import { test } from './fixtures'
import { deregisterWorkerViaAPI, hubRequest, listWorkersViaAPI, waitForNewOnlineWorkerViaAPI } from './helpers/api'
import { finishCleanup, withCleanup } from './helpers/cleanup'
import { captureClipboardText } from './helpers/clipboardCapture'
import { spawnWorkerProcess } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { spawnTestProcess, trackProcess } from './helpers/processRegistry'
import { createTestDirectory } from './helpers/runDirectory'
import { getGlobalState, hubSpawnEnv } from './helpers/server'
import { createServerOutput } from './helpers/serverOutput'
import { expandSidebarSection, openAppAs, sidebarSectionHeader } from './helpers/ui'

// The registration dialog's two-step CLI: the registration command and
// the start command are SEPARATE commands with separate copy actions,
// the shell pills switch the quoting, and the register command never
// starts the worker by itself.
test.describe('registration dialog CLI', () => {
  test('revokes a real key returned after close before the CLI can use it', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    const section = sidebarSectionHeader(page, 'workers')
    await expandSidebarSection(section)
    const previous = new Set((await listWorkersViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken)).map(worker => worker.id))
    const created = deferred<string>()
    const release = deferred<void>()
    const directory = createTestDirectory('late-registration-')
    const output = createServerOutput()
    let key: string | undefined
    let registration: ChildProcess | undefined
    await withCleanup(async () => {
      await page.route('**/leapmux.v1.WorkerManagementService/CreateRegistrationKey', async (route) => {
        const response = await route.fetch()
        const payload = await response.json() as { registrationKey?: unknown }
        if (typeof payload.registrationKey !== 'string' || payload.registrationKey === '') {
          created.reject(new Error('The Hub did not mint a registration key.'))
          await route.fulfill({ response })
          return
        }
        key = payload.registrationKey
        created.resolve(key)
        await release.promise
        await route.fulfill({ response })
      })
      await page.locator('[data-testid="sidebar-register-worker"]:visible').first().click()
      const minted = await created.promise
      const revoked = page.waitForResponse((response) => {
        return response.url().endsWith('/leapmux.v1.WorkerManagementService/RevokeRegistrationKey')
          && response.request().postDataJSON()?.registrationKey === minted
      })
      await page.getByRole('dialog', { name: 'Register Worker' }).getByRole('button', { name: 'Close', exact: true }).click()
      await expect(page.getByRole('dialog', { name: 'Register Worker' })).toHaveCount(0)
      release.resolve()
      expect((await revoked).ok()).toBe(true)
      registration = spawnTestProcess(getGlobalState().binaryPath, [
        'daemon',
        'worker',
        'register',
        '--hub',
        leapmuxServer.hubUrl,
        '--registration-key-stdin',
        '--data-dir',
        directory,
      ], {
        stdio: ['pipe', 'pipe', 'pipe'],
        env: hubSpawnEnv(leapmuxServer.agentEnv),
      })
      const completion = new Promise<{ code: number | null, signal: NodeJS.Signals | null }>((resolve, reject) => {
        registration!.once('error', reject)
        registration!.stdin!.once('error', reject)
        registration!.stdin!.end(minted)
        registration!.once('close', (code, signal) => resolve({ code, signal }))
      })
      output.capture(registration, 'revoked registration')
      // The Hub refused the credential of the call, the key: exit status 3, with the next step that fixes it.
      expect(await completion, output.since(0)).toEqual({ code: 3, signal: null })
      expect(output.since(0)).toContain('generate a new registration key in the Register Worker dialog of the Hub')
      expect(output.since(0)).not.toContain('auth login')
      expect(existsSync(join(directory, 'credentials.json'))).toBe(false)
      expect(existsSync(join(directory, 'worker.db'))).toBe(false)
      expect(new Set((await listWorkersViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken)).map(worker => worker.id))).toEqual(previous)
    }, async () => {
      release.resolve()
      await finishCleanup([
        registration
          ? stopProcess(registration)
          : Promise.resolve(),
        (async () => {
          if (key) {
            const response = await hubRequest(leapmuxServer.hubUrl, 'WorkerManagementService/RevokeRegistrationKey', { registrationKey: key }, { cookie: leapmuxServer.adminToken })
            await response.arrayBuffer()
            if (!response.ok && response.status !== 404)
              throw new Error(`Registration key cleanup returned HTTP ${response.status}.`)
          }
          for (const worker of await listWorkersViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken)) {
            if (!previous.has(worker.id))
              await deregisterWorkerViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, worker.id)
          }
        })(),
      ])
      rmSync(directory, { recursive: true, force: true })
    })
  })

  test('executes copied registration to completion before a separate worker comes online', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    const section = sidebarSectionHeader(page, 'workers')
    await expandSidebarSection(section)
    const previous = new Set((await listWorkersViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken)).map(worker => worker.id))
    await page.getByTestId('sidebar-register-worker').click()
    const windows = process.platform === 'win32'
    if (windows)
      await page.getByRole('radio', { name: 'PowerShell' }).click()
    const copied = await captureClipboardText(page, () => page.getByTestId('copy-registration-command').click())
    expect(copied).toBe(await page.getByTestId('registration-command').textContent())
    const start = await captureClipboardText(page, () => page.getByTestId('copy-start-command').click())
    expect(start).toBe('leapmux daemon worker start')
    const directory = createTestDirectory('copied-registration-')
    const binaryDirectory = createTestDirectory('copied-registration-bin-')
    const command = copied
    const output = createServerOutput()
    let registration: ChildProcess | undefined
    let registrationJob: ReturnType<typeof spawnWindowsCommandJob> | undefined
    let runtime: ChildProcess | undefined
    let workerId: string | undefined
    await withCleanup(async () => {
      copyFileSync(getGlobalState().binaryPath, join(binaryDirectory, windows ? 'leapmux.exe' : 'leapmux'))
      const environment = hubSpawnEnv(leapmuxServer.agentEnv)
      const pathKey = Object.keys(environment).find(key => key.toUpperCase() === 'PATH') ?? 'PATH'
      environment[pathKey] = `${binaryDirectory}${delimiter}${environment[pathKey] ?? ''}`
      environment.LEAPMUX_WORKER_DATA_DIR = directory
      const options = {
        stdio: ['ignore', 'pipe', 'pipe'] as const,
        env: environment,
      }
      if (windows) {
        registrationJob = spawnWindowsCommandJob('powershell.exe', [
          '-NoProfile',
          '-NonInteractive',
          '-Command',
          command,
        ], {
          ...options,
          stdio: [...options.stdio],
        }, 5000)
        registration = registrationJob.child
        trackProcess(getGlobalState().tmpDir, registration)
      }
      else {
        registration = spawnTestProcess('/bin/sh', ['-c', command], {
          ...options,
          stdio: [...options.stdio],
        })
      }
      output.capture(registration, 'copied registration')
      const result = await new Promise<{ code: number | null, signal: NodeJS.Signals | null }>((resolve, reject) => {
        registration!.once('error', reject)
        registration!.once('close', (code, signal) => resolve({ code, signal }))
      })
      expect(result, output.since(0)).toEqual({ code: 0, signal: null })
      expect(existsSync(join(directory, 'credentials.json'))).toBe(true)
      expect(existsSync(join(directory, 'worker.db'))).toBe(false)
      const registered = (await listWorkersViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken)).filter(worker => !previous.has(worker.id))
      expect(registered).toHaveLength(1)
      workerId = registered[0]!.id
      expect(registered[0]!.online).toBe(false)
      runtime = await spawnWorkerProcess({
        hubUrl: leapmuxServer.hubUrl,
        name: 'copied-command-worker',
        dataDir: directory,
        env: leapmuxServer.agentEnv,
        output,
      })
      expect(await waitForNewOnlineWorkerViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, previous)).toBe(workerId)
      // The title bar has a Close button too. It shows an icon and no text.
      await page.getByRole('dialog', { name: 'Register Worker' }).getByRole('button', { name: 'Close', exact: true }).filter({ hasText: 'Close' }).click()
      await expect(section.locator('[data-testid="worker-row"]:visible').filter({ hasText: 'copied-command-worker' }).first()).toBeVisible()
    }, async () => {
      await finishCleanup([
        runtime
          ? stopProcess(runtime)
          : Promise.resolve(),
        registrationJob
          ? registrationJob.stop()
          : registration
            ? stopProcess(registration)
            : Promise.resolve(),
        workerId
          ? deregisterWorkerViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, workerId)
          : Promise.resolve(),
      ])
      rmSync(directory, { recursive: true, force: true })
      rmSync(binaryDirectory, { recursive: true, force: true })
    })
  })
  test('renders register then start commands for both shells', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    const workersSection = sidebarSectionHeader(page, 'workers')
    await expandSidebarSection(workersSection)
    await page.getByTestId('sidebar-register-worker').click()

    const command = page.getByTestId('registration-command')
    await expect(command).toContainText('leapmux daemon worker register --hub')
    await expect(command).toContainText('--registration-key')
    await expect(page.getByTestId('start-command')).toHaveText('leapmux daemon worker start')

    // Registration and startup stay separate: the register command
    // never starts the Worker by itself.
    await expect(command).not.toContainText(' start')

    // The shell pills switch the quoting.
    await page.getByRole('radio', { name: 'PowerShell' }).click()
    await expect(command).toContainText('System.Diagnostics.ProcessStartInfo')
    await expect(command).toContainText('--hub "')
  })

  test('offers separate copy actions and keeps the key valid while open', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    const workersSection = sidebarSectionHeader(page, 'workers')
    await expandSidebarSection(workersSection)
    await page.getByTestId('sidebar-register-worker').click()

    await expect(page.getByTestId('copy-registration-command')).toBeEnabled()
    await expect(page.getByTestId('copy-start-command')).toBeEnabled()
    await expect(commandLocator(page)).toContainText('--registration-key')
  })
})

function commandLocator(page: import('@playwright/test').Page) {
  return page.getByTestId('registration-command')
}
