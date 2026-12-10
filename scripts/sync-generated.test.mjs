import { spawnSync } from 'node:child_process'
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, symlinkSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import process from 'node:process'
import { brotliDecompressSync } from 'node:zlib'
import { afterEach, describe, expect, it } from 'bun:test'

const root = resolve(import.meta.dirname, '..')
const fixtures = []

function fixture() {
  mkdirSync(join(root, '.tmp'), { recursive: true })
  const dir = mkdtempSync(join(root, '.tmp', 'sync-generated-'))
  fixtures.push(dir)
  mkdirSync(join(dir, 'source'))
  mkdirSync(join(dir, 'output'))
  writeFileSync(join(dir, 'source', 'file'), 'same bytes')
  return dir
}

function run(dir, args = []) {
  return spawnSync(process.execPath, [
    join(root, 'scripts/sync-generated.mjs'),
    '--base',
    dir,
    '--copy',
    join(dir, 'source'),
    'staged',
    '--out',
    'staged',
    join(dir, 'output'),
    ...args,
  ], { encoding: 'utf8' })
}

afterEach(() => {
  for (const dir of fixtures.splice(0))
    rmSync(dir, { recursive: true, force: true })
})

describe('generated output publication', () => {
  it('preserves identical files and removes obsolete outputs', () => {
    const dir = fixture()
    expect(run(dir).status).toBe(0)
    const before = statSync(join(dir, 'output', 'file')).mtimeMs
    writeFileSync(join(dir, 'output', 'obsolete'), 'removed')
    expect(run(dir).status).toBe(0)
    expect(statSync(join(dir, 'output', 'file')).mtimeMs).toBe(before)
    expect(readdirSync(join(dir, 'output'))).toEqual(['file'])
  })

  it('removes staging after a generator fails and preserves published files', () => {
    const dir = fixture()
    writeFileSync(join(dir, 'output', 'file'), 'previous output')
    const result = run(dir, [
      '--',
      process.execPath,
      '-e',
      'process.exit(7)',
    ])
    expect(result.status).toBe(7)
    expect(readFileSync(join(dir, 'output', 'file'), 'utf8')).toBe('previous output')
    expect(readdirSync(dir).filter(name => name.startsWith('.gen-stage-'))).toEqual([])
  })

  it('removes staging when the generator executable does not exist', () => {
    const dir = fixture()
    const result = run(dir, [
      '--',
      join(dir, 'missing-executable'),
    ])
    expect(result.status).not.toBe(0)
    expect(result.stderr).toContain('failed to run generator')
    expect(readdirSync(dir).filter(name => name.startsWith('.gen-stage-'))).toEqual([])
  })

  it('validates every output group before publishing the first group', () => {
    const dir = fixture()
    writeFileSync(join(dir, 'output', 'file'), 'previous output')
    const result = run(dir, [
      '--out',
      'missing',
      join(dir, 'other'),
    ])
    expect(result.status).not.toBe(0)
    expect(readFileSync(join(dir, 'output', 'file'), 'utf8')).toBe('previous output')
    expect(readdirSync(dir).filter(name => name.startsWith('.gen-stage-'))).toEqual([])
  })

  it.skipIf(process.platform === 'win32')('replaces a destination symlink without writing through it', () => {
    const dir = fixture()
    writeFileSync(join(dir, 'outside'), 'keep this')
    symlinkSync(join(dir, 'outside'), join(dir, 'output', 'file'))
    expect(run(dir).status).toBe(0)
    expect(readFileSync(join(dir, 'outside'), 'utf8')).toBe('keep this')
    expect(readFileSync(join(dir, 'output', 'file'), 'utf8')).toBe('same bytes')
  })

  it('rejects a file where an output directory is required before publishing any group', () => {
    const dir = fixture()
    writeFileSync(join(dir, 'output', 'file'), 'previous output')
    const result = run(dir, [
      '--out',
      'staged/file',
      join(dir, 'other'),
    ])
    expect(result.status).not.toBe(0)
    expect(result.stderr).toContain('Generator output is not a directory')
    expect(readFileSync(join(dir, 'output', 'file'), 'utf8')).toBe('previous output')
    expect(readdirSync(dir).filter(name => name.startsWith('.gen-stage-'))).toEqual([])
  })

  it.skipIf(process.platform === 'win32')('rejects a generated symlink before changing the destination', () => {
    const dir = fixture()
    writeFileSync(join(dir, 'output', 'file'), 'previous output')
    symlinkSync(join(dir, 'source', 'file'), join(dir, 'source', 'link'))
    const result = run(dir)
    expect(result.status).not.toBe(0)
    expect(result.stderr).toContain('Generator output is not a regular file')
    expect(readFileSync(join(dir, 'output', 'file'), 'utf8')).toBe('previous output')
    expect(readdirSync(dir).filter(name => name.startsWith('.gen-stage-'))).toEqual([])
  })

  it('publishes brotli-only files, prunes stale raw copies, and preserves mtime when unchanged', () => {
    const dir = fixture()
    mkdirSync(join(dir, 'source', 'assets'), { recursive: true })
    writeFileSync(join(dir, 'source', 'root.map'), '{"version":3,"file":"root.js"}')
    writeFileSync(join(dir, 'source', 'assets', 'app.js'), 'bundle')
    writeFileSync(join(dir, 'source', 'assets', 'app.js.map'), '{"version":3,"file":"app.js"}')
    mkdirSync(join(dir, 'output', 'assets'), { recursive: true })
    writeFileSync(join(dir, 'output', 'assets', 'app.js.map'), 'stale raw map')
    expect(run(dir, ['--brotli-only', '**/*.map']).status).toBe(0)
    expect(readdirSync(join(dir, 'output')).sort()).toEqual(['assets', 'file', 'root.map.br'])
    expect(readdirSync(join(dir, 'output', 'assets')).sort()).toEqual(['app.js', 'app.js.map.br'])
    expect(brotliDecompressSync(readFileSync(join(dir, 'output', 'root.map.br'))).toString('utf8')).toBe('{"version":3,"file":"root.js"}')
    expect(brotliDecompressSync(readFileSync(join(dir, 'output', 'assets', 'app.js.map.br'))).toString('utf8')).toBe('{"version":3,"file":"app.js"}')
    const before = statSync(join(dir, 'output', 'assets', 'app.js.map.br')).mtimeMs
    expect(run(dir, ['--brotli-only', '**/*.map']).status).toBe(0)
    expect(statSync(join(dir, 'output', 'assets', 'app.js.map.br')).mtimeMs).toBe(before)
  })

  it('handles empty brotli-only files and missing --brotli-only glob argument', () => {
    const dir = fixture()
    writeFileSync(join(dir, 'source', 'empty.map'), '')
    expect(run(dir, ['--brotli-only', '**/*.map']).status).toBe(0)
    expect(brotliDecompressSync(readFileSync(join(dir, 'output', 'empty.map.br'))).toString('utf8')).toBe('')
    const missingArg = run(dir, ['--brotli-only'])
    expect(missingArg.status).toBe(2)
    expect(missingArg.stderr).toContain('--brotli-only needs GLOB')
  })

  it.skipIf(process.platform === 'win32')('replaces a destination symlink for a brotli-only output and rejects a source symlink', () => {
    const dir = fixture()
    writeFileSync(join(dir, 'outside'), 'keep this')
    writeFileSync(join(dir, 'source', 'app.js.map'), '{"version":3}')
    symlinkSync(join(dir, 'outside'), join(dir, 'output', 'app.js.map.br'))
    expect(run(dir, ['--brotli-only', '**/*.map']).status).toBe(0)
    expect(readFileSync(join(dir, 'outside'), 'utf8')).toBe('keep this')
    expect(brotliDecompressSync(readFileSync(join(dir, 'output', 'app.js.map.br'))).toString('utf8')).toBe('{"version":3}')

    symlinkSync(join(dir, 'source', 'app.js.map'), join(dir, 'source', 'link.map'))
    const rejected = run(dir, ['--brotli-only', '**/*.map'])
    expect(rejected.status).not.toBe(0)
    expect(rejected.stderr).toContain('Generator output is not a regular file')
  })

  it('supports configurable --brotli-quality and rejects out-of-range values', () => {
    const dir = fixture()
    for (let i = 0; i < 6; i++) {
      writeFileSync(join(dir, 'source', `chunk-${i}.map`), JSON.stringify({
        version: 3,
        file: `chunk-${i}.js`,
        mappings: 'AAAA;'.repeat(200),
      }))
    }
    expect(run(dir, [
      '--brotli-only',
      '**/*.map',
      '--brotli-quality',
      '4',
    ]).status).toBe(0)
    for (let i = 0; i < 6; i++)
      expect(JSON.parse(brotliDecompressSync(readFileSync(join(dir, 'output', `chunk-${i}.map.br`))).toString('utf8')).file).toBe(`chunk-${i}.js`)
    for (const bad of [
      ['--brotli-quality'],
      ['--brotli-quality', '-1'],
      ['--brotli-quality', '12'],
      ['--brotli-quality', 'fast'],
    ]) {
      const res = run(dir, bad)
      expect(res.status).toBe(2)
      expect(res.stderr).toContain('--brotli-quality needs an integer between 0 and 11')
    }
  })
})
