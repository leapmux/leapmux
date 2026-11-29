import { createServer } from 'node:net'
import { afterEach, describe, expect, it } from 'vitest'
import { connectionResult, echoThroughPort, pickFreePort, startEchoServer } from './echoServer'

// Each test stops what it started here, also when an assertion failed first.
const cleanups: Array<() => Promise<void>> = []

afterEach(async () => {
  for (const cleanup of cleanups.splice(0))
    await cleanup()
})

async function startedEchoServer(): Promise<{ port: number, stop: () => Promise<void> }> {
  const echo = await startEchoServer()
  cleanups.push(echo.stop)
  return echo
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

  it('refuses a connection after its stop', async () => {
    const echo = await startEchoServer()
    await echo.stop()

    expect(await connectionResult(echo.port)).toBe('ECONNREFUSED')
  })
})

describe('pickFreePort', () => {
  it('returns a port that a server can bind', async () => {
    const port = await pickFreePort()

    expect(port).toBeGreaterThan(0)
    const server = createServer()
    cleanups.push(() => new Promise(resolve => server.close(() => resolve())))
    await new Promise<void>((resolve, reject) => {
      server.once('error', reject)
      server.listen(port, '127.0.0.1', () => resolve())
    })
    expect(await connectionResult(port)).toBe('connected')
  })

  it('returns a port that nothing listens on', async () => {
    const port = await pickFreePort()

    expect(await connectionResult(port)).toBe('ECONNREFUSED')
  })
})

describe('echoThroughPort', () => {
  it('rejects when nothing listens on the port', async () => {
    const port = await pickFreePort()

    await expect(echoThroughPort(port, 'NOBODY')).rejects.toMatchObject({ code: 'ECONNREFUSED' })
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
    const port = await pickFreePort()

    expect(await connectionResult(port)).toBe('ECONNREFUSED')
  })
})
