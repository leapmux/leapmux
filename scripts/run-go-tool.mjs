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

// Only core installs the pinned browser on macOS and Windows.
const corePackages = ['./cmd/leapmux', './internal/worker/browser']
// Each of these packages can occupy most of a runner's time on its own.
const slowPackages = ['./internal/worker/service', './internal/cli/control/cmd', './internal/worker/gitutil', './internal/worker/development']

// The directories outside the Go modules that Go tests read, each with the files
// that count. Go caches the result of a test and does not notice a change of a
// file outside its module, but it does notice a changed environment variable.
// testutil.TrackRepoInput reads the variable of a directory and refuses one
// that is absent here.
export const REPOSITORY_TEST_INPUTS = {
  // The wire test reads the picture limit. The protocol test reads the OCR fixture.
  computer: ['computer/rust/src/session.rs', 'computer/rust/testdata/recognition/label.png'],
  contracts: ['contracts'],
  docker: ['docker'],
  // The tests read a stylesheet of a dependency, and the lockfile fixes its version.
  frontend: ['frontend/package.json', 'frontend/bun.lock'],
  icons: ['icons'],
  site: [
    'site/content',
    'site/data',
    'site/layouts',
    'site/static/agent-guide.md',
  ],
  skills: ['skills'],
  testdata: ['testdata'],
}

/** One checksum for each directory, over the paths and the contents of its files that Git does not ignore. */
export function repositoryInputEnv(checkout, run = spawnSync) {
  const env = {}
  for (const [directory, paths] of Object.entries(REPOSITORY_TEST_INPUTS)) {
    const listed = run('git', [
      'ls-files',
      '-z',
      '--cached',
      '--others',
      '--exclude-standard',
      '--deduplicate',
      '--',
      ...paths,
    ], {
      cwd: checkout,
      encoding: 'utf8',
      maxBuffer: 64 * 1024 * 1024,
    })
    // Without Git, as in a source archive, the tests run without the checksums.
    if (listed.error || listed.status !== 0)
      return {}
    const hash = createHash('sha256')
    for (const path of listed.stdout.split('\0').filter(Boolean).toSorted()) {
      const file = join(checkout, path)
      // The index still lists a deleted file.
      if (!existsSync(file))
        continue
      const content = readFileSync(file)
      hash.update(`${path}\0${content.length}\0`).update(content)
    }
    env[`LEAPMUX_TEST_INPUT_${directory.toUpperCase()}`] = hash.digest('hex')
  }
  return { ...env, LEAPMUX_TEST_INPUTS_TRACKED: '1' }
}

export function selectBackendTestShard(packages, shard) {
  if (!shard)
    return { packages, flags: [] }
  if (shard === 'store' || shard === 'non-store') {
    const store = './internal/hub/store'
    const selected = packages.filter(pkg => (pkg === store || pkg.startsWith(`${store}/`)) === (shard === 'store'))
    if (selected.length === 0)
      throw new Error(`Backend test shard "${shard}" is empty.`)
    return { packages: selected, flags: [] }
  }

  const numbered = /^slow-([1-9]\d*)-of-([1-9]\d*)$/.exec(shard)
  const index = Number(numbered?.[1])
  const count = Number(numbered?.[2])
  // Go's regexp package permits at most 1000 repetitions.
  if (shard !== 'core' && shard !== 'backend' && (!numbered || index > count || count > 1000))
    throw new Error(`Unknown backend test shard: ${shard}. Expected store, non-store, core, backend, or slow-I-of-N.`)

  const assigned = new Set([...corePackages, ...slowPackages])
  const missing = [...assigned].filter(pkg => !packages.includes(pkg))
  if (missing.length > 0)
    throw new Error(`Backend test shard "${shard}" requires missing package(s): ${missing.join(', ')}.`)

  if (shard === 'core')
    return { packages: corePackages, flags: [] }
  if (shard === 'backend')
    return { packages: packages.filter(pkg => !assigned.has(pkg)), flags: [] }

  // Split by the length of the top-level test name modulo the shard count.
  // One -run component keeps every subtest with its parent. Listing thousands
  // of individual tests in the expression exceeds Windows' command line limit.
  return { packages: slowPackages, flags: [`-run=^(.{${count}})*.{${index - 1}}$`] }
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
  const selected = selectBackendTestShard(packages, shard)
  return [
    ...args.slice(0, wildcardIndex),
    ...selected.flags,
    ...orderGoTestPackages(selected.packages),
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

// The waits in milliseconds before each new start of a tool whose file is busy.
const BUSY_WAITS = [100, 200, 400, 800, 1600, 3200]

function sleep(milliseconds) {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, milliseconds)
}

/**
 * Start a tool from the build cache of Go. Linux refuses this with ETXTBSY
 * while another Go command still writes the same tool, as two parallel lint
 * tasks do with a cold cache. `go tool` starts it again for the same reason.
 */
function startCachedTool(run, wait, executable, args, options) {
  for (const delay of BUSY_WAITS) {
    const result = run(executable, args, options)
    if (result.error?.code !== 'ETXTBSY')
      return result
    wait(delay)
  }
  return run(executable, args, options)
}

/** Build with the tool's graph, then execute with the caller's directory and environment. */
export function runGoTool(name, args, { checkout = root, cwd = process.cwd(), env = process.env, run = spawnSync, inputs = repositoryInputEnv, wait = sleep } = {}) {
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
  const toolEnv = {
    ...env,
    [pathKey]: `${join(GOROOT, 'bin')}${delimiter}${env[pathKey] ?? ''}`,
    ...(name === 'gotestsum' && inputs(checkout)),
  }
  const toolArgs = name === 'gotestsum'
    ? expandPriorityGoTestArgs(args, { cwd, env: toolEnv, run })
    : args
  return exitStatus(startCachedTool(run, wait, executable, toolArgs, {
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
