import type { ChildProcess, SpawnOptions } from 'node:child_process'
import { execFile, execFileSync, spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve, win32 } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import { isObject } from '../src/lib/jsonPick'
import { withCleanup } from '../tests/e2e/helpers/cleanup'
import { stopProcess, validateProcessShutdownDelay } from '../tests/e2e/helpers/process'

interface JobMember {
  pid: number
  creationTime: string
}

export interface WindowsJobState {
  version: 1
  ownerPid: number
  rootPid: number
  complete: boolean
  members: JobMember[]
}

export interface WindowsJobPayload {
  version: 1
  command: string
  args: string[]
  argv0: string
  verbatimArguments: boolean
  cwd: string
  environment: Record<string, string>
  statePath: string
  stopEventName: string
  shutdownDelayMs: number
  searchCurrentDirectory: boolean
}

function requireText(value: unknown, field: string, empty = false): asserts value is string {
  if (typeof value !== 'string' || value.includes('\0'))
    throw new Error(`The Windows command ${field} must be a string without NUL.`)
  if (!empty && value.length === 0)
    throw new Error(`The Windows command ${field} must not be empty.`)
}

/**
 * Keep the first key under Node's Windows key ordering. Keep empty values and omit undefined values.
 *
 * On Windows a replacement environment also receives the system variables a process needs to boot at
 * all (SystemRoot, SystemDrive, ComSpec, PATHEXT) whenever the caller's environment lacks them:
 * without SystemRoot most executables crash or hang, node included.
 */
export function windowsCommandEnvironment(env: NodeJS.ProcessEnv): Record<string, string> {
  // The system lookup keeps the original spelling of each variable as this process received it.
  const system = new Map<string, [name: string, value: string]>()
  for (const [name, value] of Object.entries(process.env)) {
    if (value !== undefined && !system.has(name.toLowerCase()))
      system.set(name.toLowerCase(), [name, value])
  }
  const requiredNames = process.platform === 'win32'
    ? [
        'systemroot',
        'systemdrive',
        'comspec',
        'pathext',
      ]
    : []
  const keys = new Set(Object.keys(env).map(key => key.toLowerCase()))
  const required = requiredNames
    .filter(name => !keys.has(name))
    .map(name => system.get(name))
    .filter((entry): entry is [string, string] => entry !== undefined)
    .map(([name]) => name)
  const result: Record<string, string> = {}
  const seen = new Set<string>()
  for (const key of [
    ...Object.keys(env).sort(),
    ...required,
  ]) {
    requireText(key, 'environment key')
    const folded = key.toLowerCase()
    if (seen.has(folded))
      continue
    seen.add(folded)
    const value = env[key] ?? (required.includes(key)
      ? system.get(folded)?.[1]
      : undefined)
    if (value === undefined)
      continue
    requireText(value, 'environment value', true)
    Object.defineProperty(result, key, {
      value,
      enumerable: true,
      configurable: true,
      writable: true,
    })
  }
  return result
}

function isWindowsProcessId(value: unknown): value is number {
  return typeof value === 'number' && Number.isSafeInteger(value) && value > 1 && value <= 4_294_967_295
}

export function parseWindowsJobState(value: unknown, ownerPid: number): WindowsJobState {
  if (!isObject(value) || value.version !== 1 || value.ownerPid !== ownerPid || !isWindowsProcessId(value.ownerPid) || !isWindowsProcessId(value.rootPid) || typeof value.complete !== 'boolean' || !Array.isArray(value.members))
    throw new Error('The Windows job state does not identify its owning launcher.')
  const pids = new Set<number>()
  const members = value.members.map((member: unknown) => {
    if (!isObject(member) || !isWindowsProcessId(member.pid) || member.pid === ownerPid || pids.has(member.pid) || typeof member.creationTime !== 'string' || !/^[1-9]\d{0,18}$/u.test(member.creationTime) || BigInt(member.creationTime) > 9_223_372_036_854_775_807n)
      throw new Error('The Windows job state contains an invalid process identity.')
    pids.add(member.pid)
    return { pid: member.pid, creationTime: member.creationTime }
  })
  if (!pids.has(value.rootPid))
    throw new Error('The Windows job state contains no root process identity.')
  return {
    version: 1,
    ownerPid: value.ownerPid,
    rootPid: value.rootPid,
    complete: value.complete,
    members,
  }
}

function powerShellPath(): string {
  const systemRoot = Object.entries(process.env).find(([key]) => key.toUpperCase() === 'SYSTEMROOT')?.[1]
  if (!systemRoot)
    throw new Error('The Windows system directory is unavailable.')
  return win32.join(systemRoot, 'System32', 'WindowsPowerShell', 'v1.0', 'powershell.exe')
}

const PREPARE_TIMEOUT_MS = 90_000

export function windowsCommandJobAssemblyPath(): string {
  const sourcePath = resolve(import.meta.dirname, 'windows-command-job.cs')
  const hash = createHash('sha256').update(readFileSync(sourcePath)).digest('hex')
  return resolve(import.meta.dirname, '../../.tmp/windows-command-job-cache', `LeapMuxCommandJob-${hash}.dll`)
}

export function windowsJobArguments(mode: 'Run' | 'Stop' | 'Verify' | 'Snapshot' | 'Prepare', payloadPath?: string): string[] {
  const scriptPath = resolve(import.meta.dirname, 'windows-command-job.ps1')
  return [
    '-NoProfile',
    '-NonInteractive',
    '-ExecutionPolicy',
    'Bypass',
    '-File',
    scriptPath,
    '-Mode',
    mode,
    ...(payloadPath
      ? ['-PayloadPath', payloadPath]
      : []),
  ]
}

/**
 * Compile and cache the Windows command-job helper assembly once before parallel
 * test workers start, so concurrent first-use PowerShell runs do not contend on
 * `Add-Type` compilation on cold Windows runners.
 */
export function prepareWindowsCommandJobAssembly(): void {
  if (process.platform !== 'win32' || existsSync(windowsCommandJobAssemblyPath()))
    return
  execFileSync(powerShellPath(), windowsJobArguments('Prepare'), {
    timeout: PREPARE_TIMEOUT_MS,
    windowsHide: true,
  })
}

interface JobControl {
  executable: string
  cwd: string
  environment: NodeJS.ProcessEnv
}

const CONTROL_STARTUP_ALLOWANCE_MS = 30_000
const MAX_TIMER_DELAY_MS = 2_147_483_647

function runControl(mode: 'Stop' | 'Verify', payloadPath: string, control: JobControl, delay: number): Promise<void> {
  return new Promise((accept, reject) => {
    execFile(control.executable, windowsJobArguments(mode, payloadPath), {
      cwd: control.cwd,
      env: control.environment,
      windowsHide: true,
      // PowerShell starts and Add-Type compiles the native helper before its shutdown timer starts.
      // Include startup in this watchdog's budget as well as the native shutdown delay.
      timeout: Math.min(MAX_TIMER_DELAY_MS, CONTROL_STARTUP_ALLOWANCE_MS + Math.ceil(delay)),
    }, (error) => {
      if (error)
        reject(error)
      else
        accept()
    })
  })
}

function waitForOwnerExit(child: ChildProcess, delay: number): Promise<void> {
  if (child.exitCode !== null || child.signalCode !== null || child.pid === undefined)
    return Promise.resolve()
  return new Promise((accept, reject) => {
    let finished = false
    let timer: ReturnType<typeof setTimeout> | undefined
    const finish = (error?: unknown) => {
      if (finished)
        return
      finished = true
      if (timer !== undefined)
        clearTimeout(timer)
      child.off('exit', exited)
      child.off('error', failed)
      if (error === undefined)
        accept()
      else
        reject(error)
    }
    function exited() {
      finish()
    }
    function failed(error: Error) {
      finish(error)
    }
    child.once('exit', exited)
    child.once('error', failed)
    timer = setTimeout(() => {
      void stopProcess(child, delay).then(() => finish(), finish)
    }, delay)
  })
}

/** The job owns every descendant. The wrapped process handle owns the launcher. */
export function spawnWindowsCommandJob(command: string, args: string[], options: SpawnOptions, delay: number) {
  validateProcessShutdownDelay(delay)
  requireText(command, 'executable')
  if (options.shell)
    throw new Error('The Windows job launcher requires a direct executable.')
  const argumentsValue = [options.argv0 ?? command, ...args]
  for (const argument of argumentsValue)
    requireText(argument, 'argument', true)
  const cwd = typeof options.cwd === 'string'
    ? win32.resolve(options.cwd)
    : options.cwd
      ? fileURLToPath(options.cwd)
      : win32.resolve(process.cwd())
  const environment = windowsCommandEnvironment(options.env ?? process.env)
  const controlEnvironment = { ...process.env }
  for (const [key, value] of Object.entries(options.env ?? {})) {
    if (value !== undefined)
      controlEnvironment[key] = value
  }
  const control: JobControl = {
    executable: powerShellPath(),
    cwd,
    environment: controlEnvironment,
  }
  const scratch = resolve(import.meta.dirname, '../../.tmp')
  mkdirSync(scratch, { recursive: true })
  const directory = mkdtempSync(join(scratch, 'windows-command-job-'))
  const payloadPath = join(directory, 'payload.json')
  const statePath = join(directory, 'state.json')
  const payload: WindowsJobPayload = {
    version: 1,
    command,
    args: [...args],
    argv0: options.argv0 ?? command,
    verbatimArguments: options.windowsVerbatimArguments === true,
    cwd,
    environment,
    statePath,
    stopEventName: `Local\\LeapMuxE2EJob-${crypto.randomUUID()}`,
    shutdownDelayMs: Math.max(1, Math.ceil(delay)),
    searchCurrentDirectory: !Object.keys(process.env).some(key => key.toUpperCase() === 'NODEFAULTCURRENTDIRECTORYINEXEPATH'),
  }
  let child: ChildProcess
  try {
    writeFileSync(payloadPath, JSON.stringify(payload), { mode: 0o600, flag: 'wx' })
    // The launcher runs with the control environment, never the payload's command environment:
    // options.env describes the COMMAND inside the job (an empty map for an isolated command),
    // and PowerShell with an empty environment cannot even resolve the system directory.
    child = spawn(control.executable, windowsJobArguments('Run', payloadPath), {
      ...options,
      env: controlEnvironment,
      argv0: undefined,
      shell: false,
      windowsVerbatimArguments: false,
      detached: false,
    })
  }
  catch (error) {
    try {
      rmSync(directory, {
        recursive: true,
        force: true,
        maxRetries: 10,
        retryDelay: 100,
      })
    }
    catch (cleanupError) {
      throw new AggregateError([error, cleanupError], 'The Windows job start and its private file cleanup failed.', { cause: cleanupError })
    }
    throw error
  }
  let stopping: Promise<void> | undefined
  let membersVerified = false
  return {
    child,
    stop: () => {
      stopping ??= withCleanup(async () => {
        if (child.pid === undefined) {
          membersVerified = true
          return
        }
        const errors: unknown[] = []
        const recordFailure = (error: unknown) => {
          if (!errors.includes(error))
            errors.push(error)
        }
        if (child.exitCode === null && child.signalCode === null) {
          try {
            await runControl('Stop', payloadPath, control, delay)
          }
          catch (error) {
            const absentEvent = isObject(error) && error.code === 2
            if (!absentEvent)
              recordFailure(error)
            try {
              await stopProcess(child, delay)
            }
            catch (stopError) {
              recordFailure(stopError)
            }
          }
          try {
            await waitForOwnerExit(child, delay)
          }
          catch (error) {
            recordFailure(error)
          }
        }
        if (existsSync(statePath)) {
          try {
            parseWindowsJobState(JSON.parse(readFileSync(statePath, 'utf8')), child.pid)
            await runControl('Verify', payloadPath, control, delay)
            membersVerified = true
          }
          catch (error) {
            recordFailure(error)
          }
        }
        else {
          membersVerified = true
        }
        if (errors.length === 1)
          throw errors[0]
        if (errors.length > 1)
          throw new AggregateError(errors, 'The Windows job shutdown and verification failed.')
      }, async () => {
        await stopProcess(child, delay)
        if (membersVerified) {
          try {
            rmSync(directory, {
              recursive: true,
              force: true,
              maxRetries: 10,
              retryDelay: 100,
            })
          }
          catch {
            // A Windows handle on the private scratch directory can outlive every verified
            // member by seconds. The directory holds only this job's payload and state, so
            // the .tmp sweep removes it later without failing a completed stop.
          }
        }
      })
      return stopping
    },
  }
}
