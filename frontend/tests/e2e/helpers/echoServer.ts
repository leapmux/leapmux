import type { AddressInfo } from 'node:net'
import { createConnection, createServer } from 'node:net'

/** Start a loopback TCP echo server and return its bound port and stop function. */
export async function startEchoServer(): Promise<{ port: number, stop: () => Promise<void> }> {
  const server = createServer((socket) => {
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
    stop: () => new Promise(resolve => server.close(() => resolve())),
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
 * Connect to a loopback port, send `line`, and return what came back once it
 * holds `line`. The promise rejects when the connection fails.
 */
export function echoThroughPort(port: number, line: string): Promise<string> {
  return new Promise<string>((resolve, reject) => {
    const sock = createConnection({ host: '127.0.0.1', port }, () => {
      sock.write(`${line}\n`)
    })
    let received = ''
    sock.on('data', (chunk) => {
      received += chunk.toString('utf8')
      if (received.includes(line)) {
        sock.end()
        resolve(received)
      }
    })
    sock.once('error', reject)
  })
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
