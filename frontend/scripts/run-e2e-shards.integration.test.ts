import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { basename, dirname, join } from 'node:path'
import { describe, expect, it, vi } from 'vitest'
import {
  fixtureStringField,
  launcherFixtureDiagnostics,
  readFixtureRecord,
  runLauncherFixtureProject,
} from '../tests/e2e/helpers/launcherFixtureProject'
import {
  createFixtureTracker,
  INTEGRATION_DEADLINE_MS,
  requireAllRunDirsRemoved,
  requireFixtureCleanupAndArtifacts,
  retainedArtifactFiles,
  runArtifactEngineFixtures,
} from './runE2EIntegrationSupport'

const { createFixture, executeFixture } = createFixtureTracker()

describe('runE2E Playwright shard integration', () => {
  it('selects only the failed parallel case when a serial run uses last-failed', async () => {
    const root = createFixture()
    const failed = await executeFixture(2, ['beta'], {
      root,
      reportPath: join(root, 'first-report.json'),
    })
    expect(failed.code).not.toBe(0)
    expect(failed.cases.map(test => test.status), launcherFixtureDiagnostics(failed)).toEqual(['expected', 'unexpected'])
    requireFixtureCleanupAndArtifacts(failed, 2)
    const precedingArtifacts = retainedArtifactFiles(root)
    expect([
      ...precedingArtifacts.keys(),
    ].filter(path => path.endsWith('receipt.txt'))).toHaveLength(2)
    expect([
      ...precedingArtifacts.keys(),
    ].some(path => path.endsWith('report.json'))).toBe(true)
    expect([
      ...precedingArtifacts.keys(),
    ].some(path => path.endsWith('.zip'))).toBe(true)

    const resumed = await executeFixture(1, undefined, {
      root,
      args: ['--last-failed'],
      reportPath: join(root, 'second-report.json'),
    })
    expect(resumed.code, launcherFixtureDiagnostics(resumed)).toBe(0)
    expect(resumed.cases.map(test => test.title)).toEqual(['executes beta'])
    expect(resumed.cases[0]?.results).toHaveLength(1)
    expect(resumed.cases[0]?.status).toBe('expected')
    expect(resumed.report.stats).toMatchObject({
      expected: 1,
      unexpected: 0,
      skipped: 0,
      flaky: 0,
    })
    expect(existsSync(join(root, 'records', 'entry-alpha.json'))).toBe(false)
    expect(existsSync(join(root, 'records', 'entry-beta.json'))).toBe(true)
    expect(readFileSync(join(root, 'build-count'), 'utf8')).toBe('2')
    requireAllRunDirsRemoved(root)
    for (const [path, content] of precedingArtifacts) {
      expect(existsSync(path), `The serial run must keep the preceding evidence: ${path}`).toBe(true)
      expect(readFileSync(path)).toEqual(content)
    }
  }, INTEGRATION_DEADLINE_MS)

  it('clears prior parallel failures after a complete passing parallel run', async () => {
    const root = createFixture()
    const failed = await executeFixture(2, ['beta'], {
      root,
      reportPath: join(root, 'first-report.json'),
    })
    expect(failed.code).not.toBe(0)
    const beta = failed.cases.find(test => test.title === 'executes beta')
    expect(beta?.status).toBe('unexpected')
    expect(readFixtureRecord(join(root, 'retained-artifacts', '.last-run.json'))).toEqual({
      status: 'failed',
      failedTests: [beta?.id],
    })

    const passed = await executeFixture(2, undefined, {
      root,
      reportPath: join(root, 'second-report.json'),
    })
    expect(passed.code, launcherFixtureDiagnostics(passed)).toBe(0)
    expect(passed.cases.map(test => test.title)).toEqual(['executes alpha', 'executes beta'])
    expect(passed.report.stats).toMatchObject({
      expected: 2,
      unexpected: 0,
      skipped: 0,
      flaky: 0,
    })
    expect(readFixtureRecord(join(root, 'retained-artifacts', '.last-run.json'))).toEqual({ status: 'passed', failedTests: [] })

    const empty = await executeFixture(1, undefined, {
      root,
      args: ['--last-failed', '--pass-with-no-tests'],
      reportPath: join(root, 'third-report.json'),
    })
    expect(empty.code, launcherFixtureDiagnostics(empty)).toBe(0)
    expect(empty.cases).toEqual([])
    expect(empty.report.stats).toMatchObject({
      expected: 0,
      unexpected: 0,
      skipped: 0,
      flaky: 0,
    })
    expect(existsSync(join(root, 'records', 'entry-alpha.json'))).toBe(false)
    expect(existsSync(join(root, 'records', 'entry-beta.json'))).toBe(false)
    expect(readFileSync(join(root, 'build-count'), 'utf8')).toBe('3')
    requireAllRunDirsRemoved(root)
  }, INTEGRATION_DEADLINE_MS)

  it('runs isolated Playwright shards in parallel and merges every case once', async () => {
    const run = await executeFixture(2)
    expect(run.code, launcherFixtureDiagnostics(run)).toBe(0)
    expect(run.parallelRelease).toBe(true)
    expect(run.report.stats).toMatchObject({
      expected: 2,
      unexpected: 0,
      flaky: 0,
      skipped: 0,
    })
    expect(run.cases.map(test => test.status), launcherFixtureDiagnostics(run)).toEqual(['expected', 'expected'])
    requireFixtureCleanupAndArtifacts(run, 2)
    const entries = ['alpha', 'beta'].map(label => readFixtureRecord(join(run.records, `entry-${label}.json`)))
    expect(new Set(entries.map(entry => entry.workerProcessId)).size).toBe(2)
  }, INTEGRATION_DEADLINE_MS)

  it('runs one Playwright worker serially when the caller selects one worker', async () => {
    const run = await executeFixture(1)
    expect(run.code, launcherFixtureDiagnostics(run)).toBe(0)
    expect(run.parallelRelease).toBe(false)
    expect(run.report.stats).toMatchObject({
      expected: 2,
      unexpected: 0,
      flaky: 0,
      skipped: 0,
    })
    requireFixtureCleanupAndArtifacts(run, 1)
    const alpha = readFixtureRecord(join(run.records, 'entry-alpha.json'))
    const beta = readFixtureRecord(join(run.records, 'entry-beta.json'))
    const alphaExit = readFixtureRecord(join(run.records, 'exit-alpha.json'))
    expect(alpha.workerProcessId).toBe(beta.workerProcessId)
    expect(BigInt(fixtureStringField(beta, 'started'))).toBeGreaterThanOrEqual(BigInt(fixtureStringField(alphaExit, 'finished')))
  }, INTEGRATION_DEADLINE_MS)

  it.runIf(runArtifactEngineFixtures).each(['firefox', 'webkit'])('runs the selected %s browser and replaces the prior qualification report', async (engine) => {
    vi.stubEnv('LEAPMUX_ARTIFACT_ENGINES', '1')
    const root = createFixture({ browserTrace: true })
    const reportPath = join(root, 'qualification.json')
    writeFileSync(reportPath, JSON.stringify({ suites: [] }))
    const project = `artifact-${engine}`
    const run = await runLauncherFixtureProject(root, {
      workers: 1,
      args: [`--project=${project}`, 'alpha.spec.ts'],
      browserTrace: true,
      expectedCases: ['alpha'],
      reportPath,
    })
    expect(run.code, launcherFixtureDiagnostics(run)).toBe(0)
    expect(run.cases).toEqual([
      expect.objectContaining({
        file: 'alpha.spec.ts',
        title: 'executes alpha',
        status: 'expected',
        results: [
          expect.objectContaining({ status: 'passed' }),
        ],
      }),
    ])
    const entry = readFixtureRecord(join(run.records, 'entry-alpha.json'))
    expect(entry).toMatchObject({ projectName: project, browserName: engine })
    const nonce = fixtureStringField(entry, 'nonce')
    expect(readFixtureRecord(join(run.records, `browser-alpha-${nonce}.json`))).toMatchObject({ label: 'alpha', nonce })
    expect(existsSync(join(run.records, 'entry-beta.json'))).toBe(false)
    const reports = [
      ...retainedArtifactFiles(root).keys(),
    ].filter(path => basename(path) === 'report.json')
    expect(reports).toHaveLength(2)
    const discoveryReport = reports.find(path => basename(dirname(path)) === 'discovery')
    const executionReport = reports.find(path => basename(dirname(path)) !== 'discovery')
    expect(discoveryReport).toBeDefined()
    expect(readFixtureRecord(executionReport!)).toEqual(run.report)
    requireAllRunDirsRemoved(root)
  }, INTEGRATION_DEADLINE_MS)
})
