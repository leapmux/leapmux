import type { ServerInfo } from '../fixtures'
import { execFile } from 'node:child_process'
import { delimiter, dirname, join } from 'node:path'
import process from 'node:process'
import { promisify } from 'node:util'
import { deregisterWorkerViaAPI } from './api'
import { spawnRegisteredWorker } from './nativeWorker'
import { stopProcess } from './process'
import { createTestDirectory } from './runDirectory'
import { isInsideDirectory } from './runRoot'
import { getGlobalState, hubSpawnEnv } from './server'
import { createServerOutput } from './serverOutput'
import { setupWorkerFixtureEnvironment, verifyFixtureRoots } from './setupFixture'

const execute = promisify(execFile)

export function suiteDevtoolsHome(): string {
  const env = getGlobalState().setupEnv
  if (!env?.HOME)
    throw new Error('This suite requires the tagged setup fixture binary.')
  return env.HOME
}

export function fixturePath(path: string): string {
  if (!isInsideDirectory(path, getGlobalState().runRoot, { allowEqual: false }))
    throw new Error('The path must stay inside the private setup run.')
  return path
}

// A fleet test can install commands in the suite account. A separate account
// must not inherit those commands as external entries on its own PATH.
function separateAccountEnv(base: Record<string, string>) {
  const home = suiteDevtoolsHome()
  const windows = process.platform === 'win32'
  const suiteBin = windows
    ? join(home, 'localdata', 'LeapMux', 'bin')
    : join(home, '.local', 'bin')
  const normalizedSuiteBin = windows
    ? suiteBin.toLowerCase()
    : suiteBin
  const pathKey = windows
    ? (Object.keys(base).find(key => key.toLowerCase() === 'path') ?? 'PATH')
    : 'PATH'
  const filtered = (base[pathKey] ?? '')
    .split(delimiter)
    .filter(dir => (windows
      ? dir.toLowerCase()
      : dir) !== normalizedSuiteBin)
    .join(delimiter)
  return {
    ...base,
    [pathKey]: filtered,
  }
}

export interface DevtoolsWorker {
  stop: () => Promise<void>
  workerId: string
  home: string
  dispose: () => Promise<void>
}

export async function startDevtoolsWorker(server: Pick<ServerInfo, 'hubUrl' | 'adminToken' | 'agentEnv'>, name: string, env = server.agentEnv): Promise<DevtoolsWorker> {
  suiteDevtoolsHome()
  const dataDir = createTestDirectory('tools-worker-')
  const { proc, workerId, setupEnv } = await spawnRegisteredWorker(server, {
    name,
    dataDir,
    env: separateAccountEnv(env),
    output: createServerOutput(),
  })
  const home = fixturePath(setupEnv!.HOME!)
  let stopped: Promise<void> | undefined
  const stop = () => stopped ??= stopProcess(proc)
  return {
    home,
    workerId,
    stop,
    async dispose() {
      try {
        await deregisterWorkerViaAPI(server.hubUrl, server.adminToken, workerId)
      }
      finally {
        await stop()
      }
    },
  }
}

export async function runDevtoolsCLI(workerOrHome: Pick<DevtoolsWorker, 'home'> | string, args: string[], extraEnv: Record<string, string> = {}): Promise<{ stdout: string, stderr: string, exitCode: number }> {
  const state = getGlobalState()
  const home = typeof workerOrHome === 'string'
    ? workerOrHome
    : workerOrHome.home
  const suite = suiteDevtoolsHome()
  const env = home === suite
    ? state.setupEnv!
    : setupWorkerFixtureEnvironment(state.runRoot, dirname(home), separateAccountEnv(state.agentEnv))
  const effective = hubSpawnEnv({
    ...state.agentEnv,
    ...env,
    ...extraEnv,
  })
  for (const key of ['LEAPMUX_CONTROL_SOCK', 'LEAPMUX_CONTROL_CLI', 'LEAPMUX_HUB'])
    delete effective[key]
  await verifyFixtureRoots(state.binaryPath, state.runRoot, effective)
  try {
    const { stdout, stderr } = await execute(state.binaryPath, args, { cwd: home, env: effective, encoding: 'utf8' })
    return { stdout, stderr, exitCode: 0 }
  }
  catch (error) {
    if (error && typeof error === 'object' && 'code' in error && typeof error.code === 'number' && 'stdout' in error && 'stderr' in error) {
      return {
        exitCode: error.code,
        stdout: String(error.stdout),
        stderr: String(error.stderr),
      }
    }
    throw error
  }
}
