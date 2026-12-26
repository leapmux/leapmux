import type { Tab } from './tab.types'
import type { CreateTabAttentionAckStoreOpts } from './tabAttentionAck.store'
import type { AckTabAttentionResponse } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { create } from '@bufbuild/protobuf'
import { Code, ConnectError } from '@connectrpc/connect'
import { createRenderEffect, createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useVisibleFocusedAttentionAutoAck } from '~/components/shell/useVisibleFocusedAttentionAutoAck'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { AckTabAttentionResponseSchema, TabAttentionKind, TabAttentionStateSchema } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { isTabAttentionSuppressed, resolveTabAttentionPolicy } from '~/lib/attentionPolicy'
import { KEY_PENDING_ATTENTION_ACKS, localStorageGet, localStorageSet, setStorageAccountForTests } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { flush } from '~/test-support/async'
import { useTestStorage } from '~/test-support/persistentStorage'
import { attentionStorageTabKey, createTabAttentionAckStore } from './tabAttentionAck.store'
import { createTabMetadataStore } from './tabMetadata.store'

useTestStorage()

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason?: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function createTestAckStore(sendAck: NonNullable<CreateTabAttentionAckStoreOpts['sendAck']>, metadata = createTabMetadataStore()) {
  return createTabAttentionAckStore({ metadata, sendAck })
}

function makeAckResp(tabType: TabType, tabId: string, attentionSeq: bigint, ackSeq: bigint): AckTabAttentionResponse {
  return create(AckTabAttentionResponseSchema, {
    state: create(TabAttentionStateSchema, {
      tab: { tabType, tabId },
      attentionSeq,
      ackSeq,
      kind: TabAttentionKind.COMPLETED,
      occurredAtMs: 1000n,
    }),
  })
}

function makeAgentTab(overrides: Partial<Tab> & { id: string }): Tab {
  return {
    type: TabType.AGENT,
    title: overrides.id,
    workspaceId: 'ws-1',
    tileId: 'tile-1',
    position: '0',
    workerId: 'w1',
    ...overrides,
  } as Tab
}

describe('tabAttentionAck.store', () => {
  beforeEach(() => {
    setStorageAccountForTests('user-ack-1')
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('sets localPendingAckSeq at 0 ms, persists to KEY_PENDING_ATTENTION_ACKS, sends AckTabAttention, and prunes on confirmation', async () => {
    await createRoot(async (dispose) => {
      try {
        const rpc = deferred<AckTabAttentionResponse>()
        const sendAck = vi.fn(() => rpc.promise)
        const store = createTestAckStore(sendAck)

        store.ack({ workerId: 'w1', tabType: 'agent', tabId: 'a1' }, 4)

        // 0 ms optimistic update & persistence.
        expect(store.pendingAckSeq('w1', 'agent', 'a1')).toBe(4)
        expect(store.pendingAckSeq('w1', TabType.AGENT, 'a1')).toBe(4)
        expect(localStorageGet(KEY_PENDING_ATTENTION_ACKS)).toEqual({
          w1: { 'agent:a1': 4 },
        })
        await flush()
        expect(sendAck).toHaveBeenCalledExactlyOnceWith('w1', { tabType: TabType.AGENT, tabId: 'a1' }, 4n)

        // Worker confirms ackSeq >= 4 -> prunes reactive state and storage.
        rpc.resolve(makeAckResp(TabType.AGENT, 'a1', 4n, 4n))
        await flush()

        expect(store.pendingAckSeq('w1', 'agent', 'a1')).toBe(0)
        expect(localStorageGet(KEY_PENDING_ATTENTION_ACKS)).toBeUndefined()
      }
      finally { dispose() }
    })
  })

  it('keeps the dismissed update hidden when the RPC finishes before the private stream updates the tab', async () => {
    await createRoot(async (dispose) => {
      try {
        const metadata = createTabMetadataStore()
        const rpc = deferred<AckTabAttentionResponse>()
        const store = createTestAckStore(() => rpc.promise, metadata)
        metadata.applyTabAttentionState('w1', makeAckResp(TabType.AGENT, 'a1', 4n, 0n).state!)
        const unread: boolean[] = []
        createRenderEffect(() => {
          const tab = metadata.get('a1')!
          const pending = store.pendingAckSeq('w1', 'agent', 'a1')
          unread.push(Number(tab.attentionSeq) > Math.max(Number(tab.ackSeq), pending))
        })
        store.ack({ workerId: 'w1', tabType: 'agent', tabId: 'a1' }, 4)
        await flush()
        expect(unread).toEqual([true, false])
        const response = makeAckResp(TabType.AGENT, 'a1', 4n, 4n)
        rpc.resolve(response)
        await flush()
        expect(store.pendingAckSeq('w1', 'agent', 'a1')).toBe(0)
        metadata.applyTabAttentionState('w1', response.state!)
        store.observeConfirmedAttention('w1', response.state!)
        expect(unread.slice(1)).not.toContain(true)
      }
      finally { dispose() }
    })
  })

  it('preserves newer attention when the previous dismissal completes', async () => {
    await createRoot(async (dispose) => {
      try {
        const metadata = createTabMetadataStore()
        const rpc = deferred<AckTabAttentionResponse>()
        const store = createTestAckStore(() => rpc.promise, metadata)
        metadata.applyTabAttentionState('w1', makeAckResp(TabType.AGENT, 'a1', 4n, 0n).state!)
        store.ack({ workerId: 'w1', tabType: 'agent', tabId: 'a1' }, 4)
        metadata.applyTabAttentionState('w1', makeAckResp(TabType.AGENT, 'a1', 5n, 0n).state!)
        rpc.resolve(makeAckResp(TabType.AGENT, 'a1', 4n, 4n))
        await flush()
        expect(metadata.get('a1')?.attentionSeq).toBe(5n)
        expect(store.pendingAckSeq('w1', 'agent', 'a1')).toBe(0)
      }
      finally { dispose() }
    })
  })

  it('queues higher throughSeq while an ack is in-flight and ignores lower or non-positive seqs', async () => {
    await createRoot(async (dispose) => {
      try {
        const first = deferred<AckTabAttentionResponse>()
        const second = deferred<AckTabAttentionResponse>()
        const sendAck = vi.fn()
          .mockReturnValueOnce(first.promise)
          .mockReturnValueOnce(second.promise)
        const store = createTestAckStore(sendAck)

        store.ack({ workerId: 'w1', tabType: 'terminal', tabId: 't1' }, 0)
        store.ack({ workerId: 'w1', tabType: 'terminal', tabId: 't1' }, -2)
        expect(store.pendingAckSeq('w1', 'terminal', 't1')).toBe(0)

        store.ack({ workerId: 'w1', tabType: 'terminal', tabId: 't1' }, 2)
        await flush()
        expect(sendAck).toHaveBeenCalledTimes(1)

        // Lower seq never downgrades.
        store.ack({ workerId: 'w1', tabType: 'terminal', tabId: 't1' }, 1)
        expect(store.pendingAckSeq('w1', 'terminal', 't1')).toBe(2)

        // Higher seq updates pending immediately and dispatches once the first completes.
        store.ack({ workerId: 'w1', tabType: 'terminal', tabId: 't1' }, 5)
        expect(store.pendingAckSeq('w1', 'terminal', 't1')).toBe(5)
        expect(sendAck).toHaveBeenCalledTimes(1)

        first.resolve(makeAckResp(TabType.TERMINAL, 't1', 5n, 2n))
        await flush()
        expect(sendAck).toHaveBeenCalledTimes(2)
        expect(sendAck).toHaveBeenLastCalledWith('w1', { tabType: TabType.TERMINAL, tabId: 't1' }, 5n)

        second.resolve(makeAckResp(TabType.TERMINAL, 't1', 5n, 5n))
        await flush()
        expect(store.pendingAckSeq('w1', 'terminal', 't1')).toBe(0)
      }
      finally { dispose() }
    })
  })

  it('keeps entry queued on transient Unavailable / DeadlineExceeded / transport failures with backoff without spinning, then replays on WorkerBootstrapComplete', async () => {
    await createRoot(async (dispose) => {
      try {
        let nowMs = 10_000
        const sendAck = vi.fn()
          .mockRejectedValueOnce(new ChannelError('rpc', 'worker unavailable', { code: Code.Unavailable }))
          .mockRejectedValueOnce(new ConnectError('deadline', Code.DeadlineExceeded))
          .mockRejectedValueOnce(new ChannelError('transport', 'socket dropped'))
          .mockResolvedValueOnce(makeAckResp(TabType.AGENT, 'a1', 3n, 3n))
        const store = createTabAttentionAckStore({
          metadata: createTabMetadataStore(),
          sendAck,
          now: () => nowMs,
          baseBackoffMs: 2000,
          maxBackoffMs: 10_000,
        })

        store.ack({ workerId: 'w1', tabType: 'agent', tabId: 'a1' }, 3)
        await flush()
        expect(sendAck).toHaveBeenCalledTimes(1)
        // Entry stays queued in reactive store and browser storage.
        expect(store.pendingAckSeq('w1', 'agent', 'a1')).toBe(3)
        expect(localStorageGet(KEY_PENDING_ATTENTION_ACKS)).toEqual({
          w1: { 'agent:a1': 3 },
        })

        // Calling ack again during the 2000ms backoff window does not spin.
        nowMs += 1500
        store.ack({ workerId: 'w1', tabType: 'agent', tabId: 'a1' }, 3)
        await flush()
        expect(sendAck).toHaveBeenCalledTimes(1)

        // Once 2000ms passes, next call attempts and doubles backoff to 4000ms.
        nowMs += 600
        store.ack({ workerId: 'w1', tabType: 'agent', tabId: 'a1' }, 3)
        await flush()
        expect(sendAck).toHaveBeenCalledTimes(2)
        expect(store.pendingAckSeq('w1', 'agent', 'a1')).toBe(3)

        // Still backed off at +3500ms.
        nowMs += 3500
        store.ack({ workerId: 'w1', tabType: 'agent', tabId: 'a1' }, 3)
        await flush()
        expect(sendAck).toHaveBeenCalledTimes(2)

        // Allowed at +4000ms -> hits transport failure -> backoff doubles to 8000ms.
        nowMs += 600
        store.ack({ workerId: 'w1', tabType: 'agent', tabId: 'a1' }, 3)
        await flush()
        expect(sendAck).toHaveBeenCalledTimes(3)
        expect(store.pendingAckSeq('w1', 'agent', 'a1')).toBe(3)

        // WorkerBootstrapComplete clears backoff and replays immediately while tab is open and unacked.
        store.reconcileWorkerBootstrap(
          'w1',
          new Map([
            [
              attentionStorageTabKey('agent', 'a1'),
              { attentionSeq: 3n, ackSeq: 1n },
            ],
          ]),
          new Set([
            attentionStorageTabKey('agent', 'a1'),
          ]),
        )
        await flush()
        expect(sendAck).toHaveBeenCalledTimes(4)
        expect(store.pendingAckSeq('w1', 'agent', 'a1')).toBe(0)
        expect(localStorageGet(KEY_PENDING_ATTENTION_ACKS)).toBeUndefined()
      }
      finally { dispose() }
    })
  })

  it.each([
    [
      'ChannelError NotFound',
      new ChannelError('rpc', 'not found', { code: Code.NotFound }),
    ],
    [
      'ChannelError PermissionDenied',
      new ChannelError('rpc', 'denied', { code: Code.PermissionDenied }),
    ],
    [
      'ChannelError FailedPrecondition',
      new ChannelError('rpc', 'archived', { code: Code.FailedPrecondition }),
    ],
    [
      'ChannelError InvalidArgument',
      new ChannelError('rpc', 'bad seq', { code: Code.InvalidArgument }),
    ],
    [
      'ConnectError NotFound',
      new ConnectError('not found', Code.NotFound),
    ],
    [
      'ConnectError PermissionDenied',
      new ConnectError('denied', Code.PermissionDenied),
    ],
    [
      'ConnectError FailedPrecondition',
      new ConnectError('archived', Code.FailedPrecondition),
    ],
    [
      'ConnectError InvalidArgument',
      new ConnectError('bad seq', Code.InvalidArgument),
    ],
  ])('prunes persisted entry and localPendingAckSeq on permanent rejection (%s)', async (_label, err) => {
    await createRoot(async (dispose) => {
      try {
        const sendAck = vi.fn().mockRejectedValueOnce(err)
        const store = createTestAckStore(sendAck)

        store.ack({ workerId: 'w1', tabType: 'agent', tabId: 'a-perm' }, 2)
        expect(store.pendingAckSeq('w1', 'agent', 'a-perm')).toBe(2)

        await flush()
        expect(sendAck).toHaveBeenCalledTimes(1)
        expect(store.pendingAckSeq('w1', 'agent', 'a-perm')).toBe(0)
        expect(localStorageGet(KEY_PENDING_ATTENTION_ACKS)).toBeUndefined()
      }
      finally { dispose() }
    })
  })

  it('prunes confirmed acks and absent tabs on reconcileWorkerBootstrap without RPC, while replaying open unconfirmed tabs from storage', async () => {
    localStorageSet(KEY_PENDING_ATTENTION_ACKS, {
      w1: {
        'agent:a-confirmed': 4,
        'terminal:t-closed': 2,
        'agent:a-open-unacked': 5,
      },
      w2: {
        'agent:a-other-worker': 3,
      },
    })

    await createRoot(async (dispose) => {
      try {
        const sendAck = vi.fn().mockResolvedValue(makeAckResp(TabType.AGENT, 'a-open-unacked', 5n, 5n))
        const store = createTestAckStore(sendAck)

        // Restored synchronously from KEY_PENDING_ATTENTION_ACKS on construction.
        expect(store.pendingAckSeq('w1', 'agent', 'a-confirmed')).toBe(4)
        expect(store.pendingAckSeq('w1', 'terminal', 't-closed')).toBe(2)
        expect(store.pendingAckSeq('w1', 'agent', 'a-open-unacked')).toBe(5)
        expect(store.pendingAckSeq('w2', 'agent', 'a-other-worker')).toBe(3)

        store.reconcileWorkerBootstrap(
          'w1',
          new Map([
            [
              'agent:a-confirmed',
              { attentionSeq: 4n, ackSeq: 4n },
            ],
            [
              'agent:a-open-unacked',
              { attentionSeq: 5n, ackSeq: 1n },
            ],
          ]),
          new Set(['agent:a-confirmed', 'agent:a-open-unacked']),
        )

        // Confirmed and absent tabs pruned synchronously; only open-unacked replays.
        expect(store.pendingAckSeq('w1', 'agent', 'a-confirmed')).toBe(0)
        expect(store.pendingAckSeq('w1', 'terminal', 't-closed')).toBe(0)
        expect(store.pendingAckSeq('w2', 'agent', 'a-other-worker')).toBe(3)

        await flush()
        expect(sendAck).toHaveBeenCalledExactlyOnceWith('w1', { tabType: TabType.AGENT, tabId: 'a-open-unacked' }, 5n)
        expect(store.pendingAckSeq('w1', 'agent', 'a-open-unacked')).toBe(0)
        expect(localStorageGet(KEY_PENDING_ATTENTION_ACKS)).toEqual({
          w2: { 'agent:a-other-worker': 3 },
        })
      }
      finally { dispose() }
    })
  })

  it('prunes pending entry when a live TabAttentionState update confirms ackSeq >= throughSeq', async () => {
    await createRoot(async (dispose) => {
      try {
        const sendAck = vi.fn().mockRejectedValueOnce(new ChannelError('transport', 'offline'))
        const store = createTestAckStore(sendAck)

        store.ack({ workerId: 'w1', tabType: 'agent', tabId: 'a1' }, 4)
        await flush()
        expect(store.pendingAckSeq('w1', 'agent', 'a1')).toBe(4)

        // Lower ackSeq keeps entry pending.
        store.observeConfirmedAttention('w1', create(TabAttentionStateSchema, {
          tab: { tabType: TabType.AGENT, tabId: 'a1' },
          attentionSeq: 4n,
          ackSeq: 3n,
        }))
        expect(store.pendingAckSeq('w1', 'agent', 'a1')).toBe(4)

        // Confirmed ackSeq >= 4 prunes immediately.
        store.observeConfirmedAttention('w1', create(TabAttentionStateSchema, {
          tab: { tabType: TabType.AGENT, tabId: 'a1' },
          attentionSeq: 4n,
          ackSeq: 4n,
        }))
        expect(store.pendingAckSeq('w1', 'agent', 'a1')).toBe(0)
        expect(localStorageGet(KEY_PENDING_ATTENTION_ACKS)).toBeUndefined()
      }
      finally { dispose() }
    })
  })

  it('isolates queued acks across account switches and fences stale in-flight RPCs on reset', async () => {
    await createRoot(async (dispose) => {
      try {
        const inFlightRpc = deferred<AckTabAttentionResponse>()
        const sendAck = vi.fn().mockReturnValueOnce(inFlightRpc.promise)
        const store = createTestAckStore(sendAck)

        store.ack({ workerId: 'w1', tabType: 'agent', tabId: 'a-user1' }, 2)
        await flush()
        expect(store.pendingAckSeq('w1', 'agent', 'a-user1')).toBe(2)

        // Reset & switch to user-ack-2.
        store.reset()
        expect(store.pendingAckSeq('w1', 'agent', 'a-user1')).toBe(0)
        setStorageAccountForTests('user-ack-2')
        expect(store.pendingAckSeq('w1', 'agent', 'a-user1')).toBe(0)

        // Resolving user-ack-1's stale RPC must not mutate user-ack-2 or touch storage.
        inFlightRpc.resolve(makeAckResp(TabType.AGENT, 'a-user1', 2n, 2n))
        await flush()

        // Switching back to user-ack-1 still sees user-ack-1's persisted offline entry.
        setStorageAccountForTests('user-ack-1')
        expect(store.pendingAckSeq('w1', 'agent', 'a-user1')).toBe(2)
      }
      finally { dispose() }
    })
  })
})

describe('useVisibleFocusedAttentionAutoAck', () => {
  beforeEach(() => {
    setStorageAccountForTests('user-auto-ack')
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  function stubDocumentVisibilityAndFocus(initial: { visible: boolean, focused: boolean }) {
    let visible = initial.visible
    let focused = initial.focused
    vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => (visible
      ? 'visible'
      : 'hidden'))
    vi.spyOn(document, 'hasFocus').mockImplementation(() => focused)
    return {
      setVisible(next: boolean) {
        visible = next
        document.dispatchEvent(new Event('visibilitychange'))
      },
      setFocused(next: boolean) {
        focused = next
        window.dispatchEvent(new Event(next
          ? 'focus'
          : 'blur'))
      },
    }
  }

  it('auto-acks ONLY when document is visible AND focused, workspace is not archived, and session can write', async () => {
    const env = stubDocumentVisibilityAndFocus({ visible: false, focused: false })
    await createRoot(async (dispose) => {
      try {
        const sendAck = vi.fn().mockResolvedValue(makeAckResp(TabType.AGENT, 'a1', 3n, 3n))
        const attentionAck = createTestAckStore(sendAck)
        const [tabs, setTabs] = createSignal<Tab[]>([
          makeAgentTab({
            id: 'a1',
            workspaceId: 'ws-1',
            attentionSeq: 3n,
            ackSeq: 0n,
            attentionKind: TabAttentionKind.COMPLETED,
          }),
        ])
        const [archived, setArchived] = createSignal(false)
        const [canWrite, setCanWrite] = createSignal(true)

        useVisibleFocusedAttentionAutoAck({
          attentionAck,
          activeWorkspaceTabs: tabs,
          isTabVisible: tab => tab.id === 'a1',
          isWorkspaceArchived: () => archived(),
          canWriteTab: () => canWrite(),
        })

        await flush()
        expect(sendAck).not.toHaveBeenCalled()

        // Visible but unfocused -> still must not ack.
        env.setVisible(true)
        await flush()
        expect(sendAck).not.toHaveBeenCalled()

        // Focused while hidden -> still must not ack.
        env.setVisible(false)
        env.setFocused(true)
        await flush()
        expect(sendAck).not.toHaveBeenCalled()

        // Archived workspace with visible + focused -> must not ack.
        setArchived(true)
        env.setVisible(true)
        await flush()
        expect(sendAck).not.toHaveBeenCalled()

        // Unarchived but read-only -> must not ack.
        setCanWrite(false)
        setArchived(false)
        await flush()
        expect(sendAck).not.toHaveBeenCalled()

        // Writable + non-archived + visible + focused -> auto-acks!
        setCanWrite(true)
        await flush()
        expect(sendAck).toHaveBeenCalledExactlyOnceWith('w1', { tabType: TabType.AGENT, tabId: 'a1' }, 3n)

        // New event arriving while still visible + focused auto-acks the new seq.
        setTabs([
          makeAgentTab({
            id: 'a1',
            workspaceId: 'ws-1',
            attentionSeq: 4n,
            ackSeq: 3n,
            attentionKind: TabAttentionKind.COMPLETED,
          }),
        ])
        await flush()
        expect(sendAck).toHaveBeenCalledTimes(2)
        expect(sendAck).toHaveBeenLastCalledWith('w1', { tabType: TabType.AGENT, tabId: 'a1' }, 4n)
      }
      finally { dispose() }
    })
  })

  it('does not loop when AckTabAttention returns a permanent rejection while tab remains visible and focused', async () => {
    stubDocumentVisibilityAndFocus({ visible: true, focused: true })
    await createRoot(async (dispose) => {
      try {
        const sendAck = vi.fn().mockRejectedValue(new ChannelError('rpc', 'read only', { code: Code.PermissionDenied }))
        const attentionAck = createTestAckStore(sendAck)
        const [tabs] = createSignal<Tab[]>([
          makeAgentTab({
            id: 'a-ro',
            workspaceId: 'ws-1',
            attentionSeq: 2n,
            ackSeq: 0n,
            attentionKind: TabAttentionKind.ERROR,
          }),
        ])

        useVisibleFocusedAttentionAutoAck({
          attentionAck,
          activeWorkspaceTabs: tabs,
          isTabVisible: () => true,
          isWorkspaceArchived: () => false,
        })

        await flush()
        await flush()
        expect(sendAck).toHaveBeenCalledTimes(1)
        expect(attentionAck.pendingAckSeq('w1', 'agent', 'a-ro')).toBe(0)
      }
      finally { dispose() }
    })
  })

  it('auto-acks NORMAL and fail-open DELEGATED tabs while skipping suppressed DELEGATED and MUTED tabs', async () => {
    stubDocumentVisibilityAndFocus({ visible: true, focused: true })
    await createRoot(async (dispose) => {
      try {
        const [tabs, setTabs] = createSignal<Tab[]>([
          makeAgentTab({
            id: 'a-normal',
            workspaceId: 'ws-1',
            attentionMode: TabAttentionMode.NORMAL,
            attentionSeq: 2n,
            ackSeq: 0n,
            attentionKind: TabAttentionKind.COMPLETED,
          }),
          makeAgentTab({
            id: 'a-delegated',
            workspaceId: 'ws-1',
            parentTabId: 'a-normal',
            attentionMode: TabAttentionMode.DELEGATED,
            attentionSeq: 3n,
            ackSeq: 0n,
            attentionKind: TabAttentionKind.INPUT,
          }),
          makeAgentTab({
            id: 'a-muted',
            workspaceId: 'ws-1',
            attentionMode: TabAttentionMode.MUTED,
            attentionSeq: 4n,
            ackSeq: 0n,
            attentionKind: TabAttentionKind.INPUT,
          }),
        ])
        const sendAck = vi.fn(async (_workerId: string, tab: { tabType: TabType, tabId: string }, seq: bigint) => {
          setTabs(prev => prev.map(t => (t.id === tab.tabId
            ? { ...t, ackSeq: seq }
            : t)))
          return makeAckResp(tab.tabType, tab.tabId, seq, seq)
        })
        const attentionAck = createTestAckStore(sendAck)
        const [failOpenIds, setFailOpenIds] = createSignal<ReadonlySet<string>>(new Set())
        const shouldAutoAckSpy = vi.fn((tab: Tab) => !isTabAttentionSuppressed(resolveTabAttentionPolicy({
          attentionMode: tab.attentionMode,
          hasLiveControlRequest: tab.id === 'a-delegated' || tab.id === 'a-muted',
          parentFailOpen: failOpenIds().has(tab.id),
        })))

        useVisibleFocusedAttentionAutoAck({
          attentionAck,
          activeWorkspaceTabs: tabs,
          isTabVisible: () => true,
          isWorkspaceArchived: () => false,
          shouldAutoAck: shouldAutoAckSpy,
        })

        await flush()
        expect(sendAck).toHaveBeenCalledExactlyOnceWith('w1', { tabType: TabType.AGENT, tabId: 'a-normal' }, 2n)

        // Already-acked a-normal must not invoke shouldAutoAck on subsequent runs.
        shouldAutoAckSpy.mockClear()
        // Activating fail-open reactively auto-acks the DELEGATED tab; MUTED remains suppressed.
        setFailOpenIds(new Set(['a-delegated', 'a-muted']))
        await flush()
        expect(shouldAutoAckSpy).not.toHaveBeenCalledWith(expect.objectContaining({ id: 'a-normal' }))
        expect(sendAck).toHaveBeenCalledTimes(2)
        expect(sendAck).toHaveBeenNthCalledWith(2, 'w1', { tabType: TabType.AGENT, tabId: 'a-delegated' }, 3n)
      }
      finally { dispose() }
    })
  })
})
