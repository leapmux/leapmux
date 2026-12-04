import { execFileSync } from 'node:child_process'
import process from 'node:process'
import { pathToFileURL } from 'node:url'
import { runGoTool } from './run-go-tool.mjs'
import { testReportPath } from './test-results-path.mjs'

const windowsExtendedPackages = [
  'github.com/leapmux/leapmux/developertools',
  'github.com/leapmux/leapmux/internal/worker/service',
]

export function testBackendNoDocker({
  native = false,
  platform = process.platform,
  cwd = process.cwd(),
  env = process.env,
  runTests = runGoTool,
} = {}) {
  const format = ['--format', 'pkgname-and-test-fails']
  const goTest = ['--', '-vet=off']
  const options = { cwd, env }
  if (!native || platform !== 'win32') {
    return runTests('gotestsum', [
      ...format,
      ...goTest,
      './...',
    ], options)
  }

  // Discover both groups from the same module and environment.
  const packages = execFileSync('go', ['list', './...'], {
    ...options,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'inherit'],
  }).trim().split(/\r?\n/)
  const remaining = packages.filter(name => !windowsExtendedPackages.includes(name))
  if (new Set(packages).size !== packages.length || remaining.length === 0
    || packages.length - remaining.length !== windowsExtendedPackages.length) {
    throw new Error(`Expected a unique Windows backend package list including ${windowsExtendedPackages.join(' and ')}.`)
  }

  const report = testReportPath('go-backend-windows-extended', env)
  const reportArgs = report === undefined
    ? []
    : ['--junitfile', report]
  const backendStatus = runTests('gotestsum', [
    ...format,
    ...goTest,
    ...remaining,
  ], options)
  // Earlier Windows Worker service passes reported up to about 27 minutes.
  const extendedStatus = runTests('gotestsum', [
    ...format,
    ...reportArgs,
    ...goTest,
    '-timeout=35m',
    ...windowsExtendedPackages,
  ], options)
  return backendStatus || extendedStatus
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    const [mode, extra] = process.argv.slice(2)
    if (extra !== undefined || (mode !== undefined && mode !== '--native'))
      throw new Error('Usage: test-backend-no-docker.mjs [--native]')
    process.exitCode = testBackendNoDocker({ native: mode === '--native' })
  }
  catch (error) {
    console.error(error.message)
    process.exitCode = 1
  }
}
