import type { CommandProcess } from './e2eCommandProcess'
import type { ChildSelection, StaticShard } from './e2eOptions'
import type { E2EDiscoveredTestCoverage } from './e2eReports'
import { constants, copyFileSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { tmpdir } from 'node:os'
import { basename, delimiter, dirname, join, resolve } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import { inspect } from 'node:util'
import { escapeRegExp } from '../src/lib/regexp'
import { writeAncestorInstructionSentinels } from '../tests/e2e/helpers/ancestorInstructions'
import { finishCleanup } from '../tests/e2e/helpers/cleanup'
import { stopTrackedProcesses } from '../tests/e2e/helpers/processRegistry'
import { copyRunBinary, copyRunComputerBinary, LEAPMUX_BINARY_NAME, LEAPMUX_COMPUTER_BINARY_NAME } from '../tests/e2e/helpers/runBinary'
import { RUN_ROOT_ENV, RUN_ROOT_PREFIX } from '../tests/e2e/helpers/runRoot'
import { runCommand } from './e2eCommand'
import { lastRunStatePath, readLastFailedState } from './e2eLastRunReporter'
import { discoveryRunArgs, parseE2EOptions, serialRunArgs, shardRunArgs, shardSelectionArgs } from './e2eOptions'
import { assertMergedTestCoverage, assertReportIsCurrent, collectShardBlobs, LAST_RUN_REPORT_FILE, mergedJsonDestination, readDiscoveredTestCoverage, readFailedReportFiles, reportedFileDurations, shardReporterEnvironment, successfulReportProjects } from './e2eReports'
import { DURATION_HISTORY_FILE, formatShardPlan, mergeDurationHistory, planShards, readDurationHistory, testListContent, writeDurationHistory } from './e2eShardPlan'
import { readOptionalStateFile, writeFileAtomically } from './e2eStateFiles'
import { deleteRepositoryGitEnv } from './gitRepositoryEnv'
import { removeTree } from './removeTree'
import { resolveTaskBin } from './resolve-task-bin'

const require = createRequire(import.meta.url)
const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..')
const playwrightCli = require.resolve('@playwright/test/cli')
const lastRunReporter = fileURLToPath(new URL('./e2eLastRunReporter.ts', import.meta.url))

/**
 * The directory that holds the run root of each E2E run.
 *
 * Agent CLIs read instruction files from the directories above their working directory, so no checkout and no home
 * may be above the run root. The run root must also stay short: native providers create Unix socket paths under it,
 * and macOS limits such a path to 104 bytes. `os.tmpdir()` is a long per-user path on macOS, so the parent is `/tmp`
 * there, as on Linux, by its real path, because a Worker reports the real path of each directory. Windows sets no such
 * limit, and its temporary directory is its one shared directory, although that directory is under the home. The guard
 * of `tests/e2e/helpers/ancestorInstructions.ts` refuses a provider that reads that far up.
 *
 * `LEAPMUX_E2E_RUN_PARENT` replaces the parent, for a test of the launcher or a machine whose `/tmp` cannot hold a run.
 */
export function runRootParent(env: NodeJS.ProcessEnv = process.env, platform: NodeJS.Platform = process.platform): string {
  const override = env.LEAPMUX_E2E_RUN_PARENT
  if (override)
    return resolve(override)
  return realpathSync(platform === 'win32'
    ? tmpdir()
    : '/tmp')
}

/**
 * Build the environment of a Playwright test run that owns the private run directory `runDir`, which is the run root
 * itself or a shard directory in it. The run states `runRoot` to the mock model server, whose guard refuses an
 * instruction file outside it (`tests/e2e/helpers/ancestorInstructions.ts`).
 */
function privateRunEnvironment(env: NodeJS.ProcessEnv, { runDir, runRoot, computerBinary, setupSource }: {
  runDir: string
  runRoot: string
  computerBinary: string
  setupSource?: string | undefined
}): NodeJS.ProcessEnv {
  let fixtureBinary: string | undefined
  if (setupSource !== undefined) {
    const directory = join(runDir, 'setup-bin')
    mkdirSync(directory, { mode: 0o700 })
    fixtureBinary = copyRunBinary(setupSource, directory)
  }
  const runtimeDir = join(runDir, 'r')
  mkdirSync(runtimeDir, { mode: 0o700 })
  const noncePath = join(runDir, 'nonce')
  const nonce = crypto.randomUUID()
  // Global setup verifies this nonce before it starts any fixture.
  writeFileSync(noncePath, nonce)
  // No private directory of the run may inherit a Git repository from above the run root, through a variable or
  // through a parent directory.
  return deleteRepositoryGitEnv({
    ...env,
    LEAPMUX_RUNTIME_DIR: runtimeDir,
    LEAPMUX_E2E_SETUP_BINARY: fixtureBinary,
    LEAPMUX_E2E_COMPUTER_BIN: computerBinary,
    LEAPMUX_E2E_SETUP_SOURCE: undefined,
    E2E_STATE_PATH: undefined,
    LEAPMUX_E2E_OUTPUT_FILE_DIR: undefined,
    LEAPMUX_E2E_NONCE_PATH: noncePath,
    LEAPMUX_E2E_NONCE: nonce,
    [RUN_ROOT_ENV]: runRoot,
    GIT_CEILING_DIRECTORIES: [runDir, env.GIT_CEILING_DIRECTORIES].filter(Boolean).join(delimiter),
  })
}

/** Keep each failure group, and remove each repeated copy of one underlying error. */
function distinctFailures(errors: readonly unknown[]): unknown[] {
  const seen = new Set<unknown>()
  const groups = new Set<AggregateError>()
  const visit = (error: unknown): unknown[] => {
    if (error instanceof AggregateError && error.errors.length) {
      if (groups.has(error))
        return []
      groups.add(error)
      const original: unknown[] = error.errors
      const children = original.flatMap(visit)
      if (children.length === 0)
        return []
      if (children.length === original.length && children.every((child, index) => child === original[index]))
        return [error]
      return [
        new AggregateError(children, error.message),
      ]
    }
    if (seen.has(error))
      return []
    seen.add(error)
    return [error]
  }
  return errors.flatMap(visit)
}

/**
 * Finish a run that selects no test.
 * No test ran, so the run leaves the saved last-run state as it is. A mistyped filter then cannot erase the saved failures.
 * Playwright itself replaces the state with an empty one. A serial run keeps that behavior, because it leaves the selection to Playwright.
 */
function finishWithoutTests(passWithNoTests: boolean, reason: string): number {
  if (passWithNoTests) {
    process.stdout.write(`${reason}\n`)
    return 0
  }
  process.stderr.write(`${reason} Add --pass-with-no-tests to accept an empty selection.\n`)
  return 1
}

/**
 * Save the measured file durations for the next shard plan.
 * Read the saved history again, because another run can share the output root and end while this run goes on.
 * The history only balances later runs. A failure to save it does not change this run's result, so report it as a warning.
 */
function recordDurationHistory(path: string, report: unknown): void {
  try {
    writeDurationHistory(path, mergeDurationHistory(readDurationHistory(path), reportedFileDurations(report)))
  }
  catch (error) {
    process.stderr.write(`Warning: the E2E duration history at ${path} was not saved. A later run can use Playwright's own shard split.\n${inspect(error)}\n`)
  }
}

/**
 * Build once. Each shard owns its servers and its browser.
 * A unit test supplies its own projectRoot so it cannot replace the real binary.
 */
export async function runE2E(args: string[], projectRoot: string = root): Promise<number> {
  const options = parseE2EOptions(args)
  const enginesEnabled = process.env.LEAPMUX_ARTIFACT_ENGINES === '1'
  const artifactEngines = selectedArtifactEngines(options.projects, enginesEnabled)
  if (artifactEngines.length > 0) {
    if (!enginesEnabled) {
      process.stderr.write('Set LEAPMUX_ARTIFACT_ENGINES=1 to run an artifact preview browser project.\n')
      return 1
    }
    if (!options.inspectOnly && options.passWithNoTests)
      return missingQualificationTests('Remove --pass-with-no-tests.')
  }
  const cwd = join(projectRoot, 'frontend')
  const outputRoot = resolve(cwd, options.outputDir ?? 'test-results')
  const parentLastRun = join(outputRoot, '.last-run.json')
  const lastRunState = lastRunStatePath(options.lastFailedFile, process.env, cwd, parentLastRun)
  const lastRunReport = join(outputRoot, LAST_RUN_REPORT_FILE)
  const historyPath = join(outputRoot, DURATION_HISTORY_FILE)
  // Read each saved selection before the build, so an absent, malformed, or empty selection costs no build.
  const lastFailed = options.lastFailed
    ? readLastFailedState(lastRunState)
    : undefined
  // A serial run keeps Playwright's own result for an empty selection, because Playwright writes the reports of that run.
  if (lastFailed?.failedTests.length === 0 && !options.serial)
    return finishWithoutTests(options.passWithNoTests, `The last-run state at ${lastRunState} lists no failed tests.`)
  let failedFiles: { report: string, files: string[], testList: string } | undefined
  if (options.failedFiles) {
    const report = options.failedFilesFrom === undefined
      ? lastRunReport
      : resolve(cwd, options.failedFilesFrom)
    const files = readFailedReportFiles(report)
    // The caller chooses an explicit report. The saved report must describe the last run, which a serial run does not save.
    if (options.failedFilesFrom === undefined)
      assertReportIsCurrent(report, lastRunState)
    if (files.length === 0) {
      if (artifactEngines.length > 0)
        return missingQualificationTests(`No failed E2E test files exist in ${report}.`)
      process.stdout.write(`No failed E2E test files exist in ${report}.\n`)
      return 0
    }
    failedFiles = {
      report,
      files,
      testList: testListContent(files),
    }
  }
  const owned = new Set<CommandProcess>()
  const directories = new Map<CommandProcess, string>()
  const pending = new Map<Promise<number>, CommandProcess | undefined>()
  const runDirs: string[] = []
  let runDir = ''
  let interrupted = 0
  let stopping = Promise.resolve()
  let resolveStopped!: (code: number) => void
  let rejectFailedStop!: (error: unknown) => void
  const signalStopped = new Promise<number>((resolve, reject) => {
    resolveStopped = resolve
    rejectFailedStop = reject
  })
  const command = (...parameters: Parameters<typeof runCommand>) => {
    const [name, argv, launch = {}, runtime = {}] = parameters
    let owner: CommandProcess | undefined
    const result = runCommand(name, argv, launch, {
      ...runtime,
      // A Playwright parent can exit before its workers finish teardown.
      // Retain ownership of the whole command tree until every process exits.
      ownership: { ...runtime.ownership, ownTree: true },
      observe: (ownedProcess) => {
        owner = ownedProcess
        owned.add(ownedProcess)
        const nonce = launch.env?.LEAPMUX_E2E_NONCE_PATH
        if (nonce)
          directories.set(ownedProcess, dirname(nonce))
        runtime.observe?.(ownedProcess)
      },
    })
    pending.set(result, owner)
    void result.then(() => pending.delete(result), () => pending.delete(result))
    const completion = Promise.race([result, signalStopped])
    // A partial launch can fail before its caller reaches the command wait.
    void completion.catch(() => {})
    return completion
  }
  const stop = (code: number) => {
    if (interrupted)
      return
    interrupted = code
    stopping = finishCleanup([...owned].map(async command => command.stop()))
    void stopping.then(() => resolveStopped(interrupted), rejectFailedStop)
  }
  const interrupt = () => stop(130)
  const terminate = () => stop(143)
  process.on('SIGINT', interrupt)
  process.on('SIGTERM', terminate)
  const operation = async (): Promise<number> => {
    // The specs read terminals and timing events through the test hooks, which a build
    // contains only with this variable. Every other build leaves them out, so a switch
    // between an E2E run and another build repeats the frontend build.
    const env: NodeJS.ProcessEnv = {
      ...process.env,
      LEAPMUX_TEST_HOOKS: 'true',
      LEAPMUX_E2E_SETUP_SOURCE: undefined,
      LEAPMUX_E2E_SETUP_BINARY: undefined,
      E2E_STATE_PATH: undefined,
      LEAPMUX_E2E_OUTPUT_FILE_DIR: undefined,
      LEAPMUX_E2E_NONCE_PATH: undefined,
      LEAPMUX_E2E_NONCE: undefined,
      LEAPMUX_E2E_ARTIFACT_ENGINE: artifactEngines.length > 0
        ? artifactEngines.join(',')
        : undefined,
      [RUN_ROOT_ENV]: undefined,
    }
    const buildCode = await command(resolveTaskBin(), ['build-backend', 'build-computer'], { cwd: projectRoot, env })
    if (interrupted || buildCode !== 0)
      return interrupted || buildCode
    const runParent = runRootParent()
    mkdirSync(runParent, { recursive: true })
    // Native providers create UUID socket paths under this actual runtime root.
    runDir = mkdtempSync(join(runParent, RUN_ROOT_PREFIX))
    // Above every working directory of the run, so an agent that reads instruction files above its own fails its test.
    writeAncestorInstructionSentinels(runDir)
    // Copy the binaries before another Task pipeline can replace the root build.
    const binary = copyRunBinary(join(projectRoot, LEAPMUX_BINARY_NAME), runDir)
    const computerBinary = copyRunComputerBinary(join(projectRoot, LEAPMUX_COMPUTER_BINARY_NAME), runDir)
    const outputFileDir = join(outputRoot, 'runs', `e2e-${basename(runDir).slice(RUN_ROOT_PREFIX.length)}`)
    mkdirSync(outputFileDir, { recursive: true })
    let failedFilesList: string | undefined
    if (failedFiles) {
      failedFilesList = join(outputFileDir, 'failed-files.txt')
      writeFileSync(failedFilesList, failedFiles.testList, { flag: 'wx' })
      process.stdout.write(`E2E --failed-files: ${failedFiles.files.length} ${failedFiles.files.length === 1
        ? 'file'
        : 'files'} from ${failedFiles.report}\n`)
    }
    const runSerial = async (setupSource?: string): Promise<number> => {
      runDirs.push(runDir)
      const qualificationReport = !options.inspectOnly && artifactEngines.length > 0
        ? join(outputFileDir, 'report.json')
        : undefined
      const reporters = qualificationReport === undefined
        ? undefined
        : [
            ...new Set([
              ...(options.reporters ?? 'list').split(','),
              'json',
            ]),
          ].join(',')
      const serialEnv: NodeJS.ProcessEnv = {
        ...privateRunEnvironment(env, { runDir, runRoot: runDir, computerBinary, setupSource }),
        LEAPMUX_E2E_OUTPUT_FILE_DIR: outputFileDir,
        ...(qualificationReport === undefined
          ? {}
          : { PLAYWRIGHT_JSON_OUTPUT_FILE: qualificationReport }),
        // The Playwright CLI gives --last-failed-file precedence over this environment value.
        PLAYWRIGHT_LAST_RUN_OUTPUT_FILE: env.PLAYWRIGHT_LAST_RUN_OUTPUT_FILE || parentLastRun,
      }
      const code = await command('node', [
        playwrightCli,
        'test',
        '--workers=1',
        '--retries=0',
        ...serialRunArgs(options.playwrightArgs, join(outputFileDir, 'test-results'), failedFilesList, reporters),
      ], { cwd, env: serialEnv }, {
        logPath: join(outputFileDir, 'console.log'),
      })
      process.stdout.write(`E2E artifacts: ${outputFileDir}\n`)
      if (interrupted || qualificationReport === undefined)
        return interrupted || code
      const reportText = readOptionalStateFile(qualificationReport)
      if (reportText === undefined)
        return code || missingQualificationTests('Playwright wrote no qualification report.')
      const requestedReport = mergedJsonDestination(process.env, cwd, outputFileDir)
      if (requestedReport !== qualificationReport)
        writeFileAtomically(requestedReport, reportText)
      else if (options.reporters?.split(',').includes('json'))
        process.stdout.write(`${reportText}\n`)
      return code || verifyArtifactQualification(JSON.parse(reportText), artifactEngines)
    }
    if (options.inspectOnly)
      return runSerial()

    // Playwright writes its last-run result back to the file that it reads.
    // Each child therefore reads a private copy of one snapshot, and only the merge writes the caller's state.
    let lastFailedSnapshot: string | undefined
    if (lastFailed) {
      lastFailedSnapshot = join(outputFileDir, 'last-failed.json')
      writeFileSync(lastFailedSnapshot, lastFailed.content, { flag: 'wx' })
    }
    const filters = shardSelectionArgs(options.playwrightArgs)
    const selection: ChildSelection = {
      filters,
      ...(lastFailedSnapshot === undefined
        ? {}
        : { lastFailedFile: lastFailedSnapshot }),
      ...(failedFilesList === undefined
        ? {}
        : { testList: failedFilesList }),
    }
    const discover = async (name: string, shard?: StaticShard): Promise<E2EDiscoveredTestCoverage | number> => {
      const directory = join(outputFileDir, name)
      mkdirSync(directory)
      const discoveryEnv = shardReporterEnvironment(env, directory)
      const code = await command('node', [
        playwrightCli,
        'test',
        ...(shard === undefined
          ? []
          : [`--shard=${shard.index}/${shard.total}`]),
        ...discoveryRunArgs(selection),
      ], { cwd, env: discoveryEnv }, {
        logPath: join(directory, 'console.log'),
        label: name,
      })
      if (code !== 0 || interrupted)
        return interrupted || code
      return readDiscoveredTestCoverage(discoveryEnv.PLAYWRIGHT_JSON_OUTPUT_FILE!)
    }
    const coverage = await discover('discovery')
    if (typeof coverage === 'number')
      return coverage
    const missingEngines = artifactEngines.filter(engine => !coverage.cases.some(test => test.projectName.toLowerCase() === `artifact-${engine}`))
    if (missingEngines.length > 0)
      return missingQualificationTests(`No tests selected for ${missingEngines.join(', ')}.`)

    const setupFiles = new Set(coverage.setupFixtureFiles)
    let setupSource: string | undefined
    if (setupFiles.size > 0) {
      const fixtureDir = join(runDir, 'tagged')
      mkdirSync(fixtureDir, { mode: 0o700 })
      setupSource = join(fixtureDir, LEAPMUX_BINARY_NAME)
      const code = await command(resolveTaskBin(), ['build-setup-e2e', `SETUP_E2E_BINARY=${setupSource}`], { cwd: projectRoot, env })
      if (interrupted || code !== 0)
        return interrupted || code
    }
    if (options.serial)
      return runSerial(setupSource)
    if (failedFiles) {
      const discovered = new Set(coverage.files)
      const absent = failedFiles.files.filter(file => !discovered.has(file))
      if (absent.length)
        process.stderr.write(`Warning: these failed files from ${failedFiles.report} select no test now: ${absent.join(', ')}\n`)
    }
    if (coverage.files.length === 0) {
      return finishWithoutTests(options.passWithNoTests, lastFailed
        ? `No selected E2E test matches a failed test in ${lastRunState}.`
        : 'No selected E2E test files exist.')
    }
    const history = readDurationHistory(historyPath)
    const plan = planShards({
      coverage,
      workers: options.workers,
      balance: options.balance,
      history,
      callerTestList: options.testList,
    })
    process.stdout.write(formatShardPlan(plan, historyPath))
    const total = plan.kind === 'static'
      ? plan.total
      : plan.shards.length
    const staticSetupShards = new Set<number>()
    if (plan.kind === 'static' && setupSource !== undefined) {
      // Let Playwright assign cases to static shards, with the same selection
      // and shard arguments that each test process receives.
      const shards = await Promise.all(Array.from({ length: total }, (_, offset) => {
        const index = offset + 1
        return discover(`discovery-shard-${index}`, { index, total })
      }))
      for (const [offset, result] of shards.entries()) {
        if (typeof result === 'number')
          return result
        if (result.setupFixtureFiles.length > 0)
          staticSetupShards.add(offset + 1)
      }
    }
    const artifacts: string[] = []
    const commands: Promise<number>[] = []
    for (let index = 1; index <= total; index++) {
      if (interrupted)
        break
      const shardDir = join(runDir, String(index))
      const shardArtifacts = join(outputFileDir, `shard-${index}`)
      mkdirSync(shardDir)
      runDirs.push(shardDir)
      mkdirSync(shardArtifacts)
      copyRunBinary(binary, shardDir)
      const shardComputerBinary = copyRunComputerBinary(computerBinary, shardDir)
      artifacts.push(shardArtifacts)
      let shardSelection: ChildSelection = {
        filters,
        ...(failedFilesList === undefined
          ? {}
          : { testList: failedFilesList }),
      }
      if (plan.kind === 'balanced') {
        // The shard's own list replaces the failed-file list: Playwright accepts one test list, and the shard's files are a subset.
        const testList = join(shardArtifacts, 'test-list.txt')
        writeFileSync(testList, testListContent(plan.shards[index - 1]!.files.map(file => file.file)), { flag: 'wx' })
        shardSelection = { filters, testList }
      }
      if (lastFailedSnapshot !== undefined) {
        // Playwright replaces this copy with the shard's own result when the shard ends.
        const lastFailedFile = join(shardArtifacts, 'last-run.json')
        copyFileSync(lastFailedSnapshot, lastFailedFile, constants.COPYFILE_EXCL)
        shardSelection = { ...shardSelection, lastFailedFile }
      }
      const useSetupFixture = plan.kind === 'balanced'
        ? plan.shards[index - 1]!.files.some(file => setupFiles.has(file.file))
        : staticSetupShards.has(index)
      const testEnv = shardReporterEnvironment(privateRunEnvironment(env, {
        runDir: shardDir,
        runRoot: runDir,
        computerBinary: shardComputerBinary,
        setupSource: useSetupFixture
          ? setupSource
          : undefined,
      }), shardArtifacts)
      const shardArgs = shardRunArgs(shardSelection, plan.kind === 'static'
        ? { index, total }
        : undefined)
      commands.push(command('node', [playwrightCli, 'test', ...shardArgs], { cwd, env: testEnv }, {
        logPath: join(shardArtifacts, 'console.log'),
        label: `shard ${index}/${total}`,
      }))
    }
    const results = await Promise.allSettled(commands)
    await stopping
    if (interrupted)
      return interrupted
    const failures = results.flatMap(result => result.status === 'rejected'
      ? [result.reason]
      : [])
    if (failures.length)
      throw new AggregateError(failures, 'One or more E2E shard processes failed to run.')
    const code = results.find(result => result.status === 'fulfilled' && result.value !== 0)
    const reports = join(outputFileDir, 'combined-blobs')
    collectShardBlobs(artifacts, reports)
    const mergedEnv = shardReporterEnvironment(env, outputFileDir)
    mergedEnv.PLAYWRIGHT_JSON_OUTPUT_FILE = mergedJsonDestination(process.env, cwd, outputFileDir)
    mergedEnv.PLAYWRIGHT_BLOB_OUTPUT_DIR = join(outputFileDir, 'merged-blob-report')
    mergedEnv.PLAYWRIGHT_LAST_RUN_OUTPUT_FILE = lastRunState
    const reporters = [
      ...new Set([
        ...(options.reporters ?? 'list').split(','),
        'json',
        lastRunReporter,
      ]),
    ].join(',')
    const mergeCode = await command('node', [
      playwrightCli,
      'merge-reports',
      `--reporter=${reporters}`,
      reports,
    ], { cwd, env: mergedEnv })
    if (interrupted || mergeCode !== 0)
      return interrupted || mergeCode
    const mergedReportPath = mergedEnv.PLAYWRIGHT_JSON_OUTPUT_FILE
    const mergedText = readFileSync(mergedReportPath, 'utf8')
    const merged: unknown = JSON.parse(mergedText)
    recordDurationHistory(historyPath, merged)
    assertMergedTestCoverage(merged, coverage.cases)
    // Keep the last combined report at a fixed path for --failed-files, as the merge keeps the last-run state.
    // Save it only after the coverage check: a report that misses a selected case must not select the next rerun.
    writeFileAtomically(lastRunReport, mergedText)
    process.stdout.write(`E2E artifacts: ${outputFileDir}\n`)
    process.stdout.write(`E2E combined JSON report: ${mergedReportPath}\n`)
    if (options.reporters?.split(',').includes('json') && !process.env.PLAYWRIGHT_JSON_OUTPUT_FILE && !process.env.PLAYWRIGHT_JSON_OUTPUT_NAME)
      process.stdout.write(`${mergedText}\n`)
    if (code?.status === 'fulfilled')
      return code.value
    return artifactEngines.length > 0
      ? verifyArtifactQualification(merged, artifactEngines)
      : 0
  }

  const cleanup = async (): Promise<unknown[]> => {
    const failures: unknown[] = []
    const commands = [...owned]
    const stopped = await Promise.allSettled(commands.map(async command => command.stop()))
    const failedCommands = new Set<CommandProcess>()
    for (const [index, result] of stopped.entries()) {
      if (result.status === 'rejected') {
        failures.push(result.reason)
        failedCommands.add(commands[index]!)
      }
    }
    try {
      await stopping
    }
    catch (error) {
      failures.push(error)
    }
    const retained = new Set([...failedCommands].flatMap((command) => {
      const directory = directories.get(command)
      return directory
        ? [directory]
        : []
    }))
    // A recorded descendant can retain stdout after the command root exits.
    // Stop those descendants before waiting for the command's stream-close event.
    const descendantStops = await Promise.allSettled(runDirs.map(directory => stopTrackedProcesses(directory)))
    for (const [index, result] of descendantStops.entries()) {
      if (result.status === 'rejected') {
        failures.push(result.reason)
        retained.add(runDirs[index]!)
      }
    }
    const completed = await Promise.allSettled([...pending].flatMap(([result, owner]) => {
      const directory = owner
        ? directories.get(owner)
        : undefined
      return (owner && failedCommands.has(owner)) || (directory && retained.has(directory))
        ? []
        : [result]
    }))
    for (const result of completed) {
      if (result.status === 'rejected')
        failures.push(result.reason)
    }
    for (const directory of runDirs) {
      if (retained.has(directory))
        continue
      try {
        removeTree(directory)
      }
      catch (error) {
        failures.push(error)
      }
    }
    if (runDir && failures.length === 0) {
      try {
        removeTree(runDir)
      }
      catch (error) {
        failures.push(error)
      }
    }
    return failures
  }

  try {
    const outcome = await operation().then(
      code => ({ status: 'completed' as const, code }),
      (error: unknown) => ({ status: 'failed' as const, error }),
    )
    const cleanupFailures = await cleanup()
    if (cleanupFailures.length) {
      const failures = distinctFailures([
        ...(outcome.status === 'failed'
          ? [outcome.error]
          : []),
        ...cleanupFailures,
      ])
      throw new AggregateError(failures, 'Test cleanup failed')
    }
    if (outcome.status === 'failed')
      throw outcome.error
    return interrupted || outcome.code
  }
  finally {
    process.off('SIGINT', interrupt)
    process.off('SIGTERM', terminate)
  }
}

function verifyArtifactQualification(report: unknown, engines: readonly string[]): number {
  const successful = successfulReportProjects(report)
  const missing = engines.filter(engine => !successful.has(`artifact-${engine}`))
  return missing.length === 0
    ? 0
    : missingQualificationTests(`No successful tests for ${missing.join(', ')}.`)
}

function missingQualificationTests(reason: string): number {
  process.stderr.write(`Artifact preview browser qualification requires at least one test per selected engine. ${reason}\n`)
  return 1
}

function selectedArtifactEngines(projects: readonly string[] | undefined, enabled: boolean) {
  const engines = ['firefox', 'webkit']
  if (projects === undefined) {
    return enabled
      ? engines
      : []
  }
  // Playwright's project filters match case-insensitively and use only '*' as a wildcard.
  const patterns = projects.map(project => new RegExp(`^${project.split('*').map(escapeRegExp).join('.*')}$`, 'iu'))
  return engines.filter(engine => patterns.some(pattern => (enabled || !pattern.test('mock-chromium')) && pattern.test(`artifact-${engine}`)))
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    process.exitCode = await runE2E(process.argv.slice(2))
  }
  catch (error) {
    console.error(error)
    process.exitCode = 1
  }
}
