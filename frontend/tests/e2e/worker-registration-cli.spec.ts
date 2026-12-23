import type { ChildProcess } from 'node:child_process'
import { copyFileSync, existsSync, rmSync } from 'node:fs'
import { delimiter, join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { spawnWindowsCommandJob } from '../../scripts/windowsCommandJob'
import { test } from './fixtures'
import { deregisterWorkerViaAPI, freshAdminSessionViaAPI, listWorkersViaAPI, TEST_ADMIN_PASSWORD, waitForNewOnlineWorkerViaAPI } from './helpers/api'
import { finishCleanup, withCleanup } from './helpers/cleanup'
import { captureClipboardText } from './helpers/clipboardCapture'
import { spawnWorkerProcess } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { spawnTestProcess, trackProcess } from './helpers/processRegistry'
import { createTestDirectory } from './helpers/runDirectory'
import { getGlobalState, hubSpawnEnv } from './helpers/server'
import { createServerOutput } from './helpers/serverOutput'
import { answerElevationPrompt, expandSidebarSection, loginViaToken, openAppAs, sidebarSectionHeader } from './helpers/ui'

interface Exit { code: number | null, signal: NodeJS.Signals | null }

function exitOf(process: ChildProcess): Promise<Exit> {
  return new Promise((resolve, reject) => {
    process.once('error', reject)
    process.once('close', (code, signal) => resolve({ code, signal }))
  })
}

/** Wait until the registration command printed its code, and return the code and the link. */
async function printedApproval(output: ReturnType<typeof createServerOutput>): Promise<{ code: string, link: URL }> {
  const read = () => ({
    link: /https?:\S+registerWorker=\S+/.exec(output.since(0))?.[0],
    code: /Code: (\S+)/.exec(output.since(0))?.[1],
  })
  await expect(() => expect(read(), output.since(0)).toEqual({
    link: expect.any(String),
    code: expect.any(String),
  })).toPass({ timeout: 30_000 })
  const { link, code } = read()
  return {
    link: new URL(link!),
    code: code!,
  }
}

/** Run the registration command in an empty data directory while `use` acts on its code. */
async function withWaitingRegistration(
  server: { hubUrl: string, adminToken: string, agentEnv: Record<string, string> },
  use: (approval: { code: string, link: URL }, ended: Promise<Exit>, directory: string, output: ReturnType<typeof createServerOutput>) => Promise<void>,
): Promise<void> {
  const previous = new Set((await listWorkersViaAPI(server.hubUrl, server.adminToken)).map(worker => worker.id))
  const directory = createTestDirectory('waiting-registration-')
  const output = createServerOutput()
  const registration = spawnTestProcess(getGlobalState().binaryPath, [
    'daemon',
    'worker',
    'register',
    '--hub',
    server.hubUrl,
    '--data-dir',
    directory,
  ], {
    stdio: ['ignore', 'pipe', 'pipe'],
    env: hubSpawnEnv(server.agentEnv),
  })
  await withCleanup(async () => {
    const ended = exitOf(registration)
    output.capture(registration, 'waiting registration')
    await use(await printedApproval(output), ended, directory, output)
  }, async () => {
    await finishCleanup([
      stopProcess(registration),
      (async () => {
        for (const worker of await listWorkersViaAPI(server.hubUrl, server.adminToken)) {
          if (!previous.has(worker.id))
            await deregisterWorkerViaAPI(server.hubUrl, server.adminToken, worker.id)
        }
      })(),
    ])
    rmSync(directory, { recursive: true, force: true })
  })
}

// The Register Worker dialog and the CLI: the registration command prints a code, the user
// approves it, and only then does the machine register. The registration command and the
// start command are SEPARATE commands with separate copy actions, the shell pills switch the
// quoting, and the register command never starts the worker by itself.
test.describe('registration dialog CLI', () => {
  test('approves the link that the command prints, after the user proved a factor', async ({ page, leapmuxServer }) => {
    // Only a session that proved no factor recently shows that the approval asks for one.
    const session = await freshAdminSessionViaAPI(leapmuxServer.hubUrl)
    await withWaitingRegistration(leapmuxServer, async ({ code, link }, ended, directory, output) => {
      expect(link.origin).toBe(new URL(leapmuxServer.hubUrl).origin)
      await loginViaToken(page, session)
      await page.goto(`/${link.search}`)
      const dialog = page.getByRole('dialog', { name: 'Register Worker' })
      await expect(dialog.getByTestId('registration-code-input')).toHaveValue(code)
      await expect(dialog.getByTestId('registration-approval')).toContainText('127.0.0.1')
      // The user already ran the command, so the dialog offers no other way to add a machine.
      await expect(dialog.getByTestId('registration-command')).toHaveCount(0)
      await expect(dialog.getByTestId('register-worker-connect-ssh')).toHaveCount(0)

      await dialog.getByTestId('approve-registration').click()
      await answerElevationPrompt(page, TEST_ADMIN_PASSWORD)
      await expect(dialog.getByTestId('registration-decision')).toContainText('Approved.')
      expect(await ended, output.since(0)).toEqual({ code: 0, signal: null })
      expect(output.since(0)).toContain('Approved by admin.')
      expect(existsSync(join(directory, 'credentials.json'))).toBe(true)
      // The machine registered but did not start. The Worker that the Hub already has is no new one.
      await expect(dialog.getByTestId('register-worker-online-banner')).toHaveCount(0)

      await dialog.getByRole('button', { name: 'Close', exact: true }).first().click()
      await expect(dialog).toHaveCount(0)
      expect(new URL(page.url()).search).toBe('')
    })
  })

  test('registers nothing after the user denied the code', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    await expandSidebarSection(sidebarSectionHeader(page, 'workers'))
    await page.getByTestId('sidebar-register-worker').click()
    await withWaitingRegistration(leapmuxServer, async ({ code }, ended, directory, output) => {
      await page.getByTestId('registration-code-input').fill(code.toLowerCase())
      await page.getByTestId('deny-registration').click()
      await expect(page.getByTestId('registration-decision')).toContainText('Denied.')
      const exit = await ended
      expect(exit.signal).toBeNull()
      expect(exit.code).not.toBe(0)
      expect(output.since(0)).toContain('the registration was denied in LeapMux')
      expect(existsSync(join(directory, 'credentials.json'))).toBe(false)
    })
  })

  test('registers through the copied command before a separate worker comes online', async ({ page, leapmuxServer }) => {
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
      const ended = exitOf(registration)
      const { code } = await printedApproval(output)
      expect(existsSync(join(directory, 'credentials.json'))).toBe(false)
      await page.getByTestId('registration-code-input').fill(code)
      await page.getByTestId('approve-registration').click()
      await expect(page.getByTestId('registration-decision')).toContainText('Approved.')
      expect(await ended, output.since(0)).toEqual({ code: 0, signal: null })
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
    await expect(command).not.toContainText('key')
    await expect(page.getByTestId('start-command')).toHaveText('leapmux daemon worker start')

    // Registration and startup stay separate: the register command
    // never starts the Worker by itself.
    await expect(command).not.toContainText(' start')

    // The shell pills switch the quoting.
    await page.getByRole('radio', { name: 'PowerShell' }).click()
    await expect(command).toContainText('System.Diagnostics.ProcessStartInfo')
    await expect(command).toContainText('--hub "')
  })

  test('offers separate copy actions', async ({ page, leapmuxServer }) => {
    await openAppAs(page, leapmuxServer.adminToken)
    const workersSection = sidebarSectionHeader(page, 'workers')
    await expandSidebarSection(workersSection)
    await page.getByTestId('sidebar-register-worker').click()

    await expect(page.getByTestId('copy-registration-command')).toBeEnabled()
    await expect(page.getByTestId('copy-start-command')).toBeEnabled()
  })
})
