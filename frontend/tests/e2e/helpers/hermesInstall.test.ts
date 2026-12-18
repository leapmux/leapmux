import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import process from 'node:process'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { hermesCommandEnvironment, prepareHermesInstall, stopHermesGateway, withProcessLock } from './hermesInstall'

let directory: string

beforeEach(() => {
  directory = mkdtempSync(join(tmpdir(), 'leapmux-hermes-install-'))
})

afterEach(() => rmSync(directory, { recursive: true, force: true }))

/** A process ID that no process has: the operating system gives none above this limit. */
const ENDED_PID = 2_147_483_646

describe('hermesCommandEnvironment', () => {
  it('lets the command see only the stated home and the search path', () => {
    const home = join(directory, 'private', '.hermes')
    const environment = hermesCommandEnvironment(home, { PATH: '/usr/bin', OPENAI_API_KEY: 'secret', HOME: '/home/user' })
    expect(Object.keys(environment).sort()).toEqual([
      'HERMES_HOME',
      'HOME',
      'PATH',
      'USERPROFILE',
    ])
    expect(environment).toMatchObject({
      HERMES_HOME: home,
      HOME: join(directory, 'private'),
    })
    expect(environment.PATH).toContain('/usr/bin')
  })
})

describe('withProcessLock', () => {
  it('runs one work at a time', async () => {
    const path = join(directory, 'install.lock')
    const release = deferred<void>()
    const order: string[] = []
    const first = withProcessLock(path, async () => {
      order.push('first starts')
      await release.promise
      order.push('first ends')
    })
    await vi.waitFor(() => expect(order).toEqual(['first starts']))
    expect(readFileSync(path, 'utf8').trim()).toBe(String(process.pid))
    const second = withProcessLock(path, async () => {
      order.push('second starts')
    })
    release.resolve()
    await Promise.all([first, second])
    expect(order).toEqual(['first starts', 'first ends', 'second starts'])
    expect(existsSync(path)).toBe(false)
  })

  it('takes the lock of a process that ended', async () => {
    const path = join(directory, 'install.lock')
    writeFileSync(path, `${ENDED_PID}\n`)
    expect(await withProcessLock(path, async () => 'done')).toBe('done')
    expect(existsSync(path)).toBe(false)
  })

  it('frees the lock after a failure', async () => {
    const path = join(directory, 'install.lock')
    await expect(withProcessLock(path, async () => {
      throw new Error('the install failed')
    })).rejects.toThrow('the install failed')
    expect(existsSync(path)).toBe(false)
  })

  it('fails when the directory does not exist', async () => {
    await expect(withProcessLock(join(directory, 'absent', 'install.lock'), async () => undefined)).rejects.toThrow('ENOENT')
  })
})

describe('prepareHermesInstall', () => {
  it('creates the shared home and installs every extra under the lock', async () => {
    const home = join(directory, 'shared', '.hermes')
    const command = vi.fn(async () => {
      expect(existsSync(home)).toBe(true)
      expect(existsSync(join(directory, 'shared', 'install.lock'))).toBe(true)
    })
    await prepareHermesInstall(home, command)
    expect(command.mock.calls).toEqual([
      [
        ['pm', 'install', '--extra', 'all'],
      ],
    ])
    expect(existsSync(join(directory, 'shared', 'install.lock'))).toBe(false)
  })
})

describe('stopHermesGateway', () => {
  it('stops the gateway of the stated home', async () => {
    const command = vi.fn(async () => {})
    await stopHermesGateway(directory, command)
    expect(command.mock.calls).toEqual([
      [
        ['gateway', 'stop'],
      ],
    ])
  })
})
