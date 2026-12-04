import { execFile } from 'node:child_process'
import { createHash } from 'node:crypto'
import { mkdirSync, realpathSync } from 'node:fs'
import { delimiter, join } from 'node:path'
import process from 'node:process'
import { promisify } from 'node:util'
import { isInsideDirectory } from './runRoot'

const execute = promisify(execFile)
export const SETUP_BINARY_ENV = 'LEAPMUX_E2E_SETUP_BINARY'

/** Keep account state, shell configuration and writable targets inside the disposable run. */
export function setupFixtureEnvironment(runRoot: string, home: string, name: string, dataDir: string, base: NodeJS.ProcessEnv): Record<string, string> {
  for (const path of [home, dataDir]) {
    if (!isInsideDirectory(path, runRoot) || path === runRoot)
      throw new Error('The setup fixture requires a private directory below the E2E run root.')
  }
  mkdirSync(home, { recursive: true, mode: 0o700 })
  const canonicalHome = realpathSync.native(home)
  const bin = process.platform === 'win32'
    ? join(canonicalHome, 'localdata', 'LeapMux', 'bin')
    : join(canonicalHome, '.local', 'bin')
  const env = {
    HOME: canonicalHome,
    USERPROFILE: canonicalHome,
    LOCALAPPDATA: join(canonicalHome, 'localdata'),
    APPDATA: join(canonicalHome, 'roaming'),
    XDG_CONFIG_HOME: join(canonicalHome, '.config'),
    XDG_DATA_HOME: join(canonicalHome, '.local', 'share'),
    XDG_STATE_HOME: join(canonicalHome, '.local', 'state'),
    ZDOTDIR: canonicalHome,
    CLAUDE_CONFIG_DIR: base.CLAUDE_CONFIG_DIR || join(canonicalHome, '.claude'),
    BASH_COMPLETION_USER_DIR: join(canonicalHome, '.local', 'share', 'bash-completion'),
    LEAPMUX_DEFAULT_SHELL: base.LEAPMUX_DEFAULT_SHELL ?? (process.platform === 'win32'
      ? 'pwsh'
      : 'zsh'),
    LEAPMUX_SETUP_TEST_ROOT: realpathSync.native(runRoot),
    LEAPMUX_SETUP_TEST_HOME: canonicalHome,
    LEAPMUX_SETUP_TEST_ACCOUNT: name,
    LEAPMUX_SETUP_TEST_DATA_DIR: dataDir,
    PATH: [bin, base.PATH ?? process.env.PATH ?? ''].join(delimiter),
  }
  for (const path of [
    bin,
    env.CLAUDE_CONFIG_DIR,
    env.XDG_CONFIG_HOME,
    env.XDG_DATA_HOME,
    env.LOCALAPPDATA,
    env.APPDATA,
    join(home, 'Documents'),
    join(home, 'system', 'bin'),
  ]) {
    if (!isInsideDirectory(path, runRoot))
      throw new Error('A setup fixture target resolves outside the E2E run.')
    mkdirSync(path, { recursive: true, mode: 0o700 })
  }
  return env
}

/** A standalone Worker keeps the same fixture account when it restarts. */
export function setupWorkerFixtureEnvironment(runRoot: string, dataDir: string, base: NodeJS.ProcessEnv): Record<string, string> {
  const home = join(dataDir, 'home')
  const account = createHash('sha256').update(dataDir).digest('hex')
  return setupFixtureEnvironment(runRoot, home, account, dataDir, {
    ...base,
    CLAUDE_CONFIG_DIR: join(home, '.claude'),
  })
}

export async function verifyFixtureRoots(binary: string, runRoot: string, environment: NodeJS.ProcessEnv): Promise<void> {
  if (!isInsideDirectory(binary, runRoot))
    throw new Error('The setup fixture binary must belong to this E2E run.')
  const { stdout } = await execute(binary, ['__setup-fixture-roots'], { env: environment, encoding: 'utf8' })
  const paths: unknown = JSON.parse(stdout)
  if (!Array.isArray(paths) || paths.length === 0 || paths.some(p => typeof p !== 'string' || !isInsideDirectory(p, runRoot)))
    throw new Error('The setup fixture reported an unsafe or empty set of destinations.')
}
