import type { Page } from '@playwright/test'
import type {
  LocalBusyWork,
  LocalWorkerStatus,
  SshAuthDiagnostics,
  SshAuthSettings,
} from '../../src/api/platformBridge'
import { join } from 'node:path'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import {
  TAURI_EVENT_APP_CONFIRM_QUIT,
  TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED,
  TAURI_EVENT_SSH_AUTH_STATE_CHANGED,
  TAURI_IPC_HEADER_SESSION_BINDING,
} from '../../src/generated/contracts/desktop'
import { EndDesktopSessionRequestSchema, EndDesktopSessionResponseSchema } from '../../src/generated/proto/leapmux/desktop/v1/frame_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, deregisterWorkerViaAPI, freshAdminSessionViaAPI, getUserId, hubRequest, listOnlineWorkerIDsViaAPI, logoutViaAPI, openAgentViaAPI } from './helpers/api'
import { finishCleanup } from './helpers/cleanup'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { cssAttributeValue } from './helpers/cssAttribute'
import { installDesktopBridgeMock } from './helpers/desktopProxyMock'
import { startDesktopSidecarFixture } from './helpers/desktopSidecarFixture'
import { openEchoConnection, startEchoServer } from './helpers/echoServer'
import { readTextIfPresent } from './helpers/fileText'
import { spawnRegisteredWorker } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { findFreePort, getGlobalState } from './helpers/server'
import { createServerOutput } from './helpers/serverOutput'
import { waitForWorkerPin } from './helpers/storage'
import { chooseLogOut, expandSidebarSection, loginViaToken, openAppAs, openWorkspace, PLATFORM_MOD, sidebarSectionHeader, waitForAgentStarted, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { createGitRepo } from './helpers/worktree'

interface SoloStopHarness {
  busyWork: LocalBusyWork
  ackedPromptIds: number[]
  resolutions: Array<{ promptId: number, confirm: boolean }>
  switchModeCalls: number
  externalAppOpens: { appId: string, path: string }[]
  sshAuthSettings: SshAuthSettings
  sshAuthDiagnostics: SshAuthDiagnostics
  sshAuthUpdateCalls: SshAuthSettings[]
  sshAuthLockCalls: number
  emitQuitConfirm: (promptId: number, busyWork: LocalBusyWork) => void
  emitSshAuthStateChanged: (next: SshAuthDiagnostics) => void
  setBusyWork: (busyWork: LocalBusyWork) => void
}

const SAMPLE_BUSY_WORK: LocalBusyWork = {
  agents: [
    {
      tabId: 'tab-agent-1',
      title: 'Refactor auth',
      activeBackgroundTasks: ['Run backend tests'],
      activeChildAgents: ['Explore repository'],
    },
  ],
  terminals: [
    {
      tabId: 'tab-term-1',
      title: 'dev-shell',
      processes: [
        { pid: 4242, name: 'sleep' },
        { pid: 4243, name: 'vite' },
      ],
      totalCount: 2,
    },
  ],
  computers: [],
  sideChats: [],
}

const EMPTY_BUSY_WORK: LocalBusyWork = {
  agents: [],
  terminals: [],
  computers: [],
  sideChats: [],
}

const DEFAULT_SSH_AUTH_DIAGNOSTICS: SshAuthDiagnostics = {
  sshAvailable: true,
  sshVersion: 'OpenSSH_9.9p1',
  interactiveSupported: true,
  agentSource: 'login_shell',
  agentDetail: '/tmp/ssh-agent.sock',
  keyringAvailable: true,
  keyringLabel: 'macOS Keychain',
  keyringUnavailableReason: '',
  unlockedKeyCount: 0,
  sessionPasswordCount: 0,
}

/**
 * Installs a mock Tauri Solo-mode bridge before page load so the desktop shell
 * UI, quit-confirmation host, and switch-mode menu item run under Playwright.
 */
async function addSoloDesktopMockInitScript(page: Page, initialBusyWork: LocalBusyWork, invitationError?: string) {
  await installDesktopBridgeMock(page, { sessionBinding: 'solo-test-session' })
  await page.addInitScript(({ quitEvent, sshAuthStateEvent, initialBusyWork, defaultSshAuthDiagnostics, invitationError }) => {
    const win = window as any
    let connected = true
    let shellMode: 'solo' | 'launcher' = 'solo'

    const harness: SoloStopHarness = {
      busyWork: initialBusyWork,
      ackedPromptIds: [],
      resolutions: [],
      switchModeCalls: 0,
      externalAppOpens: [],
      sshAuthSettings: {
        interactiveAuthEnabled: true,
        idleTimeout: '4h',
        maxLifetime: '12h',
        lockOnSleepOrScreenLock: false,
      },
      sshAuthDiagnostics: {
        ...defaultSshAuthDiagnostics,
        unlockedKeyCount: 2,
        sessionPasswordCount: 1,
      },
      sshAuthUpdateCalls: [],
      sshAuthLockCalls: 0,
      emitQuitConfirm: (promptId, busyWork) => {
        win.__TAURI_INTERNALS__.emitEvent(quitEvent, { promptId, busyWork })
      },
      emitSshAuthStateChanged: (next) => {
        harness.sshAuthDiagnostics = { ...next }
        win.__TAURI_INTERNALS__.emitEvent(sshAuthStateEvent, harness.sshAuthDiagnostics)
      },
      setBusyWork: (busyWork) => {
        harness.busyWork = busyWork
      },
    }
    win.__soloStopHarness = harness

    win.__TAURI_INVOKE__ = (cmd: string, args?: any) => {
      switch (cmd) {
        case 'get_runtime_state':
          return Promise.resolve({
            shellMode,
            connected,
            hubUrl: connected
              ? window.location.origin
              : '',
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
              sshInteractiveAuth: true,
              seeThroughWindow: false,
            },
          })
        case 'get_ssh_auth_settings':
          return Promise.resolve({
            settings: { ...harness.sshAuthSettings },
            diagnostics: { ...harness.sshAuthDiagnostics },
          })
        case 'update_ssh_auth_settings':
          harness.sshAuthSettings = { ...args.settings }
          harness.sshAuthUpdateCalls.push({ ...args.settings })
          return Promise.resolve({
            settings: { ...harness.sshAuthSettings },
            diagnostics: { ...harness.sshAuthDiagnostics },
          })
        case 'lock_ssh_credentials':
          harness.sshAuthLockCalls++
          harness.sshAuthDiagnostics = {
            ...harness.sshAuthDiagnostics,
            unlockedKeyCount: 0,
            sessionPasswordCount: 0,
          }
          win.__TAURI_INTERNALS__.emitEvent(sshAuthStateEvent, harness.sshAuthDiagnostics)
          return Promise.resolve({ ...harness.sshAuthDiagnostics })
        case 'get_startup_info':
          return Promise.resolve({
            config: {
              mode: 'solo',
              hub_url: '',
              window_width: 1280,
              window_height: 800,
              window_mode: 'normal',
            },
            build_info: {
              version: '0.0.0-e2e',
              commit_hash: 'e2e',
              commit_time: '2026-01-01T00:00:00Z',
              build_time: '2026-01-01T00:00:00Z',
              branch: 'main',
            },
            launch_visibility: 'normal',
          })
        case 'check_full_disk_access':
          return Promise.resolve(true)
        case 'get_developer_tools':
          return invitationError === undefined
            ? Promise.resolve(new Uint8Array().buffer)
            : Promise.reject(invitationError)
        case 'inspect_local_busy_work':
          return Promise.resolve(harness.busyWork)
        case 'begin_switch_mode': {
          const { agents, terminals, sideChats, computers } = harness.busyWork
          if (agents.length + terminals.length + sideChats.length + computers.length === 0)
            return Promise.resolve({ kind: 'proceed', switchId: 1 })
          return Promise.resolve({
            kind: 'confirm',
            promptId: 1,
            busyWork: harness.busyWork,
          })
        }
        case 'resolve_switch_mode_confirmation':
          return Promise.resolve(args.confirm ? 1 : null)
        case 'cancel_switch_mode':
          return Promise.resolve()
        case 'ack_quit_confirmation':
          harness.ackedPromptIds.push(args.promptId)
          return Promise.resolve(true)
        case 'resolve_quit_confirmation':
          harness.resolutions.push({
            promptId: args.promptId,
            confirm: args.confirm,
          })
          return Promise.resolve()
        case 'switch_mode':
          harness.switchModeCalls++
          connected = false
          shellMode = 'launcher'
          return Promise.resolve()
        case 'list_tunnels':
          return Promise.resolve({ tunnels: [], channelEpoch: 'epoch-1' })
        case 'reset_tunnels':
        case 'set_desktop_behavior':
        case 'save_window_geometry':
          return Promise.resolve()
        case 'list_external_apps':
          return Promise.resolve([
            { id: 'vscode', displayName: 'VS Code' },
          ])
        case 'open_in_external_app':
          harness.externalAppOpens.push({ appId: args.appId, path: args.path })
          return Promise.resolve()
        default:
          return Promise.reject(new Error(`unhandled Tauri invoke: ${cmd}`))
      }
    }
  }, {
    quitEvent: TAURI_EVENT_APP_CONFIRM_QUIT,
    sshAuthStateEvent: TAURI_EVENT_SSH_AUTH_STATE_CHANGED,
    initialBusyWork,
    defaultSshAuthDiagnostics: DEFAULT_SSH_AUTH_DIAGNOSTICS,
    invitationError,
  })
}

test('keeps the macOS Solo workspace usable when the developer tools invitation fails', async ({ page, leapmuxServer }) => {
  const workspace = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'Setup invitation unavailable')
  const invitationError = 'The sidecar disconnected during the setup invitation check'
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'userAgent', { value: 'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)' })
  })
  await addSoloDesktopMockInitScript(page, EMPTY_BUSY_WORK, invitationError)

  await loginViaToken(page, leapmuxServer.adminToken)
  const [warning] = await Promise.all([
    page.waitForEvent('console', message => message.type() === 'warning' && message.text().includes('Could not check for a developer tools invitation')),
    openWorkspace(page, workspace),
  ])

  expect(warning.text()).toContain('[devtoolsInvitation]')
  expect(warning.text()).not.toContain(invitationError)
  await expect(page.getByRole('complementary', { name: 'Developer tools invitation' })).toHaveCount(0)
})

async function readHarnessState(page: Page) {
  return page.evaluate(() => {
    const h = (window as unknown as { __soloStopHarness: SoloStopHarness }).__soloStopHarness
    return {
      ackedPromptIds: [...h.ackedPromptIds],
      resolutions: [...h.resolutions],
      switchModeCalls: h.switchModeCalls,
    }
  })
}

test('opens the active tab in a local app only for the bundled Worker', async ({ page, leapmuxServer }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const repo = createGitRepo(leapmuxServer.dataDir, 'desktop-local-apps')
  const standalone = await spawnRegisteredWorker(leapmuxServer, {
    name: 'External App Remote Worker',
    dataDir: createTestDirectory('external-app-worker-'),
    env: leapmuxServer.agentEnv,
    output: createServerOutput(),
  })
  try {
    const localWorkspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'Local app checkout')
    const remoteWorkspace = await createWorkspaceViaAPI(hubUrl, adminToken, 'Remote app checkout')
    await openAgentViaAPI(leapmuxServer, localWorkspace, repo)
    await openAgentViaAPI({ ...leapmuxServer, workerId: standalone.workerId }, remoteWorkspace, repo)
    await waitForAgentStartupViaAPI(hubUrl, adminToken, leapmuxServer.workerId, localWorkspace)
    await waitForAgentStartupViaAPI(hubUrl, adminToken, standalone.workerId, remoteWorkspace)

    await addSoloDesktopMockInitScript(page, EMPTY_BUSY_WORK)
    await loginViaToken(page, adminToken)
    await openWorkspace(page, localWorkspace)
    const opens = () => page.evaluate(() => {
      return (window as unknown as { __soloStopHarness: SoloStopHarness }).__soloStopHarness.externalAppOpens
    })
    await expect(page.getByTestId('open-in-app-main')).toBeVisible()
    await page.keyboard.press(`${PLATFORM_MOD}+Shift+e`)
    await expect.poll(opens).toEqual([
      { appId: 'vscode', path: repo },
    ])

    await workspaceRowTitle(page, remoteWorkspace).click()
    await expect(workspaceRow(page, remoteWorkspace)).toHaveAttribute('data-active', 'true')
    await waitForAgentStarted(page)
    await expect(page.getByTestId('open-in-app-main')).toHaveCount(0)
    await page.keyboard.press(`${PLATFORM_MOD}+Shift+e`)
    expect(await opens()).toEqual([
      { appId: 'vscode', path: repo },
    ])
  }
  finally {
    await finishCleanup([
      stopProcess(standalone.proc),
      deregisterWorkerViaAPI(hubUrl, adminToken, standalone.workerId),
    ])
  }
})

async function emitQuitConfirm(page: Page, promptId: number, busyWork: LocalBusyWork) {
  await page.evaluate(
    ({ promptId, busyWork }) => {
      const h = (window as unknown as { __soloStopHarness: SoloStopHarness }).__soloStopHarness
      h.emitQuitConfirm(promptId, busyWork)
    },
    { promptId, busyWork },
  )
}

test.describe('desktop Solo stop confirmation', () => {
  test.beforeEach(async ({ page, emptyWorkspace, leapmuxServer }) => {
    await loginViaToken(page, leapmuxServer.adminToken)
    await addSoloDesktopMockInitScript(page, SAMPLE_BUSY_WORK)
    await openWorkspace(page, emptyWorkspace.workspaceId)
    await expect(page.getByTestId('app-menu-trigger')).toBeVisible()
  })

  test('displays busy agent and terminal details for quit events, ignores Enter, and cancels cleanly', async ({ page }) => {
    await emitQuitConfirm(page, 101, SAMPLE_BUSY_WORK)

    const dialog = page.getByTestId('local-stop-confirm-dialog')
    await expect(dialog).toBeVisible()
    await expect(dialog.getByRole('heading', { name: 'Quit LeapMux' })).toBeVisible()
    await expect(dialog).toContainText('Quitting stops work in 2 tabs:')
    await expect(dialog).toContainText('Refactor auth')
    await expect(dialog).toContainText('Run backend tests')
    await expect(dialog).toContainText('Explore repository')
    await expect(dialog).toContainText('dev-shell')
    await expect(dialog).toContainText('sleep')
    await expect(dialog).toContainText('vite')

    // Enter must not bypass the two-click danger button.
    await page.keyboard.press('Enter')
    await expect(dialog).toBeVisible()
    expect(await readHarnessState(page)).toEqual({
      ackedPromptIds: [101],
      resolutions: [],
      switchModeCalls: 0,
    })

    await dialog.getByTestId('local-stop-confirm-cancel').click()
    await expect(dialog).not.toBeVisible()
    expect(await readHarnessState(page)).toEqual({
      ackedPromptIds: [101],
      resolutions: [
        { promptId: 101, confirm: false },
      ],
      switchModeCalls: 0,
    })
  })

  test('requires two clicks on Quit anyway before resolving the quit confirmation as true', async ({ page }) => {
    await emitQuitConfirm(page, 102, SAMPLE_BUSY_WORK)

    const dialog = page.getByTestId('local-stop-confirm-dialog')
    await expect(dialog).toBeVisible()

    const confirmBtn = dialog.getByTestId('local-stop-confirm-confirm')
    await expect(confirmBtn).toHaveAccessibleName('Quit Anyway')

    await confirmBtn.click()
    await expect(confirmBtn).toHaveAccessibleName('Confirm?')
    expect(await readHarnessState(page)).toEqual({
      ackedPromptIds: [102],
      resolutions: [],
      switchModeCalls: 0,
    })

    await confirmBtn.click()
    await expect(dialog).not.toBeVisible()
    expect(await readHarnessState(page)).toEqual({
      ackedPromptIds: [102],
      resolutions: [
        { promptId: 102, confirm: true },
      ],
      switchModeCalls: 0,
    })
  })

  test('confirms Switch Mode when solo work is active before calling switch_mode', async ({ page }) => {
    await page.getByTestId('app-menu-trigger').click()
    await page.getByRole('menuitem', { name: 'Switch Mode…' }).click()

    const dialog = page.getByTestId('local-stop-confirm-dialog')
    await expect(dialog).toBeVisible()
    await expect(dialog.getByRole('heading', { name: 'Switch Mode' })).toBeVisible()
    await expect(dialog).toContainText('Switching mode stops work in 2 tabs:')

    // Cancelling leaves no fade overlay and skips switch_mode.
    await dialog.getByTestId('local-stop-confirm-cancel').click()
    await expect(dialog).not.toBeVisible()
    expect(await page.locator('[style*="2147483647"]').count()).toBe(0)
    expect((await readHarnessState(page)).switchModeCalls).toBe(0)

    // Repeat and two-click confirm.
    await page.getByTestId('app-menu-trigger').click()
    await page.getByRole('menuitem', { name: 'Switch Mode…' }).click()
    await expect(dialog).toBeVisible()

    const confirmBtn = dialog.getByTestId('local-stop-confirm-confirm')
    await expect(confirmBtn).toHaveAccessibleName('Switch Mode Anyway')
    await confirmBtn.click()
    await expect(confirmBtn).toHaveAccessibleName('Confirm?')
    expect((await readHarnessState(page)).switchModeCalls).toBe(0)

    await confirmBtn.click()
    await expect(dialog).not.toBeVisible()
    await expect.poll(async () => (await readHarnessState(page)).switchModeCalls).toBe(1)
  })

  test('warns on quit about running recordings and applications on a virtual desktop', async ({ page }) => {
    await emitQuitConfirm(page, 104, {
      ...EMPTY_BUSY_WORK,
      computers: [
        { tabId: 'physical', title: 'Workstation', recording: true, applications: false },
        { tabId: 'virtual', title: 'Virtual 2', recording: false, applications: true },
      ],
    })
    const dialog = page.getByTestId('local-stop-confirm-dialog')
    await expect(dialog).toContainText('Quitting stops work in 2 tabs:')
    await expect(dialog).toContainText('Workstation')
    await expect(dialog).toContainText('The recording stops.')
    await expect(dialog).toContainText('Virtual 2')
    await expect(dialog).toContainText('unsaved work is lost')
    await expect(dialog).not.toContainText('deletes')
    await dialog.getByTestId('local-stop-confirm-cancel').click()
    await expect(dialog).not.toBeVisible()
  })

  test('asks before a quit and before Switch Mode when only a side chat still answers', async ({ page }) => {
    const sideChatWork: LocalBusyWork = {
      ...EMPTY_BUSY_WORK,
      computers: [],
      sideChats: [
        { chatId: 'chat-1', title: 'Why does the retry wait twice?' },
      ],
    }
    await emitQuitConfirm(page, 103, sideChatWork)
    const dialog = page.getByTestId('local-stop-confirm-dialog')
    await expect(dialog.getByRole('heading', { name: 'Quit LeapMux' })).toBeVisible()
    await expect(dialog).toContainText('Quitting stops work in 1 side chat:')
    await expect(dialog).toContainText('Why does the retry wait twice?')
    await expect(dialog).toContainText('This side chat is still answering. Quitting stops the answer.')
    await dialog.getByTestId('local-stop-confirm-cancel').click()
    await expect(dialog).not.toBeVisible()

    await page.evaluate((work) => {
      const h = (window as unknown as { __soloStopHarness: SoloStopHarness }).__soloStopHarness
      h.setBusyWork(work)
    }, sideChatWork)
    await page.getByTestId('app-menu-trigger').click()
    await page.getByRole('menuitem', { name: 'Switch Mode…' }).click()
    await expect(dialog).toContainText('Switching mode stops work in 1 side chat:')
    await dialog.getByTestId('local-stop-confirm-cancel').click()
    await expect(dialog).not.toBeVisible()
    expect((await readHarnessState(page)).switchModeCalls).toBe(0)
  })

  test('calls switch_mode directly without a dialog when solo work is idle', async ({ page }) => {
    await page.evaluate((idleWork) => {
      const h = (window as unknown as { __soloStopHarness: SoloStopHarness }).__soloStopHarness
      h.setBusyWork(idleWork)
    }, EMPTY_BUSY_WORK)

    await page.getByTestId('app-menu-trigger').click()
    await page.getByRole('menuitem', { name: 'Switch Mode…' }).click()

    await expect(page.getByTestId('local-stop-confirm-dialog')).toHaveCount(0)
    await expect.poll(async () => (await readHarnessState(page)).switchModeCalls).toBe(1)
  })

  test('covers an already-open About dialog with inert and restores it on cancel', async ({ page }) => {
    await page.getByTestId('app-menu-trigger').click()
    await page.getByRole('menuitem', { name: 'About LeapMux Desktop…' }).click()

    const aboutDialog = page.getByRole('dialog', { name: 'About' })
    await expect(aboutDialog).toBeVisible()
    await expect(aboutDialog).not.toHaveAttribute('inert')

    await emitQuitConfirm(page, 104, SAMPLE_BUSY_WORK)

    const quitDialog = page.getByTestId('local-stop-confirm-dialog')
    await expect(quitDialog).toBeVisible()
    await expect(aboutDialog).toHaveAttribute('inert', '')
    await expect(quitDialog).not.toHaveAttribute('inert')

    await quitDialog.getByTestId('local-stop-confirm-cancel').click()
    await expect(quitDialog).not.toBeVisible()
    await expect(aboutDialog).not.toHaveAttribute('inert')

    // Underlying About dialog is interactive again and closes normally.
    await aboutDialog.getByRole('button', { name: 'Close' }).click()
    await expect(aboutDialog).not.toBeVisible()
  })

  test('manages Interactive SSH authentication settings, live unlocked counts, and Lock now in Preferences Desktop', async ({ page }) => {
    await page.getByTestId('app-menu-trigger').click()
    await page.getByRole('menuitem', { name: 'Preferences…' }).click()
    await page.getByTestId('preferences-nav-desktop').click()

    const sshAuthRow = page.getByTestId('ssh-auth-setting')
    await expect(sshAuthRow).toBeVisible()
    await expect(sshAuthRow.getByTestId('ssh-auth-enabled-toggle')).toBeChecked()
    await expect(sshAuthRow.getByTestId('ssh-auth-unlocked-summary')).toContainText('Unlocked: 2 keys · 1 password')
    await expect(sshAuthRow.getByTestId('ssh-auth-diag-openssh')).toContainText('OpenSSH_9.9p1 (interactive supported)')

    // Change idle timeout, max lifetime, and lock-on-sleep settings.
    await sshAuthRow.getByRole('radio', { name: '1 hour' }).click()
    await sshAuthRow.getByRole('radio', { name: '8 hours' }).click()
    await sshAuthRow.getByTestId('ssh-auth-lock-on-sleep-toggle').click()

    await expect.poll(async () => {
      return page.evaluate(() => {
        const h = (window as unknown as { __soloStopHarness: SoloStopHarness }).__soloStopHarness
        return h.sshAuthSettings
      })
    }).toEqual({
      interactiveAuthEnabled: true,
      idleTimeout: '1h',
      maxLifetime: '8h',
      lockOnSleepOrScreenLock: true,
    })

    // Live ssh-auth:state-changed event updates unlocked count immediately.
    await page.evaluate(() => {
      const h = (window as unknown as { __soloStopHarness: SoloStopHarness }).__soloStopHarness
      h.emitSshAuthStateChanged({
        ...h.sshAuthDiagnostics,
        unlockedKeyCount: 3,
        sessionPasswordCount: 0,
      })
    })
    await expect(sshAuthRow.getByTestId('ssh-auth-unlocked-summary')).toContainText('Unlocked: 3 keys · 0 passwords')

    // Lock now invokes lock_ssh_credentials and resets unlocked counts to zero.
    await sshAuthRow.getByTestId('ssh-auth-lock-now').click()
    await expect(sshAuthRow.getByTestId('ssh-auth-unlocked-summary')).toContainText('Unlocked: 0 keys · 0 passwords')
    const lockCalls = await page.evaluate(() => (
      window as unknown as { __soloStopHarness: SoloStopHarness }
    ).__soloStopHarness.sshAuthLockCalls)
    expect(lockCalls).toBe(1)

    // Toggling Interactive SSH authentication OFF hides active controls.
    await sshAuthRow.getByTestId('ssh-auth-enabled-toggle').click()
    await expect(sshAuthRow.getByTestId('ssh-auth-enabled-toggle')).not.toBeChecked()
    await expect(sshAuthRow.getByTestId('ssh-auth-active-controls')).toHaveCount(0)
  })
})

interface DistributedLocalWorkerHarness {
  status: LocalWorkerStatus
  busyWork: LocalBusyWork
  wakeCalls: Array<{ expectedUserId: string, resetEpoch: number, workerId: string, instanceId: string }>
  reconcileCalls: number
  setEnabledCalls: boolean[]
  resetLocalWorkerCalls: number
  openFdaCalls: number
  openExternalAppCalls: Array<{ appId: string, path: string }>
  ackedPromptIds: number[]
  resolutions: Array<{ promptId: number, confirm: boolean }>
  emitLocalWorkerStatus: (next: LocalWorkerStatus) => void
  emitQuitConfirm: (promptId: number, busyWork: LocalBusyWork) => void
  setBusyWork: (busyWork: LocalBusyWork) => void
}

interface DistributedDesktopMockOptions {
  endSession?: () => Promise<void>
  initialStatus?: LocalWorkerStatus
  initialBusyWork?: LocalBusyWork
  fdaGranted?: boolean
  failFirstLocalWorkerReset?: string | null
}

/**
 * Installs a mock Tauri Distributed-mode bridge with opt-in local Worker IPC,
 * reactive status events, FDA status, external app launching, and busy-work
 * inspection.
 */
async function addDistributedDesktopMockInitScript(
  page: Page,
  options: DistributedDesktopMockOptions = {},
) {
  const binding = 'distributed-session-fixture'
  await installDesktopBridgeMock(page, { sessionBinding: binding })
  if (options.endSession) {
    const endSession = options.endSession
    await page.exposeFunction('endDistributedFixtureSession', async (body: number[], header?: string) => {
      const request = fromBinary(EndDesktopSessionRequestSchema, Uint8Array.from(body))
      if (header !== binding || request.expectedSessionBinding !== binding)
        throw new Error('The Desktop session binding changed.')
      await endSession()
      return Array.from(toBinary(EndDesktopSessionResponseSchema, create(EndDesktopSessionResponseSchema, { hubLogoutConfirmed: true })))
    })
  }
  const initialStatus: LocalWorkerStatus = options.initialStatus ?? {
    enabled: false,
    state: 'disabled',
    workerId: '',
    errorMessage: '',
    instanceId: '',
    resetEpoch: 1,
    refuseWorkerCalls: false,
  }
  const initialBusyWork = options.initialBusyWork ?? EMPTY_BUSY_WORK
  const fdaGranted = options.fdaGranted ?? true
  const failFirstLocalWorkerReset = options.failFirstLocalWorkerReset ?? null

  await page.addInitScript(({
    quitEvent,
    localWorkerEvent,
    initialStatus,
    initialBusyWork,
    fdaGranted,
    failFirstLocalWorkerReset,
    defaultSshAuthDiagnostics,
    sessionHeader,
  }) => {
    const win = window as any
    let pendingResetFailure: string | null = failFirstLocalWorkerReset
    let tunnelEpoch = 1

    const isActive = (state: LocalWorkerStatus['state']) =>
      state === 'starting' || state === 'connected' || state === 'reconnecting' || state === 'stopping'

    const harness: DistributedLocalWorkerHarness = {
      status: { ...initialStatus },
      busyWork: initialBusyWork,
      wakeCalls: [],
      reconcileCalls: 0,
      setEnabledCalls: [],
      resetLocalWorkerCalls: 0,
      openFdaCalls: 0,
      openExternalAppCalls: [],
      ackedPromptIds: [],
      resolutions: [],
      emitLocalWorkerStatus: (next) => {
        harness.status = { ...next }
        win.__TAURI_INTERNALS__.emitEvent(localWorkerEvent, harness.status)
      },
      emitQuitConfirm: (promptId, busyWork) => {
        win.__TAURI_INTERNALS__.emitEvent(quitEvent, { promptId, busyWork })
      },
      setBusyWork: (busyWork) => {
        harness.busyWork = busyWork
      },
    }
    win.__distributedHarness = harness

    win.__TAURI_INVOKE__ = (cmd: string, args?: any, options?: { headers?: Record<string, string> }) => {
      switch (cmd) {
        case 'end_desktop_session': return win.endDistributedFixtureSession(Array.from(args), options?.headers?.[sessionHeader])
          .then((bytes: number[]) => Uint8Array.from(bytes).buffer)
        case 'get_runtime_state':
          return Promise.resolve({
            shellMode: 'distributed',
            connected: true,
            hubUrl: window.location.origin,
            localWorkerRunning: isActive(harness.status.state),
            localWorkerId: isActive(harness.status.state)
              ? harness.status.workerId
              : '',
            capabilities: {
              mode: 'tauri-desktop-distributed',
              tunnels: true,
              localWorker: true,
              appControl: true,
              windowControl: true,
              systemPermissions: true,
              localSolo: false,
              sshInteractiveAuth: true,
              seeThroughWindow: false,
            },
          })
        case 'get_ssh_auth_settings':
          return Promise.resolve({
            settings: {
              interactiveAuthEnabled: true,
              idleTimeout: '4h',
              maxLifetime: '12h',
              lockOnSleepOrScreenLock: false,
            },
            diagnostics: { ...defaultSshAuthDiagnostics },
          })
        case 'update_ssh_auth_settings':
          return Promise.resolve({
            settings: { ...args.settings },
            diagnostics: { ...defaultSshAuthDiagnostics },
          })
        case 'lock_ssh_credentials':
          return Promise.resolve({ ...defaultSshAuthDiagnostics })
        case 'get_startup_info':
          return Promise.resolve({
            config: {
              mode: 'distributed',
              hub_url: window.location.origin,
              window_width: 1280,
              window_height: 800,
              window_mode: 'normal',
            },
            build_info: {
              version: '0.0.0-e2e',
              commit_hash: 'e2e',
              commit_time: '2026-01-01T00:00:00Z',
              build_time: '2026-01-01T00:00:00Z',
              branch: 'main',
            },
            launch_visibility: 'normal',
          })
        case 'get_local_worker_status':
          return Promise.resolve({ ...harness.status })
        case 'wake_local_worker_reconnect':
          harness.wakeCalls.push({ ...args })
          return Promise.resolve({ ...harness.status })
        case 'reconcile_local_worker':
          harness.reconcileCalls++
          return Promise.resolve({ ...harness.status })
        case 'set_local_worker_enabled': {
          const enabled = args?.enabled === true
          harness.setEnabledCalls.push(enabled)
          harness.status = enabled
            ? {
                enabled: true,
                state: 'starting',
                workerId: '',
                errorMessage: '',
                instanceId: '',
                resetEpoch: harness.status.resetEpoch,
                refuseWorkerCalls: false,
              }
            : {
                enabled: false,
                state: 'disabled',
                workerId: '',
                errorMessage: '',
                instanceId: '',
                resetEpoch: harness.status.resetEpoch,
                refuseWorkerCalls: false,
              }
          win.__TAURI_INTERNALS__.emitEvent(localWorkerEvent, harness.status)
          return Promise.resolve({ ...harness.status })
        }
        case 'reset_local_worker': {
          harness.resetLocalWorkerCalls++
          if (pendingResetFailure) {
            const msg = pendingResetFailure
            pendingResetFailure = null
            return Promise.reject(new Error(msg))
          }
          const nextEpoch = harness.status.resetEpoch + 1
          harness.status = {
            enabled: false,
            state: 'disabled',
            workerId: '',
            errorMessage: '',
            instanceId: '',
            resetEpoch: nextEpoch,
            refuseWorkerCalls: false,
          }
          win.__TAURI_INTERNALS__.emitEvent(localWorkerEvent, harness.status)
          return Promise.resolve({ resetEpoch: nextEpoch })
        }
        case 'inspect_local_busy_work':
          return Promise.resolve(harness.busyWork)
        case 'check_full_disk_access':
          return Promise.resolve(fdaGranted)
        case 'open_full_disk_access_settings':
          harness.openFdaCalls++
          return Promise.resolve()
        case 'list_external_apps':
          return Promise.resolve([
            { id: 'vscode', displayName: 'VS Code' },
            { id: 'grok-build', displayName: 'Grok Build' },
          ])
        case 'open_in_external_app':
          harness.openExternalAppCalls.push({ appId: args.appId, path: args.path })
          return Promise.resolve()
        case 'list_tunnels':
          return Promise.resolve({ tunnels: [], channelEpoch: `epoch-${tunnelEpoch}` })
        case 'reset_tunnels':
          tunnelEpoch++
          return Promise.resolve()
        case 'ack_quit_confirmation':
          harness.ackedPromptIds.push(args.promptId)
          return Promise.resolve(true)
        case 'resolve_quit_confirmation':
          harness.resolutions.push({
            promptId: args.promptId,
            confirm: args.confirm,
          })
          return Promise.resolve()
        case 'begin_switch_mode':
          return Promise.resolve({ kind: 'proceed', switchId: 1 })
        case 'resolve_switch_mode_confirmation':
          return Promise.resolve(args.confirm ? 1 : null)
        case 'cancel_switch_mode':
        case 'switch_mode':
        case 'set_desktop_behavior':
        case 'save_window_geometry':
          return Promise.resolve()
        default:
          return Promise.reject(new Error(`unhandled Tauri invoke: ${cmd}`))
      }
    }
  }, {
    quitEvent: TAURI_EVENT_APP_CONFIRM_QUIT,
    localWorkerEvent: TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED,
    initialStatus,
    initialBusyWork,
    fdaGranted,
    failFirstLocalWorkerReset,
    defaultSshAuthDiagnostics: DEFAULT_SSH_AUTH_DIAGNOSTICS,
    sessionHeader: TAURI_IPC_HEADER_SESSION_BINDING,
  })
}

async function readDistributedHarnessState(page: Page) {
  return page.evaluate(() => {
    const h = (window as unknown as { __distributedHarness: DistributedLocalWorkerHarness }).__distributedHarness
    return {
      wakeCalls: [...h.wakeCalls],
      reconcileCalls: h.reconcileCalls,
      setEnabledCalls: [...h.setEnabledCalls],
      resetLocalWorkerCalls: h.resetLocalWorkerCalls,
      openFdaCalls: h.openFdaCalls,
      openExternalAppCalls: [...h.openExternalAppCalls],
      ackedPromptIds: [...h.ackedPromptIds],
      resolutions: [...h.resolutions],
      status: { ...h.status },
    }
  })
}

async function emitDistributedLocalWorkerStatus(page: Page, status: LocalWorkerStatus) {
  await page.evaluate((next) => {
    const h = (window as unknown as { __distributedHarness: DistributedLocalWorkerHarness }).__distributedHarness
    h.emitLocalWorkerStatus(next)
  }, status)
}

async function emitDistributedQuitConfirm(page: Page, promptId: number, busyWork: LocalBusyWork) {
  await page.evaluate(({ promptId, busyWork }) => {
    const h = (window as unknown as { __distributedHarness: DistributedLocalWorkerHarness }).__distributedHarness
    h.emitQuitConfirm(promptId, busyWork)
  }, { promptId, busyWork })
}

async function openDesktopPreferences(page: Page) {
  await page.getByTestId('app-menu-trigger').click()
  await page.getByRole('menuitem', { name: 'Preferences…' }).click()
  await page.getByTestId('preferences-nav-desktop').click()
}

test.describe('desktop Distributed local worker', () => {
  test('stops the reviewed local instance once and preserves the remote shell through a bridge loss', async ({ page, browser, leapmuxServer: hub }) => {
    const fixture = await startDesktopSidecarFixture({ distributedHubUrl: hub.hubUrl })
    try {
      await fixture.attachPage(page)
      await page.goto(fixture.frontendUrl)
      const toggle = page.getByTestId('local-worker-toggle')
      const id = page.getByTestId('local-worker-id')
      await openDesktopPreferences(page)
      await toggle.click()
      await expect(id).toBeVisible()
      const workerId = (await id.textContent())!.replace(/[()]/g, '')
      expect(workerId).not.toBe(hub.workerId)
      await page.keyboard.press('Escape')
      const cli = await mintCLITokenForAdmin(hub)
      const workspace = await createWorkspaceViaAPI(hub.hubUrl, hub.adminToken, 'Local work')
      const terminal = async (worker: string, text: string) => {
        const { id } = await runCLI(cli, [
          'terminal',
          'open',
          '--workspace',
          workspace,
          '--worker',
          worker,
          '--command',
          `export CHECK=42 && echo ${text}_$CHECK`,
        ]) as { id: string }
        await runCLI(cli, [
          'terminal',
          'wait',
          id,
          '--regex',
          `^${text}_42$`,
          '--timeout',
          '20s',
        ])
        return id
      }
      await terminal(workerId, 'LOCAL')
      const section = sidebarSectionHeader(page, 'workers')
      await expandSidebarSection(section)
      await page.locator('[data-testid="sidebar-connect-ssh"]:visible').first().click()
      const ssh = page.getByTestId('ssh-host-dialog')
      await expect(ssh).toBeVisible()
      const picker = ssh.getByTestId('ssh-gateway-picker-trigger')
      if (await picker.isVisible()) {
        await picker.click()
        await page.getByTestId(`ssh-gateway-option-${workerId}`).click()
      }
      await ssh.getByTestId(`ssh-config-host-${fixture.alias}`).click()
      await ssh.getByText('Advanced Options').click()
      await ssh.getByRole('radio', { name: 'SSH bridge' }).click()
      await ssh.getByTestId('ssh-host-save-connect').click()
      await page.getByTestId('ssh-host-key-trust').click()
      await expect(ssh).toBeHidden()
      const remote = section.locator('[data-ssh-host-id][data-worker-id]:visible').filter({ hasText: fixture.alias })
      await expect(remote.locator('[data-status="connected"]')).toBeVisible()
      const remoteId = (await remote.getAttribute('data-worker-id'))!
      const remoteShell = await terminal(remoteId, 'REMOTE')
      const menu = async (target: Page) => {
        await waitForWorkerPin(target, hub, workerId)
        const workers = sidebarSectionHeader(target, 'workers')
        await expandSidebarSection(workers)
        const row = workers.locator(`[data-worker-id="${cssAttributeValue(workerId)}"]:visible`)
        await row.hover()
        await row.locator('button[aria-expanded]').click()
        await expect(row).toContainText('Restart LeapMux Desktop')
        await expect(row.getByTestId('worker-menu-restart')).toBeDisabled()
        return row.getByTestId('worker-menu-stop')
      }
      for (const desktop of [false, true]) {
        const other = await browser.newPage({ baseURL: hub.hubUrl })
        try {
          if (desktop) {
            await addDistributedDesktopMockInitScript(other, {
              initialStatus: {
                state: 'connected',
                workerId,
                enabled: true,
                resetEpoch: 781,
                refuseWorkerCalls: false,
                instanceId: 'wrong-device',
                errorMessage: '',
              },
            })
          }
          await openAppAs(other, hub.adminToken)
          await expect(await menu(other)).toBeDisabled()
          if (desktop)
            expect((await readDistributedHarnessState(other)).setEnabledCalls).toEqual([])
        }
        finally {
          await other.close()
        }
      }
      const dialog = page.getByTestId('worker-lifecycle-dialog')
      await (await menu(page)).click()
      await expect(dialog).toContainText('1 SSH bridge')
      await dialog.getByTestId('worker-lifecycle-cancel').click()
      expect(fixture.reviewedStops()).toBe(0)
      await (await menu(page)).click()
      await dialog.getByTestId('worker-lifecycle-confirm').click()
      await expect(dialog).toContainText('Worker stopped.')
      expect(fixture.reviewedStops()).toBe(1)
      await dialog.getByRole('button', { name: 'Done' }).click()
      await retryUntilPass(async () => {
        expect(await listOnlineWorkerIDsViaAPI(hub.hubUrl, hub.adminToken)).not.toContain(remoteId)
      })
      expect(await listOnlineWorkerIDsViaAPI(hub.hubUrl, hub.adminToken)).toContain(hub.workerId)
      await openDesktopPreferences(page)
      await expect(toggle).not.toBeChecked()
      await toggle.click()
      await expect(id).toContainText(workerId)
      await page.keyboard.press('Escape')
      const saved = section.locator('[data-ssh-host-id]:visible').filter({ hasText: fixture.alias })
      await expect(saved).toBeVisible()
      await saved.hover()
      await saved.locator('button[aria-expanded]').click()
      await saved.getByTestId('worker-menu-connect-ssh').click()
      await expect(remote.locator('[data-status="connected"]')).toBeVisible()
      await runCLI(cli, [
        'terminal',
        'run',
        remoteShell,
        'echo SURVIVED_$CHECK',
      ])
      await runCLI(cli, [
        'terminal',
        'wait',
        remoteShell,
        '--regex',
        '^SURVIVED_42$',
        '--timeout',
        '20s',
      ])
      expect(fixture.reviewedStops()).toBe(1)
    }
    finally {
      await fixture.stop()
    }
  })

  // A terminal on the Worker of the suite stands for an agent on another machine of the user.
  // Its commands reach the local Worker through a channel that the Worker of the suite opens.
  test('refuses and accepts the terminals of other Workers without a restart of the local Worker', async ({ page, leapmuxServer: hub }) => {
    const fixture = await startDesktopSidecarFixture({ distributedHubUrl: hub.hubUrl })
    const echo = await startEchoServer()
    try {
      await fixture.attachPage(page)
      await page.goto(fixture.frontendUrl)
      await openDesktopPreferences(page)
      const calls = page.getByRole('switch', { name: 'Let agents on your other machines use this computer' })
      await expect(calls).toBeEnabled()
      await expect(calls).toBeChecked()
      await page.getByTestId('local-worker-toggle').click()
      const id = page.getByTestId('local-worker-id')
      await expect(id).toBeVisible()
      const workerId = (await id.textContent())!.replace(/[()]/g, '')
      expect(workerId).not.toBe(hub.workerId)

      const cli = await mintCLITokenForAdmin(hub)
      const workspace = await createWorkspaceViaAPI(hub.hubUrl, hub.adminToken, 'Other machines')
      const { binaryPath } = getGlobalState()
      const outputDir = createTestDirectory('leapmux-refuse-calls-')
      const openTerminal = async (worker: string) => (await runCLI(cli, [
        'terminal',
        'open',
        '--workspace',
        workspace,
        '--worker',
        worker,
      ]) as { id: string }).id
      const runIn = (terminal: string, command: string) => runCLI(cli, [
        'terminal',
        'run',
        terminal,
        command,
      ])
      const own = await openTerminal(workerId)
      await runIn(own, 'export CHECK=42')
      const other = await openTerminal(hub.workerId)
      // Asks the local Worker for its system info from the other machine, and returns the answer.
      const askFromOtherMachine = async (name: string) => {
        const out = join(outputDir, name)
        await runIn(other, `${binaryPath} worker info ${workerId} --json > ${out} 2>&1; echo DONE >> ${out}`)
        await expect.poll(() => readTextIfPresent(out)).toContain('DONE')
        return readTextIfPresent(out)
      }
      expect(await askFromOtherMachine('accepted')).toContain('"os"')

      // A tunnel keeps a channel of the other machine open.
      const tunnelTerminal = await openTerminal(hub.workerId)
      const localPort = await findFreePort('127.0.0.1')
      const forwardOut = join(outputDir, 'forward')
      await runIn(tunnelTerminal, `${binaryPath} tunnel forward ${localPort}:127.0.0.1:${echo.port} --worker ${workerId} > ${forwardOut} 2>&1`)
      await expect.poll(() => readTextIfPresent(forwardOut)).toContain(String(localPort))
      const held = await openEchoConnection(localPort, 'THROUGH_THE_LOCAL_WORKER')
      try {
        await expect.poll(() => echo.openConnections()).toBe(1)

        await calls.click()
        await expect(calls).toBeEnabled()
        await expect(calls).not.toBeChecked()
        await expect.poll(() => echo.openConnections()).toBe(0)
      }
      finally {
        held.socket.destroy()
      }
      expect(await askFromOtherMachine('refused')).toContain('accept_worker_calls is off')

      // The local Worker did not restart: its shell still has the variable. The user still reaches it.
      await runIn(own, 'echo KEPT_$CHECK')
      await runCLI(cli, [
        'terminal',
        'wait',
        own,
        '--regex',
        '^KEPT_42$',
        '--timeout',
        '20s',
      ])
      await expect(id).toContainText(workerId)
      await expect(page.getByTestId('local-worker-status')).toHaveAttribute('data-status', 'connected')

      await page.keyboard.press('Escape')
      await openDesktopPreferences(page)
      await expect(calls).toBeEnabled()
      await expect(calls).not.toBeChecked()
      await calls.click()
      await expect(calls).toBeEnabled()
      await expect(calls).toBeChecked()
      expect(await askFromOtherMachine('accepted-again')).toContain('"os"')
    }
    finally {
      await finishCleanup([
        fixture.stop(),
        echo.stop(),
      ])
    }
  })

  test('wakes the displayed local Worker from both sidebar controls and starts a failed run again', async ({ page, emptyWorkspace, leapmuxServer }, testInfo) => {
    const expectedUserId = await getUserId(leapmuxServer.hubUrl, leapmuxServer.adminToken)
    await loginViaToken(page, leapmuxServer.adminToken)
    await addDistributedDesktopMockInitScript(page, {})
    await openWorkspace(page, emptyWorkspace.workspaceId)
    const section = sidebarSectionHeader(page, 'workers')
    await expandSidebarSection(section)
    await expect.poll(async () => (await readDistributedHarnessState(page)).reconcileCalls).toBeGreaterThan(0)
    const before = await readDistributedHarnessState(page)
    const { workerId } = leapmuxServer
    const wake = {
      expectedUserId,
      workerId,
      instanceId: 'run-785',
      resetEpoch: 1,
    }
    const reconnecting: LocalWorkerStatus = {
      workerId,
      instanceId: wake.instanceId,
      resetEpoch: 1,
      refuseWorkerCalls: false,
      enabled: true,
      state: 'reconnecting',
      errorMessage: '',
    }
    await emitDistributedLocalWorkerStatus(page, reconnecting)
    const retry = section.getByRole('button', { name: /^Reconnect for / })
    await expect(retry).toBeVisible()
    const row = section.locator(`[data-worker-id="${cssAttributeValue(workerId)}"]:visible`)
    await row.hover()
    await row.locator('button[aria-expanded]').click()
    await row.getByRole('menuitem', { name: 'Reconnect', exact: true }).click()
    await expect.poll(async () => (await readDistributedHarnessState(page)).wakeCalls).toEqual([wake])
    await expect(retry).toHaveAttribute('aria-disabled', 'false')
    await retry.click()
    await expect.poll(async () => (await readDistributedHarnessState(page)).wakeCalls).toEqual([wake, wake])
    await expect(section.getByText('Reconnecting…', { exact: true })).toBeVisible()
    await testInfo.attach('local-reconnecting', { body: await section.screenshot(), contentType: 'image/png' })
    await emitDistributedLocalWorkerStatus(page, { ...reconnecting, state: 'connected' })
    await expect(retry).toHaveCount(0)
    const failed = {
      ...reconnecting,
      state: 'error' as const,
      workerId: '',
      instanceId: '',
    }
    await emitDistributedLocalWorkerStatus(page, failed)
    const start = section.getByRole('button', { name: /Retry Local Worker/ })
    await expect(start).toHaveCount(1)
    await start.click()
    await expect.poll(async () => (await readDistributedHarnessState(page)).setEnabledCalls).toEqual([true])
    await emitDistributedLocalWorkerStatus(page, { ...failed, enabled: false, state: 'disabled' })
    await expect(start).toHaveCount(0)
    await expect(section.getByTestId('sidebar-register-worker')).toBeFocused()
    expect((await readDistributedHarnessState(page)).reconcileCalls).toBe(before.reconcileCalls)
  })

  test('toggles local Worker in Preferences Desktop, shows FDA prompt, and confirms stop when busy', async ({ page, emptyWorkspace, leapmuxServer }) => {
    await loginViaToken(page, leapmuxServer.adminToken)
    await addDistributedDesktopMockInitScript(page, {
      initialBusyWork: SAMPLE_BUSY_WORK,
      fdaGranted: false,
    })
    await openWorkspace(page, emptyWorkspace.workspaceId)
    await expect(page.getByTestId('app-menu-trigger')).toBeVisible()

    await openDesktopPreferences(page)

    const settingRow = page.getByTestId('local-worker-setting')
    await expect(settingRow).toBeVisible()
    const toggle = settingRow.getByTestId('local-worker-toggle')
    const statusLine = settingRow.getByTestId('local-worker-status')
    await expect(toggle).not.toBeChecked()
    await expect(statusLine).toHaveAttribute('data-status', 'disabled')
    await expect(statusLine).toContainText('Disabled')

    // Verify macOS Full Disk Access prompt appears and opens Settings.
    const fdaNotice = settingRow.getByTestId('local-worker-fda-notice')
    await expect(fdaNotice).toBeVisible()
    await fdaNotice.getByTestId('local-worker-open-fda').click()
    expect((await readDistributedHarnessState(page)).openFdaCalls).toBe(1)

    // Enable the local Worker and push a live Connected status event.
    await toggle.click()
    await expect(toggle).toBeChecked()
    await expect(statusLine).toHaveAttribute('data-status', 'starting')
    await emitDistributedLocalWorkerStatus(page, {
      enabled: true,
      state: 'connected',
      workerId: leapmuxServer.workerId,
      errorMessage: '',
      instanceId: 'run-1',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    await expect(statusLine).toHaveAttribute('data-status', 'connected')
    await expect(statusLine).toContainText('Connected')
    await expect(settingRow.getByTestId('local-worker-id')).toContainText(leapmuxServer.workerId)

    // Disabling with active work opens LocalStopConfirmDialog ('stop-worker') and respects Cancel.
    await toggle.click()
    const confirmDialog = page.getByTestId('local-stop-confirm-dialog')
    await expect(confirmDialog).toBeVisible()
    await expect(confirmDialog.getByRole('heading', { name: 'Stop Local Worker' })).toBeVisible()
    await expect(confirmDialog).toContainText('Stopping the local Worker stops work in 2 tabs:')
    await confirmDialog.getByTestId('local-stop-confirm-cancel').click()
    await expect(confirmDialog).not.toBeVisible()
    await expect(toggle).toBeChecked()
    expect((await readDistributedHarnessState(page)).setEnabledCalls).toEqual([true])

    // Two-click confirmation stops the local Worker.
    await toggle.click()
    await expect(confirmDialog).toBeVisible()
    const confirmBtn = confirmDialog.getByTestId('local-stop-confirm-confirm')
    await expect(confirmBtn).toHaveAccessibleName('Stop Local Worker Anyway')
    await confirmBtn.click()
    await expect(confirmBtn).toHaveAccessibleName('Confirm?')
    await confirmBtn.click()
    await expect(confirmDialog).not.toBeVisible()
    await expect(toggle).not.toBeChecked()
    await expect(statusLine).toHaveAttribute('data-status', 'disabled')
    expect((await readDistributedHarnessState(page)).setEnabledCalls).toEqual([true, false])
  })

  test('shows open-in-app button only when the active tab runs on the Distributed local Worker', async ({ page, workspace, leapmuxServer }) => {
    await loginViaToken(page, leapmuxServer.adminToken)
    await addDistributedDesktopMockInitScript(page)
    await openWorkspace(page, workspace.workspaceId)
    await expect(page.getByTestId('app-menu-trigger')).toBeVisible()

    // With local Worker disabled, open-in-app stays hidden for tabs in Distributed mode.
    await expect(page.getByTestId('open-in-app')).toHaveCount(0)

    // A different local Worker ID treats the active tab as remote, keeping open-in-app hidden.
    await emitDistributedLocalWorkerStatus(page, {
      enabled: true,
      state: 'connected',
      workerId: 'remote-other-worker',
      errorMessage: '',
      instanceId: 'run-other',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    await expect(page.getByTestId('open-in-app')).toHaveCount(0)

    // Matching localWorkerId unlocks open-in-app reactively and launches external apps locally.
    await emitDistributedLocalWorkerStatus(page, {
      enabled: true,
      state: 'connected',
      workerId: leapmuxServer.workerId,
      errorMessage: '',
      instanceId: 'run-1',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    const openInApp = page.getByTestId('open-in-app')
    await expect(openInApp).toBeVisible()
    await openInApp.getByTestId('open-in-app-main').click()
    const grok = page.getByTestId('open-in-app-item-grok-build')
    await expect(grok).toHaveAccessibleName('Grok Build')
    await expect(grok.locator('svg')).toBeVisible()
    await grok.click()
    const request = { appId: 'grok-build', path: workspace.workingDir ?? leapmuxServer.agentEnv.HOME }
    await expect.poll(async () => (await readDistributedHarnessState(page)).openExternalAppCalls).toEqual([request])

    // The main button reuses the editor chosen in the menu.
    await openInApp.getByTestId('open-in-app-main').click()
    await expect.poll(async () => (await readDistributedHarnessState(page)).openExternalAppCalls).toEqual([request, request])

    // Stopping the local Worker hides open-in-app again.
    await emitDistributedLocalWorkerStatus(page, {
      enabled: false,
      state: 'disabled',
      workerId: '',
      errorMessage: '',
      instanceId: '',
      resetEpoch: 1,
      refuseWorkerCalls: false,
    })
    await expect(page.getByTestId('open-in-app')).toHaveCount(0)
  })

  test('confirms Quit and Logout for busy local Worker and recovers failed sign-out cleanup on login', async ({ page, emptyWorkspace, leapmuxServer }) => {
    // Use an isolated admin session so signing out never revokes the suite's shared adminToken.
    const isolatedToken = await freshAdminSessionViaAPI(leapmuxServer.hubUrl)
    await loginViaToken(page, isolatedToken)
    const currentSession = () => hubRequest(leapmuxServer.hubUrl, 'AuthService/GetCurrentUser', {}, { cookie: isolatedToken })
    expect((await currentSession()).status).toBe(200)
    await addDistributedDesktopMockInitScript(page, {
      endSession: () => logoutViaAPI(leapmuxServer.hubUrl, isolatedToken),
      initialStatus: {
        enabled: true,
        state: 'connected',
        workerId: leapmuxServer.workerId,
        errorMessage: '',
        instanceId: 'run-1',
        resetEpoch: 1,
        refuseWorkerCalls: false,
      },
      initialBusyWork: SAMPLE_BUSY_WORK,
      failFirstLocalWorkerReset: 'local worker sidecar reset refused',
    })
    await openWorkspace(page, emptyWorkspace.workspaceId)
    await expect(page.getByTestId('app-menu-trigger')).toBeVisible()

    // 1. Quit confirmation event prompts for the Distributed local Worker's busy work.
    await emitDistributedQuitConfirm(page, 201, SAMPLE_BUSY_WORK)
    const confirmDialog = page.getByTestId('local-stop-confirm-dialog')
    await expect(confirmDialog).toBeVisible()
    await expect(confirmDialog.getByRole('heading', { name: 'Quit LeapMux' })).toBeVisible()
    await confirmDialog.getByTestId('local-stop-confirm-cancel').click()
    await expect(confirmDialog).not.toBeVisible()
    expect((await readDistributedHarnessState(page)).resolutions).toEqual([
      { promptId: 201, confirm: false },
    ])

    // 2. Logout prompts before signing out and respects Cancel.
    // One dialog lists the work and asks about the data of the account.
    const logOutDialog = page.getByRole('dialog', { name: 'Log Out' })
    await chooseLogOut(page)
    await expect(logOutDialog).toBeVisible()
    await expect(logOutDialog).toContainText('Logging out stops work in 2 tabs:')
    await expect(logOutDialog.getByRole('checkbox', { name: 'Also delete this data from this app' })).not.toBeChecked()
    await logOutDialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(logOutDialog).not.toBeVisible()
    expect((await readDistributedHarnessState(page)).resetLocalWorkerCalls).toBe(0)

    // 3. Confirmed Logout signs out, surfaces failed reset_local_worker on /login, and retries cleanly.
    await chooseLogOut(page)
    await expect(logOutDialog).toBeVisible()
    const confirmBtn = logOutDialog.getByTestId('log-out-confirm')
    await expect(confirmBtn).toHaveAccessibleName('Log Out Anyway')
    await confirmBtn.click()
    await expect(confirmBtn).toHaveAccessibleName('Confirm?')
    await confirmBtn.click()

    await expect(page).toHaveURL(/\/login/)
    expect((await currentSession()).status).toBe(401)
    const recovery = page.getByTestId('desktop-reset-recovery')
    await expect(recovery).toBeVisible()
    await expect(recovery).toContainText('Retry desktop cleanup to finish stopping the local Worker.')
    expect((await readDistributedHarnessState(page)).resetLocalWorkerCalls).toBe(1)

    await recovery.getByRole('button', { name: 'Retry Desktop Cleanup' }).click()
    await expect(recovery).toHaveCount(0)
    expect((await readDistributedHarnessState(page)).resetLocalWorkerCalls).toBe(2)
  })
})
