import type { ServerInfo } from '../fixtures'
import { execFile } from 'node:child_process'
import { mkdirSync } from 'node:fs'
import { basename, join } from 'node:path'
import { promisify } from 'node:util'
import { deregisterWorkerViaAPI } from './api'
import { spawnRegisteredWorker } from './nativeWorker'
import { stopProcess } from './process'
import { createTestDirectory } from './runDirectory'
import { getGlobalState, hubSpawnEnv } from './server'
import { createServerOutput } from './serverOutput'
import { setupFixtureEnvironment, verifyFixtureRoots } from './setupFixture'

const execute = promisify(execFile)

export function suiteDeveloperToolsHome(): string {
  const env = getGlobalState().setupEnv
  if (!env?.HOME)
    throw new Error('This suite requires the tagged setup fixture binary.')
  return env.HOME
}

export interface DeveloperToolsWorker {
  workerId: string
  home: string
  dispose: () => Promise<void>
}

export async function startDeveloperToolsWorker(server: Pick<ServerInfo, 'hubUrl' | 'adminToken' | 'agentEnv'>, name: string): Promise<DeveloperToolsWorker> {
  const state = getGlobalState()
  suiteDeveloperToolsHome()
  const dir = createTestDirectory('tools-worker-')
  const home = join(dir, 'home')
  const dataDir = join(dir, 'worker')
  mkdirSync(dataDir, { mode: 0o700 })
  const base = {
    ...server.agentEnv,
    CLAUDE_CONFIG_DIR: join(home, '.claude'),
  }
  const env = {
    ...base,
    ...setupFixtureEnvironment(state.runRoot, home, basename(dir), dataDir, base),
  }
  await verifyFixtureRoots(state.binaryPath, state.runRoot, hubSpawnEnv(env))
  const { proc, workerId } = await spawnRegisteredWorker(server, {
    name,
    dataDir,
    env,
    binaryPath: state.binaryPath,
    output: createServerOutput(),
  })
  return {
    home,
    workerId,
    async dispose() {
      try {
        await deregisterWorkerViaAPI(server.hubUrl, server.adminToken, workerId)
      }
      finally {
        await stopProcess(proc)
      }
    },
  }
}

export async function runDeveloperToolsCLI(workerOrHome: Pick<DeveloperToolsWorker, 'home'> | string, args: string[], extraEnv: Record<string, string> = {}): Promise<{ stdout: string, stderr: string, exitCode: number }> {
  const state = getGlobalState()
  const home = typeof workerOrHome === 'string'
    ? workerOrHome
    : workerOrHome.home
  const suite = suiteDeveloperToolsHome()
  const env = home === suite
    ? state.setupEnv!
    : setupFixtureEnvironment(state.runRoot, home, basename(join(home, '..')), join(home, '..', 'worker'), {
        ...state.agentEnv,
        CLAUDE_CONFIG_DIR: join(home, '.claude'),
      })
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
