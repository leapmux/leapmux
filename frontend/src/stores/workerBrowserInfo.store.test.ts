import { createRoot } from 'solid-js'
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
      await expect(store.fetchBrowserInfo('worker-1', { force: true })).resolves.toBeUndefined()
      expect(store.browserInfo('worker-1')).toEqual(first)
      dispose()
    })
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
