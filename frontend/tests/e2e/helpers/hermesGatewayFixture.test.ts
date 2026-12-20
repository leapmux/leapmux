import { describe, expect, it } from 'vitest'
import { deferred } from '../../../src/test-support/async'
import { fixtureService, gatewayController, hasIsolatedGatewaySuite } from './hermesGatewayFixture'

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
})
