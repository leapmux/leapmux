import type { BrowserContext, Page, ViewportSize } from '@playwright/test'
import type { ModelScriptFixtures } from './helpers/modelScriptFixture'
import type { SuiteServerState } from './helpers/suiteServer'
import type { TestPageServer } from './helpers/testPages'
import type { TranscriptGuardState } from './helpers/transcriptGuard'
import type { AgentWorkspaceFixture, WorkspaceFixture } from './helpers/workspace'
import { writeFileSync } from 'node:fs'
import { basename, relative } from 'node:path'
import { test as base } from '@playwright/test'
import { isResizeObserverLoopError } from '~/lib/ignorableErrorEvents'
import {
  closeTestChannels,
  deleteAllWorkspacesViaAPI,
  elevateSessionViaAPI,
  openPinnedModeAgentViaAPI,
  resetAllUserSettingsViaAPI,
  resetHubSettingsViaAPI,
  TEST_ADMIN_PASSWORD,
} from './helpers/api'
import { deleteAllAutomationsViaAPI } from './helpers/automations'
import { finishCleanup } from './helpers/cleanup'
import { closeAllUserEventsSubscriptions } from './helpers/layoutSync'
import { resetMemoryViaAPI } from './helpers/memory'
import { readMockModelDiagnostics } from './helpers/mockModelScenario'
import { modelScriptFixtures } from './helpers/modelScriptFixture'
import { getGlobalState } from './helpers/server'
import { attachServerLog } from './helpers/serverOutput'
import { markSuiteServerLog, readSuiteServerLog } from './helpers/suiteServerLog'
import { startTestPageServer } from './helpers/testPages'
import { attachToastLog, clearRecordedToasts, installToastRecorder } from './helpers/toast'
import { createTranscriptGuard, runTranscriptGuard } from './helpers/transcriptGuard'
import { loginViaToken, openWorkspace, useQueuedSendByDefault } from './helpers/ui'
import { agentWorkspaceFixture, withTestWorkspace } from './helpers/workspace'

/** The shared hub of the run, as global setup started it. */
export type ServerInfo = SuiteServerState

interface SharedPageState {
  context: BrowserContext
  page: Page
}

interface ActivePageState {
  context: BrowserContext
  page: Page
}

const DEFAULT_VIEWPORT = { width: 1280, height: 720 } as const
const DEFAULT_PERMISSIONS = ['clipboard-read', 'clipboard-write']
const PAGE_EVENTS_WITH_TEST_LISTENERS = [
  'console',
  'dialog',
  'pageerror',
  'request',
  'response',
  'websocket',
] as const
const ISOLATED_CONTEXT_SPECS = new Set([
  // Playwright's unrouteAll clears HTTP routes but leaves WebSocket routes installed.
  'viewer-refresh.spec.ts',
  '239-artifact-html-preview.spec.ts',
  'claude-code/background-tasks-sidebar.spec.ts',
  'codex/subagent-transcript-tab.spec.ts',
  'turn-end-sound.spec.ts',
  '005-first-admin-setup.spec.ts',
  '006-passkey.spec.ts',
  '007-account-recovery.spec.ts',
  '027-tunnel-ui.spec.ts',
  '077-see-through-terminals.spec.ts',
  '080-turn-end-sound-preferences.spec.ts',
  '161-watch-stream-continuity.spec.ts',
  '426-desktop-solo-stop-confirm.spec.ts',
  '427-devtools.spec.ts',
  '435-browser-system-open.spec.ts',
  '439-desktop-launcher.spec.ts',
  '443-desktop-media-relay.spec.ts',
  'ssh-hosts.spec.ts',
  // These install the Playwright clock, which no API removes from its context again.
  'codex/rate-limit-countdown.spec.ts',
  '047b-chat-scroll-rail-autohide.spec.ts',
  '047e-chat-read-position.spec.ts',
  '048g-chat-scroll-stability-row-age.spec.ts',
  '243-artifact-library-and-media.spec.ts',
  '441-global-history-navigation.spec.ts',
  'hermes-gateway-restart.spec.ts',
  // This adds an init script to its page, and the reset of the shared page cannot dispose it (see
  // holdRenderRepliesWith).
  '048f-chat-scroll-stability-late-content.spec.ts',
  // These add an init script to their page also (see recordPremeasureCommitsFromNextLoad and
  // recordRowHeightChangesFromNextLoad).
  'codex/chat-scroll-stability-file-image.spec.ts',
  'codex/chat-scroll-stability-older-request.spec.ts',
  // An isolated context lets this regression run without the shared page's Chrome DevTools session.
  'codex/chat-scroll-stability-stale-native.spec.ts',
])

/**
 * Reset every media-emulation key before the next test uses the shared page.
 *
 * Playwright retains each key that emulateMedia omits. A previous reduced-motion
 * setting can suppress transitions. A previous forced-colors setting can change
 * the next test's styles. Both failures can point at an unrelated feature.
 *
 * Use explicit values. Null restores the machine's preference, which can enable
 * Reduce Motion or Increase Contrast and change the test result.
 *
 * Required makes each media key mandatory. When Playwright adds a key, the type
 * check requires this function to supply its reset value.
 */
function mediaEmulationReset(
  colorScheme: 'dark' | 'light' | 'no-preference' | null,
): Required<NonNullable<Parameters<Page['emulateMedia']>[0]>> {
  return {
    colorScheme: colorScheme ?? 'light',
    contrast: 'no-preference',
    forcedColors: 'none',
    media: 'screen',
    reducedMotion: 'no-preference',
  }
}

async function newSharedPage(context: BrowserContext): Promise<Page> {
  const page = await context.newPage()
  await installToastRecorder(page)
  return page
}

// An isolated test skips resetSharedPage. Unload the previous app at
// teardown so it cannot acknowledge a new tab or compete for presence.
async function releaseSharedPage(state: SharedPageState): Promise<void> {
  const { page } = state
  for (const other of state.context.pages()) {
    if (other !== page)
      await other.close()
  }
  for (const event of PAGE_EVENTS_WITH_TEST_LISTENERS)
    await page.removeAllListeners(event, { behavior: 'wait' })
  await Promise.all([
    page.unrouteAll({ behavior: 'wait' }),
    state.context.unrouteAll({ behavior: 'wait' }),
  ])
  if (!page.isClosed())
    await page.goto('about:blank')
}

async function resetSharedPage(
  state: SharedPageState,
  options: {
    hubUrl: string
    viewport: ViewportSize | null
    colorScheme: 'dark' | 'light' | 'no-preference' | null
    deviceScaleFactor: number
    hasTouch: boolean
    isMobile: boolean
  },
): Promise<Page> {
  if (state.page.isClosed())
    state.page = await newSharedPage(state.context)
  const page = state.page
  await state.context.setOffline(false)
  await state.context.setExtraHTTPHeaders({})
  await state.context.setGeolocation(null)
  await state.context.clearCookies()
  await state.context.clearPermissions()
  await state.context.grantPermissions(DEFAULT_PERMISSIONS)

  const origin = new URL(options.hubUrl).origin
  const viewport = options.viewport ?? DEFAULT_VIEWPORT
  await page.setViewportSize(viewport)
  await page.emulateMedia(mediaEmulationReset(options.colorScheme))
  const cdp = await state.context.newCDPSession(page)
  try {
    await cdp.send('Storage.clearDataForOrigin', { origin, storageTypes: 'all' })
    // DOMStorage needs an active frame for its security origin. A static asset
    // establishes that frame without starting the app or opening IndexedDB.
    await page.goto(`${origin}/favicon.ico`)
    for (const isLocalStorage of [true, false]) {
      await cdp.send('DOMStorage.clear', {
        storageId: { securityOrigin: origin, isLocalStorage },
      })
    }
    await page.goto('about:blank')
    await cdp.send('Emulation.setDeviceMetricsOverride', {
      width: viewport.width,
      height: viewport.height,
      deviceScaleFactor: options.deviceScaleFactor,
      mobile: options.isMobile,
      screenWidth: viewport.width,
      screenHeight: viewport.height,
    })
    await cdp.send('Emulation.setTouchEmulationEnabled', {
      enabled: options.hasTouch,
      ...(options.hasTouch
        ? { maxTouchPoints: 1 }
        : {}),
    })
  }
  finally {
    await cdp.detach()
  }
  await clearRecordedToasts(page)
  return page
}

export const test = base.extend<
  ModelScriptFixtures & {
    transcriptGuard: TranscriptGuardState
    activePageState: ActivePageState
    hubStateReset: void
    toastRecorder: void
    pageErrorRecorder: void
    emptyWorkspace: WorkspaceFixture
    authenticatedEmptyWorkspace: WorkspaceFixture
    /**
     * The working directory of the agent that the `workspace` fixture opens. Undefined gives the Worker's default
     * directory. A spec states it once: `test.use({ agentWorkingDir: frontendRoot })`, or a fixture function that
     * makes a directory for each test and removes it after the test.
     */
    agentWorkingDir: string | undefined
    workspace: AgentWorkspaceFixture
    authenticatedWorkspace: AgentWorkspaceFixture
  },
  {
    sharedPageState: () => Promise<SharedPageState>
    leapmuxServer: ServerInfo
    /** The server of the fixture pages that the browser specs load in a Browser tab. */
    testPages: TestPageServer
  }
>({
  ...modelScriptFixtures,

  transcriptGuard: async ({}, use) => { await use(createTranscriptGuard()) },

  // Global setup starts one dev instance for the complete run.
  leapmuxServer: [
    async ({}, use) => {
      const globalState = getGlobalState()
      try {
        await use(globalState)
      }
      finally {
        await finishCleanup([
          closeAllUserEventsSubscriptions(),
          closeTestChannels(globalState.hubUrl),
        ])
      }
    },
    { scope: 'worker' },
  ],

  // A worker starts the server at its first spec that asks for it, so a worker that runs no browser spec starts none.
  testPages: [
    async ({}, use) => {
      const server = await startTestPageServer()
      try {
        await use(server)
      }
      finally {
        await server.close()
      }
    },
    { scope: 'worker' },
  ],

  sharedPageState: [
    async ({ browser, leapmuxServer }, use) => {
      let shared: Promise<SharedPageState> | undefined
      async function open(): Promise<SharedPageState> {
        const context = await browser.newContext({
          baseURL: leapmuxServer.hubUrl,
          viewport: DEFAULT_VIEWPORT,
          screen: DEFAULT_VIEWPORT,
          deviceScaleFactor: 1,
          // Touch changes hover and selection. Touch tests use their own context.
          hasTouch: false,
          isMobile: false,
          permissions: browser.browserType().name() === 'chromium'
            ? DEFAULT_PERMISSIONS
            : [],
        })
        await context.addInitScript(() => {
          ;(window as Window & { __LEAPMUX_DEV__?: boolean }).__LEAPMUX_DEV__ = true
        })
        try {
          return { context, page: await newSharedPage(context) }
        }
        catch (error) {
          await context.close()
          throw error
        }
      }
      try {
        await use(() => shared ??= open())
      }
      finally {
        await shared?.then(state => state.context.close(), () => undefined)
      }
    },
    { scope: 'worker' },
  ],

  activePageState: async ({ browser, colorScheme, deviceScaleFactor, hasTouch, isMobile, leapmuxServer, sharedPageState, viewport }, use, testInfo) => {
    const metrics = viewport ?? DEFAULT_VIEWPORT
    // Touch and device metrics belong to the browser context.
    // A test that changes either requires a separate context.
    // The shared-page reset uses Chrome DevTools. Firefox and WebKit use a fresh context.
    const isolated = browser.browserType().name() !== 'chromium' || isMobile || hasTouch || (deviceScaleFactor ?? 1) !== 1
      || ISOLATED_CONTEXT_SPECS.has(basename(testInfo.file))
      || ISOLATED_CONTEXT_SPECS.has(relative(import.meta.dirname, testInfo.file).replaceAll('\\', '/'))
    if (isolated) {
      const context = await browser.newContext({
        baseURL: leapmuxServer.hubUrl,
        viewport: metrics,
        screen: metrics,
        deviceScaleFactor: deviceScaleFactor ?? 1,
        hasTouch,
        isMobile,
        colorScheme: colorScheme ?? 'light',
        permissions: browser.browserType().name() === 'chromium'
          ? DEFAULT_PERMISSIONS
          : [],
      })
      await context.addInitScript(() => {
        ;(window as Window & { __LEAPMUX_DEV__?: boolean }).__LEAPMUX_DEV__ = true
      })
      try {
        await use({ context, page: await newSharedPage(context) })
      }
      finally {
        await context.close()
      }
      return
    }

    const shared = await sharedPageState()
    const page = await resetSharedPage(shared, {
      hubUrl: leapmuxServer.hubUrl,
      viewport,
      colorScheme,
      deviceScaleFactor: deviceScaleFactor ?? 1,
      hasTouch,
      isMobile,
    })
    try {
      await use({ context: shared.context, page })
    }
    finally {
      await releaseSharedPage(shared)
    }
  },

  context: async ({ activePageState }, use) => {
    await use(activePageState.context)
  },

  page: async ({ activePageState }, use) => {
    await use(activePageState.page)
  },

  baseURL: async ({ leapmuxServer }, use) => {
    await use(leapmuxServer.hubUrl)
  },

  // Reset the shared account and the shared hub before each test creates its workspace.
  // A failed test can leave extra workspaces, account preferences, or hub settings behind.
  // Extra workspaces change sidebar counts. Preferences can change controls
  // without a visible cause. For example, a custom terminal palette enables its
  // theme-mode control and can break a later disabled-control assertion.
  // A hub setting reaches every later test. For example, a broken SMTP setting makes a later signup fail closed.
  // A test can also drop the elevation of the shared session, as 083 does, and every hub-settings write through that
  // session then fails. So the reset elevates the session again, also when no setting needs a reset.
  // Each workspace fixture depends on this reset, so the reset cannot remove
  // a workspace that the current test creates.
  // Restore the shared window first. The four cleanup operations are then
  // independent and report every failure together.
  hubStateReset: [
    async ({ leapmuxServer }, use) => {
      const { hubUrl, adminToken, baselineHubSettings } = leapmuxServer
      await elevateSessionViaAPI(hubUrl, adminToken, TEST_ADMIN_PASSWORD)
      // Delete every Automation of the suite Worker first so its schedules and checks stop before workspace removal.
      await deleteAllAutomationsViaAPI(leapmuxServer)
      await finishCleanup([
        deleteAllWorkspacesViaAPI(hubUrl, adminToken),
        resetAllUserSettingsViaAPI(hubUrl, adminToken),
        resetHubSettingsViaAPI(hubUrl, adminToken, { baseline: baselineHubSettings, password: TEST_ADMIN_PASSWORD }),
        resetMemoryViaAPI(leapmuxServer),
      ])
      await use()
    },
    { auto: true },
  ],

  // Record page errors for every test that inherits this fixture. Do not fail the test here.
  // An uncaught app exception can otherwise appear only as a timeout on an unrelated locator.
  // Inspect page-errors attachments before converting this recorder into a suite-wide assertion.
  // Distinguish browser errors from deliberate test failures and app defects. ignorableErrorEvents holds browser exclusions.
  // Tests that extend @playwright/test directly or use process-control-fixtures do not inherit this recorder.
  // A suite-wide assertion requires those fixtures to participate also.
  pageErrorRecorder: [
    async ({ page }, use, testInfo) => {
      const pageErrors: string[] = []
      const recordPageError = (error: Error) => pageErrors.push(error.stack ?? error.message)
      page.on('pageerror', recordPageError)

      try {
        await use()
      }
      finally {
        page.off('pageerror', recordPageError)
      }

      // The chat virtualizer can exceed the ResizeObserver delivery loop.
      // Use ignorableErrorEvents to classify that browser error. Do not duplicate its regular expression here.
      const real = pageErrors.filter(message => !isResizeObserverLoopError(message))
      if (real.length > 0) {
        await testInfo.attach('page-errors', {
          body: real.join('\n\n'),
          contentType: 'text/plain',
        })
      }
    },
    { auto: true },
  ],

  // Record toasts for every test that uses this fixture.
  toastRecorder: [
    async ({ page, leapmuxServer }, use, testInfo) => {
      const serverMark = markSuiteServerLog(leapmuxServer.serverLogPath)
      await use()

      await attachToastLog(page, testInfo)
      if (testInfo.status !== testInfo.expectedStatus) {
      // An out-of-process error can otherwise appear only as a locator timeout.
        await attachServerLog(testInfo, readSuiteServerLog(leapmuxServer.serverLogPath, serverMark))

        // Attach actual model traffic and requests that reached no scenario.
        // A native provider failure includes its HTTP status and request body.
        const modelLogPath = testInfo.outputPath('model-server-log.json')
        writeFileSync(modelLogPath, JSON.stringify(await readMockModelDiagnostics(leapmuxServer.mockModelUrl), null, 2))
        await testInfo.attach('model-server-log', { path: modelLogPath, contentType: 'application/json' })
      }
    },
    { auto: true },
  ],

  emptyWorkspace: async ({ hubStateReset, leapmuxServer }, use) => {
    // The explicit dependency makes the reset finish before this workspace starts.
    void hubStateReset
    await withTestWorkspace(leapmuxServer, 'e2e', use)
  },

  agentWorkingDir: [
    undefined,
    { option: true },
  ],

  workspace: async ({ leapmuxServer, emptyWorkspace, agentWorkingDir }, use) => {
    const agentId = await openPinnedModeAgentViaAPI(leapmuxServer, emptyWorkspace.workspaceId, agentWorkingDir)
    await use(agentWorkspaceFixture(emptyWorkspace, agentId, agentWorkingDir))
  },

  authenticatedEmptyWorkspace: async ({ page, emptyWorkspace, leapmuxServer, transcriptGuard }, use, testInfo) => {
    await loginViaToken(page, leapmuxServer.adminToken)
    await useQueuedSendByDefault(page, leapmuxServer)
    await openWorkspace(page, emptyWorkspace.workspaceId)
    await use(emptyWorkspace)
    await runTranscriptGuard(page, transcriptGuard, testInfo)
  },

  // Sign in with the token and open the workspace.
  authenticatedWorkspace: async ({ page, workspace, leapmuxServer, transcriptGuard }, use, testInfo) => {
    await loginViaToken(page, leapmuxServer.adminToken)
    await useQueuedSendByDefault(page, leapmuxServer)
    await openWorkspace(page, workspace.workspaceId)

    await use(workspace)
    await runTranscriptGuard(page, transcriptGuard, testInfo)
    // The workspace fixture handles the teardown.
  },
})
