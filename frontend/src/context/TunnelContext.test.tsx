/// <reference types="vitest/globals" />
import type { TunnelStore } from '~/stores/tunnel.store'
import { render } from '@solidjs/testing-library'
import { createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { TunnelProvider, useTunnel } from './TunnelContext'

/** A store that lists no tunnel. The tests compare it by identity only. */
function emptyStore(): TunnelStore {
  return {
    tunnels: () => [],
    tunnelsForWorker: () => [],
    refresh: () => Promise.resolve(),
    add: () => Promise.reject(new Error('the test adds no tunnel')),
    remove: () => Promise.resolve(),
    removeAllForWorker: () => Promise.resolve(),
  }
}

describe('useTunnel', () => {
  it('throws outside its provider', () => {
    expect(() => createRoot((dispose) => {
      try {
        return useTunnel()
      }
      finally {
        dispose()
      }
    })).toThrow('useTunnel must be used within TunnelProvider')
  })

  it('returns the store of its provider', () => {
    const store = emptyStore()
    let seen: TunnelStore | undefined
    const Probe = () => {
      seen = useTunnel()
      return null
    }

    render(() => (
      <TunnelProvider store={store}>
        <Probe />
      </TunnelProvider>
    ))

    expect(seen).toBe(store)
  })
})
