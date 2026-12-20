import type { RegisteredWorkerOptions } from './nativeWorker'
import { existsSync } from 'node:fs'
import { mkdir, rm, writeFile } from 'node:fs/promises'
import { join, resolve } from 'node:path'
import { describe, expect, it, vi } from 'vitest'
import { deferred } from '../../../src/test-support/async'
import { fixtureService, gatewayController, hasIsolatedGatewaySuite, withHermesGatewayFixture } from './hermesGatewayFixture'

const fixture = vi.hoisted(() => ({
  spawn: vi.fn(),
  directory: vi.fn(),
  deregister: vi.fn(),
}))
vi.mock('./nativeWorker', () => ({
  spawnRegisteredWorker: fixture.spawn,
  withNativeWorker: vi.fn(),
}))
vi.mock('./runDirectory', () => ({ createTestDirectory: fixture.directory }))
vi.mock('./server', () => ({
  getGlobalState: () => ({
    setupEnv: { HOME: '/isolated' },
  }),
  hubSpawnEnv: () => ({}),
}))
vi.mock('./setupFixture', () => ({
  verifyFixtureRoots: async () => {},
}))
vi.mock('./api', () => ({
  getTestChannel: async () => ({
    callWorker: async () => ({ providers: [] }),
  }),
  deregisterWorkerViaAPI: fixture.deregister,
}))

describe('isolated Hermes gateway fixture', () => {
  it('requires only the suite marker even for empty private variables', () => {
    const marker = { LEAPMUX_E2E_HERMES_FIXTURE: '1' }
    expect(hasIsolatedGatewaySuite(marker)).toBe(true)
    expect(hasIsolatedGatewaySuite({})).toBe(false)
    expect(hasIsolatedGatewaySuite({ LEAPMUX_E2E_HERMES_FIXTURE: '0' })).toBe(false)
    for (const suffix of ['INSTANCE', 'GATEWAY_TOKEN', 'GATEWAY_URL'])
      expect(hasIsolatedGatewaySuite({ ...marker, [`LEAPMUX_E2E_HERMES_${suffix}`]: '' })).toBe(false)
  })

  it('isolates alias receipts and releases held requests on disposal', async () => {
    const controller = await gatewayController()
    const service = fixtureService()
    const first = controller.register('first', service)
    const second = controller.register('second', service)
    const send = (secret: string, verb: string) => fetch(`${first.env.LEAPMUX_E2E_HERMES_GATEWAY_URL}/${verb}`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${secret}` },
    })
    let pending: Promise<unknown> | undefined
    try {
      expect((await send('invalid', 'restart')).status).toBe(403)
      expect((await send(first.env.LEAPMUX_E2E_HERMES_GATEWAY_TOKEN, 'other')).status).toBe(403)
      expect(await (await send(first.env.LEAPMUX_E2E_HERMES_GATEWAY_TOKEN, 'review')).text()).toBe('REVIEWED_SYSTEMD_SHARED')
      expect(first.route.reviews).toBe(1)
      expect(second.route.reviews).toBe(0)
      service.pending = deferred<void>().promise
      pending = send(second.env.LEAPMUX_E2E_HERMES_GATEWAY_TOKEN, 'restart').catch(() => undefined)
      await expect.poll(() => second.route.restarts).toBe(1)
      expect(first.route.restarts).toBe(0)
    }
    finally {
      await controller.dispose()
      await pending
    }
    await expect(send(first.env.LEAPMUX_E2E_HERMES_GATEWAY_TOKEN, 'review')).rejects.toThrow()
  })

  it.each([false, true])('releases the listener and removes data after a failed launch (registered: %s)', async (registered) => {
    const dataDir = resolve('../.tmp', `hermes-test-failed-launch-${registered}`)
    await mkdir(dataDir, { recursive: true })
    fixture.directory.mockReturnValue(dataDir)
    fixture.deregister.mockReset()
    const failure = new Error('The Worker stopped before it came online.')
    const server = {
      hubUrl: 'http://isolated.invalid',
      boundHubUrl: '',
      adminToken: '',
      adminUserId: '',
      workerId: 'suite',
      newuserToken: '',
      dataDir: '',
      serverLogPath: '',
      mockModelUrl: '',
      piAgentDir: '',
      agentEnv: {},
      baselineHubSettings: [],
    }
    let endpoint: string | undefined
    fixture.spawn.mockImplementation(async (_hub, options: RegisteredWorkerOptions) => {
      endpoint = options.env?.LEAPMUX_E2E_HERMES_GATEWAY_URL
      if (registered) {
        await writeFile(join(dataDir, 'credentials.json'), JSON.stringify({
          hub_url: server.hubUrl,
          worker_id: 'private-failed-worker',
        }))
      }
      throw failure
    })
    vi.stubEnv('LEAPMUX_E2E_HERMES_FIXTURE', '1')
    try {
      const use = vi.fn()
      await expect(withHermesGatewayFixture(server, [
        {
          name: 'Private Worker',
          service: fixtureService(),
          disconnect: true,
        },
      ], use)).rejects.toThrow(failure)
      expect(use).not.toHaveBeenCalled()
      expect(existsSync(dataDir)).toBe(false)
      if (registered)
        expect(fixture.deregister).toHaveBeenCalledExactlyOnceWith(server.hubUrl, server.adminToken, 'private-failed-worker')
      else
        expect(fixture.deregister).not.toHaveBeenCalled()
      expect(endpoint).toBeTruthy()
      await expect(fetch(`${endpoint}/review`)).rejects.toThrow()
    }
    finally {
      vi.unstubAllEnvs()
      await rm(dataDir, { recursive: true, force: true })
    }
  })
})
