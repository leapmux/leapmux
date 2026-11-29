import { execFileSync } from 'node:child_process'
import { devNull } from 'node:os'
import process from 'node:process'
import { deleteRepositoryGitEnv } from './gitRepositoryEnv'

/**
 * The git commands that build the fixture repositories of the site media generators
 * (generate-site-media.ts and generate-site-cli-cast.ts). The terminal of several screenshots
 * prints the hashes of the fixture commits, so each commit must get the same hash in each run.
 */

/** The author and the committer of every fixture commit. */
export const FIXTURE_AUTHOR = { name: 'Alex Rivera', email: 'alex@acme.dev' } as const

/** The date of every fixture commit. */
export const FIXTURE_COMMIT_DATE = '2026-01-15T09:00:00+00:00'

/**
 * Run one git command in `cwd` as the fixture author, with the fixture date, and with nothing of the
 * machine of the developer who runs the generator. With fixed content, each commit then has the same
 * hash in each run. The command turns these off:
 *
 * - The global and the system configuration (`GIT_CONFIG_GLOBAL`, `GIT_CONFIG_NOSYSTEM`). Either one
 *   can sign each commit, set `i18n.commitEncoding`, or state a hook (`hook.<name>.command`) that
 *   `core.hooksPath` does not turn off.
 * - The default ignore and attributes files under `$XDG_CONFIG_HOME/git/`, which git reads with no
 *   configuration (`core.excludesFile`, `core.attributesFile`).
 * - The hooks that initGitRepo copies from the `init.templateDir` of the developer, such as a
 *   Change-Id `commit-msg` hook (`core.hooksPath`).
 * - A signature, which holds its own time (`commit.gpgsign`).
 * - `GIT_DIR` and the other variables that point git at another repository (gitRepositoryEnv.ts).
 *
 * A setting that `GIT_CONFIG_COUNT` states still applies. initGitRepo creates each repository with
 * the configuration of the developer, so a setting such as `init.defaultObjectFormat` still changes
 * every hash.
 */
export function fixtureGit(cwd: string, ...args: string[]): void {
  execFileSync('git', [
    '-c',
    'commit.gpgsign=false',
    '-c',
    `core.hooksPath=${devNull}`,
    '-c',
    `core.excludesFile=${devNull}`,
    '-c',
    `core.attributesFile=${devNull}`,
    ...args,
  ], {
    cwd,
    stdio: 'pipe',
    env: deleteRepositoryGitEnv({
      ...process.env,
      GIT_CONFIG_GLOBAL: devNull,
      GIT_CONFIG_NOSYSTEM: '1',
      GIT_AUTHOR_NAME: FIXTURE_AUTHOR.name,
      GIT_AUTHOR_EMAIL: FIXTURE_AUTHOR.email,
      GIT_AUTHOR_DATE: FIXTURE_COMMIT_DATE,
      GIT_COMMITTER_NAME: FIXTURE_AUTHOR.name,
      GIT_COMMITTER_EMAIL: FIXTURE_AUTHOR.email,
      GIT_COMMITTER_DATE: FIXTURE_COMMIT_DATE,
    }),
  })
}
