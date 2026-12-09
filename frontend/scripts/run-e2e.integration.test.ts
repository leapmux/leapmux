import type { FSWatcher } from 'node:fs'
import type { Mock } from 'vitest'
import type { FixtureRecord, LauncherCompletion } from '../tests/e2e/helpers/launcherFixtureProject'
import { ChildProcess } from 'node:child_process'
import { EventEmitter } from 'node:events'
import { existsSync, readdirSync, readFileSync, watch, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { describe, expect, it, vi } from 'vitest'
import { withCleanup } from '../tests/e2e/helpers/cleanup'
import {
  FILE_CHECK_INTERVAL_MS,
  fixtureStringField,
  launcherFixtureDiagnostics,
  readFixtureRecord,
} from '../tests/e2e/helpers/launcherFixtureProject'
import * as processHelpers from '../tests/e2e/helpers/process'
import * as processRegistry from '../tests/e2e/helpers/processRegistry'
import {
  CANCELLATION_PHASE_DEADLINE_MS,
  CANCELLATION_TEST_DEADLINE_MS,
  createFixtureTracker,
  INTEGRATION_DEADLINE_MS,
  startPrivateRunner,
  stopPrivateRunner,
} from './runE2EIntegrationSupport'

// A test replaces one watch with a watcher that reports no event: the case of a file that appears before the FSEvents
// stream of the watcher starts. Every other watch is the real one.
vi.mock('node:fs', async (importOriginal) => {
  const actual = await importOriginal<typeof import('node:fs')>()
  return {
    ...actual,
    watch: vi.fn(actual.watch),
  }
})

const CANCELLATION_CASES = [
  { signal: 'SIGINT' as const, code: 130 },
  { signal: 'SIGTERM' as const, code: 143 },
]

const { createFixture, executeFixture } = createFixtureTracker(() => {
  // Drop a silent watcher that a failed test did not consume, and restore the real watch.
  vi.mocked(watch).mockReset()
})

/** A directory watcher that reports no event, as a watch does when the file appears before its stream starts. */
type SilentWatcher = FSWatcher & { close: Mock<() => void> }

/** Make the next watch report no event, and return that watcher. */
function silenceNextWatch(): SilentWatcher {
  const watcher = Object.assign(new EventEmitter(), {
    close: vi.fn<() => void>(),
    ref: vi.fn(),
    unref: vi.fn(),
  }) as unknown as SilentWatcher
  vi.mocked(watch).mockImplementationOnce(() => watcher)
  return watcher
}

/**
 * Wait until the fixture writes each of the files into the records directory.
 *
 * The wait checks for the files when it starts, on each watch event, and every FILE_CHECK_INTERVAL_MS, as
 * `waitForFile` in the fixture project does. A directory watch alone cannot end the wait. macOS starts the FSEvents
 * stream of a watcher after watch() returns, so a file that appears in that window gives no event. The interval check
 * finds such a file, so the wait does not depend on the start order of the processes. The watch only ends the wait
 * sooner.
 */
function waitForFixtureFiles(records: string, files: string[], completion: Promise<LauncherCompletion>, signal: AbortSignal, logPath?: string): Promise<void> {
  return new Promise((accept, reject) => {
    let finished = false
    const listener = watch(records, check)
    const timer = setInterval(check, FILE_CHECK_INTERVAL_MS)
    const consoleTail = () => {
      if (!logPath || !existsSync(logPath))
        return ''
      const lines = readFileSync(logPath, 'utf8').trimEnd().split('\n')
      return `\nLauncher console tail:\n${lines.slice(-40).join('\n')}`
    }
    const finish = (error?: unknown) => {
      if (finished)
        return
      finished = true
      clearInterval(timer)
      listener.close()
      signal.removeEventListener('abort', abort)
      if (error === undefined)
        accept()
      else
        reject(error)
    }
    function abort() {
      finish(new Error(`The fixture did not create ${files.join(', ')} before the cancellation deadline.${consoleTail()}`))
    }
    function check() {
      if (files.every(file => existsSync(join(records, file))))
        finish()
    }
    listener.once('error', finish)
    signal.addEventListener('abort', abort, { once: true })
    void completion.then(() => finish(new Error(`The private runner exited before it created ${files.join(', ')}.${consoleTail()}`)), finish)
    if (signal.aborted)
      abort()
    else
      check()
  })
}

function waitForRunnerCompletion(completion: Promise<LauncherCompletion>, signal: AbortSignal): Promise<LauncherCompletion> {
  return new Promise((accept, reject) => {
    const abort = () => reject(new Error('The private runner did not exit before the cancellation deadline.'))
    signal.addEventListener('abort', abort, { once: true })
    void completion.then(accept, reject).finally(() => signal.removeEventListener('abort', abort))
    if (signal.aborted)
      abort()
  })
}

function requireProcessExit(record: FixtureRecord, key: string): void {
  const pid = record[key]
  if (typeof pid !== 'number' || !Number.isSafeInteger(pid) || pid <= 0)
    throw new Error(`The fixture record has no valid ${key}.`)
  expect(() => process.kill(pid, 0), `The fixture ${key} (${pid}) must exit before launcher completion.`)
    .toThrow(expect.objectContaining({ code: 'ESRCH' }))
}

function cancelPrivateRunner(child: ChildProcess, signal: NodeJS.Signals): void {
  if (process.platform === 'win32') {
    if (!child.stdin)
      throw new Error('The private runner has no signal control pipe.')
    child.stdin.end(`${signal}\n`)
  }
  else {
    expect(child.kill(signal)).toBe(true)
  }
}

describe('waitForFixtureFiles', () => {
  /** Start a wait on a watch that reports no event. The test advances the interval check itself. */
  function silentWait(files: string[], completion: Promise<LauncherCompletion> = new Promise(() => {})) {
    vi.useFakeTimers({
      toFake: ['setInterval', 'clearInterval'],
    })
    const records = join(createFixture(), 'records')
    const watcher = silenceNextWatch()
    const wait = waitForFixtureFiles(records, files, completion, AbortSignal.timeout(CANCELLATION_PHASE_DEADLINE_MS))
    return { records, watcher, wait }
  }

  it('finds records that appear after its first check and give no watch event', async () => {
    const { records, watcher, wait } = silentWait(['entry-alpha.json', 'entry-beta.json'])
    writeFileSync(join(records, 'entry-alpha.json'), '{}')
    await vi.advanceTimersByTimeAsync(FILE_CHECK_INTERVAL_MS)
    expect(watcher.close, 'one of the two records must not end the wait').not.toHaveBeenCalled()
    writeFileSync(join(records, 'entry-beta.json'), '{}')
    await vi.advanceTimersByTimeAsync(FILE_CHECK_INTERVAL_MS)

    await expect(wait).resolves.toBeUndefined()
    expect(watcher.close).toHaveBeenCalledOnce()
    expect(vi.getTimerCount()).toBe(0)
  }, CANCELLATION_TEST_DEADLINE_MS)

  it('stops its interval check when the watcher fails', async () => {
    const { watcher, wait } = silentWait(['entry-alpha.json'])
    const failure = new Error('The controlled watcher fails.')
    watcher.emit('error', failure)

    await expect(wait).rejects.toBe(failure)
    expect(watcher.close).toHaveBeenCalledOnce()
    expect(vi.getTimerCount()).toBe(0)
  })

  it('stops its interval check when the runner exits before the records appear', async () => {
    const { watcher, wait } = silentWait(['entry-alpha.json'], Promise.resolve({ code: 1, signal: null }))

    await expect(wait).rejects.toThrow('The private runner exited before it created entry-alpha.json.')
    expect(watcher.close).toHaveBeenCalledOnce()
    expect(vi.getTimerCount()).toBe(0)
  })
})

describe('stopPrivateRunner', () => {
  it.each(['stop', 'completion'])('preserves the %s failure beside a fixture descendant cleanup failure', async (stage) => {
    const root = createFixture()
    const original = new Error(`The controlled runner ${stage} fails.`)
    const cleanup = new Error('The controlled fixture descendant cleanup fails.')
    const stop = vi.spyOn(processHelpers, 'stopProcesses')
    if (stage === 'stop')
      stop.mockRejectedValueOnce(original)
    else
      stop.mockResolvedValueOnce(undefined)
    vi.spyOn(processRegistry, 'stopTrackedProcesses').mockRejectedValueOnce(cleanup)
    const runner = {
      child: new ChildProcess(),
      completion: stage === 'completion'
        ? Promise.reject(original)
        : Promise.resolve({ code: 0, signal: null }),
      log: join(root, 'unused-console.log'),
    }
    const failure: unknown = await stopPrivateRunner(root, join(root, 'records'), runner).catch((error: unknown) => error)
    expect(failure).toBeInstanceOf(AggregateError)
    if (!(failure instanceof AggregateError))
      throw new Error('The runner cleanup discarded one of its two failures.')
    expect(failure.errors).toEqual([original, cleanup])
    expect(processRegistry.stopTrackedProcesses).toHaveBeenCalledOnce()
  })
})

describe('runE2E Playwright integration', () => {
  it.each(CANCELLATION_CASES)('stops Task and its build command after $signal before Playwright starts', async ({ signal, code }) => {
    const root = createFixture({ holdBuild: true })
    const records = join(root, 'records')
    const runner = startPrivateRunner(root)
    await withCleanup(async () => {
      await waitForFixtureFiles(records, ['build-entry.json'], runner.completion, AbortSignal.timeout(CANCELLATION_PHASE_DEADLINE_MS), runner.log)
      const build = readFixtureRecord(join(records, 'build-entry.json'))
      console.info('Fixture build ownership:', JSON.stringify(build))
      cancelPrivateRunner(runner.child, signal)
      const result = await waitForRunnerCompletion(runner.completion, AbortSignal.timeout(CANCELLATION_PHASE_DEADLINE_MS))
      expect(result).toEqual({ code, signal: null })
      requireProcessExit(build, 'processId')
      requireProcessExit(build, 'parentProcessId')
      expect(readdirSync(records).filter(file => file.startsWith('setup-'))).toEqual([])
      expect(existsSync(join(root, 'build-count'))).toBe(false)
      expect(existsSync(join(root, '.tmp'))).toBe(false)
      expect(readFileSync(runner.log, 'utf8')).toContain('fixture-build-entered')
    }, () => stopPrivateRunner(root, records, runner))
  }, CANCELLATION_TEST_DEADLINE_MS)

  it.each(CANCELLATION_CASES.flatMap(testCase => [false, true].map(holdWorkerTeardown => ({ ...testCase, holdWorkerTeardown }))))('stops every fixture descendant and retains logs after $signal with held teardown $holdWorkerTeardown', async ({ signal, code, holdWorkerTeardown }) => {
    const root = createFixture({ cancellation: true, holdWorkerTeardown })
    const records = join(root, 'records')
    const runner = startPrivateRunner(root)
    await withCleanup(async () => {
      await waitForFixtureFiles(records, ['entry-alpha.json', 'entry-beta.json'], runner.completion, AbortSignal.timeout(CANCELLATION_PHASE_DEADLINE_MS), runner.log)
      cancelPrivateRunner(runner.child, signal)
      const result = await waitForRunnerCompletion(runner.completion, AbortSignal.timeout(CANCELLATION_PHASE_DEADLINE_MS))
      expect(result, `Launcher console:\n${readFileSync(runner.log, 'utf8')}`).toEqual({ code, signal: null })
      expect(readFileSync(join(root, 'build-count'), 'utf8')).toBe('1')
      const setupFiles = readdirSync(records).filter(file => file.startsWith('setup-'))
      expect(setupFiles).toHaveLength(2)
      const states = setupFiles.map(file => readFixtureRecord(join(records, file)))
      expect(new Set(states.map(state => state.processId)).size).toBe(2)
      for (const state of states) {
        expect(existsSync(fixtureStringField(state, 'runDir'))).toBe(false)
        requireProcessExit(state, 'processId')
      }
      for (const label of ['alpha', 'beta']) {
        const entry = readFixtureRecord(join(records, `entry-${label}.json`))
        requireProcessExit(entry, 'workerProcessId')
        requireProcessExit(entry, 'ownedChildProcessId')
      }
      expect(readdirSync(join(root, '.tmp'))).toEqual([])
      const artifactRuns = join(root, 'retained-artifacts', 'runs')
      const runs = readdirSync(artifactRuns)
      expect(runs).toHaveLength(1)
      const outputFileDirectory = join(artifactRuns, runs[0]!)
      for (const index of [1, 2]) {
        const log = join(outputFileDirectory, `shard-${index}`, 'console.log')
        expect(readFileSync(log, 'utf8')).toContain('Running 1 test using 1 worker')
      }
      expect(readFileSync(runner.log, 'utf8')).toContain('Running 1 test using 1 worker')
    }, () => stopPrivateRunner(root, records, runner))
  }, CANCELLATION_TEST_DEADLINE_MS)

  it.each([
    { workers: 1 as const, parallelRelease: false },
    { workers: 2 as const, parallelRelease: true },
  ])('releases the cases of $workers worker(s) when the records watch reports no event', async ({ workers, parallelRelease }) => {
    const watcher = silenceNextWatch()
    const run = await executeFixture(workers)
    expect(run.code, launcherFixtureDiagnostics(run)).toBe(0)
    expect(run.cases.map(test => test.status), launcherFixtureDiagnostics(run)).toEqual(['expected', 'expected'])
    expect(run.parallelRelease).toBe(parallelRelease)
    expect(watcher.close).toHaveBeenCalledOnce()
  }, INTEGRATION_DEADLINE_MS)
})
