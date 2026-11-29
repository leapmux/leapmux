/// <reference types="vitest/globals" />
import type { TabTunnelActions } from '~/components/workers/tabTunnelActions'
import { render } from '@solidjs/testing-library'
import { createRoot } from 'solid-js'
import { describe, expect, it } from 'vitest'
import { TabTunnelProvider, useTabTunnels } from './TabTunnelContext'

/** Actions that list no tunnel. The tests compare them by identity only. */
function emptyActions(): TabTunnelActions {
  return {
    sessionsForTarget: () => [],
    label: () => '',
    stop: () => Promise.resolve(),
  }
}

describe('useTabTunnels', () => {
  it('throws outside its provider', () => {
    expect(() => createRoot((dispose) => {
      try {
        return useTabTunnels()
      }
      finally {
        dispose()
      }
    })).toThrow('useTabTunnels must be used within TabTunnelProvider')
  })

  it('returns the actions of its provider', () => {
    const actions = emptyActions()
    let seen: TabTunnelActions | undefined
    const Probe = () => {
      seen = useTabTunnels()
      return null
    }

    render(() => (
      <TabTunnelProvider actions={actions}>
        <Probe />
      </TabTunnelProvider>
    ))

    expect(seen).toBe(actions)
  })
})
