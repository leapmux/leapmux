import { execFile } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync, lstatSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { basename, dirname, isAbsolute, join } from 'node:path'
import { promisify } from 'node:util'
import { sleep } from '../../../src/lib/sleep'
import { finishCleanup } from './cleanup'
import { signalProcess } from './process'

const execFileAsync = promisify(execFile)

/**
 * The directory under each data directory that holds `runtime.lock` and the runtime record
 * (`lifecycleDirName` in backend/lifecycle/paths.go).
 */
const LIFECYCLE_DIR_NAME = 'lifecycle'
/** The longest wait that `daemon worker stop` may spend on the shutdown of one remote Worker. */
const REMOTE_WORKER_STOP_TIMEOUT_MS = 60_000
/** The longest wait for a remote Worker process to exit after `daemon worker stop` returns. */
export const REMOTE_WORKER_EXIT_TIMEOUT_MS = 10_000
const REMOTE_WORKER_EXIT_POLL_MS = 50
/** The run directory's subdirectory that holds one record for each SSH remote home. */
const REMOTE_HOMES_DIR = 'remote-homes'
const REMOTE_HOME_RECORD_NAME = /^[0-9a-f]{32}\.json$/

/** What the run needs to stop the remote Workers of one SSH remote home after its fixture is gone. */
export interface RemoteHomeRecord {
  /** The leapmux binary that the gateway uploaded, which also stops the remote Workers. */
  binaryPath: string
  /** The remote HOME that sshtestd serves. */
  remoteHome: string
  /** An empty config file, so the stop command never reads the developer's config. */
  configPath: string
}

function collectRuntimeLockDirs(rootDir: string, maxDepth = 6): string[] {
  const dirs: string[] = []
  function walk(dir: string, depth: number): void {
    if (depth > maxDepth || !existsSync(dir))
      return
    let entries
    try {
      entries = readdirSync(dir, { withFileTypes: true })
    }
    catch {
      return
    }
    for (const entry of entries) {
      if (entry.isFile() && entry.name === 'runtime.lock') {
        dirs.push(dir)
      }
      else if (entry.isDirectory()) {
        walk(join(dir, entry.name), depth + 1)
      }
    }
  }
  walk(rootDir, 0)
  return dirs
}

/**
 * Read the pid at the top level of the runtime record in `lifecycleDir`. The nested status repeats it
 * with indentation, so only a line that starts at column 0 matches. Return undefined when the instance
 * wrote no record.
 */
function readRecordedPid(lifecycleDir: string): number | undefined {
  let record: string
  try {
    record = readFileSync(join(lifecycleDir, 'runtime.yaml'), 'utf8')
  }
  catch (error) {
    if ((error as NodeJS.ErrnoException).code === 'ENOENT')
      return undefined
    throw error
  }
  const match = /^pid: ([1-9]\d*)$/m.exec(record)
  if (!match)
    throw new Error(`The runtime record of ${dirname(lifecycleDir)} gives no pid`)
  return Number(match[1])
}

async function waitForRemoteWorkerExit(pid: number, dataDir: string): Promise<void> {
  const deadline = Date.now() + REMOTE_WORKER_EXIT_TIMEOUT_MS
  while (signalProcess(pid, 0)) {
    if (Date.now() >= deadline)
      throw new Error(`The remote Worker process ${pid} of ${dataDir} still runs ${REMOTE_WORKER_EXIT_TIMEOUT_MS} ms after \`daemon worker stop\` returned`)
    await sleep(REMOTE_WORKER_EXIT_POLL_MS)
  }
}

/**
 * Stop the remote Worker whose `runtime.lock` lies in `lifecycleDir`, and confirm that its process exited.
 *
 * `daemon worker stop` returns once the runtime lock is free, and it refuses a directory that holds no
 * instance. A stop that succeeds while the recorded process still runs means that the command reached
 * another instance or none, so the exit check of the recorded process makes that failure loud. The check
 * covers only a process that ran before the stop, so a stale record does not fail it.
 */
async function stopRemoteWorker(binaryPath: string, lifecycleDir: string, configPath: string): Promise<void> {
  if (basename(lifecycleDir) !== LIFECYCLE_DIR_NAME) {
    throw new Error(`${join(lifecycleDir, 'runtime.lock')} lies outside a ${LIFECYCLE_DIR_NAME} directory, `
      + 'so its data directory is unknown. Update stopRemoteWorker to the layout of backend/lifecycle/paths.go.')
  }
  const dataDir = dirname(lifecycleDir)
  let pid: number | undefined
  let ranBeforeStop = false
  let recordError: unknown
  try {
    pid = readRecordedPid(lifecycleDir)
    ranBeforeStop = pid !== undefined && signalProcess(pid, 0)
  }
  catch (error) {
    recordError = error
  }
  await execFileAsync(binaryPath, [
    'daemon',
    'worker',
    'stop',
    '--config',
    configPath,
    '--data-dir',
    dataDir,
    '--timeout',
    `${REMOTE_WORKER_STOP_TIMEOUT_MS}ms`,
  ], {
    // The command enforces --timeout itself and reports it. This limit only ends a command that hangs.
    timeout: REMOTE_WORKER_STOP_TIMEOUT_MS + 30_000,
  })
  // Stop the instance first, even when its record cannot confirm the exit.
  if (recordError !== undefined)
    throw recordError
  if (ranBeforeStop)
    await waitForRemoteWorkerExit(pid!, dataDir)
}

/**
 * Stop every remote Worker whose data directory lies under `remoteHome`, and confirm that each one exited.
 * Stop them concurrently, and report every failure after all of them finish.
 *
 * `configPath` is an empty config file. `daemon worker stop` reads ~/.config/leapmux/worker/worker.yaml
 * unless `--config` gives another file, and a test must never depend on the developer's config.
 */
export async function stopDetachedRemoteWorkers(binaryPath: string, remoteHome: string, configPath: string): Promise<void> {
  const leapmuxShareDir = join(remoteHome, '.local', 'share', 'leapmux')
  await finishCleanup(collectRuntimeLockDirs(leapmuxShareDir)
    .map(lifecycleDir => stopRemoteWorker(binaryPath, lifecycleDir, configPath)))
}

/**
 * Record an SSH remote home in the run directory that owns it. A remote Worker detaches from the run, so no
 * process record holds it. When a test worker crashes before its fixture cleanup, the run's final cleanup
 * (stopTrackedProcesses) still finds the remote Workers through this record. Record the home before sshtestd
 * starts, so that no remote Worker can exist without its record.
 */
export function recordRemoteHome(runDir: string, record: RemoteHomeRecord): void {
  for (const path of [record.binaryPath, record.remoteHome, record.configPath]) {
    if (!isAbsolute(path))
      throw new Error(`A remote home record needs absolute paths: ${path}`)
  }
  const directory = join(runDir, REMOTE_HOMES_DIR)
  mkdirSync(directory, { recursive: true })
  const name = `${createHash('sha256').update(record.remoteHome).digest('hex').slice(0, 32)}.json`
  writeFileSync(join(directory, name), JSON.stringify(record), { mode: 0o600 })
}

function readRemoteHomeRecord(path: string): RemoteHomeRecord {
  const invalid = () => new Error(`Invalid remote home record: ${path}`)
  if (!REMOTE_HOME_RECORD_NAME.test(basename(path)) || !lstatSync(path).isFile())
    throw invalid()
  let value: unknown
  try {
    value = JSON.parse(readFileSync(path, 'utf8'))
  }
  catch (error) {
    throw new Error(`Invalid remote home record: ${path}`, { cause: error })
  }
  const record = value as Partial<RemoteHomeRecord> | null
  const fields = [record?.binaryPath, record?.remoteHome, record?.configPath]
  if (fields.some(field => typeof field !== 'string' || !isAbsolute(field)))
    throw invalid()
  return record as RemoteHomeRecord
}

/**
 * Stop the remote Workers of every SSH remote home recorded in `runDir`. A home that its fixture already
 * removed holds no remote Worker, so this skips it, and a stopped remote Worker stops again without effect.
 */
export async function stopRecordedRemoteWorkers(runDir: string): Promise<void> {
  const directory = join(runDir, REMOTE_HOMES_DIR)
  if (!existsSync(directory))
    return
  await finishCleanup(readdirSync(directory).map(async (file) => {
    const record = readRemoteHomeRecord(join(directory, file))
    if (existsSync(record.remoteHome))
      await stopDetachedRemoteWorkers(record.binaryPath, record.remoteHome, record.configPath)
  }))
}
