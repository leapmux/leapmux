import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { installDesktopBridgeMock } from './helpers/desktopProxyMock'

interface LauncherHarness {
  /** The address of each connect_distributed call. */
  connects: string[]
  settingsOpened: boolean
  restarted: boolean
  /** The error of the next connect_distributed call. Absent, the call succeeds. */
  nextError?: string
  /** Optional response for the next connect_solo call. */
  nextSoloResult?: { status: 'connected' } | { status: 'already_running', stopCommand: string }
  /** Optional error for the next connect_solo call. */
  nextSoloError?: string
  /** Log file path returned by get_desktop_log_file. */
  logFilePath: string
}

/** Installs a desktop shell that starts on the launcher, as on the first launch. */
async function openLauncher(page: Page, hasAccess = true, logFilePath = '/state/desktop/logs/start.log') {
  await installDesktopBridgeMock(page)
  await page.addInitScript(({ granted, logFilePath }) => {
    const win = window as any
    const harness: LauncherHarness = { connects: [], settingsOpened: false, restarted: false, logFilePath }
    let connected = false
    let enabled = false
    win.__launcherHarness = harness
    win.__TAURI_INVOKE__ = (cmd: string, args?: any) => {
      switch (cmd) {
        case 'get_runtime_state':
          return Promise.resolve({
            shellMode: connected
              ? 'distributed'
              : 'launcher',
            connected,
            hubUrl: connected
              ? window.location.origin
              : '',
            localWorkerRunning: false,
            localWorkerId: '',
            capabilities: {
              mode: 'tauri-desktop-distributed',
              tunnels: true,
              localWorker: false,
              appControl: true,
              windowControl: true,
              systemPermissions: true,
              localSolo: true,
              sshInteractiveAuth: false,
            },
          })
        case 'get_startup_info':
          return Promise.resolve({
            config: {
              mode: '',
              hub_url: '',
              window_width: 1280,
              window_height: 800,
              window_mode: 'normal',
            },
            build_info: {
              version: '0.0.0-e2e',
              commit_hash: 'e2e',
              commit_time: '',
              build_time: '',
              branch: 'main',
            },
            launch_visibility: 'normal',
          })
        case 'launcher_permissions':
          enabled = args?.enabled ?? enabled
          return Promise.resolve({
            enabled,
            recording: false,
            control: true,
            file_steps: ['Open *Full Disk Access* and click *+*.', 'Choose *LeapMux Desktop* in Applications, and click *Add*.', '*Bypass System Protections* / Choose Folders', 'Click *Turn On Full Disk Access*.'],
            recording_steps: ['Turn on *LeapMux Computer Use*.'],
            control_steps: [],
            password: 'Click Quit Later.',
            problem: '',
          })
        case 'check_full_disk_access':
          return Promise.resolve(granted || harness.settingsOpened)
        case 'open_full_disk_access_settings':
          harness.settingsOpened = true
          return Promise.resolve()
        case 'restart_app':
          harness.restarted = true
          return Promise.resolve()
        case 'get_desktop_log_file':
          return Promise.resolve(harness.logFilePath)
        case 'connect_solo': {
          const error = harness.nextSoloError
          delete harness.nextSoloError
          if (error !== undefined)
            return Promise.reject(error)
          const result = harness.nextSoloResult ?? { status: 'connected' }
          delete harness.nextSoloResult
          if (result.status === 'connected')
            connected = true
          return Promise.resolve(result)
        }
        case 'connect_distributed': {
          harness.connects.push(args.hubUrl)
          const error = harness.nextError
          delete harness.nextError
          if (error !== undefined)
            return Promise.reject(error)
          connected = true
          return Promise.resolve()
        }
        default:
          return Promise.reject(new Error(`unhandled Tauri invoke: ${cmd}`))
      }
    }
  }, { granted: hasAccess, logFilePath })
  await page.goto('/')
  await expect(page.getByText('Choose how to use LeapMux')).toBeVisible()
}

function connects(page: Page) {
  return page.evaluate(() => (window as unknown as { __launcherHarness: LauncherHarness }).__launcherHarness.connects)
}

test('Enter in the Hub URL field connects to the Hub', async ({ page, leapmuxServer }) => {
  void leapmuxServer
  await openLauncher(page)
  await page.getByRole('button', { name: /Distributed/ }).click()
  const hubUrl = page.getByLabel('Hub URL')
  const connect = page.getByRole('button', { name: 'Connect', exact: true })

  // The address is empty, so neither Connect nor Enter starts a connection.
  await hubUrl.press('Enter')
  await expect(connect).toBeDisabled()
  expect(await connects(page)).toEqual([])

  await page.evaluate(() => {
    ;(window as unknown as { __launcherHarness: LauncherHarness }).__launcherHarness.nextError = 'no such hub'
  })
  await hubUrl.fill('hub.example')
  await hubUrl.press('Enter')
  await expect(page.getByText('no such hub')).toBeVisible()
  expect(await connects(page)).toEqual(['hub.example'])

  // The focus stays in the field, so Enter tries again.
  await expect(hubUrl).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(page.getByText('Choose how to use LeapMux')).toHaveCount(0)
  expect(await connects(page)).toEqual(['hub.example', 'hub.example'])
})

test('Back and Escape keep the Hub URL and restore focus to the card', async ({ page, leapmuxServer }) => {
  void leapmuxServer
  await openLauncher(page)
  const distributed = page.getByRole('button', { name: /Distributed/ })
  const hubUrl = page.getByLabel('Hub URL')
  await expect(page.getByRole('button', { name: 'Connect', exact: true })).toHaveCount(0)
  await distributed.click()
  await expect(hubUrl).toBeFocused()
  await hubUrl.fill('example.org')
  await page.keyboard.press('Escape')
  await expect(distributed).toBeFocused()
  await expect(hubUrl).toHaveCount(0)
  await distributed.click()
  await expect(hubUrl).toHaveValue('example.org')
  await page.getByRole('button', { name: 'Back' }).click()
  await expect(distributed).toBeFocused()
})

test('shows the macOS steps in solo mode and restarts on Launch even without Screen Recording', async ({ page, leapmuxServer }) => {
  void leapmuxServer
  await page.setViewportSize({ width: 800, height: 600 })
  await openLauncher(page, false)
  await page.getByRole('button', { name: /Solo/ }).click()
  const steps = page.getByRole('listitem')
  await expect(steps).toHaveCount(4)
  await expect(steps.first()).toContainText('Open Full Disk Access')
  await expect(steps.nth(1)).toContainText('LeapMux Desktop in Applications')
  await expect(steps.nth(2)).toContainText('Bypass System Protections')
  await expect(steps.last()).toContainText('Turn On Full Disk Access')
  const launch = page.getByRole('button', { name: 'Launch', exact: true })
  await expect(launch).toBeDisabled()
  await expect(page.getByRole('button', { name: 'Back' })).toBeInViewport()
  await expect(launch).toBeInViewport()
  await page.getByRole('button', { name: 'Back' }).click()
  await expect(steps).toHaveCount(0)
  await page.getByRole('button', { name: /Solo/ }).click()
  await page.getByRole('button', { name: 'Open System Settings' }).click()
  await expect(launch).toBeEnabled()
  const toggle = page.getByRole('switch', { name: 'Computer Use' })
  await toggle.check()
  await expect(page.getByText('Record the screen')).toBeVisible()
  await toggle.uncheck()
  await expect(page.getByText('Record the screen')).toHaveCount(0)
  await toggle.check()
  await expect(page.getByText('Control all apps')).toBeVisible()
  const restarted = () => page.evaluate(() => (window as unknown as { __launcherHarness: LauncherHarness }).__launcherHarness.restarted)
  expect(await restarted()).toBe(false)
  await launch.click()
  await expect.poll(restarted).toBe(true)
})

test('aligns the error alert and wrapped log path to the card width and shows the Solo stop command', async ({ page, leapmuxServer }) => {
  void leapmuxServer
  await page.setViewportSize({ width: 1024, height: 760 })
  const longLogPath = 'C:\\Users\\example\\AppData\\Local\\leapmux\\state\\desktop\\logs\\very-long-directory-segment-without-spaces-18f6f62aa2812edc0000000000002178.log'
  await openLauncher(page, true, longLogPath)

  // Choose page: Solo already running shows the stop command with Copy and aligns with the two cards.
  await page.evaluate(() => {
    ;(window as unknown as { __launcherHarness: LauncherHarness }).__launcherHarness.nextSoloResult = {
      status: 'already_running',
      stopCommand: 'leapmux down',
    }
  })
  await page.getByRole('button', { name: /Solo/ }).click()
  const alert = page.getByTestId('solo-already-running')
  await expect(alert).toBeVisible()
  await expect(alert).toContainText('LeapMux already runs in the background on this computer.')
  await expect(page.getByTestId('solo-stop-command')).toHaveText('leapmux down')
  await expect(page.getByTestId('solo-stop-command-copy')).toBeVisible()
  const logFile = page.getByTestId('desktop-log-file')
  await expect(logFile).toBeVisible()

  const chooseBoxes = await page.evaluate(() => {
    const soloButton = Array.from(document.querySelectorAll('button')).find(btn => btn.textContent?.includes('Solo'))
    const cards = soloButton?.parentElement?.getBoundingClientRect()
    const alertBox = document.querySelector('[role="alert"]')?.getBoundingClientRect()
    const logBox = document.querySelector('[data-testid="desktop-log-file"]')?.getBoundingClientRect()
    const pathEl = document.querySelector('[data-testid="desktop-log-file"] span')
    const pathBox = pathEl?.getBoundingClientRect()
    return { cards, alertBox, logBox, pathBox, scrollWidth: document.documentElement.scrollWidth, clientWidth: document.documentElement.clientWidth }
  })
  expect(chooseBoxes.cards).toBeTruthy()
  expect(chooseBoxes.alertBox).toBeTruthy()
  expect(chooseBoxes.logBox).toBeTruthy()
  expect(chooseBoxes.pathBox).toBeTruthy()
  expect(Math.abs(chooseBoxes.alertBox!.width - chooseBoxes.cards!.width)).toBeLessThanOrEqual(1)
  expect(Math.abs(chooseBoxes.alertBox!.left - chooseBoxes.cards!.left)).toBeLessThanOrEqual(1)
  expect(Math.abs(chooseBoxes.logBox!.width - chooseBoxes.cards!.width)).toBeLessThanOrEqual(1)
  expect(Math.abs(chooseBoxes.logBox!.left - chooseBoxes.cards!.left)).toBeLessThanOrEqual(1)
  expect(chooseBoxes.pathBox!.right).toBeLessThanOrEqual(chooseBoxes.cards!.right + 1)
  expect(chooseBoxes.scrollWidth).toBeLessThanOrEqual(chooseBoxes.clientWidth)

  // Distributed page: error alert and log file also align to the panel width.
  await page.getByRole('button', { name: /Distributed/ }).click()
  await page.evaluate(() => {
    ;(window as unknown as { __launcherHarness: LauncherHarness }).__launcherHarness.nextError = 'Could not reach the Hub at https://hub.example.internal/with/a/very/long/error/message/that/spans/multiple/lines'
  })
  await page.getByLabel('Hub URL').fill('hub.example')
  await page.getByRole('button', { name: 'Connect', exact: true }).click()
  await expect(page.getByRole('alert')).toBeVisible()
  await expect(logFile).toBeVisible()
  const distBoxes = await page.evaluate(() => {
    const input = document.querySelector('#hubUrl')
    const panel = input?.parentElement?.getBoundingClientRect()
    const alertBox = document.querySelector('[role="alert"]')?.getBoundingClientRect()
    const logBox = document.querySelector('[data-testid="desktop-log-file"]')?.getBoundingClientRect()
    return { panel, alertBox, logBox }
  })
  expect(Math.abs(distBoxes.alertBox!.width - distBoxes.panel!.width)).toBeLessThanOrEqual(1)
  expect(Math.abs(distBoxes.alertBox!.left - distBoxes.panel!.left)).toBeLessThanOrEqual(1)
  expect(Math.abs(distBoxes.logBox!.width - distBoxes.panel!.width)).toBeLessThanOrEqual(1)
  expect(Math.abs(distBoxes.logBox!.left - distBoxes.panel!.left)).toBeLessThanOrEqual(1)
})
