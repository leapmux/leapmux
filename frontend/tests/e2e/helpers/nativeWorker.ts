import type { Buffer } from 'node:buffer'
import type { ChildProcess } from 'node:child_process'
import type { ServerInfo } from '../fixtures'
import type { ServerOutput } from './serverOutput'
import { rmSync } from 'node:fs'
import { readFile } from 'node:fs/promises'
import { join } from 'node:path'
import { isObject } from '../../../src/lib/jsonPick'
import { deregisterWorkerViaAPI, listOnlineWorkerIDsViaAPI, mintRegistrationKeyViaAPI, waitForNewOnlineWorkerViaAPI } from './api'
import { cleanupOnFailure, finishCleanup, withCleanup } from './cleanup'
import { withPrivateInput } from './privateInput'
import { stopProcess } from './process'
import { spawnTestProcess } from './processRegistry'
import { isAlive } from './processTree'
import { createTestDirectory } from './runDirectory'
import { getGlobalState, hubSpawnEnv } from './server'
import { createServerOutput } from './serverOutput'
import { setupWorkerFixtureEnvironment, verifyFixtureRoots } from './setupFixture'

/** The command line, the environment, and the output capture of one Worker process. */
export interface WorkerProcessOptions {
  binaryPath?: string
  /** The Hub endpoint saved by registration. Runtime takes no endpoint flag. */
  hubUrl: string
  /** The Worker name. The Worker reads it from `LEAPMUX_WORKER_NAME`, and the output capture uses it as the label. */
  name: string
  /** The data directory of the Worker. The caller creates it and removes it. */
  dataDir: string
  /** The environment of the Worker, on top of `hubSpawnEnv`. */
  env?: NodeJS.ProcessEnv
  /** The runtime arguments after `--data-dir`, such as `['--encryption-mode', 'post-quantum']`. */
  extraArgs?: readonly string[]
  /** The buffer that captures the stdout and the stderr of the Worker. */
  output: ServerOutput
  /**
   * Start the Worker in its own process group, and let the test process exit without a wait for it.
   * The process group protects the Worker from a signal to the test runner.
   */
  detached?: boolean
}

/**
 * Spawn one Worker process and capture its output.
 * The Worker uses the registration that its data directory holds. Runtime arguments cannot include a registration key.
 */
export async function spawnWorkerProcess(options: WorkerProcessOptions): Promise<ChildProcess> {
  const { binaryPath, env } = await prepareWorkerLaunch(options)
  return launchWorkerProcess({ ...options, binaryPath, env })
}

async function prepareWorkerLaunch(options: Pick<WorkerProcessOptions, 'binaryPath' | 'dataDir' | 'env'>, signal?: AbortSignal) {
  const state = getGlobalState()
  const binaryPath = options.binaryPath ?? state.binaryPath
  if (!state.setupEnv || binaryPath !== state.binaryPath)
    return { binaryPath, env: options.env }

  const fixture = setupWorkerFixtureEnvironment(state.runRoot, options.dataDir, hubSpawnEnv(options.env))
  const env = {
    ...options.env,
    ...fixture,
  }
  await verifyFixtureRoots(binaryPath, state.runRoot, hubSpawnEnv(env), signal)
  return { binaryPath, env, fixture }
}

function launchWorkerProcess(options: Omit<WorkerProcessOptions, 'binaryPath' | 'env'> & { binaryPath: string, env: NodeJS.ProcessEnv | undefined }): ChildProcess {
  // Runtime execution: the saved registration in the data directory is
  // the only credential source, so this process RUNS the worker.
  const proc = spawnTestProcess(options.binaryPath, [
    'daemon',
    'worker',
    'run',
    '--data-dir',
    options.dataDir,
    ...options.extraArgs ?? [],
  ], {
    stdio: ['ignore', 'pipe', 'pipe'],
    detached: options.detached ?? false,
    env: hubSpawnEnv({ ...options.env, LEAPMUX_WORKER_NAME: options.name }),
  })
  if (options.detached)
    proc.unref()
  options.output.capture(proc, options.name)
  return proc
}

/** The Hub that a Worker registers with, and an administrator session on it. */
export type WorkerHub = Pick<ServerInfo, 'hubUrl' | 'adminToken'>

export interface RegisteredWorkerOptions extends Omit<WorkerProcessOptions, 'hubUrl'> {
  /**
   * Receive the process right after the spawn, before the online wait and before any output arrives.
   * A caller uses it to track the process or to read its streams. The registration still stops the process when it
   * fails.
   */
  onSpawn?: (proc: ChildProcess) => void
  /** Receive the short-lived registration child before waiting for its completion. */
  onRegistrationSpawn?: (proc: ChildProcess) => void
  /** Cancel registration or the online wait and join the current child. */
  signal?: AbortSignal | undefined
}

/** A Worker process that the Hub lists online, with the Worker ID that the Hub assigned. */
export interface RegisteredWorker {
  proc: ChildProcess
  workerId: string
  setupEnv?: Record<string, string>
}

/**
 * Register a new Worker with `hub`, wait for the registration child to exit successfully, and start the Worker.
 * Wait until the Hub lists the new Worker online.
 * The wait fails at once when the process fails or exits. After the spawn, a failure stops the process.
 *
 * The new Worker is the one online Worker ID that the Hub did not list before the spawn. Two concurrent
 * registrations with one Hub can therefore select the same Worker, so a caller must serialize them.
 */
export async function spawnRegisteredWorker(hub: WorkerHub, options: RegisteredWorkerOptions): Promise<RegisteredWorker> {
  // Registration is its OWN process now: mint the key, run
  // `worker register` to completion, and only then run the worker.
  // The registration process is tracked with the worker so a suite
  // cleanup stops both.
  options.signal?.throwIfAborted()
  const { binaryPath, env, fixture } = await prepareWorkerLaunch(options, options.signal)
  options.signal?.throwIfAborted()
  const registrationKey = await mintRegistrationKeyViaAPI(hub.hubUrl, hub.adminToken)
  const previousWorkers = new Set(await listOnlineWorkerIDsViaAPI(hub.hubUrl, hub.adminToken))
  options.signal?.throwIfAborted()
  const cancellation = watchCancellation(options.signal)
  try {
    const { onSpawn, onRegistrationSpawn, signal, extraArgs = [], ...processOptions } = options
    const registerProc = spawnTestProcess(binaryPath, [
      'daemon',
      'worker',
      'register',
      '--hub',
      hub.hubUrl,
      '--registration-key-stdin',
      '--data-dir',
      options.dataDir,
    ], {
      stdio: ['pipe', 'pipe', 'pipe'],
      env: hubSpawnEnv(env),
    })
    const registrationExit = watchProcessExit(registerProc, `The registration of Worker ${options.name}`)
    try {
      await cleanupOnFailure(async () => {
        options.output.capture(registerProc, `${options.name} registration`)
        onRegistrationSpawn?.(registerProc)
        const outcome = await withPrivateInput(registerProc, registrationKey, Promise.race([registrationExit.completion, cancellation.failure]))
        if (outcome.code !== 0 || outcome.signal !== null)
          throw new Error(`The registration of Worker ${options.name} exited: code ${outcome.code}, signal ${outcome.signal}.`)
      }, () => stopProcess(registerProc))
    }
    finally {
      registrationExit.dispose()
    }

    signal?.throwIfAborted()
    const proc = launchWorkerProcess({
      ...processOptions,
      binaryPath,
      env,
      hubUrl: hub.hubUrl,
      extraArgs,
    })
    const subject = `The Worker ${options.name}`
    return await cleanupOnFailure(async () => {
      onSpawn?.(proc)
      const exit = watchProcessExit(proc, subject)
      const online = new AbortController()
      void exit.failure.catch((error: unknown) => online.abort(error))
      void cancellation.failure.catch((error: unknown) => online.abort(error))
      try {
        requireRunning(proc, subject)
        const workerId = await Promise.race([
          waitForNewOnlineWorkerViaAPI(hub.hubUrl, hub.adminToken, previousWorkers, undefined, online.signal),
          exit.failure,
          cancellation.failure,
        ])
        requireRunning(proc, subject)
        return {
          proc,
          workerId,
          ...(fixture
            ? { setupEnv: fixture }
            : {}),
        }
      }
      finally {
        exit.dispose()
        online.abort(new Error(`The online wait of ${subject} ended.`))
      }
    }, () => stopProcess(proc))
  }
  finally {
    cancellation.dispose()
  }
}

/** A promise that rejects when a process fails or exits, until `dispose` removes its listeners. */
interface ProcessExitWatch {
  failure: Promise<never>
  completion: Promise<{ code: number | null, signal: NodeJS.Signals | null }>
  dispose: () => void
}

function watchProcessExit(proc: ChildProcess, subject: string): ProcessExitWatch {
  let rejectFailure!: (error: Error) => void
  let rejectCompletion!: (error: Error) => void
  let resolveCompletion!: (outcome: { code: number | null, signal: NodeJS.Signals | null }) => void
  const failure = new Promise<never>((_, reject) => {
    rejectFailure = reject
  })
  // A failure that no race reads any more must not become an unhandled rejection.
  failure.catch(() => {})
  const completion = new Promise<{ code: number | null, signal: NodeJS.Signals | null }>((resolve, reject) => {
    resolveCompletion = resolve
    rejectCompletion = reject
  })
  completion.catch(() => {})
  const onError = (error: Error) => {
    rejectFailure(error)
    rejectCompletion(error)
  }
  const onExit = (code: number | null, signal: NodeJS.Signals | null) => {
    rejectFailure(new Error(`${subject} exited: code ${code}, signal ${signal}.`))
    resolveCompletion({ code, signal })
  }
  proc.on('error', onError)
  proc.on('exit', onExit)
  if (proc.exitCode !== null || proc.signalCode !== null)
    onExit(proc.exitCode, proc.signalCode)
  return {
    failure,
    completion,
    dispose: () => {
      proc.off('error', onError)
      proc.off('exit', onExit)
    },
  }
}

function watchCancellation(signal?: AbortSignal): Pick<ProcessExitWatch, 'failure' | 'dispose'> {
  let rejectFailure!: (reason: unknown) => void
  const failure = new Promise<never>((_resolve, reject) => {
    rejectFailure = reject
  })
  failure.catch(() => {})
  const onAbort = () => rejectFailure(signal?.reason ?? new Error('Worker startup was cancelled.'))
  signal?.addEventListener('abort', onAbort, { once: true })
  if (signal?.aborted)
    onAbort()
  return {
    failure,
    dispose: () => signal?.removeEventListener('abort', onAbort),
  }
}

/** Refuse a process that exited already. Its exit event fired before a watch could see it. */
function requireRunning(proc: ChildProcess, subject: string): void {
  if (proc.exitCode !== null || proc.signalCode !== null)
    throw new Error(`${subject} exited already: code ${proc.exitCode}, signal ${proc.signalCode}.`)
}

// A registered Worker can exit before the Hub reports it online. Read only
// the identity from the private fixture registration to deregister it.
async function readFixtureWorkerID(dataDir: string, hubUrl: string): Promise<string | undefined> {
  let record: unknown
  try {
    record = JSON.parse(await readFile(join(dataDir, 'credentials.json'), 'utf8'))
  }
  catch (error) {
    if (isObject(error) && error.code === 'ENOENT')
      return
    throw error
  }
  if (!isObject(record) || record.hub_url !== hubUrl || typeof record.worker_id !== 'string' || !record.worker_id)
    throw new Error('The isolated Worker registration has an invalid identity.')
  return record.worker_id
}

type NativeWorkerServer = Pick<ServerInfo, 'hubUrl' | 'adminToken' | 'workerId'> & Partial<Pick<ServerInfo, 'agentEnv'>>

export interface NativeWorker<Server extends NativeWorkerServer> {
  server: Omit<Server, 'workerId' | 'agentEnv'> & { workerId: string, agentEnv: Record<string, string> }
  workerId: string
  dataDir: string
  output: ServerOutput
}

export interface NativeWorkerOptions {
  signal?: AbortSignal | undefined
  dataDirPrefix: string
  workerName: string
  env?: NodeJS.ProcessEnv
  /**
   * Directories of private files that the Worker or its agents read, such as a private home. The Worker removes each
   * one with its data directory, under the same rule: only after its process exited, because a live process can still
   * need the files.
   */
  privateDirectories?: readonly string[]
  onStdio?: (chunk: Buffer, stream: 'stdout' | 'stderr') => void
  onStdioEnd?: (stream: 'stdout' | 'stderr') => void
}

/**
 * Register one private Worker with the suite Hub and retain all failure diagnostics.
 *
 * The cleanup stops the Worker, and then requires that its process ID no longer exists: a stop that returned while the
 * process still runs fails the cleanup. The deregistration runs whether or not that check passes. The data directory
 * and the `privateDirectories` go away only after the process exited.
 */
export async function withNativeWorker<Server extends NativeWorkerServer>(
  server: Server,
  options: NativeWorkerOptions,
  use: (worker: NativeWorker<Server>, stop: () => Promise<void>) => Promise<void>,
): Promise<void> {
  const privateDirectories = options.privateDirectories ?? []
  let agentEnv: Record<string, string>
  try {
    agentEnv = privateAgentEnvironment(server, options)
  }
  catch (error) {
    // No Worker started, so no process can still read the private files.
    removeDirectories(privateDirectories)
    throw error
  }
  const dataDir = createTestDirectory(`${options.dataDirPrefix}-`)
  const output = createServerOutput()
  // The registration sets these from its callback, which the control flow analysis of TypeScript cannot follow.
  let stopping: Promise<void> | undefined
  const worker: { proc?: ChildProcess, registration?: ChildProcess, id?: string } = {}
  try {
    await withCleanup(async () => {
      const registered = await spawnRegisteredWorker(server, {
        name: options.workerName,
        dataDir,
        env: {
          ...server.agentEnv,
          ...options.env,
        },
        output,
        signal: options.signal,
        onRegistrationSpawn: (registration) => {
          worker.registration = registration
          // Registration has a separate stream lifetime. Its output stays in
          // diagnostic capture; ending it must not close runtime consumers.
        },
        onSpawn: (proc) => {
          worker.proc = proc
          forwardStdio(proc, options)
        },
      })
      worker.id = registered.workerId
      const exit = watchProcessExit(registered.proc, 'The private Worker')
      // A planned disconnect keeps the Hub registration until the scenario ends.
      const stop = () => {
        if (!stopping) {
          requireRunning(registered.proc, 'The private Worker')
          exit.dispose()
          stopping = stopProcess(registered.proc)
        }
        return stopping
      }
      try {
        await Promise.race([
          use({
            server: {
              ...server,
              workerId: registered.workerId,
              agentEnv: {
                ...agentEnv,
                ...registered.setupEnv,
              },
            },
            workerId: registered.workerId,
            dataDir,
            output,
          }, stop),
          exit.failure,
        ])
      }
      finally {
        exit.dispose()
      }
    }, async () => {
      const { proc, registration, id } = worker
      const current = proc ?? registration
      if (!current)
        return
      // The registration stops a Worker that it could not register, and a second stop of an exited process returns
      // at once. This stop still runs, because the physical exit check must see each stopped Worker.
      await finishCleanup([
        (async () => {
          if (proc || (current.exitCode === null && current.signalCode === null))
            await (stopping ?? stopProcess(current))
          requirePhysicalExit(current)
        })(),
        (async () => {
          const workerId = id ?? await readFixtureWorkerID(dataDir, server.hubUrl)
          if (workerId)
            // The data directory goes away below, so a copy that no other Worker holds goes away in any case.
            await deregisterWorkerViaAPI(server.hubUrl, server.adminToken, workerId, { acceptLastCopy: true })
        })(),
      ])
    })
  }
  catch (error) {
    throw new Error(`The private Worker failed.\n${output.since(0)}`, { cause: error })
  }
  finally {
    // Keep a live Worker's files if stop fails. Process cleanup can still need those files.
    const { proc, registration } = worker
    const current = proc ?? registration
    if (!current || exited(current))
      removeDirectories([dataDir, ...privateDirectories])
  }
}

/** Validate the private Worker options, and return the agent environment of the Worker: each variable with a value. */
function privateAgentEnvironment(server: NativeWorkerServer, options: NativeWorkerOptions): Record<string, string> {
  if (!server.agentEnv || !server.agentEnv.HOME)
    throw new Error('The private Worker requires the isolated agent environment and HOME.')
  if (!options.workerName.trim() || !options.dataDirPrefix.trim())
    throw new Error('The private Worker requires a name and a data directory prefix.')
  const agentEnv: Record<string, string> = {}
  for (const [key, value] of Object.entries({
    ...server.agentEnv,
    ...options.env,
  })) {
    if (typeof value === 'string')
      agentEnv[key] = value
  }
  if (!agentEnv.HOME?.trim())
    throw new Error('The private Worker environment requires a nonempty isolated HOME.')
  return agentEnv
}

function removeDirectories(directories: readonly string[]): void {
  for (const directory of directories)
    rmSync(directory, { recursive: true, force: true })
}

/** Whether a process exited: Node recorded its exit, and the operating system lists no process with its ID. */
function exited(proc: ChildProcess): boolean {
  if (proc.exitCode === null && proc.signalCode === null)
    return false
  return proc.pid === undefined || !isAlive(proc.pid)
}

/**
 * Refuse a stopped Worker whose process ID still exists. The check asks the operating system, so it does not rest on
 * the exit that Node recorded.
 */
function requirePhysicalExit(proc: ChildProcess): void {
  if (proc.pid !== undefined && isAlive(proc.pid))
    throw new Error(`The private Worker ${proc.pid} did not physically exit.`)
}

/** Forward each chunk of the Worker output, and the end of each stream, to the callbacks of the caller. */
function forwardStdio(proc: ChildProcess, options: Pick<NativeWorkerOptions, 'onStdio' | 'onStdioEnd'>): void {
  proc.stdout?.on('data', (chunk: Buffer) => options.onStdio?.(chunk, 'stdout'))
  proc.stderr?.on('data', (chunk: Buffer) => options.onStdio?.(chunk, 'stderr'))
  proc.stdout?.once('end', () => options.onStdioEnd?.('stdout'))
  proc.stderr?.once('end', () => options.onStdioEnd?.('stderr'))
  proc.once('close', () => {
    options.onStdioEnd?.('stdout')
    options.onStdioEnd?.('stderr')
  })
}
