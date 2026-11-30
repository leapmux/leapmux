import type { AddressInfo } from 'node:net'
import type { EchoServer } from './echoServer'
import { createServer, Server } from 'node:net'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { connectionResult, echoThroughPort, openEchoConnection, startEchoServer } from './echoServer'

// Each test stops what it started here, also when an assertion failed first.
const cleanups: Array<() => Promise<void>> = []

afterEach(async () => {
  for (const cleanup of cleanups.splice(0))
    await cleanup()
})

async function startedEchoServer(): Promise<EchoServer> {
  const echo = await startEchoServer()
  cleanups.push(echo.stop)
  return echo
}

/** Hold a local TCP port with an outgoing connection and no listener. */
async function heldClientPort(): Promise<number> {
  const echo = await startedEchoServer()
  const { socket } = await openEchoConnection(echo.port, 'HELD_CLIENT_PORT')
  cleanups.push(async () => {
    socket.destroy()
  })
  const port = socket.localPort
  if (port === undefined)
    throw new Error('The connected socket has no local port.')
  return port
}

/**
 * Start a loopback server that reads the first chunk of each connection and
 * then ends the connection cleanly, without an echo. A tunnel whose remote
 * stream ends before the echo looks like this to its local client.
 */
async function startedSilentServer(): Promise<number> {
  const server = createServer((socket) => {
    socket.on('error', () => socket.destroy())
    socket.once('data', () => socket.end())
  })
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', () => resolve())
  })
  cleanups.push(() => new Promise(resolve => server.close(() => resolve())))
  return (server.address() as AddressInfo).port
}

describe('startEchoServer', () => {
  it('echoes what a client sends', async () => {
    const echo = await startedEchoServer()

    expect(await echoThroughPort(echo.port, 'ECHO_HELPER')).toContain('ECHO_HELPER')
  })

  it('serves two clients at once', async () => {
    const echo = await startedEchoServer()

    const answers = await Promise.all([
      echoThroughPort(echo.port, 'FIRST_CLIENT'),
      echoThroughPort(echo.port, 'SECOND_CLIENT'),
    ])

    // Each client reads its own line, and never the line of the other one.
    expect(answers[0]).toContain('FIRST_CLIENT')
    expect(answers[0]).not.toContain('SECOND_CLIENT')
    expect(answers[1]).toContain('SECOND_CLIENT')
    expect(answers[1]).not.toContain('FIRST_CLIENT')
  })

  it('closes its listener on stop', async () => {
    const close = vi.spyOn(Server.prototype, 'close')
    try {
      const echo = await startedEchoServer()
      await echo.stop()

      expect(close).toHaveBeenCalledOnce()
      expect(close.mock.contexts[0]).toMatchObject({ listening: false })
    }
    finally {
      close.mockRestore()
    }
  })

  it('counts a connection while it is open', async () => {
    const echo = await startedEchoServer()
    expect(echo.openConnections()).toBe(0)

    const { socket } = await openEchoConnection(echo.port, 'COUNTED')
    cleanups.push(async () => {
      socket.destroy()
    })
    expect(echo.openConnections()).toBe(1)

    socket.end()
    await vi.waitFor(() => expect(echo.openConnections()).toBe(0))
  })

  it('forgets a connection that its client resets', async () => {
    const echo = await startedEchoServer()
    const { socket } = await openEchoConnection(echo.port, 'RESET')
    expect(echo.openConnections()).toBe(1)

    socket.resetAndDestroy()

    await vi.waitFor(() => expect(echo.openConnections()).toBe(0))
  })

  it('waits for every open connection to close when stopped', async () => {
    const echo = await startedEchoServer()
    const connections = await Promise.all([
      openEchoConnection(echo.port, 'FIRST_OPEN'),
      openEchoConnection(echo.port, 'SECOND_OPEN'),
    ])
    const clientsClosed = connections.map(({ socket }) => new Promise<void>(resolve => socket.once('close', () => resolve())))

    expect(echo.openConnections()).toBe(2)
    const stopAndCheck = async () => {
      await echo.stop()
      expect(echo.openConnections()).toBe(0)
    }
    await Promise.all([
      stopAndCheck(),
      stopAndCheck(),
    ])

    await Promise.all(clientsClosed)
  })
})

describe('openEchoConnection', () => {
  it('keeps the connection open after the echo', async () => {
    const echo = await startedEchoServer()

    const { socket, received } = await openEchoConnection(echo.port, 'HELD_OPEN')
    cleanups.push(async () => {
      socket.destroy()
    })

    expect(received).toContain('HELD_OPEN')
    expect(echo.openConnections()).toBe(1)
    // A connection that the helper half-closed still counts as open for a
    // moment, and then ends without any act of the caller. A second line that
    // comes back proves that both directions are open.
    expect(socket.writable).toBe(true)
    const secondEcho = new Promise<void>((resolve) => {
      let echoed = ''
      socket.on('data', (chunk) => {
        echoed += chunk.toString('utf8')
        if (echoed.includes('SECOND_LINE'))
          resolve()
      })
    })
    socket.write('SECOND_LINE\n')
    await secondEcho
    expect(echo.openConnections()).toBe(1)
  })

  it('rejects when nothing listens on the port', async () => {
    const port = await heldClientPort()

    await expect(openEchoConnection(port, 'NOBODY')).rejects.toMatchObject({ code: 'ECONNREFUSED' })
  })

  it('rejects when the peer ends the connection before the echo', async () => {
    const port = await startedSilentServer()

    await expect(openEchoConnection(port, 'NEVER_ECHOED')).rejects.toThrow(/closed the connection before the echo/)
  })
})

describe('echoThroughPort', () => {
  it('rejects when nothing listens on the port', async () => {
    const port = await heldClientPort()

    await expect(echoThroughPort(port, 'NOBODY')).rejects.toMatchObject({ code: 'ECONNREFUSED' })
  })

  it('rejects when the peer ends the connection before the echo', async () => {
    const port = await startedSilentServer()

    await expect(echoThroughPort(port, 'NEVER_ECHOED')).rejects.toThrow(/closed the connection before the echo/)
  })
})

describe('connectionResult', () => {
  it('reports a listening port as connected', async () => {
    const echo = await startedEchoServer()

    expect(await connectionResult(echo.port)).toBe('connected')
  })

  // Both tunnel specs prove the end of a tunnel with this value, so it must
  // differ from the result for a port that still listens.
  it('reports the code of a refused connection', async () => {
    const port = await heldClientPort()

    expect(await connectionResult(port)).toBe('ECONNREFUSED')
  })
})
