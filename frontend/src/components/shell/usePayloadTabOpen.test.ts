import type { TabCreationCoordinator } from './useTabCreation'
import { describe, expect, it, vi } from 'vitest'
import { browserTabPayload } from '~/lib/tabPayload'
import { deferred } from '~/test-support/async'
import { withTestBridge } from '~/test-support/crdtBridge'
import { createTestTabStores } from '~/test-support/tabStores'
import { usePayloadTabOpen } from './usePayloadTabOpen'

describe('Browser launch identity', () => {
  it('joins only repeated clicks on the same draft and preserves its private pin', () => withTestBridge(async ({ workspaceId, rootTileId }) => {
    const held = deferred<boolean>()
    const registerPayload = vi.fn(() => held.promise)
    const payload = usePayloadTabOpen({
      ...createTestTabStores(workspaceId),
      creation: { registerPayload } as unknown as TabCreationCoordinator,
      getActiveWorkspaceId: () => workspaceId,
      getCurrentTabContext: vi.fn(),
    })
    const open = (id: string) => payload.persistPayloadTab({
      key: 'same',
      workerId: 'worker',
      label: 'Browser',
      checkoutPinId: 'pin',
      draftOrigin: {
        id,
        tileId: rootTileId,
        isCurrent: () => true,
        onPrepared: vi.fn(),
      },
      payload: browserTabPayload({
        url: 'about:blank',
        workingDir: '/repo',
        networkWorkerId: '',
        boundAgentId: '',
      }),
    })
    const first = open('a')
    expect(open('a')).toBe(first)
    const second = open('b')
    expect(registerPayload).toHaveBeenCalledTimes(2)
    expect(registerPayload).toHaveBeenCalledWith(expect.objectContaining({
      request: expect.objectContaining({ checkoutPinId: 'pin' }),
    }))
    held.resolve(true)
    await Promise.all([first, second])
  }))
})
