import { execFile } from 'node:child_process'
import { mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import process from 'node:process'
import { setTimeout as sleep } from 'node:timers/promises'
import { promisify } from 'node:util'
import { isObject } from '../../../src/lib/jsonPick'
import { agentSearchPathEnv } from './binaryOnPath'
import { HERMES_SHARED_HOME } from './hermesEnvironment'

const run = promisify(execFile)

/** The wait between two attempts to take the lock of the shared home. */
const LOCK_POLL_MS = 200

/** One command of the installed `hermes`, in a home of its own. */
export type HermesCommand = (args: readonly string[]) => Promise<void>

/** The environment of a `hermes` command that can read and write only `home`. */
export function hermesCommandEnvironment(home: string, env: NodeJS.ProcessEnv = process.env): Record<string, string> {
  const path = agentSearchPathEnv(env).PATH ?? env.PATH ?? ''
  return {
    HOME: dirname(home),
    USERPROFILE: dirname(home),
    HERMES_HOME: home,
    PATH: path,
  }
}

function hermesCommand(home: string): HermesCommand {
  return async (args) => {
    await run('hermes', args, {
      env: hermesCommandEnvironment(home),
      cwd: dirname(home),
    })
  }
}

function processRuns(pid: number): boolean {
  try {
    process.kill(pid, 0)
    return true
  }
  catch (error) {
    return isObject(error) && error.code === 'EPERM'
  }
}

/** Run `work` while this process holds the lock file. A lock of a process that ended is free. */
export async function withProcessLock<T>(path: string, work: () => Promise<T>): Promise<T> {
  for (;;) {
    try {
      writeFileSync(path, `${process.pid}\n`, { flag: 'wx', mode: 0o600 })
      break
    }
    catch (error) {
      if (!isObject(error) || error.code !== 'EEXIST')
        throw error
    }
    const owner = lockOwner(path)
    if (owner !== undefined && !processRuns(owner))
      rmSync(path, { force: true })
    else
      await sleep(LOCK_POLL_MS)
  }
  try {
    return await work()
  }
  finally {
    rmSync(path, { force: true })
  }
}

/** The process that holds the lock, or undefined while it writes its ID or after it removed the file. */
function lockOwner(path: string): number | undefined {
  try {
    const pid = Number(readFileSync(path, 'utf8').trim())
    return Number.isSafeInteger(pid) && pid > 0
      ? pid
      : undefined
  }
  catch {
    return undefined
  }
}

/**
 * Install the Python environment of the installed Hermes into the shared home.
 *
 * The command returns at once when the environment is there, and it installs again after an update of Hermes. Several
 * test processes can start at the same time, and one of them installs.
 */
export async function prepareHermesInstall(sharedHome: string = HERMES_SHARED_HOME, command: HermesCommand = hermesCommand(sharedHome)): Promise<void> {
  mkdirSync(sharedHome, { recursive: true, mode: 0o700 })
  await withProcessLock(join(dirname(sharedHome), 'install.lock'), () => command(['pm', 'install', '--extra', 'all']))
}

/**
 * Stop the gateway of a private test home, when one runs.
 *
 * The gateway is a process of its own that outlives its clients, so the end of a LeapMux server leaves it running.
 */
export async function stopHermesGateway(home: string, command: HermesCommand = hermesCommand(home)): Promise<void> {
  await command(['gateway', 'stop'])
}
