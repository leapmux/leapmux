// Run `go vet ./...` concurrently across multiple target operating systems
// for one Go module directory. Output is buffered per GOOS so diagnostics from
// parallel runs never interleave, and every failing target is reported.
import { Buffer } from 'node:buffer'
import { spawn } from 'node:child_process'
import { resolve } from 'node:path'
import process from 'node:process'
import { pathToFileURL } from 'node:url'

const VALID_GOOS = new Set(['windows', 'linux', 'darwin'])

function runVetForOS(cwd, goos, env, spawnProcess) {
  return new Promise((resolveResult) => {
    const chunks = []
    const child = spawnProcess('go', ['vet', './...'], {
      cwd,
      env: { ...env, GOOS: goos },
      stdio: ['ignore', 'pipe', 'pipe'],
    })
    child.stdout?.on('data', chunk => chunks.push(chunk))
    child.stderr?.on('data', chunk => chunks.push(chunk))
    child.on('error', (error) => {
      resolveResult({
        goos,
        status: 1,
        output: `${error.message}\n`,
      })
    })
    child.on('close', (code, signal) => {
      resolveResult({
        goos,
        status: code ?? (signal
          ? 128
          : 1),
        output: Buffer.concat(chunks).toString('utf8'),
      })
    })
  })
}

export async function runCrossOSVet(moduleDir, targetOSes, {
  cwd = process.cwd(),
  env = process.env,
  spawnProcess = spawn,
  stdout = process.stdout,
  stderr = process.stderr,
} = {}) {
  if (!moduleDir)
    throw new Error('Usage: run-cross-os-vet.mjs <module-dir> <goos> [<goos>...]')
  if (!Array.isArray(targetOSes) || targetOSes.length === 0)
    throw new Error('At least one GOOS target is required.')
  for (const goos of targetOSes) {
    if (!VALID_GOOS.has(goos))
      throw new Error(`Unsupported GOOS target: ${goos}`)
  }

  const targetDir = resolve(cwd, moduleDir)
  const results = await Promise.all(
    targetOSes.map(goos => runVetForOS(targetDir, goos, env, spawnProcess)),
  )

  let exitCode = 0
  for (const result of results) {
    if (result.status !== 0) {
      exitCode = result.status
      stderr.write(`GOOS=${result.goos} go vet ./... failed (exit ${result.status}):\n`)
      if (result.output)
        stderr.write(result.output)
    }
    else if (result.output) {
      stdout.write(result.output)
    }
  }
  return exitCode
}

if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href) {
  const [moduleDir, ...targets] = process.argv.slice(2)
  runCrossOSVet(moduleDir, targets).then(
    (code) => { process.exitCode = code },
    (error) => {
      process.stderr.write(`${error.message}\n`)
      process.exitCode = 1
    },
  )
}
