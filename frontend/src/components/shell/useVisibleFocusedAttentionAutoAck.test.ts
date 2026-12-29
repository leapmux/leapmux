import type { Tab } from '~/stores/tab.types'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { useVisibleFocusedAttentionAutoAck } from './useVisibleFocusedAttentionAutoAck'

function makeAgentTab(id: string, workspaceId: string, tileId: string, attentionSeq: bigint, ackSeq = 0n): Tab {
  return {
    type: TabType.AGENT,
    id,
    workspaceId,
    tileId,
    workerId: 'worker-1',
    position: 'a',
    attentionSeq,
    ackSeq,
  } as Tab
}

describe('useVisibleFocusedAttentionAutoAck', () => {
  beforeEach(() => {
    vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('visible')
    vi.spyOn(document, 'hasFocus').mockReturnValue(true)
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('acknowledges visible attention tabs in the active workspace and ignores hidden warm workspaces', () => {
    const ack = vi.fn()
    const [activeWorkspaceId, setActiveWorkspaceId] = createSignal('ws-active')

    const activeTab = makeAgentTab('a-active', 'ws-active', 'tile-active', 5n)
    const warmHiddenTab = makeAgentTab('a-warm', 'ws-warm', 'tile-warm', 9n)
    const tabsByWorkspace = new Map<string, readonly Tab[]>([
      ['ws-active', [activeTab]],
      ['ws-warm', [warmHiddenTab]],
    ])

    const dispose = createRoot((d) => {
      useVisibleFocusedAttentionAutoAck({
        attentionAck: {
          ack,
          pendingAckSeq: () => 0,
        },
        activeWorkspaceTabs: () => tabsByWorkspace.get(activeWorkspaceId()) ?? [],
        // Even if a warm hidden workspace's tile still has a-warm selected,
        // activeWorkspaceTabs only exposes the on-screen workspace.
        isTabVisible: () => true,
        isWorkspaceArchived: () => false,
      })
      return d
    })

    try {
      expect(ack).toHaveBeenCalledTimes(1)
      expect(ack).toHaveBeenCalledWith(
        { workerId: 'worker-1', tabType: 'agent', tabId: 'a-active' },
        5,
      )

      // Switching to the warm workspace acknowledges its visible tab on reveal.
      setActiveWorkspaceId('ws-warm')
      expect(ack).toHaveBeenCalledTimes(2)
      expect(ack).toHaveBeenLastCalledWith(
        { workerId: 'worker-1', tabType: 'agent', tabId: 'a-warm' },
        9,
      )
    }
    finally {
      dispose()
    }
  })

  it('keeps the hidden split unread through focus changes in an unfocused window', () => {
    const ack = vi.fn()
    const [focused, focus] = createSignal('left')
    const tabs = ['left', 'right'].map(id => makeAgentTab(id, 'ws', id, 1n))
    const dispose = createRoot((cleanup) => {
      useVisibleFocusedAttentionAutoAck({
        attentionAck: { ack, pendingAckSeq: () => 0 },
        activeWorkspaceTabs: () => tabs,
        isTabVisible: tab => tab.tileId === focused(),
        isWorkspaceArchived: () => false,
      })
      return cleanup
    })
    try {
      expect(ack).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ tabId: 'left' }), 1)
      vi.mocked(document.hasFocus).mockReturnValue(false)
      window.dispatchEvent(new Event('blur'))
      focus('right')
      expect(ack).toHaveBeenCalledTimes(1)
    }
    finally {
      dispose()
    }
  })

  it('skips hidden tabs and archived workspaces even when the window is focused', () => {
    const ack = vi.fn()
    const visibleArchived = makeAgentTab('a-arch', 'ws-arch', 'tile-arch', 4n)
    const hiddenActive = makeAgentTab('a-hidden', 'ws-1', 'tile-1', 7n)

    const dispose = createRoot((d) => {
      useVisibleFocusedAttentionAutoAck({
        attentionAck: {
          ack,
          pendingAckSeq: () => 0,
        },
        activeWorkspaceTabs: () => [visibleArchived, hiddenActive],
        isTabVisible: tab => tab.id === 'a-arch',
        isWorkspaceArchived: wsId => wsId === 'ws-arch',
      })
      return d
    })

    try {
      expect(ack).not.toHaveBeenCalled()
    }
    finally {
      dispose()
    }
  })
})
