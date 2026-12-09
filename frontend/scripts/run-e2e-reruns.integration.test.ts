import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { basename, dirname, join } from 'node:path'
import { describe, expect, it, vi } from 'vitest'
import { isObject } from '../src/lib/jsonPick'
import { withCleanup } from '../tests/e2e/helpers/cleanup'
import {
  launcherFixtureDiagnostics,
  readFixtureRecord,
  runLauncherFixtureProject,
  startLauncher,
} from '../tests/e2e/helpers/launcherFixtureProject'
import {
  createFixtureTracker,
  INTEGRATION_DEADLINE_MS,
  requireAllRunDirsRemoved,
  requireFixtureCleanupAndArtifacts,
  retainedArtifactFiles,
  stopPrivateRunner,
} from './runE2EIntegrationSupport'

const { createFixture, executeFixture } = createFixtureTracker()

describe('runE2E Playwright rerun and balancing integration', () => {
  it('refuses an empty browser qualification after real parallel Playwright discovery', async () => {
    vi.stubEnv('LEAPMUX_ARTIFACT_ENGINES', '1')
    const root = createFixture()
    const reportPath = join(root, 'qualification.json')
    const runner = startLauncher(root, {
      args: [
        '--workers=2',
        '--project=artifact-firefox',
        'missing.spec.ts',
        `--output=${join(root, 'retained-artifacts')}`,
      ],
      reportPath,
    })
    const records = join(root, 'records')
    await withCleanup(async () => {
      expect(await runner.completion).toEqual({ code: 1, signal: null })
      expect(readFileSync(runner.log, 'utf8')).toContain('No tests selected for firefox.')
      expect(readdirSync(records)).toEqual(['policy.json'])
      expect(existsSync(reportPath)).toBe(false)
      const reports = [
        ...retainedArtifactFiles(root).keys(),
      ].filter(path => basename(path) === 'report.json')
      expect(reports).toHaveLength(1)
      expect(basename(dirname(reports[0]!))).toBe('discovery')
      expect(readFixtureRecord(reports[0]!)).toMatchObject({ suites: [] })
      requireAllRunDirsRemoved(root)
    }, () => stopPrivateRunner(root, records, runner))
  }, INTEGRATION_DEADLINE_MS)

  it('retains a failed fixture case and cleans both shards before returning failure', async () => {
    const run = await executeFixture(2, ['beta'])
    expect(run.code).not.toBe(0)
    expect(run.parallelRelease).toBe(true)
    expect(run.report.stats).toMatchObject({
      expected: 1,
      unexpected: 1,
      flaky: 0,
      skipped: 0,
    })
    expect(run.cases.map(test => test.status), launcherFixtureDiagnostics(run)).toEqual(['expected', 'unexpected'])
    requireFixtureCleanupAndArtifacts(run, 2)
    const failed = run.cases.find(test => test.status === 'unexpected')
    expect(failed?.title).toBe('executes beta')
    expect(failed?.results[0]).toMatchObject({
      status: 'failed',
      error: {
        message: expect.stringContaining('intentional fixture failure'),
      },
    })
  }, INTEGRATION_DEADLINE_MS)

  it('balances parallel shards from the recorded duration history', async () => {
    const root = createFixture()
    const first = await executeFixture(2, undefined, {
      root,
      reportPath: join(root, 'first-report.json'),
    })
    expect(first.code, launcherFixtureDiagnostics(first)).toBe(0)
    const history = readFixtureRecord(join(root, 'retained-artifacts', '.file-durations.json'))
    expect(history.version).toBe(1)
    if (!isObject(history.files))
      throw new Error('The duration history has no file map.')
    expect(Object.keys(history.files).sort()).toEqual(['alpha.spec.ts', 'beta.spec.ts'])

    const balanced = await executeFixture(2, undefined, {
      root,
      reportPath: join(root, 'second-report.json'),
    })
    expect(balanced.code, launcherFixtureDiagnostics(balanced)).toBe(0)
    expect(balanced.cases.map(test => test.status)).toEqual(['expected', 'expected'])
    const log = readFileSync(balanced.consolePath, 'utf8')
    expect(log).toContain('E2E shard plan: 2 shards, balanced by the duration history')
    expect(log).toContain('    alpha.spec.ts:')
    expect(log).toContain('    beta.spec.ts:')

    const staticSplit = await executeFixture(2, undefined, {
      root,
      args: ['--balance=off'],
      reportPath: join(root, 'third-report.json'),
    })
    expect(staticSplit.code, launcherFixtureDiagnostics(staticSplit)).toBe(0)
    expect(readFileSync(staticSplit.consolePath, 'utf8')).toContain('Playwright\'s own --shard=i/2 split. Reason: --balance=off selects it')
    expect(readFileSync(join(root, 'build-count'), 'utf8')).toBe('3')
    requireAllRunDirsRemoved(root)
  }, INTEGRATION_DEADLINE_MS)

  it('reruns the failed tests of the last parallel run in parallel shards', async () => {
    const root = createFixture()
    const failed = await executeFixture(2, ['beta'], {
      root,
      reportPath: join(root, 'first-report.json'),
    })
    expect(failed.code, launcherFixtureDiagnostics(failed)).not.toBe(0)

    const rerun = await runLauncherFixtureProject(root, {
      workers: 2,
      args: ['--last-failed'],
      expectedCases: ['beta'],
      reportPath: join(root, 'second-report.json'),
    })
    expect(rerun.code, launcherFixtureDiagnostics(rerun)).toBe(0)
    expect(rerun.cases.map(test => test.title)).toEqual(['executes beta'])
    expect(rerun.report.stats).toMatchObject({
      expected: 1,
      unexpected: 0,
      skipped: 0,
      flaky: 0,
    })
    expect(existsSync(join(root, 'records', 'entry-alpha.json'))).toBe(false)
    expect(existsSync(join(root, 'records', 'entry-beta.json'))).toBe(true)
    // The merged shards replace the caller's last-run state.
    expect(readFixtureRecord(join(root, 'retained-artifacts', '.last-run.json'))).toEqual({ status: 'passed', failedTests: [] })
    requireAllRunDirsRemoved(root)
  }, INTEGRATION_DEADLINE_MS)

  it('reruns the complete failed files of the last parallel run', async () => {
    const root = createFixture()
    const failed = await executeFixture(2, ['beta'], {
      root,
      reportPath: join(root, 'first-report.json'),
    })
    expect(failed.code, launcherFixtureDiagnostics(failed)).not.toBe(0)
    expect(existsSync(join(root, 'retained-artifacts', '.last-run-report.json'))).toBe(true)

    const rerun = await runLauncherFixtureProject(root, {
      workers: 2,
      args: ['--failed-files'],
      expectedCases: ['beta'],
      reportPath: join(root, 'second-report.json'),
    })
    expect(rerun.code, launcherFixtureDiagnostics(rerun)).toBe(0)
    expect(rerun.cases.map(test => test.title)).toEqual(['executes beta'])
    expect(readFileSync(rerun.consolePath, 'utf8')).toContain('E2E --failed-files: 1 file from')
    expect(existsSync(join(root, 'records', 'entry-alpha.json'))).toBe(false)
    expect(existsSync(join(root, 'records', 'entry-beta.json'))).toBe(true)
    requireAllRunDirsRemoved(root)
  }, INTEGRATION_DEADLINE_MS)
})
