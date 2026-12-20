import { Buffer } from 'node:buffer'
import { copyFileSync, existsSync, readFileSync, realpathSync, symlinkSync, writeFileSync } from 'node:fs'
import { basename, delimiter, join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI, runCLIBinary, runCLIText } from './helpers/cli'
import { withNativeWorker } from './helpers/nativeWorker'
import { createTestDirectory } from './helpers/runDirectory'
import { addWorktree, commitFile, git, initGitRepo } from './helpers/worktree'

test('preserves binary streams and refuses accidental replacement', async ({ leapmuxServer }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const dir = realpathSync(createTestDirectory('transfers-'))
  const input = Buffer.from([0, 255, 13, 10, 37, 128])
  const file = join(dir, 'remote')
  const flags = ['--worker', leapmuxServer.workerId]
  const upload = await runCLIBinary(cli, ['file', 'put', ...flags, '-', file], input)
  expect(upload.code, upload.stderr.toString()).toBe(0)
  expect(readFileSync(file)).toEqual(input)
  expect((await runCLIBinary(cli, ['file', 'put', ...flags, '-', file], Buffer.from('replace'))).code).toBe(5)
  const downloaded = await runCLIBinary(cli, ['file', 'get', ...flags, file, '-'])
  expect(downloaded.code, downloaded.stderr.toString()).toBe(0)
  expect(downloaded.stdout).toEqual(input)
  await runCLI(cli, [
    'file',
    'get',
    ...flags,
    file,
    join(dir, 'copy'),
  ])
  expect(readFileSync(join(dir, 'copy'))).toEqual(input)
  const receipt = join(dir, 'status')
  const result = await runCLIBinary(cli, [
    'worker',
    'exec',
    leapmuxServer.workerId,
    '--status-file',
    receipt,
    '--stdin',
    '--',
    process.execPath,
    '-e',
    'process.stdin.pipe(process.stdout); process.stderr.write(Buffer.from([255,0])); process.exitCode=7',
  ], input)
  expect(result.code, result.stderr.toString()).toBe(7)
  expect(result.stdout).toEqual(input)
  expect(result.stderr).toEqual(Buffer.from([255, 0]))
  expect(JSON.parse(readFileSync(receipt, 'utf8')).data).toMatchObject({
    origin: 'child',
    exit_code: 7,
    message: expect.stringContaining('observed descendants'),
  })
})

test('verifies reviewed bytes on a second Worker while the source moves', async ({ leapmuxServer }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const dir = realpathSync(createTestDirectory('integration-'))
  const repo = join(dir, 'repo')
  initGitRepo(repo)
  git(repo, ['config', 'core.autocrlf', 'false'])
  commitFile(repo, 'shared', 'one\ntwo\nthree\n', 'base')
  const a = addWorktree(repo, dir, 'api', 'api')
  const b = addWorktree(repo, dir, 'cli', 'cli')
  commitFile(a, 'shared', 'api\ntwo\nthree\n', 'api')
  writeFileSync(join(b, 'shared'), 'one\ntwo\ncli\n')
  writeFileSync(join(b, '.env'), 'private')
  const source = ['--worker', leapmuxServer.workerId]
  const inputs = [
    ...source,
    '--dir',
    repo,
    '--base',
    'main',
    'branch:api',
    'branch:cli',
  ]
  const overlap = await runCLI(cli, [
    'worktree',
    'overlap',
    ...inputs,
    '--check-merge',
  ]) as { paths: Record<string, string[]>, merges: Array<{ state: string }> }
  expect(overlap.paths.shared).toHaveLength(2)
  expect(overlap.merges[0]?.state).toBe('clean')
  const snapshot = await runCLI(cli, [
    'worktree',
    'preview',
    ...inputs,
    '--working',
  ]) as { id: string, candidate: string }
  expect(snapshot.id).toBeTruthy()
  const inspect = async () => await runCLI(cli, [
    'worktree',
    'status',
    snapshot.id,
    ...source,
    '--files',
  ]) as { freshness: string, files: Array<{ path: string }> }
  expect((await inspect()).freshness).toBe('current')
  writeFileSync(join(b, 'shared'), 'edited after capture')
  const stale = await inspect()
  expect(stale.freshness).toBe('stale')
  expect(stale.files.map(f => f.path)).not.toContain('.env')
  const marker = join(dir, 'execution-marker')
  await withNativeWorker(leapmuxServer, {
    dataDirPrefix: 'verify-target',
    workerName: 'integration-target',
    env: { VERIFY_WORKER_MARKER: 'only-on-target' },
  }, async ({ workerId }) => {
    const check = [
      'const fs = require("node:fs")',
      'fs.writeFileSync(process.argv[2], process.env.VERIFY_WORKER_MARKER ?? "")',
      'const head = require("node:child_process").execFileSync("git", ["rev-parse", "HEAD"]).toString().trim()',
      'if (head !== process.argv[1] || process.env.VERIFY_WORKER_MARKER !== "only-on-target") process.exit(2)',
      'if (fs.existsSync(".env") || fs.readFileSync("shared", "utf8") !== "api\\ntwo\\ncli\\n") process.exit(3)',
      'fs.writeFileSync("created-in-isolation", "ok")',
    ].join(';')
    const args = [
      'wt',
      'verify',
      ...source,
      '--snapshot',
      snapshot.id,
      '--on',
      workerId,
    ]
    const program = [
      '--',
      process.execPath,
      '-e',
      check,
      snapshot.candidate,
      marker,
    ]
    const refused = await runCLIText(cli, [
      ...args,
      ...program,
    ], { allowNonZero: true })
    expect(refused.code, refused.stderr).toBe(5)
    expect(existsSync(marker)).toBe(false)
    const result = await runCLI(cli, [
      ...args,
      '--allow-transfer',
      ...program,
    ]) as { outcome: string, freshness: string, results: Record<string, { cleanup: string, detail?: string }> }
    expect(result.outcome).toBe('passed')
    expect(result.freshness).toBe('stale')
    expect(result.results[workerId]?.cleanup).toBe('complete')
    if (process.platform !== 'win32')
      expect(result.results[workerId]?.detail).toContain('observed descendants')
    expect(readFileSync(marker, 'utf8')).toBe('only-on-target')
  })
  expect(git(repo, ['status', '--porcelain'])).toBe('')
  expect(readFileSync(join(b, 'shared'), 'utf8')).toBe('edited after capture')
})

test('cancels a detached verification and forgets the run after cleanup', async ({ leapmuxServer }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = realpathSync(createTestDirectory('cancel-verification-'))
  initGitRepo(repo)
  commitFile(repo, 'tracked', 'candidate', 'base')
  const source = ['--worker', leapmuxServer.workerId]
  const run = await runCLI(cli, [
    'worktree',
    'verify',
    ...source,
    '--dir',
    repo,
    '--base',
    'main',
    'branch:main',
    '--detach',
    '--',
    process.execPath,
    '-e',
    'require("node:fs").watch(".")',
  ]) as { run_id: string }
  const args = [run.run_id, ...source]
  const status = () => runCLI(cli, ['worktree', 'status', ...args])
  await expect(status()).resolves.toMatchObject({ outcome: 'running' })
  await expect(runCLI(cli, ['worktree', 'forget', ...args])).rejects.toMatchObject({ code: 'conflict' })
  await expect(runCLI(cli, ['worktree', 'cancel', ...args])).resolves.toMatchObject({ outcome: 'cancellation_acknowledged' })
  await expect.poll(status).toMatchObject({
    results: {
      [leapmuxServer.workerId]: { state: 'cancelled', cleanup: 'complete' },
    },
  })
  await expect(runCLI(cli, ['worktree', 'forget', ...args])).resolves.toEqual({ forgotten: run.run_id })
  await expect(status()).rejects.toMatchObject({ code: 'not_found' })
})

test('reuses the run when only one Worker launches the command', async ({ leapmuxServer }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const dir = realpathSync(createTestDirectory('partial-verification-'))
  const repo = join(dir, 'repo')
  initGitRepo(repo)
  commitFile(repo, 'tracked', 'candidate', 'base')
  const source = ['--worker', leapmuxServer.workerId]
  const snapshot = await runCLI(cli, [
    'wt',
    'preview',
    ...source,
    '--dir',
    repo,
    '--base',
    'main',
    'branch:main',
  ]) as { id: string }

  const marker = join(dir, 'launches')
  const executable = `verification-test-node-${basename(dir)}`
  if (process.platform === 'win32')
    copyFileSync(process.execPath, join(dir, `${executable}.exe`))
  else
    symlinkSync(process.execPath, join(dir, executable))

  await withNativeWorker(leapmuxServer, {
    dataDirPrefix: 'verify-accepts',
    workerName: 'verify-accepts',
    env: {
      PATH: [dir, leapmuxServer.agentEnv.PATH ?? process.env.PATH ?? ''].join(delimiter),
      VERIFY_WORKER_MARKER: 'accepted',
    },
  }, async ({ workerId: acceptingWorker }) => {
    const args = [
      '--json',
      'wt',
      'verify',
      ...source,
      '--snapshot',
      snapshot.id,
      '--request-id',
      basename(dir),
      '--allow-transfer',
      '--on',
      acceptingWorker,
    ]
    const program = [
      '--',
      executable,
      '-e',
      'require("node:fs").appendFileSync(process.argv[1], process.env.VERIFY_WORKER_MARKER + "\\n")',
      marker,
    ]
    const checkRun = async (refusingWorker: string) => {
      const result = await runCLIText(cli, [
        ...args,
        '--on',
        refusingWorker,
        ...program,
      ], { allowNonZero: true })
      expect(result.code, `${result.stderr}\n${result.stdout}`).toBe(1)
      const { data } = JSON.parse(result.stdout) as {
        data: { run_id: string, results: Record<string, { state: string, detail?: string, exit_code?: number }> }
      }
      expect(data.run_id).toMatch(/^r_/)
      expect(data.results[acceptingWorker]?.state).toBe('passed')
      const refused = data.results[refusingWorker]
      expect(refused?.state).toBe('failed')
      expect(refused?.detail).toContain(executable)
      expect(refused?.exit_code).toBeUndefined()
      expect(readFileSync(marker, 'utf8')).toBe('accepted\n')
      return data.run_id
    }

    let replay!: () => Promise<void>
    await withNativeWorker(leapmuxServer, {
      dataDirPrefix: 'verify-refuses',
      workerName: 'verify-refuses',
      env: { VERIFY_WORKER_MARKER: 'refused' },
    }, async ({ workerId }) => {
      const runID = await checkRun(workerId)
      replay = async () => expect(await checkRun(workerId)).toBe(runID)
    })
    // The target no longer accepts connections after its Worker fixture exits.
    await replay()
  })
})
