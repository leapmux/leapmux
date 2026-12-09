import type { ExecFileOptionsWithStringEncoding } from 'node:child_process'
import { chmodSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import { Server } from 'node:net'
import { basename, join, resolve } from 'node:path'
import { setImmediate } from 'node:timers/promises'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { withCleanup } from './cleanup'
import { ancestorInstructionsReport, refusedHostsReport, startSuiteServer } from './suiteServer'

/**
 * Every E2E run tests successful suite startup.
 * These unit cases test failures after the mock listener and data directory exist.
 * Failed startup must release both resources.
 */

const roots: string[] = []

afterEach(() => {
  for (const root of roots.splice(0))
    rmSync(root, { recursive: true, force: true })
})

function scratchRoot(): string {
  const scratch = resolve(import.meta.dirname, '../../../../.tmp')
  mkdirSync(scratch, { recursive: true })
  const root = mkdtempSync(join(scratch, 'suite-server-test-'))
  roots.push(root)
  return root
}

// Letta setup is external to suite-server ownership. Keep its command boundary controlled.
vi.mock('node:child_process', async (importOriginal) => {
  const actual = await importOriginal<typeof import('node:child_process')>()
  return {
    ...actual,
    execFile: (file: string, args: readonly string[], options: ExecFileOptionsWithStringEncoding, callback: (error: Error | null, stdout: string, stderr: string) => void) => {
      if (!/^letta(?:\.(?:exe|cmd|bat))?$/i.test(basename(file)))
        return actual.execFile(file, args, options, callback)
      queueMicrotask(() => callback(null, '', ''))
      return new actual.ChildProcess()
    },
  }
})

describe('startSuiteServer', () => {
  it('rejects when the binary does not exist', async () => {
    const root = scratchRoot()
    await expect(startSuiteServer({
      binaryPath: join(root, 'no-such-leapmux'),
      tmpDir: root,
      runRoot: root,
      env: {
        LEAPMUX_RUNTIME_DIR: join(root, 'r'),
      },
    }))
      .rejects
      .toThrow(/ENOENT|no-such-leapmux/)
  })

  it('removes the data directory it created when the start fails', async () => {
    // Startup creates this directory before it executes the binary. Failure must remove it.
    const root = scratchRoot()
    await startSuiteServer({
      binaryPath: join(root, 'no-such-leapmux'),
      tmpDir: root,
      runRoot: root,
      env: {
        LEAPMUX_RUNTIME_DIR: join(root, 'r'),
      },
    }).catch(() => {})
    expect(readdirSync(root).filter(entry => entry.startsWith('leapmux-e2e-dev-'))).toEqual([])
  })

  it('closes the model server it bound when the start fails', async () => {
    // Startup opens the mock listener before it executes the binary. Failure must close it.
    const root = scratchRoot()
    const before = activeServers()
    await startSuiteServer({
      binaryPath: join(root, 'no-such-leapmux'),
      tmpDir: root,
      runRoot: root,
      env: {
        LEAPMUX_RUNTIME_DIR: join(root, 'r'),
      },
    }).catch(() => {})
    expect(await settledNewServerCount(before)).toBe(0)
  })

  it.skipIf(process.platform === 'win32')('binds the hub\'s local IPC socket from --listen at a path that fits sun_path', async () => {
    // macOS limits a Unix socket path to 104 bytes. Deep workspaces require a separate short path.
    // The repeated --listen flag must supply that path.
    const root = scratchRoot()
    const { binary, recorded } = writeRecordingFakeBinary(root)

    // The fake hub exits 1, so the rejection is the expected outcome. Keep it:
    // a missing record then reports why the binary never ran, instead of an
    // anonymous ENOENT.
    let startFailure: unknown
    await startSuiteServer({
      binaryPath: binary,
      tmpDir: root,
      runRoot: root,
      env: {
        LEAPMUX_RUNTIME_DIR: join(root, 'r'),
      },
    })
      .catch((error: unknown) => { startFailure = error })
    let raw: string
    try {
      raw = readFileSync(recorded, 'utf8')
    }
    catch (error) {
      throw new AggregateError([error, startFailure], 'the recording fake hub left no record')
    }
    const record = JSON.parse(raw) as FakeRunRecord

    const sockets = record.argv.filter(entry => entry.startsWith('unix:'))
    expect(sockets, `the argv must specify one local IPC socket: ${JSON.stringify(record.argv)}`).toHaveLength(1)
    const socketPath = sockets[0]?.slice('unix:'.length) ?? ''
    // Leave room below the native Unix socket path limit.
    expect(socketPath.length, `socket path is ${socketPath.length} bytes: ${socketPath}`).toBeLessThan(104)
    expect(socketPath.endsWith('/hub.sock')).toBe(true)
    // The IPC socket must use its separate path.
    const dataDirIndex = record.argv.indexOf('--data-dir')
    expect(dataDirIndex).toBeGreaterThanOrEqual(0)
    expect(socketPath.startsWith(record.argv[dataDirIndex + 1] ?? '')).toBe(false)
    // The short path comes from the flag, not from an environment variable.
    expect(record.localListenEnv).toBeNull()
    expect(record.listenEnv).toBeNull()
  })

  it.skipIf(process.platform === 'win32')('asks for an ephemeral TCP port and builds the hub URL from the state file', async () => {
    // Request an ephemeral port to avoid a race between free-port detection and binding.
    // The fake Hub writes its resolved address into the state file.
    const root = scratchRoot()
    const { binary } = writeRecordingFakeBinary(root)

    const failure = await startSuiteServer({
      binaryPath: binary,
      tmpDir: root,
      runRoot: root,
      env: {
        LEAPMUX_RUNTIME_DIR: join(root, 'r'),
      },
    }).then(
      () => null,
      (error: unknown) => error,
    )
    expect(failure, 'the fake hub serves no API, so the start must fail').not.toBeNull()
    // The failed API wait must use the address from the state file.
    expect(String(failure)).toContain('localhost:44321')
  })
})

interface FakeRunRecord {
  argv: string[]
  listenEnv: string | null
  localListenEnv: string | null
}

/** Write a fake dev executable that records arguments and the resolved Hub address. */
function writeRecordingFakeBinary(root: string): { binary: string, recorded: string } {
  const binary = join(root, 'record-dev')
  const recorded = join(root, 'recorded.json')
  writeFileSync(binary, `#!/bin/sh
if [ "$1" = "daemon" ] && [ "$2" = "dev" ]; then
  node -e '
    const crypto = require("crypto"), fs = require("fs"), path = require("path");
    const recorded = process.argv[1];
    const args = process.argv.slice(2);
    const dataDir = args[args.indexOf("--data-dir") + 1];
    const unixEntry = args.find(a => a.startsWith("unix:")) ?? null;
    const hubDir = path.join(dataDir, "hub");
    fs.mkdirSync(hubDir, { recursive: true });
    // The endpoints file is the ready signal the suite waits for, so the record
    // lands first: a reader that wakes on the endpoints file must find the record.
    fs.writeFileSync(recorded, JSON.stringify({ argv: args, listenEnv: process.env.LEAPMUX_HUB_LISTEN ?? null, localListenEnv: process.env.LEAPMUX_HUB_LOCAL_LISTEN ?? null }));
    const canonical = fs.realpathSync.native(hubDir);
    const hash = crypto.createHash("sha256").update(canonical).digest("hex").slice(0, 16);
    const endpointsDir = path.join(process.env.LEAPMUX_RUNTIME_DIR, hash);
    fs.mkdirSync(endpointsDir, { recursive: true });
    const endpointsPath = path.join(endpointsDir, "endpoints.json");
    const pendingState = endpointsPath + ".tmp";
    fs.writeFileSync(pendingState, JSON.stringify({ pid: 1, listen: ["127.0.0.1:44321", unixEntry] }));
    fs.renameSync(pendingState, endpointsPath);
  ' ${JSON.stringify(recorded)} "$@"
  exit 1
fi
exit 0
`)
  chmodSync(binary, 0o755)
  return { binary, recorded }
}

/** Read actual TCP server identities. The positive control validates the runtime hook. */
function activeServers(): Set<Server> {
  const active = Reflect.get(process, '_getActiveHandles')
  if (typeof active !== 'function')
    throw new TypeError('The runtime does not supply process._getActiveHandles.')
  const handles: unknown = Reflect.apply(active, process, [])
  if (!Array.isArray(handles))
    throw new TypeError('The runtime returned an invalid active handle list.')
  return new Set(handles.filter((handle): handle is Server => handle instanceof Server))
}

/**
 * Wait for new server handles to disappear after close.
 * Compare identities because an earlier closed handle can disappear during this test.
 * Deferred handle removal needs another event-loop turn after the close callback.
 */
async function settledNewServerCount(before: ReadonlySet<Server>, timeoutMs = 30_000): Promise<number> {
  const deadline = Date.now() + timeoutMs
  const addedCount = () => [
    ...activeServers(),
  ].filter(server => !before.has(server)).length
  let count = addedCount()
  while (count !== 0 && Date.now() < deadline) {
    await setImmediate()
    count = addedCount()
  }
  return count
}

describe('activeServers', () => {
  it('sees a server open and close, so the leak assertion is not vacuous', async () => {
    const before = activeServers()
    const server = createServer()
    expect(before.has(server)).toBe(false)
    await new Promise<void>((resolve, reject) => {
      server.once('error', reject)
      server.listen(0, '127.0.0.1', () => {
        server.off('error', reject)
        resolve()
      })
    })
    await withCleanup(async () => {
      expect(activeServers().has(server)).toBe(true)
    }, () => new Promise<void>((resolve, reject) => {
      server.close(error => error
        ? reject(error)
        : resolve())
    }))
    expect(await settledNewServerCount(before)).toBe(0)
    expect(activeServers().has(server)).toBe(false)
  })
})

describe('refusedHostsReport', () => {
  it('states each refused host once, in a stable order, with its count', () => {
    expect(refusedHostsReport(new Map([
      ['github.com:443', 2],
      ['app.kiro.dev:443', 1],
    ]))).toEqual([
      'The mock proxy refused 1 request to app.kiro.dev:443.',
      'The mock proxy refused 2 requests to github.com:443.',
    ])
  })

  it('states nothing for a run that refused nothing', () => {
    expect(refusedHostsReport(new Map())).toEqual([])
  })
})

describe('ancestorInstructionsReport', () => {
  it('states nothing for a run whose requests held no ancestor instruction text', () => {
    expect(ancestorInstructionsReport(0)).toBe('')
  })

  it.each([
    [1, 'The mock refused 1 request that held'],
    [3, 'The mock refused 3 requests that held'],
  ])('states the count of %i refused requests', (count, start) => {
    expect(ancestorInstructionsReport(count)).toMatch(new RegExp(`^${start} an instruction file above the working directory of an agent\\.`))
  })
})
