import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { installDesktopBridgeMock } from './helpers/desktopProxyMock'

interface LauncherHarness {
  /** The address of each connect_distributed call. */
  connects: string[]
  /** The error of the next connect_distributed call. Absent, the call succeeds. */
  nextError?: string
}

/** Installs a desktop shell that starts on the launcher, as on the first launch. */
async function openLauncher(page: Page) {
  await installDesktopBridgeMock(page)
  await page.addInitScript(() => {
    const win = window as any
    const harness: LauncherHarness = { connects: [] }
    let connected = false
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
        case 'check_full_disk_access':
          return Promise.resolve(true)
        case 'get_desktop_log_file':
          return Promise.resolve('/state/desktop/logs/start.log')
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
  })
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

test('Tab skips the controls of a collapsed section', async ({ page, leapmuxServer }) => {
  void leapmuxServer
  await openLauncher(page)
  const distributed = page.getByRole('button', { name: /Distributed/ })
  const hubUrl = page.getByLabel('Hub URL')
  const connect = page.getByRole('button', { name: 'Connect', exact: true })

  // In Solo mode, the Hub URL field and the Full Disk Access notice are collapsed.
  await distributed.focus()
  await page.keyboard.press('Tab')
  await expect(connect).toBeFocused()

  await distributed.click()
  await page.keyboard.press('Tab')
  await expect(hubUrl).toBeFocused()
})
