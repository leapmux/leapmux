import { execFileSync, spawnSync } from 'node:child_process'
import { existsSync } from 'node:fs'
import { homedir } from 'node:os'
import { join } from 'node:path'
import process from 'node:process'
import { readCodingAgentMatrix } from './validate-coding-agent-matrix.mjs'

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

function installedVersion(id, contract) {
  const provider = Object.values(contract.providers).find(entry => entry.displayName.toLowerCase().match(/[a-z0-9]+/g)?.join('-') === id)
  if (!provider)
    throw new Error(`Unknown provider ${id}`)
  if (id === 'zcode' && process.platform === 'darwin') {
    for (const dir of [
      join(homedir(), 'Applications'),
      '/Applications',
    ]) {
      const plist = join(dir, 'ZCode.app/Contents/Info.plist')
      if (existsSync(plist)) {
        return execFileSync('plutil', [
          '-extract',
          'CFBundleShortVersionString',
          'raw',
          plist,
        ], { encoding: 'utf8' }).trim()
      }
    }
  }
  const output = execFileSync(provider.executables[0], ['--version'], { encoding: 'utf8', timeout: 30000 })
  const version = output.match(/\bv?(\d+\.\d+\.\d+(?:-[\w.-]+)?)/u)?.[1]
  if (!version)
    throw new Error(`Could not identify the installed version of ${id}`)
  return version
}

if (import.meta.main) {
  const { checklist, providerContract } = readCodingAgentMatrix()
  const ids = process.argv.slice(2)
  const selected = ids.length
    ? ids
    : checklist.providerGroups.flat().map(entry => entry.id)
  const versions = Object.fromEntries(selected.map(id => [
    id,
    installedVersion(id, providerContract),
  ]))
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
