/**
 * Helpers for Computer Use E2E specs using the shared `leapmuxServer` (`daemon dev`)
 * fixture and the isolated synthetic `leapmux-computer-use --fake` companion binary.
 *
 * Never launches a standalone Hub or Solo server, never drives the host desktop,
 * and never modifies host permissions or system services.
 */

import type { Locator, Page } from '@playwright/test'
import type { Buffer } from 'node:buffer'
import type { ChildProcess } from 'node:child_process'
import type { CLIConfigDir } from './cli'
import type { SuiteServerState } from './suiteServer'
import { execFile } from 'node:child_process'
import { createHash } from 'node:crypto'
import { appendFileSync, existsSync, readFileSync, realpathSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import process from 'node:process'
import { promisify } from 'node:util'
import { expect } from '@playwright/test'
import { TAB_TYPE_WIRE_TOKEN } from '../../../src/generated/contracts/tab-types'
import { TabType } from '../../../src/generated/proto/leapmux/v1/common_pb'
import { runCLI } from './cli'
import { stopProcess } from './process'
import { spawnTestProcess } from './processRegistry'
import { createTestDirectory } from './runDirectory'
import { getGlobalState, hubEndpointsFilePath, hubSpawnEnv } from './server'
import { tabIdSelector } from './tabSelectors'
import { waitForActiveTabContext } from './ui'

const execFileAsync = promisify(execFile)

const COMPUTER_PANE_SELECTOR = '[data-testid="computer-pane"]'

const NEW_TAB_MENU_TRIGGERS = [
  '[data-testid="tab-more-menu"]:visible',
  '[data-testid="collapsed-new-tab-button"]:visible',
  '[data-testid="collapsed-overflow-button"]:visible',
].join(', ')

/**
 * One action that the fake desktop performed, in one flat record. `kind` is the name of its field in `ComputerAction` or
 * `ComputerInput` in `computer.proto`. A field that the action does not use holds the default value of its type. The fake companion writes no `text`, because it can hold
 * a secret.
 */
export interface FakeComputerAction {
  kind: string
  key: string
  modifiers: string[]
  button: string
  ref_id: string
  x: number
  y: number
  end_x: number
  end_y: number
  delta_x: number
  delta_y: number
  app: string
  window_id: string
  menu_path: string[]
}

export interface FakeComputerCompanion {
  proc: ChildProcess
  socketEndpoint: string
  controlFile: string
  stdout: () => string
  stderr: () => string
  /** The local user presses the stop shortcut while the desktop of `tabId` still has an action and a frame to send. */
  stopWithQueuedInputAndMedia: (tabId: string) => void
  recoverAuthority: (tabId: string) => void
  emitFrame: (tabId: string) => void
  /** The system takes the picture away from `tabId`, as the separate screen of Windows for a permission does. */
  interrupt: (tabId: string) => void
  endInterruption: (tabId: string) => void
  /** The actions that the fake desktop of `tabId` performed, in order. */
  receivedActions: (tabId: string) => FakeComputerAction[]
  stop: () => Promise<void>
}

export interface ComputerCanvasSample {
  width: number
  height: number
  r: number
  g: number
  b: number
  a: number
}

/**
 * The Worker of a test, by the directory that holds its data: the Worker of the suite, or the one of the
 * `separateHubWorker` fixture, which a test can stop.
 */
type ComputerWorkerServer = Pick<SuiteServerState, 'dataDir'>

/** Resolve the Worker's data directory (`<dataDir>/worker`). */
export function devWorkerDataDir(server: ComputerWorkerServer): string {
  return join(server.dataDir, 'worker')
}

/**
 * Resolve the isolated Computer IPC socket endpoint for the shard Worker,
 * matching Go's `computer.SocketURLForDataDir(workerDataDir)` and staying well
 * under macOS's 104-byte Unix `sun_path` limit.
 */
export function computerSocketEndpoint(server: ComputerWorkerServer, env: NodeJS.ProcessEnv = hubSpawnEnv()): string {
  const workerDir = devWorkerDataDir(server)
  if (process.platform === 'win32') {
    const canonical = existsSync(workerDir) ? realpathSync.native(workerDir) : resolve(workerDir)
    const hash = createHash('sha256').update(canonical).digest('hex').slice(0, 16)
    return `\\\\.\\pipe\\leapmux-computer-${hash}`
  }
  const runtimeDir = dirname(hubEndpointsFilePath(workerDir, env))
  return join(runtimeDir, 'computer.sock')
}

/** The private copy of the `leapmux-computer-use` binary that the launcher made for this E2E run. */
export function computerBinaryPath(): string {
  const path = process.env.LEAPMUX_E2E_COMPUTER_BIN
  if (!path)
    throw new Error('LEAPMUX_E2E_COMPUTER_BIN is not set. Start the E2E tests with `task test-e2e` or `bun run test:e2e`.')
  return path
}

/**
 * Enable or disable Computer Use locally on the shard Worker using the real
 * `leapmux daemon worker computer enable|disable` command with `hubSpawnEnv`.
 */
export async function setWorkerComputerPolicy(
  server: ComputerWorkerServer,
  mode: 'control' | 'observe' | 'off',
): Promise<void> {
  const state = getGlobalState()
  const workerDir = devWorkerDataDir(server)
  const args = mode === 'off'
    ? ['daemon', 'worker', 'computer', 'disable', '--data-dir', workerDir, '--json']
    : ['daemon', 'worker', 'computer', 'enable', '--mode', mode, '--data-dir', workerDir, '--json']
  await execFileAsync(state.binaryPath, args, {
    env: hubSpawnEnv(),
    timeout: 15_000,
  })
}

/**
 * Spawn `leapmux-computer-use --fake` connected to the shard Worker's isolated
 * `computer.sock`, registered with `trackProcess` via `spawnTestProcess` and
 * isolated with `hubSpawnEnv`, then wait on observable Worker readiness
 * (`leapmux computer status --availability` reporting `companion_connected === true`).
 */
export async function startFakeComputerCompanion(
  server: ComputerWorkerServer,
  cli: CLIConfigDir,
  /** `scene` is a folder with an invented desktop, which replaces the plain one (`--fake-scene`). */
  { scene }: { scene?: string } = {},
): Promise<FakeComputerCompanion> {
  const state = getGlobalState()
  const env = hubSpawnEnv()
  const socketEndpoint = computerSocketEndpoint(server, env)
  const binPath = computerBinaryPath()
  const ctlDir = createTestDirectory('computer-fake-ctl-')
  const controlFile = join(ctlDir, 'control.txt')
  writeFileSync(controlFile, '', 'utf8')

  let stdoutText = ''
  let stderrText = ''
  const proc = spawnTestProcess(
    binPath,
    ['--fake', '--socket', socketEndpoint, '--fake-control-file', controlFile, ...(scene ? ['--fake-scene', scene] : [])],
    {
      stdio: ['ignore', 'pipe', 'pipe'],
      env,
    },
    state.tmpDir,
  )
  proc.stdout?.on('data', (chunk: Buffer) => {
    stdoutText += chunk.toString('utf8')
  })
  proc.stderr?.on('data', (chunk: Buffer) => {
    stderrText += chunk.toString('utf8')
  })

  const appendCommand = (line: string) => {
    appendFileSync(controlFile, `${line}\n`, 'utf8')
  }

  // Wait for observable companion registration on the live Worker (no fixed sleep).
  await expect.poll(async () => {
    if (proc.exitCode !== null || proc.signalCode !== null) {
      throw new Error(
        `leapmux-computer-use --fake exited before connecting (code=${proc.exitCode ?? 'none'} signal=${proc.signalCode ?? 'none'}):\nstdout: ${stdoutText}\nstderr: ${stderrText}`,
      )
    }
    const avail = await computerCLI(cli, ['status', '--availability']) as { companion_connected?: boolean }
    return avail.companion_connected === true
  }, { message: 'Worker observes leapmux-computer-use --fake connected over local IPC' }).toBe(true)

  return {
    proc,
    socketEndpoint,
    controlFile,
    stdout: () => stdoutText,
    stderr: () => stderrText,
    stopWithQueuedInputAndMedia: tabId => appendCommand(`queue_action_media_then_stop ${tabId}`),
    recoverAuthority: (tabId) => {
      appendCommand(`recover ${tabId}`)
    },
    emitFrame: (tabId) => {
      appendCommand(`frame ${tabId}`)
    },
    interrupt: (tabId) => {
      appendCommand(`interrupt ${tabId}`)
    },
    endInterruption: (tabId) => {
      appendCommand(`end_interruption ${tabId}`)
    },
    receivedActions: tabId => receivedActions(`${controlFile}.actions`, tabId),
    stop: async () => {
      await stopProcess(proc)
    },
  }
}

/**
 * Read the actions of `tabId` from the log that the fake companion writes beside its control file. Each line is one
 * JSON object: a `FakeComputerAction` with its `tab_id`. The companion writes a complete line at once, and before it
 * answers the action.
 */
function receivedActions(path: string, tabId: string): FakeComputerAction[] {
  if (!existsSync(path))
    return []
  return readFileSync(path, 'utf8')
    .split('\n')
    .filter(Boolean)
    .map(line => JSON.parse(line) as FakeComputerAction & { tab_id: string })
    .filter(action => action.tab_id === tabId)
}

/** Visible Computer tabs in the active workspace's tile tab strips. */
export function computerTabs(page: Page): Locator {
  return page.locator(`[data-testid="tab"][data-tab-type="${TAB_TYPE_WIRE_TOKEN[TabType.COMPUTER]}"]:visible`)
}

/** The mounted Computer pane for `tabId`. */
export function computerPane(page: Page, tabId: string): Locator {
  return page.locator(`${COMPUTER_PANE_SELECTOR}${tabIdSelector(tabId)}`)
}

/** Tab IDs of all mounted Computer panes in the active workspace. */
export function computerPaneIds(page: Page): Promise<string[]> {
  return page.locator(COMPUTER_PANE_SELECTOR).evaluateAll(panes =>
    panes
      .filter(pane => !pane.closest?.('[data-workspace-active="false"]'))
      .map(pane => pane.getAttribute('data-tab-id') ?? ''),
  )
}

/** Open the new-tab menu and choose Computer. */
export async function openNewComputerTabMenu(page: Page): Promise<void> {
  await waitForActiveTabContext(page)
  await page.locator(NEW_TAB_MENU_TRIGGERS).first().click()
  await page.locator('menu[popover]:visible [data-testid="menu-new-computer"]').click()
}

/** Open a Computer tab of the physical desktop through the UI launcher and return its tab ID. */
export async function openComputerTabViaUI(page: Page): Promise<string> {
  const before = new Set(await computerPaneIds(page))
  await openNewComputerTabMenu(page)
  const launchBtn = page.locator('[data-testid="computer-launch-action"]:visible')
  await expect(launchBtn).toBeEnabled()
  // On Linux, the launcher selects a virtual desktop, and its tab asks before it closes.
  const physical = page.locator('[data-testid="computer-launch-fields"]:visible').getByRole('radio', { name: 'Physical', exact: true })
  if (!await physical.isChecked())
    await physical.click()
  await launchBtn.click()
  let opened = ''
  await expect.poll(async () => {
    opened = (await computerPaneIds(page)).find(id => id !== '' && !before.has(id)) ?? ''
    return opened
  }, { message: 'the launcher opens a Computer tab' }).not.toBe('')
  await expect(computerPane(page, opened)).toBeVisible()
  return opened
}

/**
 * Choose the agent `agentId` for the Computer tab `tabId` of the physical desktop in the UI, and give the control to
 * that agent. The choice alone gives no control there. Without an agent, **Hand Back** gives the control to the local
 * user.
 */
export async function bindComputerAgentViaUI(page: Page, tabId: string, agentId: string): Promise<void> {
  const pane = computerPane(page, tabId)
  const banner = pane.getByTestId('computer-control-banner')
  await pane.getByTestId('computer-bind-menu-trigger').click()
  await page.getByTestId(`computer-bind-menu-agent-${agentId}`).click()
  // The button is disabled until the tab has the agent.
  await pane.getByTestId('computer-resume-agent').click()
  await expect(banner).toHaveAttribute('data-controller', 'agent')
  await waitForComputerFrame(page, tabId)
}

/** Parse the integer frame sequence from `data-frame-seq`, or 0 when unset. */
export function computerFrameSeq(attribute: string | null): number {
  if (attribute === null)
    return 0
  const seq = /^\d+$/.test(attribute) ? Number(attribute) : Number.NaN
  if (!Number.isSafeInteger(seq))
    throw new TypeError(`Invalid computer viewport frame seq: ${JSON.stringify(attribute)}`)
  return seq
}

/** Wait until the Computer tab `tabId` renders a frame whose seq exceeds `afterSeq`. */
export async function waitForComputerFrame(page: Page, tabId: string, afterSeq = 0): Promise<number> {
  const viewport = computerPane(page, tabId).getByTestId('computer-viewport')
  let seq = 0
  await expect.poll(async () => {
    seq = computerFrameSeq(await viewport.getAttribute('data-frame-seq'))
    return seq
  }, { message: `Computer tab ${tabId} draws a frame after seq ${afterSeq}` }).toBeGreaterThan(afterSeq)
  return seq
}

/**
 * Sample the center pixel of the Computer viewport's `<canvas>` by copying it
 * into a temporary 2D scratch canvas. Works for both main-thread 2D canvases
 * and `transferControlToOffscreen()` canvases rendered by `MediaDecoderWorker`.
 */
export async function readComputerCanvasSample(page: Page, tabId: string): Promise<ComputerCanvasSample> {
  const canvas = computerPane(page, tabId).getByTestId('computer-viewport').locator('canvas').first()
  return canvas.evaluate((el) => {
    const src = el as HTMLCanvasElement
    const width = src.width
    const height = src.height
    if (width <= 0 || height <= 0)
      return { width, height, r: 0, g: 0, b: 0, a: 0 }
    const scratch = document.createElement('canvas')
    scratch.width = width
    scratch.height = height
    const ctx = scratch.getContext('2d')
    if (!ctx)
      return { width, height, r: 0, g: 0, b: 0, a: 0 }
    ctx.drawImage(src, 0, 0)
    const data = ctx.getImageData(Math.floor(width / 2), Math.floor(height / 2), 1, 1).data
    return {
      width,
      height,
      r: data[0] ?? 0,
      g: data[1] ?? 0,
      b: data[2] ?? 0,
      a: data[3] ?? 0,
    }
  })
}

/** Wait until the Computer viewport canvas holds opaque painted pixels. */
export async function expectComputerCanvasPainted(page: Page, tabId: string): Promise<ComputerCanvasSample> {
  let latest: ComputerCanvasSample = { width: 0, height: 0, r: 0, g: 0, b: 0, a: 0 }
  await expect.poll(async () => {
    latest = await readComputerCanvasSample(page, tabId)
    return latest.width > 0 && latest.height > 0 && latest.a === 255 && (latest.r + latest.g + latest.b) > 0
  }, { message: `Computer tab ${tabId} canvas holds opaque painted pixels` }).toBe(true)
  return latest
}

/** Verify the Computer viewport canvas is actually cleared (attributes, curtain, and transparent/empty pixels). */
export async function expectComputerCanvasCleared(page: Page, tabId: string): Promise<void> {
  const pane = computerPane(page, tabId)
  const viewport = pane.getByTestId('computer-viewport')
  await expect(viewport).toHaveAttribute('data-frame-cleared', 'true')
  await expect(viewport).not.toHaveAttribute('data-frame-seq', /^\d+$/)
  await expect(pane.getByTestId('computer-cleared-curtain')).toBeVisible()
  await expect.poll(async () => {
    const sample = await readComputerCanvasSample(page, tabId)
    return sample.width === 0 || sample.height === 0 || sample.a === 0
  }, { message: `Computer tab ${tabId} canvas pixels are cleared` }).toBe(true)
}

/** Run `leapmux computer <args>` with an interactive OAuth CLI credential carrying `computer:*`. */
export function computerCLI(cli: CLIConfigDir, args: readonly string[]): Promise<unknown> {
  return runCLI(cli, ['computer', ...args])
}
