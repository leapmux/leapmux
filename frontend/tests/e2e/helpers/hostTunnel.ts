import type { Buffer } from 'node:buffer'
import type { AddressInfo, Socket } from 'node:net'
import type { Duplex } from 'node:stream'
import { createServer } from 'node:http'
import { connect } from 'node:net'

/** An HTTP proxy that reaches only the hosts of its table. */
export interface HostTunnel {
  /** The proxy URL for `HTTPS_PROXY`. */
  url: string
  /** The authorities of the tunnels that the proxy opened, in order, such as `api.example.com:443`. */
  opened: () => readonly string[]
  close: () => Promise<void>
}

/**
 * Start a proxy that connects each authority of `hosts` to a loopback port, and refuses every other request.
 *
 * Some agents send a native option only to the fixed host of one model service. Point such an authority at a TLS
 * listener in front of the mock model server. The agent then sends its real request, and nothing leaves the machine.
 */
export async function startHostTunnel(hosts: Readonly<Record<string, number>>): Promise<HostTunnel> {
  const sockets = new Set<Duplex>()
  const opened: string[] = []
  const track = (socket: Duplex) => {
    sockets.add(socket)
    socket.once('close', () => sockets.delete(socket))
    // A peer that resets its connection must not end the test process.
    socket.on('error', () => socket.destroy())
  }
  const server = createServer((_request, response) => {
    response.writeHead(403, { 'content-length': '0' }).end()
  })
  server.on('connection', (socket: Socket) => track(socket))
  server.on('connect', (request, socket: Duplex, head: Buffer) => {
    const authority = request.url ?? ''
    const port = Object.hasOwn(hosts, authority)
      ? hosts[authority]
      : undefined
    if (port === undefined) {
      socket.end('HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\nConnection: close\r\n\r\n')
      return
    }
    opened.push(authority)
    const peer = connect(port, '127.0.0.1', () => {
      socket.write('HTTP/1.1 200 Connection Established\r\n\r\n')
      if (head.length > 0)
        peer.write(head)
      peer.pipe(socket)
      socket.pipe(peer)
    })
    track(peer)
    peer.once('close', () => socket.destroy())
    socket.once('close', () => peer.destroy())
  })
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', resolve)
  })
  return {
    url: `http://127.0.0.1:${(server.address() as AddressInfo).port}`,
    opened: () => opened,
    close: async () => {
      const closed = new Promise<void>((resolve, reject) => {
        server.close(error => error
          ? reject(error)
          : resolve())
      })
      for (const socket of sockets)
        socket.destroy()
      await closed
    },
  }
}
