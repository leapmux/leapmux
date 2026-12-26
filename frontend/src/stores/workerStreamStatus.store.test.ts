import { createComputed, createMemo, createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { createWorkerStreamStatusStore } from './workerStreamStatus.store'

describe('createWorkerStreamStatusStore', () => {
  it('tracks live stream readiness separately from monotonic initial bootstrap and resets on account end', () => {
    createRoot((dispose) => {
      const store = createWorkerStreamStatusStore()

      expect(store.status('w-1')).toBe('idle')
      expect(store.isReady('w-1')).toBe(false)
      expect(store.hasBootstrapped('w-1')).toBe(false)
      expect(store.isReady('')).toBe(true)
      expect(store.hasBootstrapped('')).toBe(true)

      const isReady = createMemo(() => store.isReady('w-1'))
      const readyHistory: boolean[] = []
      createComputed(() => {
        readyHistory.push(isReady())
      })
      expect(readyHistory).toEqual([false])

      store.setStatus('w-1', 'connecting')
      expect(store.status('w-1')).toBe('connecting')
      expect(store.isReady('w-1')).toBe(false)
      expect(store.hasBootstrapped('w-1')).toBe(false)

      store.setStatus('w-1', 'ready')
      expect(store.isReady('w-1')).toBe(true)
      expect(store.hasBootstrapped('w-1')).toBe(true)
      expect(readyHistory).toEqual([false, true])

      // Post-bootstrap reconnect drops isReady but keeps hasBootstrapped true.
      store.setStatus('w-1', 'connecting')
      expect(store.isReady('w-1')).toBe(false)
      expect(store.hasBootstrapped('w-1')).toBe(true)
      expect(readyHistory).toEqual([false, true, false])

      store.setStatus('w-1', 'disconnected')
      expect(store.status('w-1')).toBe('disconnected')
      expect(store.isReady('w-1')).toBe(false)
      expect(store.hasBootstrapped('w-1')).toBe(true)

      store.reset()
      expect(store.status('w-1')).toBe('idle')
      expect(store.isReady('w-1')).toBe(false)
      expect(store.hasBootstrapped('w-1')).toBe(false)
      dispose()
    })
  })
})
