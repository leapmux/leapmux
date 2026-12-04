import { execFileSync } from 'node:child_process'
import process from 'node:process'
import { pathToFileURL } from 'node:url'
import { runGoTool } from './run-go-tool.mjs'
import { testReportPath } from './test-results-path.mjs'

const developerToolsPackage = 'github.com/leapmux/leapmux/developertools'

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

  // The Windows Developer Tools suite can exceed Go's default package deadline.
  // Discover the remaining packages from the same module and environment.
  const packages = execFileSync('go', ['list', './...'], {
    ...options,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'inherit'],
  }).trim().split(/\r?\n/)
  const remaining = packages.filter(name => name !== developerToolsPackage)
  if (remaining.length === 0 || remaining.length !== packages.length - 1)
    throw new Error(`Expected one ${developerToolsPackage} package alongside the other backend packages.`)

  const report = testReportPath('go-backend-developertools', env)
  const reportArgs = report === undefined
    ? []
    : ['--junitfile', report]
  const backendStatus = runTests('gotestsum', [
    ...format,
    ...goTest,
    ...remaining,
  ], options)
  const developerToolsStatus = runTests('gotestsum', [
    ...format,
    ...reportArgs,
    ...goTest,
    '-timeout=20m',
    developerToolsPackage,
  ], options)
  return backendStatus || developerToolsStatus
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
