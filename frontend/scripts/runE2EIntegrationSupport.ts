import type { Buffer } from 'node:buffer'
import type { FixturePolicy, FixtureRun } from '../tests/e2e/helpers/launcherFixtureProject'
import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs'
import { basename, dirname, isAbsolute, join, relative, resolve, sep } from 'node:path'
import process from 'node:process'
import { afterEach, beforeEach, expect, vi } from 'vitest'
import { isObject } from '../src/lib/jsonPick'
import { withCleanup } from '../tests/e2e/helpers/cleanup'
import {
  cleanupLauncherFixtureProject,
  createLauncherFixtureProject,
  fixtureStringField,
  readFixtureRecord,
  releaseFixtureProcesses,
  runLauncherFixtureProject,
  startLauncher,
} from '../tests/e2e/helpers/launcherFixtureProject'
import * as processHelpers from '../tests/e2e/helpers/process'
import * as processRegistry from '../tests/e2e/helpers/processRegistry'

export const INTEGRATION_DEADLINE_MS = 120_000
export const CANCELLATION_PHASE_DEADLINE_MS = 45_000
export const CANCELLATION_CLEANUP_DEADLINE_MS = 10_000
export const CANCELLATION_TEST_DEADLINE_MS = 120_000
export const runArtifactEngineFixtures = process.env.LEAPMUX_ARTIFACT_ENGINES === '1'

export interface RepeatedFixture {
  root: string
  args?: string[]
  reportPath: string
}

export function createFixtureTracker(onAfterEach?: () => void) {
  const fixtures = new Set<string>()

  beforeEach(() => {
    vi.stubEnv('LEAPMUX_ARTIFACT_ENGINES', undefined)
  })

  afterEach((context) => {
    const passed = context.task.result?.state === 'pass'
    for (const fixture of fixtures) {
      if (!passed)
        console.info('Launcher fixture failure evidence directory:', fixture)
      cleanupLauncherFixtureProject(fixture, passed)
    }
    fixtures.clear()
    vi.restoreAllMocks()
    onAfterEach?.()
    vi.useRealTimers()
    vi.unstubAllEnvs()
  })

  function createFixture(policy: FixturePolicy = {}): string {
    const root = createLauncherFixtureProject(policy)
    fixtures.add(root)
    return root
  }

  function executeFixture(workers: 1 | 2, failCases?: readonly string[], repeated?: RepeatedFixture): Promise<FixtureRun> {
    const root = repeated?.root ?? createFixture(failCases === undefined
      ? {}
      : { failCases })
    return runLauncherFixtureProject(root, {
      workers,
      ...(failCases === undefined
        ? {}
        : { failCases }),
      ...(repeated?.args === undefined
        ? {}
        : { args: repeated.args }),
      ...(repeated?.reportPath === undefined
        ? {}
        : { reportPath: repeated.reportPath }),
    })
  }

  return { createFixture, executeFixture }
}

export function startPrivateRunner(root: string): ReturnType<typeof startLauncher> {
  return startLauncher(root)
}

export async function stopPrivateRunner(root: string, records: string, runner: ReturnType<typeof startPrivateRunner>): Promise<void> {
  releaseFixtureProcesses(records)
  await withCleanup(async () => {
    await processHelpers.stopProcesses([runner.child], CANCELLATION_CLEANUP_DEADLINE_MS)
    await runner.completion
  }, () => stopFixtureDescendants(root, records))
}

/** Stop owned fixture descendants after an assertion exposes a runner cleanup defect. */
export async function stopFixtureDescendants(root: string, records: string): Promise<void> {
  const directory = join(root, 'fixture-cleanup', 'processes')
  mkdirSync(directory, { recursive: true })
  const pids = new Set<number>()
  for (const file of readdirSync(records)) {
    let fields: string[] = []
    if (file.startsWith('setup-') && file.endsWith('.json'))
      fields = ['processId']
    else if (/^entry-(?:alpha|beta)\.json$/u.test(file))
      fields = ['workerProcessId', 'ownedChildProcessId']
    else if (/^owned-child-(?:alpha|beta)\.json$/u.test(file))
      fields = ['ownedChildProcessId']
    else if (file === 'build-entry.json')
      fields = ['processId', 'parentProcessId']
    if (fields.length === 0)
      continue
    const record = readFixtureRecord(join(records, file))
    for (const field of fields) {
      const pid = record[field]
      if (typeof pid === 'number' && Number.isSafeInteger(pid) && pid > 1 && pid !== process.pid)
        pids.add(pid)
    }
  }
  for (const pid of pids)
    writeFileSync(join(directory, String(pid)), '')
  await processRegistry.stopTrackedProcesses(join(root, 'fixture-cleanup'))
}

export function requireFixtureCleanupAndArtifacts(run: FixtureRun, setupCount: number): void {
  expect(readFileSync(join(run.root, 'build-count'), 'utf8')).toBe('1')
  const setupFiles = readdirSync(run.records).filter(file => file.startsWith('setup-'))
  const teardownFiles = readdirSync(run.records).filter(file => file.startsWith('teardown-'))
  expect(setupFiles).toHaveLength(setupCount)
  expect(teardownFiles).toHaveLength(setupCount)
  const states = setupFiles.map(file => readFixtureRecord(join(run.records, file)))
  const teardowns = teardownFiles.map(file => readFixtureRecord(join(run.records, file)))
  expect(new Set(states.map(state => fixtureStringField(state, 'runDir'))).size).toBe(setupCount)
  expect(new Set(states.map(state => fixtureStringField(state, 'nonce'))).size).toBe(setupCount)
  expect(new Set(states.map(state => fixtureStringField(state, 'noncePath'))).size).toBe(setupCount)
  expect(new Set(states.map(state => fixtureStringField(state, 'statePath'))).size).toBe(setupCount)
  expect(new Set(states.map(state => state.processId)).size).toBe(setupCount)
  expect(new Set(states.map(state => state.port)).size).toBe(setupCount)
  for (const state of states) {
    expect(state.workers).toBe(1)
    const runDir = fixtureStringField(state, 'runDir')
    expect(state.runDirIsSymlink).toBe(false)
    const runRoot = setupCount === 1
      ? runDir
      : dirname(runDir)
    expect(basename(runRoot)).toMatch(/^leapmux-e2e-[A-Za-z0-9]{6}$/)
    if (setupCount > 1)
      expect(basename(runDir)).toMatch(/^[1-9]\d*$/)
    const inside = relative(join(run.root, '.tmp'), runDir)
    expect(isAbsolute(inside)).toBe(false)
    expect(inside === '..' || inside.startsWith(`..${sep}`)).toBe(false)
    expect(dirname(fixtureStringField(state, 'binaryPath'))).toBe(runDir)
    expect(dirname(fixtureStringField(state, 'noncePath'))).toBe(runDir)
    expect(existsSync(runDir)).toBe(false)
    expect(existsSync(fixtureStringField(state, 'binaryPath'))).toBe(false)
    expect(teardowns).toContainEqual({ nonce: state.nonce, port: state.port })
  }
  expect(readdirSync(join(run.root, '.tmp'))).toEqual([])
  expect(run.report.errors).toEqual([])
  expect(run.cases.map(test => test.title)).toEqual(['executes alpha', 'executes beta'])
  expect(new Set(run.cases.map(test => test.file)).size).toBe(2)
  for (const test of run.cases) {
    expect(test.results).toHaveLength(1)
    const result = test.results[0]
    if (!isObject(result) || !Array.isArray(result.attachments))
      throw new Error('The fixture result has no attachment array.')
    const attachments = result.attachments.filter(attachment => isObject(attachment) && attachment.name === 'isolation-receipt')
    expect(attachments).toHaveLength(1)
    const attachment = attachments[0]
    if (!isObject(attachment))
      throw new Error('The fixture result has no isolation receipt.')
    const path = fixtureStringField(attachment, 'path')
    const retainedPath = isAbsolute(path)
      ? path
      : resolve(run.root, 'frontend', path)
    expect(readFileSync(retainedPath, 'utf8')).toBe(`fixture-case-${test.title.slice('executes '.length)}`)
  }
  for (const label of ['alpha', 'beta']) {
    const entry = readFixtureRecord(join(run.records, `entry-${label}.json`))
    expect(entry.parallelIndex).toBe(0)
    expect(states.map(state => state.nonce)).toContain(entry.nonce)
    expect(states.map(state => state.port)).toContain(entry.port)
  }
}

export function requireAllRunDirsRemoved(root: string): void {
  const records = join(root, 'records')
  for (const file of readdirSync(records).filter(file => file.startsWith('setup-') && file.endsWith('.json'))) {
    const state = readFixtureRecord(join(records, file))
    expect(existsSync(fixtureStringField(state, 'runDir'))).toBe(false)
  }
  expect(readdirSync(join(root, '.tmp'))).toEqual([])
}

/** Save each preceding run's evidence before another command uses the same output root. */
export function retainedArtifactFiles(root: string): Map<string, Buffer> {
  const files = new Map<string, Buffer>()
  const visit = (directory: string): void => {
    for (const entry of readdirSync(directory, { withFileTypes: true })) {
      const path = join(directory, entry.name)
      if (entry.isDirectory())
        visit(path)
      else if (entry.isFile())
        files.set(path, readFileSync(path))
      else
        throw new Error('The retained evidence contains an unexpected filesystem entry.')
    }
  }
  visit(join(root, 'retained-artifacts', 'runs'))
  return files
}
