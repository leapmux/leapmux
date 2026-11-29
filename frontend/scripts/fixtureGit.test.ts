import { execFileSync, spawnSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join, sep } from 'node:path'
import process from 'node:process'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { quotePosixShellArgument } from '../tests/e2e/helpers/shellArguments'
import { FIXTURE_AUTHOR, FIXTURE_COMMIT_DATE, fixtureGit } from './fixtureGit'

const scratch: string[] = []

function scratchDirectory(prefix: string): string {
  const directory = mkdtempSync(join(tmpdir(), prefix))
  scratch.push(directory)
  return directory
}

/** Run git with the environment of the test, which the stubs below change. */
function git(cwd: string, ...args: string[]): string {
  return execFileSync('git', args, {
    cwd,
    encoding: 'utf8',
    stdio: 'pipe',
    env: process.env,
  }).trim()
}

/**
 * A new repository on `main`, with the settings that keep a second writer out of `.git`, as
 * tests/e2e/helpers/worktree.ts pins them.
 */
function newRepository(): string {
  const directory = scratchDirectory('fixture-git-repo-')
  git(directory, '-c', 'core.fsmonitor=false', 'init', '--quiet', '--initial-branch=main')
  const pinned: ReadonlyArray<readonly [string, string]> = [
    ['core.fsmonitor', 'false'],
    ['gc.auto', '0'],
    ['maintenance.auto', 'false'],
  ]
  for (const [key, value] of pinned)
    git(directory, 'config', key, value)
  return directory
}

/** Commit one file as the generator commits its first fixture, and return the hash. */
function commitScaffold(directory: string): string {
  writeFileSync(join(directory, 'README.md'), '# payments-api\n')
  fixtureGit(directory, 'add', '.')
  fixtureGit(directory, 'commit', '--quiet', '-m', 'chore: scaffold payments-api module and docs')
  return git(directory, 'rev-parse', 'HEAD')
}

const hookTrailer = 'Developer hook ran'
const developerHook = `#!/bin/sh\nprintf '%s\\n' '${hookTrailer}' >> "$1"\n`

function expectPlainGitRunsTheHook(directory: string): void {
  const relativeMessage = '.git/test-commit-message'
  const message = join(directory, relativeMessage)
  writeFileSync(message, 'Commit message\n')
  git(directory, 'hook', 'run', 'commit-msg', '--', relativeMessage)
  expect(readFileSync(message, 'utf8')).toContain(hookTrailer)
}

beforeEach(() => {
  // A global configuration that signs every commit, as the machine of a developer can, with a
  // signing program that always fails. A signature that the fixture does not turn off therefore
  // fails the commit, and the test sees it.
  const config = join(scratchDirectory('fixture-git-home-'), 'gitconfig')
  writeFileSync(config, '[commit]\n\tgpgsign = true\n[gpg]\n\tprogram = false\n')
  vi.stubEnv('GIT_CONFIG_GLOBAL', config)
  vi.stubEnv('GIT_CONFIG_NOSYSTEM', '1')
})

afterEach(() => {
  vi.unstubAllEnvs()
  for (const directory of scratch.splice(0))
    rmSync(directory, { recursive: true, force: true })
})

describe('fixtureGit', () => {
  it('commits as the fixture author, on the fixture date, with no signature', () => {
    const directory = newRepository()
    commitScaffold(directory)
    const commit = git(directory, 'cat-file', '-p', 'HEAD')
    const seconds = Date.parse(FIXTURE_COMMIT_DATE) / 1000
    expect(commit).toContain(`author ${FIXTURE_AUTHOR.name} <${FIXTURE_AUTHOR.email}> ${seconds} +0000`)
    expect(commit).toContain(`committer ${FIXTURE_AUTHOR.name} <${FIXTURE_AUTHOR.email}> ${seconds} +0000`)
    expect(commit).not.toContain('gpgsig')
  })

  it('gives the same commit the same hash in two repositories', () => {
    const first = newRepository()
    const second = newRepository()
    expect(commitScaffold(first)).toBe(commitScaffold(second))
    // A second commit on top keeps the two histories equal.
    for (const directory of [first, second]) {
      writeFileSync(join(directory, 'go.mod'), 'module acme.dev/payments\n')
      fixtureGit(directory, 'add', '.')
      fixtureGit(directory, 'commit', '--quiet', '-m', 'feat(retry): add exponential backoff helper')
    }
    expect(git(first, 'rev-parse', 'HEAD')).toBe(git(second, 'rev-parse', 'HEAD'))
  })

  it('fails a plain commit, because the global configuration of the test signs every commit', () => {
    // Without this check, the tests above would also pass on a machine that signs nothing.
    const directory = newRepository()
    writeFileSync(join(directory, 'README.md'), '# payments-api\n')
    git(directory, 'add', '.')
    const plainCommit = () => execFileSync('git', ['commit', '--quiet', '-m', 'plain'], {
      cwd: directory,
      stdio: 'pipe',
      env: {
        ...process.env,
        GIT_AUTHOR_NAME: FIXTURE_AUTHOR.name,
        GIT_AUTHOR_EMAIL: FIXTURE_AUTHOR.email,
        GIT_COMMITTER_NAME: FIXTURE_AUTHOR.name,
        GIT_COMMITTER_EMAIL: FIXTURE_AUTHOR.email,
      },
    })
    expect(plainCommit).toThrow(/sign/)
  })

  it('keeps the git settings that the environment states', () => {
    // A command-line setting in GIT_CONFIG_COUNT and GIT_CONFIG_KEY_<n> must still apply. The
    // encoding is a setting that the commit object records, so the test can see it.
    vi.stubEnv('GIT_CONFIG_COUNT', '1')
    vi.stubEnv('GIT_CONFIG_KEY_0', 'i18n.commitEncoding')
    vi.stubEnv('GIT_CONFIG_VALUE_0', 'ISO-8859-1')
    const directory = newRepository()
    commitScaffold(directory)
    expect(git(directory, 'cat-file', '-p', 'HEAD')).toContain('encoding ISO-8859-1')
  })

  it('ignores a global hook in a path with backslashes and spaces', () => {
    const baseline = commitScaffold(newRepository())
    const hooks = join(scratchDirectory('fixture-git-hooks-'), 'hooks\\with spaces')
    mkdirSync(hooks, { recursive: true })
    writeFileSync(join(hooks, 'commit-msg'), developerHook, { mode: 0o755 })
    const config = join(scratchDirectory('fixture-git-home-'), 'gitconfig')
    git(hooks, 'config', '--file', config, 'core.hooksPath', hooks)
    vi.stubEnv('GIT_CONFIG_GLOBAL', config)
    const directory = newRepository()
    expectPlainGitRunsTheHook(directory)
    expect(commitScaffold(directory)).toBe(baseline)
  })

  it('ignores a hook installed in the fixture repository', () => {
    const baseline = commitScaffold(newRepository())
    const directory = newRepository()
    const hooks = join(directory, '.git', 'hooks')
    mkdirSync(hooks, { recursive: true })
    writeFileSync(join(hooks, 'commit-msg'), developerHook, { mode: 0o755 })
    expectPlainGitRunsTheHook(directory)
    expect(commitScaffold(directory)).toBe(baseline)
  })

  /** Whether this git runs a hook that the configuration states (`hook.<name>.command`, git 2.54 and later). */
  const runsConfiguredHooks = (() => {
    const result = spawnSync('git', [
      '-c',
      'hook.probe.command=true',
      '-c',
      'hook.probe.event=commit-msg',
      'hook',
      'list',
      'commit-msg',
    ], { encoding: 'utf8' })
    return result.status === 0 && result.stdout.includes('probe')
  })()

  it.skipIf(!runsConfiguredHooks)('ignores a hook that global configuration specifies as a command', () => {
    // A hook of the configuration, which core.hooksPath does not turn off.
    const baseline = commitScaffold(newRepository())
    const hooks = scratchDirectory('fixture-git-hooks-')
    const script = join(hooks, 'change id')
    writeFileSync(script, developerHook, { mode: 0o755 })
    const config = join(scratchDirectory('fixture-git-home-'), 'gitconfig')
    const command = quotePosixShellArgument(script.split(sep).join('/'))
    git(hooks, 'config', '--file', config, 'hook.change-id.command', command)
    git(hooks, 'config', '--file', config, 'hook.change-id.event', 'commit-msg')
    vi.stubEnv('GIT_CONFIG_GLOBAL', config)
    const directory = newRepository()
    expectPlainGitRunsTheHook(directory)
    expect(commitScaffold(directory)).toBe(baseline)
  })

  it('commits a file that the default ignore file of the developer lists', () => {
    // Git reads $XDG_CONFIG_HOME/git/ignore with no configuration at all.
    const xdg = scratchDirectory('fixture-git-xdg-')
    mkdirSync(join(xdg, 'git'))
    writeFileSync(join(xdg, 'git', 'ignore'), 'README.md\n')
    vi.stubEnv('XDG_CONFIG_HOME', xdg)
    const directory = newRepository()
    commitScaffold(directory)
    expect(git(directory, 'ls-files')).toBe('README.md')
  })

  it('ignores attributes from the default attributes file', () => {
    const xdg = scratchDirectory('fixture-git-xdg-')
    mkdirSync(join(xdg, 'git'))
    writeFileSync(join(xdg, 'git', 'attributes'), 'README.md text\n')
    vi.stubEnv('XDG_CONFIG_HOME', xdg)
    const directory = newRepository()
    const content = '# payments-api\r\n\r\nPayment service\r\n'
    writeFileSync(join(directory, 'README.md'), content)

    expect(git(directory, 'check-attr', 'text', '--', 'README.md')).toBe('README.md: text: set')
    fixtureGit(directory, 'add', 'README.md')
    expect(git(directory, 'show', ':README.md')).toBe(content.trim())
  })

  it('commits in its own directory although the environment points git at another repository', () => {
    // Git exports these variables to a hook, so a generator that a hook starts inherits them.
    const outer = newRepository()
    const inner = newRepository()
    writeFileSync(join(inner, 'README.md'), '# payments-api\n')
    vi.stubEnv('GIT_DIR', join(outer, '.git'))
    vi.stubEnv('GIT_WORK_TREE', outer)
    vi.stubEnv('GIT_INDEX_FILE', join(outer, '.git', 'index'))
    fixtureGit(inner, 'add', '.')
    fixtureGit(inner, 'commit', '--quiet', '-m', 'chore: scaffold payments-api module and docs')
    vi.unstubAllEnvs()
    expect(git(inner, 'log', '--format=%s')).toBe('chore: scaffold payments-api module and docs')
    expect(() => git(outer, 'rev-parse', '--verify', '--quiet', 'HEAD'), 'the outer repository has no commit').toThrow(/Command failed: git rev-parse --verify --quiet HEAD/)
  })

  it('fails for a git command that fails, so the generator stops', () => {
    const directory = newRepository()
    // Node states the failed command line in the error, in every locale, so the assertion also
    // sees that the command ran with signing turned off.
    expect(() => fixtureGit(directory, 'checkout', 'no-such-branch'))
      .toThrow(/Command failed: git -c commit\.gpgsign=false .* checkout no-such-branch/)
  })
})
