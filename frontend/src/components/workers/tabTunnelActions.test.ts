/// <reference types="vitest/globals" />
import { createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { setLayoutBridge } from '~/lib/layout'
import { installTestLayoutBridge } from '~/test-support/layoutBridge'
import { createCanonicalTabPublisher } from '~/test-support/tabPublication'
import { createTestTabStores } from '~/test-support/tabStores'
import { makeTabTunnel } from '~/test-support/tabTunnels'

const closeTabTunnelSession = vi.hoisted(() => vi.fn<(workerId: string, req: { sessionId: string }) => Promise<object>>())
vi.mock('~/api/workerRpc', () => ({
  workerPrivate: { closeTabTunnelSession },
  channelManager: {},
}))

const { createTabTunnelActions } = await import('./tabTunnelActions')

const WS = 'ws-active'

/** Run `body` with the actions over a view that places the tab t1 on `tabWorkerId`. */
function withActions(tabWorkerId: string, body: (ctx: {
  actions: ReturnType<typeof createTabTunnelActions>
  stores: ReturnType<typeof createTestTabStores>
}) => void | Promise<void>): Promise<void> {
  return createRoot(async (dispose) => {
    try {
      const harness = installTestLayoutBridge({ workspaceId: WS })
      const stores = createTestTabStores(WS)
      createCanonicalTabPublisher(harness).publish(TabType.TERMINAL, 't1', { workerId: tabWorkerId })
      stores.metadata.patch('t1', { title: 'Fix dataloader' })
      await body({
        actions: createTabTunnelActions({ store: stores.tunnels, view: stores.view }),
        stores,
      })
    }
    finally { dispose() }
  })
}

beforeEach(() => {
  closeTabTunnelSession.mockReset()
  closeTabTunnelSession.mockResolvedValue({})
})
afterEach(() => setLayoutBridge(null))

describe('createTabTunnelActions', () => {
  it('labels a tunnel with the tab that its host worker hosts', async () => {
    await withActions('w1', ({ actions }) => {
      expect(actions.label(makeTabTunnel())).toBe('Fix dataloader')
    })
  })

  it('labels a tunnel without a tab as a quake terminal', async () => {
    await withActions('w1', ({ actions }) => {
      expect(actions.label(makeTabTunnel({ tabId: '' }))).toBe('Quake terminal')
    })
  })

  it('labels a tunnel of an unknown tab by the type of the tab', async () => {
    await withActions('w1', ({ actions }) => {
      expect(actions.label(makeTabTunnel({ tabId: 'unknown', tabType: TabType.TERMINAL }))).toBe('Terminal tab')
      expect(actions.label(makeTabTunnel({ tabId: 'unknown', tabType: TabType.AGENT }))).toBe('Agent tab')
    })
  })

  // Only an agent or a terminal runs a process that can open a session. The
  // label of any other type does not invent a name for it.
  it('labels a tunnel of an unknown tab of another type as a tab', async () => {
    await withActions('w1', ({ actions }) => {
      expect(actions.label(makeTabTunnel({ tabId: 'unknown', tabType: TabType.FILE }))).toBe('Tab')
    })
  })

  // A tab id is unique only within one worker's tabs of a kind, so a tab of
  // another worker with the same id is not the one that opened the session.
  it('labels a tunnel by the type of its tab when another worker hosts the tab', async () => {
    await withActions('w3', ({ actions }) => {
      expect(actions.label(makeTabTunnel({ hostWorkerId: 'w1' }))).toBe('Terminal tab')
    })
  })

  // The session states the type of its tab, and a tab of another type with
  // the same id is not the one that opened the session.
  it('labels a tunnel by the type of its tab when the tab with its id has another type', async () => {
    await withActions('w1', ({ actions }) => {
      expect(actions.label(makeTabTunnel({ tabType: TabType.AGENT }))).toBe('Agent tab')
    })
  })

  // The row shows under the target worker. The host worker holds the session.
  it('stops a tunnel on its host worker', async () => {
    await withActions('w1', async ({ actions }) => {
      await actions.stop(makeTabTunnel({ hostWorkerId: 'w1', targetWorkerId: 'w2', sessionId: 's9' }))

      expect(closeTabTunnelSession).toHaveBeenCalledExactlyOnceWith('w1', { sessionId: 's9' })
    })
  })

  it('passes a failed stop to its caller', async () => {
    const failure = new Error('the worker is offline')
    closeTabTunnelSession.mockRejectedValue(failure)
    await withActions('w1', async ({ actions }) => {
      await expect(actions.stop(makeTabTunnel())).rejects.toBe(failure)
    })
  })

  it('returns the sessions of the store for a target', async () => {
    await withActions('w1', ({ actions, stores }) => {
      const { hostWorkerId, ...reported } = makeTabTunnel()
      stores.tunnels.apply(hostWorkerId, [reported])

      expect(actions.sessionsForTarget('w2')).toEqual([
        makeTabTunnel(),
      ])
      expect(actions.sessionsForTarget('w1')).toEqual([])
    })
  })
})
