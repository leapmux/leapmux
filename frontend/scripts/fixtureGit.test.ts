import { execFileSync } from 'node:child_process'
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import process from 'node:process'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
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

  it('needs its own setting, because the global configuration of the test signs a plain commit', () => {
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

  it('fails for a git command that fails, so the generator stops', () => {
    const directory = newRepository()
    // Node states the failed command line in the error, in every locale, so the assertion also
    // sees that the command ran with signing turned off.
    expect(() => fixtureGit(directory, 'checkout', 'no-such-branch'))
      .toThrow(/Command failed: git -c commit\.gpgsign=false checkout no-such-branch/)
  })
})
