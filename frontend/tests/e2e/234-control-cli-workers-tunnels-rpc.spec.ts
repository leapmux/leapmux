/**
 * End-to-end coverage for worker, tunnel, events, and rpc CLI commands against
 * a live Hub, Workers, real TCP servers, and real SMTP capture:
 *
 *   worker list|get|info|ping|rename|deregister|key create|key extend|key revoke|email-instructions|pins list|pins get|pins remove,
 *   tunnel forward|connect,
 *   events,
 *   rpc.
 */

import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { clearSmtpViaAPI, configureCaptureSmtpViaAPI, elevateSessionViaAPI, loginViaAPI, TEST_ADMIN_PASSWORD, waitForEmailEnabled } from './helpers/api'
import { withCleanup } from './helpers/cleanup'
import { mintCLITokenForAdmin, mintInteractiveOAuthCLI, runCLI, spawnCLILive, startControlEventStream } from './helpers/cli'
import { connectionResult, echoThroughPort, openEchoConnection, startEchoServer } from './helpers/echoServer'
import { readTextIfPresent } from './helpers/fileText'
import { startCaptureSmtpServer } from './helpers/mail'
import { spawnRegisteredWorker } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { createTestDirectory } from './helpers/runDirectory'
import { findFreePort, getGlobalState } from './helpers/server'
import { createServerOutput } from './helpers/serverOutput'

test.describe('control CLI workers, tunnels, events, and rpc', () => {
  test('inspects workers, pins, registration keys including email, and renames and deregisters a secondary worker', async ({ leapmuxServer }) => {
    const cli = await mintInteractiveOAuthCLI(leapmuxServer)

    const listed = await runCLI(cli, ['worker', 'list']) as {
      workers: Array<{ id: string, online: boolean }>
    }
    expect(listed.workers.some(w => w.id === leapmuxServer.workerId && w.online)).toBe(true)

    const got = await runCLI(cli, ['worker', 'get', leapmuxServer.workerId]) as { id: string }
    expect(got.id).toBe(leapmuxServer.workerId)

    const info = await runCLI(cli, ['worker', 'info', leapmuxServer.workerId]) as {
      os?: string
      arch?: string
      hostname?: string
    }
    expect(info.os || info.hostname).toBeTruthy()

    const ping = await runCLI(cli, ['worker', 'ping', leapmuxServer.workerId]) as {
      ok?: boolean
      rtt_ms?: number
      latency_ms?: number
    }
    expect(ping).toBeTruthy()

    // TOFU pins populated by `worker info`/`worker ping` above.
    const pins = await runCLI(cli, ['worker', 'pins', 'list']) as {
      pins: Array<{ worker_id: string, fingerprint?: string }>
    }
    expect(pins.pins.some(p => p.worker_id === leapmuxServer.workerId)).toBe(true)

    const pinGot = await runCLI(cli, [
      'worker',
      'pins',
      'get',
      leapmuxServer.workerId,
    ]) as { worker_id: string }
    expect(pinGot.worker_id).toBe(leapmuxServer.workerId)

    await runCLI(cli, [
      'worker',
      'pins',
      'remove',
      leapmuxServer.workerId,
    ])
    const pinsAfterRemove = await runCLI(cli, ['worker', 'pins', 'list']) as {
      pins: Array<{ worker_id: string }>
    }
    expect(pinsAfterRemove.pins.some(p => p.worker_id === leapmuxServer.workerId)).toBe(false)

    // Registration keys: create, extend, email (via real capture SMTP), and revoke.
    // Use a disposable user created with a verified email so the hub's cached UserInfo
    // carries `email_verified=true` immediately and the shared admin account stays unmodified.
    const smtp = await startCaptureSmtpServer()
    await elevateSessionViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, TEST_ADMIN_PASSWORD)
    const mailUser = `e2e-wkmail-${Date.now()}`
    const mailPass = 'WorkerMail-E2E-2026!'
    const createdMailUser = await runCLI(cli, [
      'admin',
      'user',
      'create',
      mailUser,
      '--password',
      mailPass,
      '--email',
      'worker-mail-e2e@test.local',
      '--email-verified',
    ]) as { id: string }
    await withCleanup(async () => {
      await configureCaptureSmtpViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, smtp)
      await waitForEmailEnabled(leapmuxServer.hubUrl)
      const mailCookie = await loginViaAPI(leapmuxServer.hubUrl, mailUser, mailPass)
      const mailCli = await mintInteractiveOAuthCLI(
        { hubUrl: leapmuxServer.hubUrl, adminToken: mailCookie },
        {
          password: mailPass,
          scopes: ['account:read', 'worker:read', 'worker:admin'],
          elevate: true,
        },
      )

      const createdKey = await runCLI(mailCli, ['worker', 'key', 'create']) as { key: string }
      expect(createdKey.key).toBeTruthy()

      // Freshly minted keys are not yet in the extension window; confirm the real
      // Hub enforces that guard through `worker key extend`.
      await expect(runCLI(mailCli, [
        'worker',
        'key',
        'extend',
        createdKey.key,
      ])).rejects.toMatchObject({ code: 'conflict' })

      const emailWait = smtp.waitForMessage()
      const emailed = await runCLI(mailCli, [
        'worker',
        'email-instructions',
      ]) as { sent: boolean }
      expect(emailed.sent).toBe(true)
      const receivedMail = await emailWait
      expect(receivedMail).toContain('leapmux daemon worker register')
      expect(receivedMail).not.toContain('registration-key')

      await runCLI(mailCli, [
        'worker',
        'key',
        'revoke',
        createdKey.key,
      ])
    }, async () => {
      await runCLI(cli, [
        'admin',
        'user',
        'delete',
        createdMailUser.id,
        '--force',
      ]).catch(() => {})
      await clearSmtpViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken).catch(() => {})
      await smtp.stop()
    })

    // Register a disposable 2nd worker, rename it via `worker rename`, and deregister it via `worker deregister`.
    const extraDataDir = createTestDirectory('leapmux-extra-worker-')
    const extra = await spawnRegisteredWorker({
      hubUrl: leapmuxServer.hubUrl,
      adminToken: leapmuxServer.adminToken,
    }, {
      name: 'cli-deregister-target',
      dataDir: extraDataDir,
      env: leapmuxServer.agentEnv,
      output: createServerOutput(),
    })
    try {
      const renamed = await runCLI(cli, [
        'worker',
        'rename',
        extra.workerId,
        'cli-renamed-target',
      ]) as {
        id: string
        name: string
      }
      expect(renamed).toEqual({ id: extra.workerId, name: 'cli-renamed-target' })

      const renamedInfo = await runCLI(cli, ['worker', 'info', 'name:cli-renamed-target']) as {
        id: string
        name?: string
      }
      expect(renamedInfo.id).toBe(extra.workerId)
      expect(renamedInfo.name).toBe('cli-renamed-target')

      const listedAfterRename = await runCLI(cli, ['worker', 'list']) as {
        workers: Array<{ id: string, name?: string }>
      }
      expect(listedAfterRename.workers.find(w => w.id === extra.workerId)?.name).toBe('cli-renamed-target')

      await runCLI(cli, ['worker', 'deregister', extra.workerId])
      const afterDereg = await runCLI(cli, ['worker', 'list']) as {
        workers: Array<{ id: string }>
      }
      expect(afterDereg.workers.some(w => w.id === extra.workerId)).toBe(false)
    }
    finally {
      await stopProcess(extra.proc)
    }
  })

  test('forwards TCP ports and pipes stdio through E2EE tunnels plus exercises events and rpc', async ({ authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const echo = await startEchoServer()
    try {
      // 1. `tunnel connect` stdio round-trip over Noise_NK E2EE.
      const connProc = spawnCLILive(cli, [
        'tunnel',
        'connect',
        `127.0.0.1:${echo.port}`,
        '--worker',
        leapmuxServer.workerId,
      ])
      try {
        connProc.child.stdin?.write('TUNNEL_STDIO_HELLO\n')
        await expect.poll(() => connProc.stdout()).toContain('TUNNEL_STDIO_HELLO')
      }
      finally {
        await connProc.stop()
      }

      // 2. `tunnel forward` TCP round-trip over Noise_NK E2EE.
      const localPort = await findFreePort('127.0.0.1')
      const fwdProc = spawnCLILive(cli, [
        'tunnel',
        'forward',
        `${localPort}:127.0.0.1:${echo.port}`,
        '--worker',
        leapmuxServer.workerId,
      ], { json: true })
      try {
        await expect.poll(() => fwdProc.stdout() + fwdProc.stderr()).toContain(String(localPort))
        expect(await echoThroughPort(localPort, 'TUNNEL_FORWARD_PING')).toContain('TUNNEL_FORWARD_PING')
      }
      finally {
        await fwdProc.stop()
      }
    }
    finally {
      await echo.stop()
    }

    // 3. `rpc` against both the Hub and a Worker inner procedure.
    const hubRpc = await runCLI(cli, [
      'rpc',
      'WorkspaceService/ListWorkspaces',
      '{}',
    ]) as { workspaces: Array<{ id: string }> }
    expect(hubRpc.workspaces.some(w => w.id === authenticatedWorkspace.workspaceId)).toBe(true)

    const workerRpc = await runCLI(cli, [
      'rpc',
      'WorkerTerminalService/ListAvailableShells',
      '{}',
      '--worker',
      leapmuxServer.workerId,
    ]) as { shells: string[] }
    expect(workerRpc.shells.length).toBeGreaterThan(0)

    // 4. `events` live stream receives workspace updates cleanly.
    const stream = startControlEventStream(cli, [
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--kind',
      'stream.ready',
    ])
    try {
      await expect.poll(() => stream.events().map(e => e.kind)).toContain('stream.ready')
    }
    finally {
      stream.child.kill('SIGINT')
      await stream.finished
    }
  })

  // Inside a tab the CLI talks to the tab's control socket, and the tab's
  // Worker carries the tunnel. No command here passes --hub.
  test('opens tunnels from inside a terminal tab through the tab socket', async ({ authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { binaryPath } = getGlobalState()
    const outputDir = createTestDirectory('leapmux-tab-tunnel-')
    const echo = await startEchoServer()
    const openTerminal = async () => (await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
    ]) as { id: string }).id
    const siblingOutput = createServerOutput()
    const sibling = await spawnRegisteredWorker({
      hubUrl: leapmuxServer.hubUrl,
      adminToken: leapmuxServer.adminToken,
    }, {
      name: 'tab-tunnel-target',
      dataDir: createTestDirectory('leapmux-tab-tunnel-worker-'),
      env: leapmuxServer.agentEnv,
      output: siblingOutput,
    })
    try {
      // 1. `tunnel connect` to the tab's own Worker, which dials the target
      //    itself.
      const terminalId = await openTerminal()
      const connectOut = join(outputDir, 'connect.out')
      await runCLI(cli, [
        'terminal',
        'run',
        terminalId,
        `printf 'TAB_TUNNEL_STDIO\\n' | ${binaryPath} tunnel connect 127.0.0.1:${echo.port} > ${connectOut}`,
      ])
      await expect.poll(() => readTextIfPresent(connectOut)).toContain('TAB_TUNNEL_STDIO')

      // 2. `tunnel forward` to another Worker, over a channel that the tab's
      //    Worker opens.
      const localPort = await findFreePort('127.0.0.1')
      const forwardOut = join(outputDir, 'forward.out')
      const siblingMark = siblingOutput.mark()
      await runCLI(cli, [
        'terminal',
        'run',
        terminalId,
        `${binaryPath} tunnel forward ${localPort}:127.0.0.1:${echo.port} --worker ${sibling.workerId} > ${forwardOut} 2>&1`,
      ])
      await expect.poll(() => readTextIfPresent(forwardOut)).toContain(String(localPort))
      expect(await echoThroughPort(localPort, 'TAB_TUNNEL_FORWARD')).toContain('TAB_TUNNEL_FORWARD')
      await expect.poll(() => siblingOutput.since(siblingMark)).toContain('tunnel connection opened')

      // 3. The tunnel ends with its tab. One connection stays open through
      //    the tunnel while the tab closes. The echo server must then see
      //    that connection end, which proves that both Workers released the
      //    path to the target. A refused port alone proves only that the
      //    command's process ended.
      //    The Worker ends every process of a terminal that closes, a detached
      //    one included, so the command cannot outlive the tab and report the
      //    closed socket here. The CLI's own tests cover that report, against
      //    a real tab socket that closes under a running command.
      const held = await openEchoConnection(localPort, 'TAB_TUNNEL_HELD')
      try {
        await expect.poll(() => echo.openConnections()).toBe(1)
        await runCLI(cli, [
          'tab',
          'close',
          terminalId,
          '--allow-busy',
        ])
        await expect.poll(() => echo.openConnections()).toBe(0)
        await expect.poll(() => connectionResult(localPort)).toBe('ECONNREFUSED')
      }
      finally {
        held.socket.destroy()
      }

      // 4. Inside a tab, the listener must bind a loopback address.
      const secondTerminalId = await openTerminal()
      const bindOut = join(outputDir, 'bind.out')
      await runCLI(cli, [
        'terminal',
        'run',
        secondTerminalId,
        `${binaryPath} tunnel forward 0.0.0.0:${localPort}:127.0.0.1:${echo.port} --json > ${bindOut} 2>&1`,
      ])
      await expect.poll(() => readTextIfPresent(bindOut)).toContain('loopback address only')
      expect(readTextIfPresent(bindOut)).toContain('usage')
    }
    finally {
      await stopProcess(sibling.proc)
      await echo.stop()
    }
  })
})
