import { execFile, spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, rmSync, symlinkSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { promisify } from 'node:util'
import { agentSearchPath, findBinary, requireBinary } from '../frontend/tests/e2e/helpers/binaryOnPath.ts'
import { readCodingAgentMatrix, slug } from './validate-coding-agent-matrix.mjs'

const execute = promisify(execFile)

export function changedProviderSpecs(checklist, versions) {
  const specs = new Set()
  for (const [id, version] of Object.entries(versions)) {
    const cells = Object.values(checklist.cells).map(row => row[id]).filter(cell => cell?.evidence)
    if (!cells.length)
      throw new Error(`No versioned checks for ${id}`)
    for (const cell of cells) {
      if (cell.evidence.version !== version)
        specs.add(cell.spec.replace(/^frontend\//, ''))
    }
  }
  return [...specs].sort()
}

export async function installedVersion(id, contract, env = process.env) {
  const provider = Object.values(contract.providers).find(entry => slug(entry.displayName) === id)
  if (!provider)
    throw new Error(`Unknown provider ${id}`)
  if (id === 'zcode' && (env.LEAPMUX_ZCODE_SCRIPT?.trim() || !findBinary(provider.executables[0], env))) {
    // Read app.asar through the Worker's native installation resolver.
    const { stdout } = await execute('go', ['run', './backend/internal/worker/agent/providers/zcode/cmd/version'], {
      cwd: join(import.meta.dirname, '..'),
      env,
    })
    return stdout.trim()
  }
  const binary = requireBinary(provider.executables, `No installation found for ${id}`, env)
  const scratch = join(import.meta.dirname, '..', '.tmp')
  mkdirSync(scratch, { recursive: true })
  const home = mkdtempSync(join(scratch, 'version-'))
  try {
    const extraEnv = {}
    if (id === 'hermes') {
      // Hermes requires its committed dependency environment under $HERMES_HOME/installs
      // even for `--version`. Link the existing installs directory into the isolated temp
      // home so the probe stays isolated without mutating or copying ~430 MB of packages.
      const sourceHome = env.HERMES_HOME?.trim() || ((env.HOME || env.USERPROFILE) ? join(env.HOME || env.USERPROFILE, '.hermes') : '')
      const sourceInstalls = sourceHome ? join(sourceHome, 'installs') : ''
      if (sourceInstalls && existsSync(sourceInstalls)) {
        const hermesHome = join(home, '.hermes')
        mkdirSync(hermesHome, { recursive: true })
        symlinkSync(sourceInstalls, join(hermesHome, 'installs'), 'junction')
        extraEnv.HERMES_HOME = hermesHome
      }
    }
    const options = {
      timeout: 30000,
      cwd: home,
      env: {
        PATH: agentSearchPath(env.PATH),
        SYSTEMROOT: env.SYSTEMROOT,
        PATHEXT: env.PATHEXT,
        HOME: home,
        USERPROFILE: home,
        APPDATA: home,
        LOCALAPPDATA: home,
        TMPDIR: home,
        TMP: home,
        TEMP: home,
        GROK_DISABLE_AUTOUPDATER: '1',
        LEAPMUX_VERSION_BINARY: binary,
        ...extraEnv,
      },
    }
    const { stdout } = process.platform === 'win32' && /\.(?:bat|cmd)$/i.test(binary)
      ? await execute(env.ComSpec || 'cmd.exe', [
          '/d',
          '/v:off',
          '/s',
          '/c',
          '""%LEAPMUX_VERSION_BINARY%" --version"',
        ], { ...options, windowsVerbatimArguments: true })
      : await execute(binary, ['--version'], options)
    const version = stdout.match(/\bv?(\d+\.\d+\.\d+(?:-[\w.-]+)?(?:\+[\w.-]+)?)/u)?.[1]
    if (!version)
      throw new Error(`Could not identify the installed version of ${id}`)
    return version
  }
  finally {
    rmSync(home, { recursive: true, force: true })
  }
}

if (import.meta.main) {
  const { checklist, providerContract } = readCodingAgentMatrix()
  const ids = process.argv.slice(2)
  const selected = ids.length
    ? [
        ...new Set(ids),
      ]
    : checklist.providerGroups.flat().map(entry => entry.id)
  const versions = {}
  const parallel = 4
  for (let i = 0; i < selected.length; i += parallel) {
    const batch = selected.slice(i, i + parallel)
    const values = await Promise.all(batch.map(id => installedVersion(id, providerContract)))
    for (const [index, id] of batch.entries())
      versions[id] = values[index]
  }
  const specs = changedProviderSpecs(checklist, versions)
  console.log(JSON.stringify({ versions, specs }, null, 2))
  if (specs.length) {
    const result = spawnSync('bun', ['run', 'test:e2e', ...specs], {
      cwd: join(import.meta.dirname, '..', 'frontend'),
      stdio: 'inherit',
    })
    if (result.error)
      throw result.error
    process.exitCode = result.status ?? 1
    if (result.status === 0)
      console.log('Review the native mechanisms and record the tested versions and date in the checklist.')
  }
}
