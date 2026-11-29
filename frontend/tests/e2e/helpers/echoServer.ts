import type { AddressInfo, Socket } from 'node:net'
import { createConnection, createServer } from 'node:net'

/** A loopback TCP echo server that `startEchoServer` started. */
export interface EchoServer {
  port: number
  /** End every open connection and stop listening. */
  stop: () => Promise<void>
  /** The number of connections that the server holds open now. */
  openConnections: () => number
}

/** Start a loopback TCP echo server on a free port. */
export async function startEchoServer(): Promise<EchoServer> {
  const open = new Set<Socket>()
  const server = createServer((socket) => {
    open.add(socket)
    socket.once('close', () => open.delete(socket))
    // A peer that resets the connection must not end the test process with
    // an unhandled `error` event. The `close` event follows the destroy.
    socket.on('error', () => socket.destroy())
    socket.on('data', (chunk) => {
      socket.write(chunk)
    })
  })
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', () => resolve())
  })
  const addr = server.address() as AddressInfo
  return {
    port: addr.port,
    // `server.close` waits for every connection to end, so a connection that a
    // failed test left open would hold the stop for good.
    stop: () => new Promise((resolve) => {
      for (const socket of open)
        socket.destroy()
      server.close(() => resolve())
    }),
    openConnections: () => open.size,
  }
}

/** Find a free local TCP port for `tunnel forward`. */
export async function pickFreePort(): Promise<number> {
  const server = createServer()
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', () => resolve())
  })
  const port = (server.address() as AddressInfo).port
  await new Promise<void>(resolve => server.close(() => resolve()))
  return port
}

/**
 * Connect to a loopback port, send `line`, and wait until what came back holds
 * `line`. The connection stays open: the caller ends or destroys `socket`. The
 * promise rejects when the connection fails before the echo arrives.
 */
export function openEchoConnection(port: number, line: string): Promise<{ socket: Socket, received: string }> {
  return new Promise((resolve, reject) => {
    const socket = createConnection({ host: '127.0.0.1', port }, () => {
      socket.write(`${line}\n`)
    })
    let received = ''
    socket.on('data', (chunk) => {
      received += chunk.toString('utf8')
      if (received.includes(line))
        resolve({ socket, received })
    })
    // After the echo arrived, a failure of the open connection reaches this
    // listener too, where the reject of a settled promise does nothing. A
    // connection that its peer resets therefore ends without an unhandled
    // `error` event.
    socket.on('error', reject)
  })
}

/**
 * Connect to a loopback port, send `line`, and return what came back once it
 * holds `line`. The promise rejects when the connection fails.
 */
export async function echoThroughPort(port: number, line: string): Promise<string> {
  const { socket, received } = await openEchoConnection(port, line)
  socket.end()
  return received
}

/**
 * Try one connection to a loopback port, and return the error code of a
 * refused connection, or 'connected' when something still listens there.
 */
export function connectionResult(port: number): Promise<string> {
  return new Promise<string>((resolve) => {
    const sock = createConnection({ host: '127.0.0.1', port }, () => {
      sock.destroy()
      resolve('connected')
    })
    sock.once('error', (err: NodeJS.ErrnoException) => resolve(err.code ?? err.message))
  })
}
