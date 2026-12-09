import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { existsSync, readFileSync } from 'node:fs'
import { constants } from 'node:os'
import { basename, delimiter, isAbsolute, join, resolve } from 'node:path'
import process from 'node:process'
import { pathToFileURL } from 'node:url'
import { GO_TOOL_NAMES } from './go-tools.mjs'
import { testReportPath } from './test-results-path.mjs'

const root = resolve(import.meta.dirname, '..')
const BACKEND_MODULE = 'github.com/leapmux/leapmux'

// Schedule the slowest Go test packages first when expanding `./...` so
// `go test` starts them immediately alongside smaller packages instead of
// reaching them late in alphabetical order and stranding them in a long tail.
export const PRIORITY_GO_TEST_PACKAGES = [
  './internal/worker/service',
  './cmd/leapmux',
  './internal/cli/control/cmd',
  './internal/worker/browser',
  './internal/worker/inputqueue',
  './solo',
  './internal/hub/store/mysql',
  './internal/hub/store/postgres',
  './internal/worker/gitutil',
]

export const SERVICE_BACKEND_TEST_PACKAGE = './internal/worker/service'

// Native CI shards run these heaviest non-browser backend packages outside
// `core`, while `core` runs the browser-dependent packages (`./cmd/leapmux`,
// `./internal/worker/browser`), the remaining lighter backend packages,
// desktop, frontend-native, packaging, and native CLI verification.
// macOS runs all of them together in `heavy`; Windows splits `service`
// (`./internal/worker/service`) from `backend` (the rest) so `service` runs
// without multi-package contention.
export const HEAVY_BACKEND_TEST_PACKAGES = [
  SERVICE_BACKEND_TEST_PACKAGE,
  './internal/cli/control/cmd',
  './solo',
  './internal/worker/inputqueue',
  './internal/worker/agent/internal/launch',
  './internal/worker/agent/providers/dirac',
  './internal/hub/service',
  './hub',
  './internal/worker/gitutil',
  './internal/worker/agent/providers/muse',
  './internal/worker/agent/providers/kimi',
  './internal/util/shellwrap',
  './internal/worker/terminal',
  './internal/util/testutil',
  './internal/worker/agent/providers/codebuddy',
  './internal/worker/agent/providers/amp',
  './internal/worker/agent/providers/zcode',
]

export function selectBackendTestShard(packages, shard) {
  if (!shard)
    return packages
  if (shard !== 'core' && shard !== 'heavy' && shard !== 'backend' && shard !== 'service')
    throw new Error(`Unknown backend test shard: ${shard}. Expected "core", "heavy", "backend", or "service".`)
  const packageSet = new Set(packages)
  const missing = HEAVY_BACKEND_TEST_PACKAGES.filter(pkg => !packageSet.has(pkg))
  if (missing.length > 0)
    throw new Error(`Backend test shard "${shard}" references missing package(s): ${missing.join(', ')}.`)
  const heavySet = new Set(HEAVY_BACKEND_TEST_PACKAGES)
  if (shard === 'heavy')
    return packages.filter(pkg => heavySet.has(pkg))
  if (shard === 'service')
    return packages.filter(pkg => pkg === SERVICE_BACKEND_TEST_PACKAGE)
  if (shard === 'backend')
    return packages.filter(pkg => heavySet.has(pkg) && pkg !== SERVICE_BACKEND_TEST_PACKAGE)
  return packages.filter(pkg => !heavySet.has(pkg))
}

export function orderGoTestPackages(packages, priority = PRIORITY_GO_TEST_PACKAGES) {
  const rank = new Map(priority.map((pkg, index) => [pkg, index]))
  const prioritized = []
  const remaining = []
  for (const pkg of packages) {
    if (rank.has(pkg))
      prioritized.push(pkg)
    else
      remaining.push(pkg)
  }
  prioritized.sort((a, b) => rank.get(a) - rank.get(b))
  return [
    ...prioritized,
    ...remaining,
  ]
}

function readGoModulePath(cwd) {
  const goMod = join(cwd, 'go.mod')
  if (!existsSync(goMod))
    return null
  const match = /^module\s+(\S+)/m.exec(readFileSync(goMod, 'utf8'))
  return match?.[1] ?? null
}

function expandPriorityGoTestArgs(args, { cwd, env, run }) {
  const separator = args.indexOf('--')
  if (separator === -1)
    return args
  const wildcardIndex = args.indexOf('./...', separator + 1)
  if (wildcardIndex === -1)
    return args
  const modulePath = readGoModulePath(cwd)
  if (modulePath !== BACKEND_MODULE)
    return args
  const shard = env.LEAPMUX_BACKEND_TEST_SHARD ?? ''
  const listed = run('go', ['list', './...'], {
    cwd,
    env,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'inherit'],
  })
  if (listed.error || listed.status !== 0) {
    if (shard)
      throw new Error(`Failed to list backend packages for shard "${shard}".`)
    return args
  }
  const packages = listed.stdout
    .split(/\r?\n/)
    .map(line => line.trim())
    .filter(Boolean)
    .map((pkg) => {
      if (pkg === modulePath)
        return '.'
      return pkg.startsWith(`${modulePath}/`)
        ? `./${pkg.slice(modulePath.length + 1)}`
        : pkg
    })
  if (packages.length === 0) {
    if (shard)
      throw new Error(`No backend packages found for shard "${shard}".`)
    return args
  }
  const ordered = orderGoTestPackages(selectBackendTestShard(packages, shard))
  return [
    ...args.slice(0, wildcardIndex),
    ...ordered,
    ...args.slice(wildcardIndex + 1),
  ]
}

function exitStatus(result) {
  if (result.error)
    throw result.error
  return result.status ?? (result.signal
    ? 128 + (constants.signals[result.signal] ?? 1)
    : 1)
}

/** Build with the tool's graph, then execute with the caller's directory and environment. */
export function runGoTool(name, args, { checkout = root, cwd = process.cwd(), env = process.env, run = spawnSync } = {}) {
  if (!GO_TOOL_NAMES.includes(name))
    throw new Error(`Unknown Go tool: ${name ?? '(missing)'}.`)
  if (name === 'gotestsum' && env.LEAPMUX_TEST_RESULTS_DIR && !args.some(arg => arg === '--junitfile' || arg.startsWith('--junitfile='))) {
    const identity = createHash('sha256').update(resolve(cwd)).digest('hex').slice(0, 12)
    const report = testReportPath(`go-${basename(cwd).replace(/[^a-z0-9-]/gi, '-').slice(0, 48)}-${identity}`, env)
    if (report)
      args = ['--junitfile', report, ...args]
  }
  // Application build flags can select another module file or cross-compile a binary
  // that cannot run here. They apply to the tool's work, never to its compilation.
  // An empty GOFLAGS falls back to the user's persisted Go settings.
  const buildEnv = { ...env, GOWORK: 'off', GOFLAGS: '-mod=readonly -trimpath' }
  const host = run('go', [
    'env',
    '-json',
    'GOHOSTOS',
    'GOHOSTARCH',
    'GOROOT',
  ], {
    cwd: resolve(checkout, 'tools', name),
    env: buildEnv,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'inherit'],
  })
  const hostStatus = exitStatus(host)
  if (hostStatus !== 0)
    return hostStatus
  const { GOHOSTOS, GOHOSTARCH, GOROOT } = JSON.parse(host.stdout)
  const built = run('go', ['tool', '-n', name], {
    cwd: resolve(checkout, 'tools', name),
    env: { ...buildEnv, GOOS: GOHOSTOS, GOARCH: GOHOSTARCH },
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'inherit'],
  })
  const buildStatus = exitStatus(built)
  if (buildStatus !== 0)
    return buildStatus
  // No tool arguments follow the name, so stdout is one executable path, including spaces.
  const executable = built.stdout.trim()
  if (!isAbsolute(executable) || /[\r\n]/.test(executable))
    throw new Error(`Go returned an invalid executable path for ${name}.`)
  // Match go tool: subprocesses use the Go toolchain that compiled the tool.
  const pathKey = Object.keys(env).find(key => key.toLowerCase() === 'path') ?? 'PATH'
  const toolEnv = { ...env, [pathKey]: `${join(GOROOT, 'bin')}${delimiter}${env[pathKey] ?? ''}` }
  const toolArgs = name === 'gotestsum'
    ? expandPriorityGoTestArgs(args, { cwd, env: toolEnv, run })
    : args
  return exitStatus(run(executable, toolArgs, {
    cwd,
    env: toolEnv,
    stdio: 'inherit',
  }))
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  try {
    process.exitCode = runGoTool(process.argv[2], process.argv.slice(3))
  }
  catch (error) {
    console.error(error.message)
    process.exitCode = 1
  }
}
