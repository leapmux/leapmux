import type { HostTunnel } from './hostTunnel'
import { Buffer } from 'node:buffer'
import { request } from 'node:http'
import { connect } from 'node:net'
import { afterEach, describe, expect, it } from 'vitest'
import { startEchoServer } from './echoServer'
import { startHostTunnel } from './hostTunnel'

const cleanups: (() => Promise<void>)[] = []

afterEach(async () => {
  for (const cleanup of cleanups.splice(0).reverse())
    await cleanup()
})

async function echo() {
  const server = await startEchoServer()
  cleanups.push(server.stop)
  return server
}

async function tunnel(hosts: Record<string, number>): Promise<HostTunnel> {
  const started = await startHostTunnel(hosts)
  cleanups.push(started.close)
  return started
}

/** Ask the proxy for one authority, and return its status and what comes back for `line`. */
async function throughTunnel(proxy: HostTunnel, authority: string, line: string): Promise<{ status: number, echoed: string }> {
  const { hostname, port } = new URL(proxy.url)
  return new Promise((resolve, reject) => {
    const open = request({
      hostname,
      port,
      method: 'CONNECT',
      path: authority,
    })
    open.once('error', reject)
    open.once('connect', (response, socket) => {
      const status = response.statusCode ?? 0
      if (status !== 200) {
        socket.destroy()
        resolve({ status, echoed: '' })
        return
      }
      socket.once('data', (chunk: Buffer) => {
        socket.destroy()
        resolve({
          status,
          echoed: chunk.toString(),
        })
      })
      socket.write(line)
    })
    open.end()
  })
}

describe('startHostTunnel', () => {
  it('connects a listed authority to its loopback port', async () => {
    const server = await echo()
    const proxy = await tunnel({ 'api.example.com:443': server.port })
    expect(await throughTunnel(proxy, 'api.example.com:443', 'hello')).toEqual({ status: 200, echoed: 'hello' })
    expect(proxy.opened()).toEqual(['api.example.com:443'])
  })

  it.each([
    'other.example.com:443',
    'api.example.com:80',
    'toString',
    '',
  ])('refuses the authority %j', async (authority) => {
    const server = await echo()
    const proxy = await tunnel({ 'api.example.com:443': server.port })
    expect((await throughTunnel(proxy, authority, 'hello')).status).toBe(403)
    expect(proxy.opened()).toEqual([])
    expect(server.openConnections()).toBe(0)
  })

  it('refuses a plain request', async () => {
    const proxy = await tunnel({})
    expect((await fetch(proxy.url)).status).toBe(403)
  })

  it('passes the bytes that follow the request in the same packet', async () => {
    const server = await echo()
    const proxy = await tunnel({ 'api.example.com:443': server.port })
    const answer = await new Promise<string>((resolve, reject) => {
      const socket = connect(Number(new URL(proxy.url).port), '127.0.0.1')
      let received = ''
      socket.on('error', reject)
      socket.on('data', (chunk: Buffer) => {
        received += chunk.toString()
        if (received.endsWith('early')) {
          socket.destroy()
          resolve(received)
        }
      })
      socket.write(Buffer.from('CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443\r\n\r\nearly'))
    })
    expect(answer).toContain('200 Connection Established')
  })

  it('ends its open tunnels when it closes', async () => {
    const server = await echo()
    const proxy = await startHostTunnel({ 'api.example.com:443': server.port })
    const { hostname, port } = new URL(proxy.url)
    const ended = new Promise<void>((resolve, reject) => {
      const open = request({
        hostname,
        port,
        method: 'CONNECT',
        path: 'api.example.com:443',
      })
      open.once('error', reject)
      open.once('connect', (_response, socket) => {
        socket.once('close', () => resolve())
        socket.resume()
        void proxy.close().catch(reject)
      })
      open.end()
    })
    await ended
    await expect.poll(() => server.openConnections()).toBe(0)
  })
})
