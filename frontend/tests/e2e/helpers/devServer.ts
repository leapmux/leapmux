/**
 * Start a private dev instance for a test that cannot use the shared fixture.
 * Callers can supply custom environment settings or capture server output.
 * Examples include startup tracing, an invalid shell, and a shorter startup deadline.
 */
import type { Buffer } from 'node:buffer'
import type { ChildProcess } from 'node:child_process'
import type { CLIConfigDir } from './cli'
import { rmSync } from 'node:fs'
import {
  closeTestChannels,
  getUserId,
  getWorkerId,
  signUpViaAPI,
  TEST_ADMIN_DISPLAY_NAME,
  TEST_ADMIN_PASSWORD,
  TEST_ADMIN_USERNAME,
} from './api'
import { cleanupOnFailure, finishCleanup, withCleanup } from './cleanup'
import { mintCLITokenForAdmin } from './cli'
import { stopProcess } from './process'
import { spawnTestProcess } from './processRegistry'
import { createTestDirectory } from './runDirectory'
import { getGlobalState, hubDataDir, hubEndpointsFilePath, hubSpawnEnv, waitForHubStart } from './server'

export interface DevServerHandle {
  hubUrl: string
  adminToken: string
  /**
   * The administrator user ID.
   * Browser storage requires this ID before a test sets account preferences ahead of login.
   */
  adminUserId: string
  workerId: string
  proc: ChildProcess
  dataDir: string
}

export interface UnseededDevServerHandle {
  hubUrl: string
  proc: ChildProcess
  dataDir: string
}

export interface StartDevServerOptions {
  /** Extra env vars layered on top of process.env. */
  env?: Record<string, string | undefined>
  /** Prefix for the mkdtemp name (helps when debugging leftover dirs). */
  dataDirPrefix?: string
  /** Receive each stdout/stderr chunk (already `.resume()`d if absent). */
  onStdio?: (chunk: Buffer, stream: 'stdout' | 'stderr') => void
}

export async function startDevServer(opts: StartDevServerOptions = {}): Promise<DevServerHandle> {
  const unseeded = await startUnseededDevServer(opts)
  return cleanupOnFailure(async () => {
    const adminToken = await signUpViaAPI(unseeded.hubUrl, TEST_ADMIN_USERNAME, TEST_ADMIN_PASSWORD, TEST_ADMIN_DISPLAY_NAME)
    const adminUserId = await getUserId(unseeded.hubUrl, adminToken)
    const workerId = await getWorkerId(unseeded.hubUrl, adminToken)
    return {
      ...unseeded,
      adminToken,
      adminUserId,
      workerId,
    }
  }, () => stopDevServer(unseeded))
}

/**
 * Like startDevServer, but does not register the initial admin. Use this for
 * specs that need to exercise the /setup flow directly.
 */
export async function startUnseededDevServer(opts: StartDevServerOptions = {}): Promise<UnseededDevServerHandle> {
  const { binaryPath } = getGlobalState()
  const dataDir = createTestDirectory(`${opts.dataDirPrefix ?? 'leapmux-e2e-'}-`)

  const proc = spawnTestProcess(binaryPath, [
    'daemon',
    'dev',
    'run',
    '--listen',
    '127.0.0.1:0',
    '--data-dir',
    dataDir,
  ], {
    stdio: ['ignore', 'pipe', 'pipe'],
    env: hubSpawnEnv(opts.env),
  })

  consumeServerOutput(proc, opts.onStdio)

  const handle = { hubUrl: '', proc, dataDir }
  return cleanupOnFailure(async () => {
    handle.hubUrl = (await waitForHubStart(hubEndpointsFilePath(hubDataDir(dataDir), hubSpawnEnv(opts.env)), proc)).hubUrl
    return handle
  }, () => stopDevServer(handle))
}

export async function stopDevServer(handle: DevServerHandle | UnseededDevServerHandle, extraPaths: string[] = []): Promise<void> {
  await finishCleanup([
    closeTestChannels(handle.hubUrl),
    stopProcess(handle.proc),
  ])
  rmSync(handle.dataDir, { recursive: true, force: true })
  for (const p of extraPaths)
    rmSync(p, { recursive: true, force: true })
}

/**
 * Start a private dev server, let `configure` change it through the control CLI as its administrator, and run `use`
 * with it. A spec uses it for a hub setting that must not reach the shared hub, such as the captcha provider.
 *
 * The server and the credential directory of the CLI go away after `use`, and also after a failed setup. A failed
 * `configure` never reaches `use`.
 */
export async function withAdminConfiguredDevServer(
  dataDirPrefix: string,
  configure: (cli: CLIConfigDir, server: DevServerHandle) => Promise<void>,
  use: (server: DevServerHandle) => Promise<void>,
): Promise<void> {
  const server = await startDevServer({ dataDirPrefix })
  const extraPaths: string[] = []
  await withCleanup(async () => {
    const cli = await mintCLITokenForAdmin(server)
    extraPaths.push(cli.path)
    await configure(cli, server)
    await use(server)
  }, () => stopDevServer(server, extraPaths))
}

export interface SoloServerHandle {
  hubUrl: string
  /** The resolved primary TCP address, which the network panel shows. */
  listen: string
  /** Every resolved TCP address in bind order. */
  tcp: string[]
  /** Every local IPC endpoint URL in bind order. */
  local: string[]
  proc: ChildProcess
  dataDir: string
}

export interface StartSoloServerOptions extends StartDevServerOptions {
  /**
   * The host for -listen. The default 127.0.0.1 accepts only local connections.
   * Use 0.0.0.0 to test an exposed hub. Loopback requests also reach this wildcard listener.
   * The test then needs no separate interface address, which a CI host might not provide.
   */
  listenHost?: string
  /**
   * A second -listen request beside the primary one. The hub binds both,
   * and the startup state file lists both in bind order.
   */
  extraListen?: string | undefined
}

/**
 * Start a private solo instance.
 * Solo creates one account called solo through bootstrap.Run. No administrator registration is necessary.
 * Its initial password and network-access rules differ from dev mode, which requires password authentication immediately.
 * A TCP client must set the first password before the app loads. Only the desktop local IPC socket permits access without a credential.
 */
export async function startSoloServer(opts: StartSoloServerOptions = {}): Promise<SoloServerHandle> {
  const { binaryPath } = getGlobalState()
  const dataDir = createTestDirectory(`${opts.dataDirPrefix ?? 'leapmux-e2e-solo'}-`)
  const requestedListen = `${opts.listenHost ?? '127.0.0.1'}:0`

  const proc = spawnTestProcess(binaryPath, [
    'daemon',
    'solo',
    'run',
    '--listen',
    requestedListen,
    ...(opts.extraListen
      ? ['--listen', opts.extraListen]
      : []),
    '--data-dir',
    dataDir,
  ], {
    stdio: ['ignore', 'pipe', 'pipe'],
    env: hubSpawnEnv(opts.env),
  })

  consumeServerOutput(proc, opts.onStdio)

  const handle = {
    hubUrl: '',
    listen: '',
    tcp: [] as string[],
    local: [] as string[],
    proc,
    dataDir,
  }
  return cleanupOnFailure(async () => {
    const { hubUrl, listen, tcp, local } = await waitForHubStart(hubEndpointsFilePath(hubDataDir(dataDir), hubSpawnEnv(opts.env)), proc, '127.0.0.1')
    handle.hubUrl = hubUrl
    handle.listen = listen
    handle.tcp = tcp
    handle.local = local
    return handle
  }, () => stopSoloServer(handle))
}

/**
 * Stop a solo instance. Return immediately when no handle exists.
 * Playwright calls afterEach after a failed beforeEach. Accessing an absent handle would hide the startup failure with a TypeError.
 */
export async function stopSoloServer(handle: SoloServerHandle | undefined): Promise<void> {
  if (!handle)
    return
  await finishCleanup([
    closeTestChannels(handle.hubUrl),
    stopProcess(handle.proc),
  ])
  rmSync(handle.dataDir, { recursive: true, force: true })
}

function consumeServerOutput(proc: ChildProcess, onStdio: StartDevServerOptions['onStdio']): void {
  if (onStdio) {
    proc.stdout?.on('data', (chunk: Buffer) => onStdio(chunk, 'stdout'))
    proc.stderr?.on('data', (chunk: Buffer) => onStdio(chunk, 'stderr'))
  }
  else {
    proc.stdout?.resume()
    proc.stderr?.resume()
  }
}
