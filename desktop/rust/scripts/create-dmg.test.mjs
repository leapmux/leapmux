import { spawnSync } from 'node:child_process'
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { delimiter, join, resolve } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it } from 'bun:test'

const project = resolve(import.meta.dirname, '../../..')
const directories = []

// The script uses the tools of the macOS version that sw_vers reports. Each entry
// describes the calls of one tool set, so that every test runs with both.
const toolSets = [
  {
    macos: '26.4',
    unused: 'diskutil',
    isAttach: call => call[0] === 'hdiutil' && call[1] === 'attach',
    isDetach: call => call[0] === 'hdiutil' && call[1] === 'detach',
    isForced: call => call.includes('-force'),
    isConvert: call => call[0] === 'hdiutil' && call[1] === 'convert',
    mountOf: attach => attach[attach.indexOf('-mountpoint') + 1],
    // hdiutil detaches the image that the mount point belongs to.
    detachTarget: mount => mount,
  },
  {
    macos: '27.0',
    unused: 'hdiutil',
    isAttach: call => call[0] === 'diskutil' && call[1] === 'image' && call[2] === 'attach',
    isDetach: call => call[0] === 'diskutil' && call[1] === 'eject',
    isForced: call => call[2] === 'force',
    isConvert: call => call[0] === 'diskutil' && call.slice(1, 4).join(' ') === 'image create from',
    mountOf: attach => attach[attach.indexOf('--mountPoint') + 1],
    detachTarget: () => '/dev/fake4',
  },
]

function runImage(macos, extra = {}) {
  const root = mkdtempSync(join(project, '.tmp', 'dmg-test-'))
  directories.push(root)
  const bin = join(root, 'bin')
  mkdirSync(bin)
  const app = join(root, 'Application with spaces.app')
  mkdirSync(app)
  const output = join(root, 'result.dmg')
  writeFileSync(output, 'previous image')
  const driver = join(root, 'tool.mjs')
  writeFileSync(driver, `
import { appendFileSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
const root = process.env.DMG_TEST_ROOT
const [tool, ...args] = process.argv.slice(2)
const log = join(root, 'calls')
appendFileSync(log, JSON.stringify([tool, ...args]) + '\\n')
function attach(mount, volume) {
  if (process.env.DMG_FAIL === 'attach') process.exit(20)
  if (mount.startsWith(root)) mkdirSync(mount, { recursive: true })
  console.log(volume + mount)
}
function detach(forced, busyStatus) {
  if (process.env.DMG_FAIL === 'detach') process.exit(19)
  if (forced) return
  if (process.env.DMG_FAIL === 'detach-once') process.exit(19)
  if (process.env.DMG_BUSY === 'always') process.exit(busyStatus)
  if (process.env.DMG_BUSY === '1') {
    const calls = readFileSync(log, 'utf8').trim().split('\\n').map(line => JSON.parse(line))
    if (calls.filter(call => call[1] === 'detach' || call[1] === 'eject').length === 1) process.exit(busyStatus)
  }
}
function convert(output) {
  if (process.env.DMG_FAIL === 'convert') process.exit(17)
  writeFileSync(output, 'new image')
}
if (tool === 'mktemp') {
  console.log(mkdtempSync(join(root, 'stage-')))
} else if (tool === 'du') {
  console.log('1\\t' + args.at(-1))
} else if (tool === 'sw_vers') {
  console.log(process.env.DMG_MACOS)
} else if (tool === 'hdiutil') {
  if (args[0] === 'attach') attach(args[args.indexOf('-mountpoint') + 1], '/dev/fake4s1\\tApple_HFS\\t')
  if (args[0] === 'detach') detach(args.includes('-force'), 16)
  if (args[0] === 'convert') convert(args[args.indexOf('-o') + 1])
} else if (tool === 'diskutil') {
  const verb = args.slice(0, 3).join(' ')
  // The first line is the whole image, and the last line is the volume.
  if (verb.startsWith('image attach')) {
    console.log('/dev/fake4  \\tGUID_partition_scheme')
    attach(args[args.indexOf('--mountPoint') + 1], '/dev/fake5s1\\tApple_APFS_Volume\\t')
  }
  if (args[0] === 'eject') detach(args[1] === 'force', 1)
  if (verb === 'image create from') convert(args.at(-1))
} else if (tool === 'node' && process.env.DMG_FAIL === 'metadata') {
  process.exit(18)
}
`)
  for (const tool of [
    'hdiutil',
    'diskutil',
    'sw_vers',
    'mktemp',
    'du',
    'cp',
    'ln',
    'node',
    'chmod',
    'sync',
    'sleep',
    'find',
  ]) {
    const path = join(bin, tool)
    writeFileSync(path, `#!/bin/sh\nexec "$DMG_BUN" "$DMG_DRIVER" ${tool} "$@"\n`)
    chmodSync(path, 0o755)
  }
  const result = spawnSync('bash', [
    join(import.meta.dirname, 'create-dmg.sh'),
    'test',
    app,
    output,
  ], {
    encoding: 'utf8',
    env: {
      ...process.env,
      PATH: `${bin}${delimiter}${process.env.PATH}`,
      DMG_TEST_ROOT: root,
      DMG_BUN: process.execPath,
      DMG_DRIVER: driver,
      DMG_MACOS: macos,
      ...extra,
    },
  })
  const calls = readFileSync(join(root, 'calls'), 'utf8').trim().split('\n').map(line => JSON.parse(line))
  return { root, app, output, calls, result }
}

afterEach(() => {
  for (const directory of directories.splice(0))
    rmSync(directory, { recursive: true, force: true })
})

describe.skipIf(process.platform === 'win32')('disk image assembly', () => {
  describe.each(toolSets)('on macOS $macos', (tools) => {
    const run = extra => runImage(tools.macos, extra)

    it('copies the app once and touches only its own mount', () => {
      const { root, app, calls, result } = run()
      expect(result.status, result.stderr).toBe(0)
      expect(calls.filter(call => call[0] === 'find')).toEqual([])
      expect(calls.filter(call => call[0] === 'cp' && call.includes(app))).toHaveLength(1)
      const mount = tools.mountOf(calls.find(tools.isAttach))
      expect(mount.startsWith(root)).toBe(true)
      const detach = calls.filter(tools.isDetach)
      expect(detach).toHaveLength(1)
      expect(tools.isForced(detach[0])).toBe(false)
      expect(detach[0]).toContain(tools.detachTarget(mount))
      expect(calls.filter(call => call[0] === 'sleep')).toEqual([])
      expect(readFileSync(join(root, 'result.dmg'), 'utf8')).toBe('new image')
      expect(readdirSync(root).filter(name => name.startsWith('stage-'))).toEqual([])
    })

    it('calls no tool of the other macOS versions', () => {
      const { calls, result } = run()
      expect(result.status, result.stderr).toBe(0)
      expect(calls.filter(call => call[0] === tools.unused)).toEqual([])
    })

    it('preserves a previous image after conversion fails', () => {
      const { output, result } = run({ DMG_FAIL: 'convert' })
      expect(result.status).toBe(17)
      expect(readFileSync(output, 'utf8')).toBe('previous image')
    })

    it('copies nothing and detaches nothing after the attach fails', () => {
      const { root, app, output, calls, result } = run({ DMG_FAIL: 'attach' })
      expect(result.status).toBe(20)
      expect(calls.filter(call => call[0] === 'cp' && call.includes(app))).toEqual([])
      expect(calls.filter(tools.isDetach)).toEqual([])
      expect(readFileSync(output, 'utf8')).toBe('previous image')
      expect(readdirSync(root).filter(name => name.startsWith('stage-'))).toEqual([])
    })

    it('detaches its mount after metadata generation fails', () => {
      const { calls, result } = run({ DMG_FAIL: 'metadata' })
      expect(result.status).toBe(18)
      const mount = tools.mountOf(calls.find(tools.isAttach))
      const detach = calls.filter(tools.isDetach)
      expect(detach).toHaveLength(1)
      expect(tools.isForced(detach[0])).toBe(true)
      expect(detach[0]).toContain(tools.detachTarget(mount))
    })

    it('waits only after an actual busy detach', () => {
      const { calls, result } = run({ DMG_BUSY: '1' })
      expect(result.status, result.stderr).toBe(0)
      expect(calls.filter(call => call[0] === 'sleep')).toEqual([
        ['sleep', '1'],
      ])
    })

    it('forces its own busy mount after five attempts', () => {
      const { calls, result } = run({ DMG_BUSY: 'always' })
      expect(result.status, result.stderr).toBe(0)
      const detach = calls.filter(tools.isDetach)
      expect(detach.map(tools.isForced)).toEqual([false, false, false, false, false, true])
      const target = tools.detachTarget(tools.mountOf(calls.find(tools.isAttach)))
      expect(detach.every(call => call.includes(target))).toBe(true)
      expect(calls.filter(call => call[0] === 'sleep')).toEqual([1, 2, 3, 4].map(delay => [
        'sleep',
        String(delay),
      ]))
    })

    it('does not retry a detach error that cannot mean a busy volume', () => {
      const { root, output, calls, result } = run({ DMG_FAIL: 'detach-once' })
      expect(result.status).toBe(19)
      expect(calls.filter(call => call[0] === 'sleep')).toEqual([])
      expect(calls.some(tools.isConvert)).toBe(false)
      expect(readFileSync(output, 'utf8')).toBe('previous image')
      expect(readdirSync(root).filter(name => name.startsWith('stage-'))).toEqual([])
    })

    it('preserves staging and the previous artifact when cleanup cannot detach the mount', () => {
      const { root, output, calls, result } = run({ DMG_FAIL: 'detach' })
      expect(result.status).not.toBe(0)
      expect(result.stderr).toContain('Staging remains intact')
      expect(calls.some(tools.isConvert)).toBe(false)
      expect(readFileSync(output, 'utf8')).toBe('previous image')
      const staging = readdirSync(root).filter(name => name.startsWith('stage-'))
      expect(staging).toHaveLength(1)
      expect(existsSync(join(root, staging[0], 'volume'))).toBe(true)
    })
  })

  it('creates images of the same size with both tool sets', () => {
    // hdiutil reads "k" as 1024 bytes, and diskutil reads it as 1000.
    const old = runImage('26.4').calls.find(call => call[0] === 'hdiutil' && call[1] === 'create')
    const current = runImage('27.0').calls.find(call => call.slice(0, 4).join(' ') === 'diskutil image create blank')
    const kibibytes = /^(\d+)k$/.exec(old[old.indexOf('-size') + 1])
    expect(kibibytes).not.toBeNull()
    expect(current[current.indexOf('--size') + 1]).toBe(String(Number(kibibytes[1]) * 1024))
  })

  it.each([
    ['15.7.2', 'hdiutil'],
    ['26', 'hdiutil'],
    ['27.3', 'diskutil'],
    ['30.0.1', 'diskutil'],
  ])('uses the tool of macOS %s', (macos, tool) => {
    const { calls, result } = runImage(macos)
    expect(result.status, result.stderr).toBe(0)
    expect(new Set(calls.map(call => call[0]).filter(name => name === 'hdiutil' || name === 'diskutil'))).toEqual(new Set([tool]))
  })
})
