import { createEffect, createRoot } from 'solid-js'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { setStorageAccountForTests } from '~/lib/browserStorage'
import { deferred } from '~/test-support/async'
import { useTestStorage } from '~/test-support/persistentStorage'

const probe = vi.hoisted(() => vi.fn())
vi.mock('~/api/workerRpc', () => ({
  workerSystem: { getBrowserAvailability: probe },
}))
const { createWorkerBrowserInfoStore } = await import('./workerBrowserInfo.store')

useTestStorage()
beforeEach(() => probe.mockReset())

const missing = {
  available: false,
  enabled: true,
  reason: 'Missing a browser library',
  installCommand: 'install a library',
}
const available = {
  available: true,
  enabled: true,
  reason: '',
  installCommand: '',
}

describe('createWorkerBrowserInfoStore', () => {
  it('shares a probe and refreshes browser availability on demand', async () => {
    await createRoot(async (dispose) => {
      const store = createWorkerBrowserInfoStore()
      const reply = deferred<typeof missing>()
      probe.mockReturnValueOnce(reply.promise)
      expect(store.browserInfo('worker-1')).toBeUndefined()
      const pending = store.fetchBrowserInfo('worker-1')
      expect(probe).toHaveBeenCalledExactlyOnceWith('worker-1')
      reply.resolve(missing)
      expect(await pending).toMatchObject({
        browserAvailable: false,
        browserEnabled: true,
        browserReason: missing.reason,
        browserInstallCommand: missing.installCommand,
      })
      probe.mockResolvedValueOnce(available)
      await store.fetchBrowserInfo('worker-1', { force: true })
      expect(store.browserInfo('worker-1')).toMatchObject({ browserAvailable: true, browserInstallCommand: '' })
      expect(probe).toHaveBeenCalledTimes(2)
      dispose()
    })
  })

  it('keeps the last browser result when a probe fails', async () => {
    await createRoot(async (dispose) => {
      const store = createWorkerBrowserInfoStore()
      probe.mockResolvedValueOnce(missing).mockRejectedValueOnce(new Error('probe timed out'))
      const first = await store.fetchBrowserInfo('worker-1')
      await expect(store.fetchBrowserInfo('worker-1', { force: true })).resolves.toEqual(first)
      expect(store.browserInfo('worker-1')).toEqual(first)
      dispose()
    })
  })

  it('does not negative-cache a failed probe', async () => {
    await createRoot(async (dispose) => {
      const store = createWorkerBrowserInfoStore()
      probe.mockRejectedValueOnce(new Error('transient error')).mockResolvedValueOnce(available)
      await expect(store.fetchBrowserInfo('worker-1')).resolves.toBeUndefined()
      await expect(store.fetchBrowserInfo('worker-1')).resolves.toMatchObject({ browserAvailable: true })
      expect(probe).toHaveBeenCalledTimes(2)
      dispose()
    })
  })

  it('does not notify reactive readers when a forced refresh returns unchanged info', async () => {
    await createRoot(async (dispose) => {
      const store = createWorkerBrowserInfoStore()
      probe.mockResolvedValue(available)
      await store.fetchBrowserInfo('worker-1')

      let runs = 0
      createEffect(() => {
        store.browserInfo('worker-1')
        runs++
      })
      expect(runs).toBe(1)

      await store.fetchBrowserInfo('worker-1', { force: true })
      expect(probe).toHaveBeenCalledTimes(2)
      expect(runs).toBe(1)
      dispose()
    })
  })

  it('measures cache freshness monotonically rather than with wall-clock Date.now()', async () => {
    let monoMs = 1_000
    let wallMs = 1_700_000_000_000
    const perfSpy = vi.spyOn(performance, 'now').mockImplementation(() => monoMs)
    const dateSpy = vi.spyOn(Date, 'now').mockImplementation(() => wallMs)
    try {
      await createRoot(async (dispose) => {
        const store = createWorkerBrowserInfoStore()
        probe.mockResolvedValue(available)
        await store.fetchBrowserInfo('worker-1')
        expect(probe).toHaveBeenCalledTimes(1)

        // Wall clock jumps backward by an hour while monotonic clock advances past TTL.
        wallMs -= 3_600_000
        monoMs += 61_000
        await store.fetchBrowserInfo('worker-1')
        expect(probe).toHaveBeenCalledTimes(2)
        dispose()
      })
    }
    finally {
      perfSpy.mockRestore()
      dateSpy.mockRestore()
    }
  })

  it('discards a probe result from the previous account', async () => {
    await createRoot(async (dispose) => {
      const store = createWorkerBrowserInfoStore()
      const reply = deferred<typeof missing>()
      probe.mockReturnValueOnce(reply.promise).mockResolvedValueOnce(available)
      const old = store.fetchBrowserInfo('worker-1')
      setStorageAccountForTests('next-account')
      const current = store.fetchBrowserInfo('worker-1')
      reply.resolve(missing)
      await expect(old).resolves.toBeUndefined()
      await expect(current).resolves.toMatchObject({ browserAvailable: true })
      expect(store.browserInfo('worker-1')).toMatchObject({ browserAvailable: true })
      dispose()
    })
  })
})
