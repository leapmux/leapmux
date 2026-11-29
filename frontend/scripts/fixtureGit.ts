import { execFileSync } from 'node:child_process'
import process from 'node:process'

/**
 * The git commands that build the fixture repositories of the site media generator
 * (generate-site-screenshots.ts). The terminal of several screenshots prints the hashes of the
 * fixture commits, so each commit must get the same hash in each run.
 */

/** The author and the committer of every fixture commit. */
export const FIXTURE_AUTHOR = { name: 'Alex Rivera', email: 'alex@acme.dev' } as const

/** The date of every fixture commit. */
export const FIXTURE_COMMIT_DATE = '2026-01-15T09:00:00+00:00'

/**
 * Run one git command in `cwd` as the fixture author, with the fixture date and no signature.
 * With fixed content, each commit then has the same hash in each run.
 *
 * The developer who runs the generator can sign every commit by default (`commit.gpgsign`). A
 * signature holds its own time, so a signed fixture commit would get another hash in each run. A
 * `-c` option turns signing off for this one command, and it leaves every `GIT_CONFIG_*` variable
 * of the environment as it is.
 */
export function fixtureGit(cwd: string, ...args: string[]): void {
  execFileSync('git', ['-c', 'commit.gpgsign=false', ...args], {
    cwd,
    stdio: 'pipe',
    env: {
      ...process.env,
      GIT_AUTHOR_NAME: FIXTURE_AUTHOR.name,
      GIT_AUTHOR_EMAIL: FIXTURE_AUTHOR.email,
      GIT_AUTHOR_DATE: FIXTURE_COMMIT_DATE,
      GIT_COMMITTER_NAME: FIXTURE_AUTHOR.name,
      GIT_COMMITTER_EMAIL: FIXTURE_AUTHOR.email,
      GIT_COMMITTER_DATE: FIXTURE_COMMIT_DATE,
    },
  })
}
