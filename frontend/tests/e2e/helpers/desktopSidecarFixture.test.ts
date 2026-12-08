import { mkdtempSync, rmSync } from 'node:fs'
import { basename, dirname } from 'node:path'
import process from 'node:process'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createShortWorkDir, parseOpenSshInteractiveSupport, systemOpenSshSupportsInteractiveAuth } from './desktopSidecarFixture'

const spawnSyncMock = vi.hoisted(() => vi.fn())

vi.mock('node:child_process', async (importOriginal) => {
  const actual = await importOriginal<typeof import('node:child_process')>()
  return {
    ...actual,
    spawnSync: (...args: unknown[]) => spawnSyncMock(...args),
  }
})

describe('parseOpenSshInteractiveSupport', () => {
  it.each([
    ['OpenSSH_8.4p1, LibreSSL 3.3.6', false],
    ['OpenSSH_8.5p1, OpenSSL 1.1.1k', true],
    ['OpenSSH_9.9p1, OpenSSL 3.4.0', true],
    ['OpenSSH_for_Windows_9.5p1, LibreSSL 3.8.2', true],
    ['OpenSSH_for_Windows_8.1p1, LibreSSL 3.0.2', false],
    ['OpenSSH_for_Windows_8.5p1, LibreSSL 3.3.6', true],
    ['unexpected version output', false],
  ])('parses %s as %s', (versionLine, expected) => {
    expect(parseOpenSshInteractiveSupport(versionLine)).toBe(expected)
  })
})

describe('systemOpenSshSupportsInteractiveAuth', () => {
  afterEach(() => {
    spawnSyncMock.mockReset()
  })

  it.each([
    ['OpenSSH_8.4p1, LibreSSL 3.3.6', false],
    ['OpenSSH_8.5p1, OpenSSL 1.1.1k', true],
    ['OpenSSH_9.9p1, OpenSSL 3.4.0', true],
    ['OpenSSH_for_Windows_9.5p1, LibreSSL 3.8.2', true],
    ['OpenSSH_for_Windows_8.1p1, LibreSSL 3.0.2', false],
    ['OpenSSH_for_Windows_8.5p1, LibreSSL 3.3.6', true],
    ['unexpected version output', false],
  ])('parses %s as %s', (versionLine, expected) => {
    spawnSyncMock.mockReturnValue({
      stderr: versionLine,
      stdout: '',
      status: 0,
    })
    expect(systemOpenSshSupportsInteractiveAuth()).toBe(expected)
  })

  it('returns false when ssh fails to spawn', () => {
    spawnSyncMock.mockReturnValue({
      error: new Error('ENOENT'),
      stderr: '',
      stdout: '',
      status: null,
    })
    expect(systemOpenSshSupportsInteractiveAuth()).toBe(false)
  })
})

describe('createShortWorkDir', () => {
  const created: string[] = []
  afterEach(() => {
    vi.unstubAllEnvs()
    for (const path of created.splice(0))
      rmSync(path, { recursive: true, force: true })
  })

  // A $TMPDIR, even a short one, never holds the directory on Unix, so the socket path cannot depend on it.
  it.skipIf(process.platform === 'win32')('creates the directory in /tmp whatever TMPDIR holds', () => {
    const base = mkdtempSync('/tmp/lmbase-')
    created.push(base)
    vi.stubEnv('TMPDIR', base)
    const dir = createShortWorkDir()
    created.push(dir)
    expect(dirname(dir)).toBe('/tmp')
    expect(basename(dir)).toMatch(/^lm-/)
  })
})
