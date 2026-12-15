import { EventEmitter } from 'node:events'
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

interface StopCall {
  binaryPath: string
  dataDir: string | undefined
  configPath: string | undefined
  args: readonly string[]
}

const stopCalls: StopCall[] = []

function argumentOf(args: readonly string[], flag: string): string | undefined {
  const index = args.indexOf(flag)
  return index < 0
    ? undefined
    : args[index + 1]
}

vi.mock('node:child_process', async (importOriginal) => {
  const actual = await importOriginal<typeof import('node:child_process')>()
  return {
    ...actual,
    execFile: (file: string, args: readonly string[], _options: unknown, callback: (error: Error | null, stdout: string, stderr: string) => void) => {
      stopCalls.push({
        binaryPath: file,
        dataDir: argumentOf(args, '--data-dir'),
        configPath: argumentOf(args, '--config'),
        args: [...args],
      })
      queueMicrotask(() => callback(null, '', ''))
      return new EventEmitter()
    },
  }
})

const { recordRemoteHome, stopRecordedRemoteWorkers } = await import('./remoteWorkers')

let root: string

beforeEach(() => {
  const scratch = resolve(import.meta.dirname, '../../../..', '.tmp')
  mkdirSync(scratch, { recursive: true })
  root = mkdtempSync(join(scratch, 'remote-workers-'))
})

afterEach(() => {
  stopCalls.length = 0
  rmSync(root, { recursive: true, force: true })
})

/** Lay out one stopped remote Worker data directory under `remoteHome`, and return it. */
function layOutRemoteWorker(remoteHome: string, hub: string): string {
  const dataDir = join(remoteHome, '.local', 'share', 'leapmux', 'ssh-worker', 'hubs', hub)
  mkdirSync(join(dataDir, 'lifecycle'), { recursive: true })
  writeFileSync(join(dataDir, 'lifecycle', 'runtime.lock'), '')
  return dataDir
}

function recordHome(name: string): { remoteHome: string, configPath: string } {
  const remoteHome = join(root, name, 'remote-home')
  const configPath = join(root, name, 'remote-worker-stop.yaml')
  mkdirSync(remoteHome, { recursive: true })
  recordRemoteHome(join(root, 'run'), { binaryPath: '/run/leapmux', remoteHome, configPath })
  return { remoteHome, configPath }
}

describe('recorded remote homes', () => {
  it('does nothing when the run recorded no remote home', async () => {
    await expect(stopRecordedRemoteWorkers(join(root, 'run'))).resolves.toBeUndefined()
    expect(stopCalls).toEqual([])
  })

  it('stops every remote Worker of each recorded home with the recorded binary and config', async () => {
    const first = recordHome('first')
    const second = recordHome('second')
    const firstWorker = layOutRemoteWorker(first.remoteHome, 'aaaa')
    const secondWorker = layOutRemoteWorker(second.remoteHome, 'bbbb')

    await stopRecordedRemoteWorkers(join(root, 'run'))

    // The command limits its own wait, so a stuck shutdown fails within the test's time instead of the default 3 minutes.
    expect(stopCalls.find(call => call.dataDir === firstWorker)?.args).toEqual([
      'daemon',
      'worker',
      'stop',
      '--config',
      first.configPath,
      '--data-dir',
      firstWorker,
      '--timeout',
      '60000ms',
    ])
    expect(stopCalls.map(({ args: _args, ...call }) => call).sort((a, b) => a.dataDir!.localeCompare(b.dataDir!))).toEqual([
      { binaryPath: '/run/leapmux', dataDir: firstWorker, configPath: first.configPath },
      { binaryPath: '/run/leapmux', dataDir: secondWorker, configPath: second.configPath },
    ].sort((a, b) => a.dataDir.localeCompare(b.dataDir)))
  })

  it('skips a recorded home that its fixture already removed', async () => {
    const removed = recordHome('removed')
    rmSync(removed.remoteHome, { recursive: true, force: true })

    await stopRecordedRemoteWorkers(join(root, 'run'))

    expect(stopCalls).toEqual([])
  })

  it('keeps one record for each remote home when the same home is recorded again', () => {
    recordHome('again')
    recordHome('again')
    const records = readdirSync(join(root, 'run', 'remote-homes'))
    expect(records).toHaveLength(1)
    expect(JSON.parse(readFileSync(join(root, 'run', 'remote-homes', records[0]!), 'utf8'))).toEqual({
      binaryPath: '/run/leapmux',
      remoteHome: join(root, 'again', 'remote-home'),
      configPath: join(root, 'again', 'remote-worker-stop.yaml'),
    })
  })

  it('refuses a record with a relative path', () => {
    expect(() => recordRemoteHome(join(root, 'run'), {
      binaryPath: 'leapmux',
      remoteHome: join(root, 'home'),
      configPath: join(root, 'config.yaml'),
    })).toThrow('absolute paths')
  })

  it('reports each invalid record and still stops the remote Workers of every valid one', async () => {
    const valid = recordHome('valid')
    const worker = layOutRemoteWorker(valid.remoteHome, 'aaaa')
    const records = join(root, 'run', 'remote-homes')
    writeFileSync(join(records, 'not-a-record.json'), '{}')
    writeFileSync(join(records, `${'a'.repeat(32)}.json`), 'not json')
    writeFileSync(join(records, `${'b'.repeat(32)}.json`), JSON.stringify({ binaryPath: 'leapmux', remoteHome: '/home', configPath: '/c.yaml' }))

    const error = await stopRecordedRemoteWorkers(join(root, 'run')).then(() => null, (reason: unknown) => reason)

    expect(error).toBeInstanceOf(AggregateError)
    expect((error as AggregateError).errors).toHaveLength(3)
    for (const reason of (error as AggregateError).errors)
      expect(String(reason)).toContain('Invalid remote home record')
    expect(stopCalls.map(call => call.dataDir)).toEqual([worker])
  })
})
