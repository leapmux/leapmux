import { execFile } from 'node:child_process'
import { createHash } from 'node:crypto'
import { constants, copyFileSync, existsSync, mkdirSync, realpathSync, writeFileSync } from 'node:fs'
import { delimiter, join } from 'node:path'
import process from 'node:process'
import { promisify } from 'node:util'
import { ohMyPiAgentDirectory } from './ohMyPiEnvironment'
import { isInsideDirectory } from './runRoot'

const execute = promisify(execFile)
export const SETUP_BINARY_ENV = 'LEAPMUX_E2E_SETUP_BINARY'

/** Keep account state, shell configuration and writable targets inside the disposable run. */
export function setupFixtureEnvironment(runRoot: string, home: string, name: string, dataDir: string, base: NodeJS.ProcessEnv): Record<string, string> {
  for (const path of [home, dataDir]) {
    if (!isInsideDirectory(path, runRoot, { allowEqual: false }))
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
    env.XDG_STATE_HOME,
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
  const env = setupFixtureEnvironment(runRoot, home, account, dataDir, {
    ...base,
    CLAUDE_CONFIG_DIR: join(home, '.claude'),
  })
  // Without a startup file, interactive zsh runs its first-use wizard
  // and consumes the commands that the terminal test sends to the shell.
  // The setup specs manage .zshrc themselves. Preserve edits on restart.
  try {
    writeFileSync(join(env.ZDOTDIR!, '.zshenv'), '', { flag: 'wx', mode: 0o600 })
  }
  catch (err) {
    if ((err as NodeJS.ErrnoException).code !== 'EEXIST')
      throw err
  }
  function copySetting(from: string, to: string, file: string) {
    const source = join(from, file)
    const copy = join(to, file)
    if (!isInsideDirectory(source, runRoot) || !isInsideDirectory(copy, home))
      throw new Error('Provider fixture settings must stay inside the private run.')
    if (!existsSync(source) || existsSync(copy))
      return
    mkdirSync(to, { recursive: true, mode: 0o700 })
    try {
      copyFileSync(source, copy, constants.COPYFILE_EXCL)
    }
    catch (err) {
      if ((err as NodeJS.ErrnoException).code !== 'EEXIST')
        throw err
    }
  }
  if (base.CLAUDE_CONFIG_DIR)
    copySetting(base.CLAUDE_CONFIG_DIR, env.CLAUDE_CONFIG_DIR!, 'settings.json')
  // Oh My Pi resolves the mock profile relative to each Worker's HOME.
  // Keep sessions and credentials private to that Worker.
  if (base.HOME && base.OMP_PROFILE) {
    const from = ohMyPiAgentDirectory(base.HOME, base.OMP_PROFILE)
    const to = ohMyPiAgentDirectory(home, base.OMP_PROFILE)
    for (const file of ['models.yml', 'config.yml', 'mcp.json'])
      copySetting(from, to, file)
  }
  // The settings of Muse Code hold the endpoint of the mock model server. Without them, it sends no request to that server.
  if (base.XDG_CONFIG_HOME)
    copySetting(join(base.XDG_CONFIG_HOME, 'muse'), join(env.XDG_CONFIG_HOME!, 'muse'), 'settings.json')
  return env
}

export async function verifyFixtureRoots(binary: string, runRoot: string, environment: NodeJS.ProcessEnv, signal?: AbortSignal): Promise<void> {
  if (!isInsideDirectory(binary, runRoot))
    throw new Error('The setup fixture binary must belong to this E2E run.')
  signal?.throwIfAborted()
  const process = execute(binary, ['__setup-fixture-roots'], { env: environment, encoding: 'utf8', signal })
  // execFile rejects on abort before the child closes its pipes.
  const closed = new Promise<void>(resolve => process.child.once('close', () => resolve()))
  const { stdout } = await process.finally(() => closed)
  const paths: unknown = JSON.parse(stdout)
  if (!Array.isArray(paths) || paths.length === 0 || paths.some(p => typeof p !== 'string' || !isInsideDirectory(p, runRoot)))
    throw new Error('The setup fixture reported an unsafe or empty set of destinations.')
}
