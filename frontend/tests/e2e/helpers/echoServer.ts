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

  let stopping: Promise<void> | undefined
  async function closeServer(): Promise<void> {
    const listenerClosed = new Promise<void>((resolve, reject) => {
      server.close((error) => {
        if (error)
          reject(error)
        else
          resolve()
      })
    })
    // Node can close the listener before the sockets emit `close`. Wait for
    // those events too so the connection count is zero when stop resolves.
    const socketsClosed = Array.from(open, socket => new Promise<void>((resolve) => {
      socket.once('close', () => resolve())
      socket.destroy()
    }))
    await Promise.all([listenerClosed, ...socketsClosed])
  }

  return {
    port: addr.port,
    stop: () => stopping ??= closeServer(),
    openConnections: () => open.size,
  }
}

/**
 * Connect to a loopback port, send `line`, and wait until what came back holds
 * `line`. The connection stays open: the caller ends or destroys `socket`. The
 * promise rejects when the connection fails before the echo arrives, and when
 * the peer closes the connection before the echo arrives.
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
    // A tunnel half-closes its local connection when its remote stream ends,
    // so a peer can end the connection cleanly before any echo. Without this
    // reject, the promise would never settle. After the echo, `received` holds
    // `line`, so a held connection that ends later rejects nothing. A failed
    // connection emits `error` before `close`, so the error stays the reason.
    const rejectBeforeEcho = () => {
      if (!received.includes(line)) {
        reject(new Error(`the peer closed the connection before the echo of ${JSON.stringify(line)} `
          + `arrived on port ${port}; received ${JSON.stringify(received)}`))
      }
    }
    socket.once('end', rejectBeforeEcho)
    socket.once('close', rejectBeforeEcho)
  })
}

/**
 * Connect to a loopback port, send `line`, and return what came back once it
 * holds `line`. The promise rejects when the connection fails, and when the
 * peer closes the connection before the echo arrives.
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
