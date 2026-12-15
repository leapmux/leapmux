import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import process from 'node:process'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { SITE_MEDIA_RUN_DIR_ENV, superviseSiteMedia } from './siteMediaSupervisor'

let root: string
const leftovers: number[] = []

beforeEach(() => {
  const scratch = resolve(import.meta.dirname, '../..', '.tmp')
  mkdirSync(scratch, { recursive: true })
  root = mkdtempSync(join(scratch, 'site-media-supervisor-'))
})

afterEach(() => {
  for (const pid of leftovers.splice(0)) {
    try {
      process.kill(pid, 'SIGKILL')
    }
    catch {}
  }
  rmSync(root, { recursive: true, force: true })
})

function processRuns(pid: number): boolean {
  try {
    process.kill(pid, 0)
    return true
  }
  catch {
    return false
  }
}

/** Write a stand-in generator. It receives the run directory as the supervisor gives it. */
function writeGenerator(body: string): string {
  const path = join(root, `generator-${leftovers.length}-${Date.now()}.mjs`)
  writeFileSync(path, [
    `import { spawn } from 'node:child_process'`,
    `import { mkdirSync, writeFileSync } from 'node:fs'`,
    `import { join } from 'node:path'`,
    `const runDir = process.env.${SITE_MEDIA_RUN_DIR_ENV}`,
    `const marker = process.argv[2]`,
    `const longLived = options => spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore', ...options })`,
    body,
  ].join('\n'))
  return path
}

function readMarker(path: string): Record<string, unknown> {
  return JSON.parse(readFileSync(path, 'utf8')) as Record<string, unknown>
}

describe('superviseSiteMedia', () => {
  it('gives the generator its run directory, returns its exit code, and removes the directory', async () => {
    const marker = join(root, 'marker.json')
    const generator = writeGenerator(`writeFileSync(marker, JSON.stringify({ runDir }))\nprocess.exit(7)`)

    const code = await superviseSiteMedia(process.execPath, [generator, marker], { runParent: root, stop: new AbortController().signal })

    expect(code).toBe(7)
    const runDir = readMarker(marker).runDir as string
    expect(dirname(runDir)).toBe(root)
    expect(runDir).toMatch(/lm-docs-[^/]+$/)
    expect(existsSync(runDir)).toBe(false)
  })

  it('stops what a crashed generator left: its process group and every recorded child', async () => {
    const marker = join(root, 'marker.json')
    // The recorded child leaves the process group, as a detached remote Worker does, so only its record finds it.
    const generator = writeGenerator([
      `const inGroup = longLived({})`,
      `const recorded = longLived({ detached: true })`,
      `mkdirSync(join(runDir, 'processes'), { recursive: true })`,
      `writeFileSync(join(runDir, 'processes', String(recorded.pid)), '')`,
      `writeFileSync(marker, JSON.stringify({ inGroup: inGroup.pid, recorded: recorded.pid }))`,
      `process.kill(process.pid, 'SIGKILL')`,
    ].join('\n'))

    const code = await superviseSiteMedia(process.execPath, [generator, marker], { runParent: root, stop: new AbortController().signal })

    const { inGroup, recorded } = readMarker(marker) as { inGroup: number, recorded: number }
    leftovers.push(inGroup, recorded)
    expect(code).toBe(1)
    expect(processRuns(inGroup)).toBe(false)
    expect(processRuns(recorded)).toBe(false)
  })

  it('stops the generator when the supervision is aborted, and reports the abort reason as the exit code', async () => {
    const marker = join(root, 'marker.json')
    const generator = writeGenerator(`writeFileSync(marker, JSON.stringify({ pid: process.pid }))\nsetInterval(() => {}, 1000)`)
    const stop = new AbortController()

    const outcome = superviseSiteMedia(process.execPath, [generator, marker], { runParent: root, stop: stop.signal })
    await vi.waitFor(() => expect(existsSync(marker)).toBe(true), { timeout: 10_000 })
    const { pid } = readMarker(marker) as { pid: number }
    leftovers.push(pid)
    stop.abort(130)

    expect(await outcome).toBe(130)
    expect(processRuns(pid)).toBe(false)
  })

  it('removes the run directory and reports the failure when the generator cannot start', async () => {
    const missing = join(root, 'no-such-generator')

    const outcome = superviseSiteMedia(missing, [], { runParent: root, stop: new AbortController().signal })

    // On Windows, Node starts the PowerShell job host, and the host looks for the executable. Node therefore
    // reports no spawn error: the host writes the reason to stderr and exits with code 1.
    if (process.platform === 'win32')
      expect(await outcome).toBe(1)
    else
      await expect(outcome).rejects.toMatchObject({ code: 'ENOENT' })
    expect(readdirSync(root).filter(name => name.startsWith('lm-docs-'))).toEqual([])
  })

  it('stops a generator that the supervision aborted before it started', async () => {
    const marker = join(root, 'marker.json')
    const generator = writeGenerator(`writeFileSync(marker, JSON.stringify({ pid: process.pid }))\nsetInterval(() => {}, 1000)`)
    const stop = new AbortController()
    stop.abort(143)

    expect(await superviseSiteMedia(process.execPath, [generator, marker], { runParent: root, stop: stop.signal })).toBe(143)
    if (existsSync(marker)) {
      const { pid } = readMarker(marker) as { pid: number }
      leftovers.push(pid)
      expect(processRuns(pid)).toBe(false)
    }
  })
})
