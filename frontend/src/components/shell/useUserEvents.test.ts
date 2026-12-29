import type { RelayReceiver } from '~/api/platformBridge'
import type { WatchUserEvent } from '~/generated/proto/leapmux/v1/user_sync_pb'
import type { LayoutBaseline } from '~/lib/layout/layoutSync'
import { create, toBinary } from '@bufbuild/protobuf'
import { createEffect, createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { WS_PARAM_CLIENT_ID, WS_PARAM_LAYOUT_SYNC, WS_PARAM_WORKSPACE_IDS } from '~/generated/contracts/wire'
import { ContentCompression } from '~/generated/proto/leapmux/v1/agent_pb'
import { LayoutStateSnapshotSchema } from '~/generated/proto/leapmux/v1/layout_pb'
import {
  AccountStateChangedSchema,
  AccountStateDomain,
  LayoutRecordsSchema,
  LayoutSyncSchema,
  PresenceUpdateSchema,
  UserSyncBootstrapSchema,
  UserSyncDeltaSchema,
  WatchUserEventSchema,
  WorkspacesDeltaSchema,
} from '~/generated/proto/leapmux/v1/user_sync_pb'
import { WorkspaceSchema } from '~/generated/proto/leapmux/v1/workspace_pb'
import { deleteAccountData, flushStorageWrites, KEY_USER_EVENTS_RELAY_SEQ, localStorageGet, localStorageSet } from '~/lib/browserStorage'
import { createLayoutCheckpointStream, handOffLayoutCheckpoint, loadLayoutCheckpoint, saveLayoutCheckpoint } from '~/lib/layout/layoutCheckpoint'
import * as layoutCodec from '~/lib/layout/layoutSync'
import { createActiveClientStore } from '~/lib/presence/activeClient'
import { getTabInstanceId, resetTabInstanceIdForTest } from '~/lib/sync/clientId'
import { deferred, settle } from '~/test-support/async'
import { rehydrateTestStorageAccount, useTestStorage } from '~/test-support/persistentStorage'
import { TEST_ACCOUNT, TEST_USER_ID } from '~/test-support/testAccount'
import { nextUserEventsRelayId, useUserEvents } from './useUserEvents'

// The reload cases below flush the relay mark to disk and re-import the
// storage gateway, so they need a real database to reload it from.
useTestStorage()

// The bridge is active in the tests that drive the native desktop relay path.
const bridge = vi.hoisted(() => ({
  isTauri: false,
  receivers: [] as RelayReceiver[],
  openCalls: 0,
  closeCalls: 0,
  openedRelayIds: [] as number[],
  openedWorkspaceIds: [] as string[][],
  openedClientIds: [] as Array<string | null | undefined>,
  closedRelayIds: [] as number[],
  pauseOpen: null as Promise<void> | null,
}))

vi.mock('~/api/platformBridge', () => ({
  desktopHub: () => null,
  isTauriApp: () => bridge.isTauri,
  platformBridge: {
    openUserEventsRelay: async (
      relayId: number,
      receiver: RelayReceiver,
      workspaceIds?: string[],
      opts?: { clientId?: string | null } | null,
    ) => {
      await bridge.pauseOpen
      if (receiver.isAbandoned())
        return false
      bridge.openCalls++
      bridge.openedRelayIds.push(relayId)
      bridge.receivers.push(receiver)
      bridge.openedWorkspaceIds.push(workspaceIds ?? [])
      bridge.openedClientIds.push(opts?.clientId)
      return true
    },
    closeUserEventsRelay: async (relayId: number) => {
      bridge.closeCalls++
      bridge.closedRelayIds.push(relayId)
    },
  },
}))

function compressedBody() {
  return { case: 'compressedRecords', value: { compression: ContentCompression.ZSTD, data: new Uint8Array() } } as const
}

function layoutAttempt(read: () => LayoutBaseline | undefined = () => undefined) {
  return {
    get baseline() { return read() },
    isValid: () => true,
  }
}

function frameEvent(evt: WatchUserEvent): ArrayBuffer {
  const payload = toBinary(WatchUserEventSchema, evt)
  const buf = new ArrayBuffer(4 + payload.length)
  const view = new DataView(buf)
  view.setUint32(0, payload.length, false) // big-endian
  new Uint8Array(buf, 4).set(payload)
  return buf
}

/**
 * FakeSocket simulates the WebSocket the hook opens against `/ws/userevents`.
 * The hook only consumes `message`/`close`/`error` events from the listener
 * side, so we expose `emit(event, data)` and `sendEvent(evt)` for synchronous
 * delivery in tests.
 */
class FakeSocket {
  static instances: FakeSocket[] = []
  url: string
  binaryType = 'arraybuffer'
  private listeners = new Map<string, Array<(ev: MessageEvent | Event) => void>>()
  closed = false

  constructor(url: string, _protocols: string[] | string) {
    this.url = url
    FakeSocket.instances.push(this)
  }

  addEventListener(name: string, fn: (ev: MessageEvent | Event) => void): void {
    if (!this.listeners.has(name))
      this.listeners.set(name, [])
    this.listeners.get(name)!.push(fn)
  }

  close(): void {
    this.closed = true
    this.emit('close', new Event('close'))
  }

  emit(name: string, ev: MessageEvent | Event): void {
    const fns = this.listeners.get(name) ?? []
    for (const fn of fns) fn(ev)
  }

  /** Frame a WatchUserEvent the way the Hub does (length-prefixed proto). */
  sendEvent(evt: WatchUserEvent): void {
    this.emit('message', {
      data: frameEvent(evt),
    } as MessageEvent)
  }
}

beforeEach(() => {
  bridge.isTauri = false
  bridge.receivers.length = 0
  bridge.pauseOpen = null
  bridge.openCalls = 0
  bridge.closeCalls = 0
  bridge.openedRelayIds.length = 0
  bridge.openedWorkspaceIds.length = 0
  bridge.openedClientIds.length = 0
  bridge.closedRelayIds.length = 0
  FakeSocket.instances = []
  vi.stubGlobal('WebSocket', FakeSocket as unknown as typeof WebSocket)
})

afterEach(() => {
  vi.unstubAllGlobals()
})

// flushEffects yields a microtask so Solid flushes queued createEffect
// invocations before tests inspect the opened FakeSocket.
async function flushEffects(): Promise<void> {
  await Promise.resolve()
}

describe('useUserEvents (websocket dispatch)', () => {
  it('resumes the accepted graph across manual and network reconnects until the scope changes', async () => {
    let baseline: LayoutBaseline | undefined
    const [filter, change] = createSignal(['a', 'b'])
    const { hook, dispose } = createRoot(dispose => ({
      dispose,
      hook: useUserEvents({
        userId: () => 'user',
        allowedWorkspaceIds: filter,
        activeClient: createActiveClientStore(),
        layoutStream: {
          beginAttempt: () => layoutAttempt(() => baseline),
          accept: (next) => { baseline = next },
          discard: () => { baseline = undefined },
        },
      }),
    }))
    const latest = () => FakeSocket.instances.at(-1)!
    const query = () => new URL(latest().url).searchParams.get(WS_PARAM_LAYOUT_SYNC)
    const boot = (snapshotId: string, baseId = '') => latest().sendEvent(create(WatchUserEventSchema, {
      event: { case: 'bootstrap', value: { userId: 'user', layoutSync: {
        userId: 'user',
        snapshotId,
        baseId,
        body: { case: 'records', value: {} },
      } } },
    }))
    try {
      const first = 'A'.repeat(48)
      const second = 'B'.repeat(48)
      boot(first)
      await settle()
      await hook.reconnect()
      expect(query()).toBe(first)
      boot(second, first)
      await settle()
      latest().emit('close', new CloseEvent('close', { code: 1006 }))
      await vi.waitFor(() => expect(query()).toBe(second))
      change(['b', 'a'])
      expect(query()).toBe(second)
      change(['a'])
      expect(query()).toBe('full')
      expect(baseline).toBeUndefined()
    }
    finally {
      dispose()
    }
  })

  it.each(['expires before response', 'expires during decode', 'reset', 'deletion'] as const)(
    'rechecks a dialed layout checkpoint when it %s',
    async (scenario) => {
      await rehydrateTestStorageAccount(TEST_ACCOUNT)
      const first = 'A'.repeat(48)
      const second = 'B'.repeat(48)
      const records = create(LayoutRecordsSchema)
      const initial = layoutCodec.applyLayoutRecords(
        create(LayoutSyncSchema, { userId: TEST_USER_ID, snapshotId: first, rev: 1n }),
        records,
        TEST_USER_ID,
      )
      saveLayoutCheckpoint(TEST_ACCOUNT, initial)
      await flushStorageWrites()
      const candidate = await loadLayoutCheckpoint(TEST_ACCOUNT)
      expect(candidate?.baseline).toEqual(initial)
      handOffLayoutCheckpoint(candidate)

      const pause = deferred<void>()
      const decode = vi.spyOn(layoutCodec, 'decodeLayoutRecords').mockImplementationOnce(async () => {
        await pause.promise
        return records
      })
      const now = vi.spyOn(Date, 'now')
      const checkpoints = createLayoutCheckpointStream()
      const onSyncBootstrap = vi.fn()
      const { hook, dispose } = createRoot(dispose => ({
        dispose,
        hook: useUserEvents({
          userId: () => TEST_USER_ID,
          activeClient: createActiveClientStore(),
          layoutStream: {
            beginAttempt: () => checkpoints.beginAttempt(TEST_ACCOUNT),
            accept: checkpoints.accept,
            discard: checkpoints.discard,
          },
          onSyncBootstrap,
        }),
      }))
      try {
        const socket = FakeSocket.instances[0]!
        expect(new URL(socket.url).searchParams.get(WS_PARAM_LAYOUT_SYNC)).toBe(first)
        expect(hook.bootstrapped()).toBe(false)
        if (scenario === 'expires before response')
          now.mockReturnValue(candidate!.expiresAt)
        socket.sendEvent(create(WatchUserEventSchema, { event: { case: 'bootstrap', value: {
          userId: TEST_USER_ID,
          rev: 2n,
          layoutSync: {
            userId: TEST_USER_ID,
            snapshotId: second,
            baseId: first,
            rev: 2n,
            body: compressedBody(),
          },
        } } }))
        if (scenario === 'expires during decode')
          now.mockReturnValue(candidate!.expiresAt)
        if (scenario === 'reset')
          checkpoints.reset()
        if (scenario === 'deletion')
          expect(await deleteAccountData(TEST_ACCOUNT)).toBe(true)
        pause.resolve()
        await settle()

        if (scenario === 'reset' || scenario === 'deletion') {
          expect(onSyncBootstrap).not.toHaveBeenCalled()
          expect(hook.bootstrapped()).toBe(false)
          expect(checkpoints.beginAttempt(TEST_ACCOUNT).baseline).toBeUndefined()
          await hook.reconnect()
          expect(new URL(FakeSocket.instances.at(-1)!.url).searchParams.get(WS_PARAM_LAYOUT_SYNC)).toBe('full')
        }
        else {
          expect(onSyncBootstrap).toHaveBeenCalledExactlyOnceWith(
            expect.objectContaining({ rev: 2n }),
            expect.objectContaining({ id: second, state: expect.objectContaining({ rev: 2n }) }),
          )
          expect(hook.bootstrapped()).toBe(true)
          await hook.reconnect()
          expect(new URL(FakeSocket.instances.at(-1)!.url).searchParams.get(WS_PARAM_LAYOUT_SYNC)).toBe(second)
        }
      }
      finally {
        pause.resolve()
        now.mockRestore()
        decode.mockRestore()
        dispose()
        checkpoints.dispose()
        handOffLayoutCheckpoint()
      }
    },
  )

  it.each(['browser', 'native'])('keeps a queued fatal close when decoding fails on the %s transport', async (transport) => {
    bridge.isTauri = transport === 'native'
    vi.useFakeTimers()
    const decodeResult = deferred<never>()
    const decode = vi.spyOn(layoutCodec, 'decodeLayoutRecords').mockReturnValueOnce(decodeResult.promise)
    const onFatalClose = vi.fn()
    const onSyncBootstrap = vi.fn()
    const { hook, dispose } = createRoot(dispose => ({
      dispose,
      hook: useUserEvents({
        userId: () => 'user',
        activeClient: createActiveClientStore(),
        layoutStream: { beginAttempt: () => layoutAttempt(), accept: vi.fn(), discard: vi.fn() },
        onSyncBootstrap,
        onFatalClose,
      }),
    }))
    try {
      await vi.advanceTimersByTimeAsync(0)
      const bootstrap = create(WatchUserEventSchema, { event: { case: 'bootstrap', value: {
        userId: 'user',
        layoutSync: { userId: 'user', snapshotId: 'A'.repeat(48), body: compressedBody() },
      } } })
      const fatal = { code: 1008, reason: 'forbidden' }
      if (transport === 'native') {
        const receiver = bridge.receivers[0]!
        receiver.onMessage(frameEvent(bootstrap))
        receiver.onMessage({ ...fatal, wasClean: false })
      }
      else {
        const socket = FakeSocket.instances[0]!
        socket.sendEvent(bootstrap)
        socket.emit('close', new CloseEvent('close', fatal))
      }
      expect(decode).toHaveBeenCalledOnce()
      expect(onFatalClose).not.toHaveBeenCalled()
      decodeResult.reject(new Error('Invalid compressed layout'))
      await vi.advanceTimersByTimeAsync(1000)
      expect(onFatalClose).toHaveBeenCalledExactlyOnceWith(fatal)
      expect(onSyncBootstrap).not.toHaveBeenCalled()
      expect(hook.bootstrapped()).toBe(false)
      expect(transport === 'native' ? bridge.openCalls : FakeSocket.instances.length).toBe(1)
    }
    finally {
      decode.mockRestore()
      dispose()
      vi.useRealTimers()
    }
  })

  it('keeps presence, a patch and a fatal close behind a pending bootstrap decode', async () => {
    const paused = deferred<void>()
    const decode = vi.spyOn(layoutCodec, 'decodeLayoutRecords').mockImplementationOnce(async () => {
      await paused.promise
      return create(LayoutRecordsSchema)
    })
    const activeClient = createActiveClientStore()
    const order: string[] = []
    let baseline: LayoutBaseline | undefined
    const { hook, dispose } = createRoot(dispose => ({
      dispose,
      hook: useUserEvents({
        userId: () => 'user',
        activeClient,
        layoutStream: {
          beginAttempt: () => layoutAttempt(() => baseline),
          accept: (next) => { baseline = next },
          discard: () => { baseline = undefined },
        },
        onSyncBootstrap: () => order.push(activeClient.active()),
        onSyncDelta: () => order.push(activeClient.active()),
        onFatalClose: () => order.push('closed'),
      }),
    }))
    try {
      const socket = FakeSocket.instances[0]!
      const first = 'A'.repeat(48)
      socket.sendEvent(create(WatchUserEventSchema, { event: { case: 'bootstrap', value: {
        userId: 'user',
        activeClientId: 'original',
        layoutSync: { userId: 'user', snapshotId: first, body: compressedBody() },
      } } }))
      socket.sendEvent(create(WatchUserEventSchema, { event: { case: 'presence', value: { activeClientId: 'successor' } } }))
      socket.sendEvent(create(WatchUserEventSchema, { event: { case: 'delta', value: {
        layoutSync: { userId: 'user', baseId: first, snapshotId: 'B'.repeat(48), body: { case: 'records', value: {} } },
      } } }))
      socket.emit('close', new CloseEvent('close', { code: 1008 }))
      await settle()
      expect(order).toEqual([])
      expect(activeClient.active()).toBe('')
      expect(decode).toHaveBeenCalledOnce()
      paused.resolve()
      await settle()
      expect(order).toEqual(['original', 'successor', 'closed'])
      expect(baseline).toBeUndefined()
      expect(hook.bootstrapped()).toBe(false)
      expect(activeClient.active()).toBe('')
    }
    finally {
      paused.resolve()
      decode.mockRestore()
      dispose()
    }
  })

  it('finishes queued layout patches before reconnecting after a browser socket error', async () => {
    vi.useFakeTimers()
    const pause = deferred<void>()
    const accepted: string[] = []
    let baseline: LayoutBaseline | undefined
    const { hook, dispose } = createRoot(dispose => ({
      dispose,
      hook: useUserEvents({
        userId: () => 'user',
        activeClient: createActiveClientStore(),
        layoutStream: {
          beginAttempt: () => layoutAttempt(() => baseline),
          accept: (next) => {
            accepted.push(next.id)
            baseline = next
          },
          discard: () => { baseline = undefined },
        },
      }),
    }))
    const decode = vi.spyOn(layoutCodec, 'decodeLayoutRecords')
    try {
      const [first, second, third] = ['A'.repeat(48), 'B'.repeat(48), 'C'.repeat(48)]
      const socket = FakeSocket.instances[0]!
      socket.sendEvent(create(WatchUserEventSchema, { event: { case: 'bootstrap', value: {
        userId: 'user',
        layoutSync: { userId: 'user', snapshotId: first!, body: { case: 'records', value: {} } },
      } } }))
      await vi.advanceTimersByTimeAsync(0)
      expect(hook.bootstrapped()).toBe(true)
      expect(accepted).toEqual([first])

      decode.mockImplementationOnce(async () => {
        await pause.promise
        return create(LayoutRecordsSchema)
      })
      for (const [baseId, snapshotId] of [[first!, second!], [second!, third!]] as const) {
        socket.sendEvent(create(WatchUserEventSchema, { event: { case: 'delta', value: {
          layoutSync: { userId: 'user', baseId, snapshotId, body: { case: 'records', value: {} } },
        } } }))
      }
      socket.emit('error', new Event('error'))
      socket.emit('close', new CloseEvent('close', { code: 1006 }))
      expect(hook.bootstrapped()).toBe(true)
      await vi.advanceTimersByTimeAsync(300)
      expect(FakeSocket.instances).toHaveLength(1)
      expect(accepted).toEqual([first])

      pause.resolve()
      await vi.advanceTimersByTimeAsync(0)
      expect(accepted).toEqual([first, second, third])
      expect(hook.bootstrapped()).toBe(false)
      await vi.advanceTimersByTimeAsync(300)
      expect(FakeSocket.instances).toHaveLength(2)
      expect(new URL(FakeSocket.instances[1]!.url).searchParams.get(WS_PARAM_LAYOUT_SYNC)).toBe(third)
    }
    finally {
      pause.resolve()
      decode.mockRestore()
      dispose()
      vi.useRealTimers()
    }
  })

  it.each(['decode', 'callback'])('ignores a superseded bootstrap during %s', async (stage) => {
    const pause = deferred<void>()
    const decode = vi.spyOn(layoutCodec, 'decodeLayoutRecords')
    const accept = vi.fn()
    const applied = vi.fn()
    const { hook, dispose } = createRoot((dispose) => {
      const hook = useUserEvents({
        userId: () => 'user',
        activeClient: createActiveClientStore(),
        layoutStream: { beginAttempt: () => layoutAttempt(), accept, discard: vi.fn() },
        onSyncBootstrap: () => {
          applied()
          if (stage === 'callback')
            void hook.reconnect()
        },
      })
      return { hook, dispose }
    })
    try {
      decode.mockImplementationOnce(async (sync) => {
        await pause.promise
        expect(sync.body.case).toBe('compressedRecords')
        return create(LayoutRecordsSchema)
      })
      FakeSocket.instances[0]!.sendEvent(create(WatchUserEventSchema, { event: { case: 'bootstrap', value: {
        userId: 'user',
        layoutSync: { userId: 'user', snapshotId: 'A'.repeat(48), body: compressedBody() },
      } } }))
      expect(decode).toHaveBeenCalled()
      if (stage === 'decode')
        await hook.reconnect()
      pause.resolve()
      await settle()
      expect(applied).toHaveBeenCalledTimes(stage === 'callback' ? 1 : 0)
      expect(accept).not.toHaveBeenCalled()
      expect(hook.bootstrapped()).toBe(false)
    }
    finally {
      decode.mockRestore()
      dispose()
    }
  })

  it.each(['unknown base', 'callback', 'tenant', 'repeated'] as const)('rejects a compact delta with %s failure before advancing', async (failure) => {
    let baseline: LayoutBaseline | undefined
    const mark = vi.fn()
    const dispose = createRoot((dispose) => {
      useUserEvents({
        userId: () => 'user',
        activeClient: createActiveClientStore(),
        layoutStream: {
          beginAttempt: () => layoutAttempt(() => baseline),
          accept: (value) => {
            mark()
            baseline = value
          },
          discard: () => { baseline = undefined },
        },
        onSyncDelta: () => {
          if (failure === 'callback')
            throw new Error('not applied')
        },
      })
      return dispose
    })
    try {
      const socket = FakeSocket.instances[0]!
      const layout = {
        userId: 'user',
        snapshotId: 'A'.repeat(48),
        body: { case: 'records' as const, value: {} },
      }
      socket.sendEvent(create(WatchUserEventSchema, { event: { case: 'bootstrap', value: { userId: 'user', layoutSync: layout } } }))
      const delta = create(WatchUserEventSchema, { event: { case: 'delta', value: { layoutSync: {
        ...layout,
        userId: failure === 'tenant' ? 'other' : 'user',
        baseId: failure === 'unknown base' ? 'Z'.repeat(48) : layout.snapshotId,
        snapshotId: 'B'.repeat(48),
      } } } })
      socket.sendEvent(delta)
      if (failure === 'repeated')
        socket.sendEvent(delta)
      await vi.waitFor(() => expect(socket.closed).toBe(true))
      expect(mark).toHaveBeenCalledTimes(failure === 'repeated' ? 2 : 1)
      expect(baseline).toBeUndefined()
    }
    finally {
      dispose()
    }
  })

  it('opens a single socket when userId becomes non-empty', async () => {
    const tabId = resetTabInstanceIdForTest('tab-open-1')
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      useUserEvents({
        userId,
        allowedWorkspaceIds: () => ['w1', 'w2'],
        activeClient: createActiveClientStore(),
        buildWsUrl: (ws, clientId) => `ws://test/userevents?w=${ws.join(',')}&c=${clientId}`,
      })
      await flushEffects()
      expect(FakeSocket.instances).toHaveLength(1)
      expect(FakeSocket.instances[0]!.url).toBe(`ws://test/userevents?w=w1,w2&c=${tabId}`)
      dispose()
    })
  })

  it('does not open a socket while userId is empty', async () => {
    await createRoot(async (dispose) => {
      const [userId] = createSignal('')
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        buildWsUrl: ws => `ws://test/userevents?w=${ws.join(',')}`,
      })
      await flushEffects()
      expect(FakeSocket.instances).toHaveLength(0)
      dispose()
    })
  })

  it('does not open a socket until the `ready` gate flips true', async () => {
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      const [ready, setReady] = createSignal(false)
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        ready,
        buildWsUrl: ws => `ws://test/userevents?w=${ws.join(',')}`,
      })
      await flushEffects()
      expect(FakeSocket.instances).toHaveLength(0)
      setReady(true)
      await flushEffects()
      expect(FakeSocket.instances).toHaveLength(1)
      dispose()
    })
  })

  it('opens immediately when no `ready` gate is supplied', async () => {
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        buildWsUrl: ws => `ws://test/userevents?w=${ws.join(',')}`,
      })
      await flushEffects()
      expect(FakeSocket.instances).toHaveLength(1)
      dispose()
    })
  })

  it('tears down the prior socket and opens a fresh one on userId change', async () => {
    await createRoot(async (dispose) => {
      const [userId, setUserId] = createSignal('user-1')
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        buildWsUrl: ws => `ws://test/userevents?w=${ws.join(',')}`,
      })
      await flushEffects()
      const first = FakeSocket.instances[0]!
      expect(first.closed).toBe(false)

      setUserId('user-2')
      await flushEffects()
      expect(first.closed).toBe(true)
      expect(FakeSocket.instances).toHaveLength(2)
      expect(FakeSocket.instances[1]!.closed).toBe(false)
      dispose()
    })
  })

  it('tears down and immediately opens a fresh socket on reconnect()', async () => {
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      const hook = useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        buildWsUrl: () => 'ws://test/userevents',
      })
      await flushEffects()
      const first = FakeSocket.instances[0]!
      expect(first.closed).toBe(false)

      await hook.reconnect()
      await flushEffects()
      expect(first.closed).toBe(true)
      expect(FakeSocket.instances).toHaveLength(2)
      expect(FakeSocket.instances[1]!.closed).toBe(false)
      dispose()
    })
  })

  it('routes UserSyncBootstrap to callbacks, adopts subscriberClientId, and sets bootstrapped', async () => {
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      const order: string[] = []
      const onSubscriberClientId = vi.fn(() => order.push('subscriber'))
      const onSyncBootstrap = vi.fn((_msg: unknown) => order.push('bootstrap'))
      const hook = useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        onSubscriberClientId,
        onSyncBootstrap,
        buildWsUrl: () => 'ws://test/userevents',
      })
      await flushEffects()
      const sock = FakeSocket.instances[0]!
      expect(hook.bootstrapped()).toBe(false)

      const bootstrap = create(UserSyncBootstrapSchema, {
        userId: 'user-1',
        subscriberClientId: 'client-from-hub',
        rev: 7n,
        ackedClientSeqs: { workspaces: 5n, layout: 3n },
        workspaces: create(WorkspacesDeltaSchema, {
          workspaces: [
            create(WorkspaceSchema, { id: 'ws-1', title: 'Alpha' }),
          ],
        }),
        layout: create(LayoutStateSnapshotSchema, {
          userId: 'user-1',
          rev: 7n,
        }),
      })
      sock.sendEvent(create(WatchUserEventSchema, {
        event: { case: 'bootstrap', value: bootstrap },
      }))

      expect(onSubscriberClientId).toHaveBeenCalledExactlyOnceWith('client-from-hub')
      expect(onSyncBootstrap).toHaveBeenCalledTimes(1)
      expect(onSyncBootstrap.mock.calls[0]?.[0]).toMatchObject({
        userId: 'user-1',
        subscriberClientId: 'client-from-hub',
        rev: 7n,
        ackedClientSeqs: { workspaces: 5n, layout: 3n },
      })
      expect(order).toEqual(['subscriber', 'bootstrap'])
      expect(hook.bootstrapped()).toBe(true)

      dispose()
    })
  })

  it('publishes bootstrap state and bootstrapped atomically in a single reactive batch', async () => {
    await createRoot(async (dispose) => {
      try {
        const [userId] = createSignal('user-1')
        const [hasWorkspaces, setHasWorkspaces] = createSignal(false)
        const hook = useUserEvents({
          userId,
          activeClient: createActiveClientStore(),
          onSyncBootstrap: () => setHasWorkspaces(true),
          buildWsUrl: () => 'ws://test/userevents',
        })
        const observations: Array<readonly [boolean, boolean]> = []
        createEffect(() => {
          observations.push([
            hasWorkspaces(),
            hook.bootstrapped(),
          ])
        })
        await flushEffects()
        observations.length = 0

        const sock = FakeSocket.instances.at(-1)!
        sock.sendEvent(create(WatchUserEventSchema, {
          event: {
            case: 'bootstrap',
            value: create(UserSyncBootstrapSchema, {
              userId: 'user-1',
              rev: 2n,
            }),
          },
        }))
        await flushEffects()

        expect(observations).toEqual([
          [true, true],
        ])
      }
      finally {
        dispose()
      }
    })
  })

  it('refuses a UserSyncBootstrap identifying another tenant', async () => {
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      const onSyncBootstrap = vi.fn()
      const onSubscriberClientId = vi.fn()
      const hook = useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        onSyncBootstrap,
        onSubscriberClientId,
        buildWsUrl: () => 'ws://test/userevents',
      })
      await flushEffects()
      const sock = FakeSocket.instances[0]!

      sock.sendEvent(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, {
            userId: 'someone-else',
            subscriberClientId: 'foreign-client',
            rev: 9n,
          }),
        },
      }))

      expect(onSyncBootstrap).not.toHaveBeenCalled()
      expect(onSubscriberClientId).not.toHaveBeenCalled()
      expect(hook.bootstrapped()).toBe(false)

      // Control: a bootstrap for the matching tenant is accepted.
      sock.sendEvent(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, {
            userId: 'user-1',
            subscriberClientId: 'own-client',
            rev: 9n,
          }),
        },
      }))
      expect(onSyncBootstrap).toHaveBeenCalledTimes(1)
      expect(onSubscriberClientId).toHaveBeenCalledExactlyOnceWith('own-client')
      expect(hook.bootstrapped()).toBe(true)
      dispose()
    })
  })

  it('fails closed in isOwnTenant when the local userId is empty at dispatch time', async () => {
    await createRoot(async (dispose) => {
      let currentUser = 'user-1'
      const onSyncBootstrap = vi.fn()
      const hook = useUserEvents({
        userId: () => currentUser,
        activeClient: createActiveClientStore(),
        onSyncBootstrap,
        buildWsUrl: () => 'ws://test/userevents',
      })
      await flushEffects()
      const sock = FakeSocket.instances[0]!

      // Local identity cleared without triggering effect teardown: isOwnTenant
      // must still refuse both matching and empty frame userIds.
      currentUser = ''
      sock.sendEvent(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, { userId: 'user-1', rev: 1n }),
        },
      }))
      sock.sendEvent(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, { userId: '', rev: 2n }),
        },
      }))

      expect(onSyncBootstrap).not.toHaveBeenCalled()
      expect(hook.bootstrapped()).toBe(false)
      dispose()
    })
  })

  // Strict framing, mirroring channel.ts: a frame with trailing bytes after the
  // declared payload length is a protocol violation dropped whole.
  it('drops a frame with trailing bytes after the declared payload', async () => {
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      const onSyncBootstrap = vi.fn()
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        onSyncBootstrap,
        buildWsUrl: () => 'ws://test/userevents',
      })
      await flushEffects()
      const sock = FakeSocket.instances[0]!

      const payload = toBinary(WatchUserEventSchema, create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, { userId: 'user-1', rev: 1n }),
        },
      }))
      const buf = new Uint8Array(4 + payload.length + 3) // 3 trailing garbage bytes
      new DataView(buf.buffer).setUint32(0, payload.length, false)
      buf.set(payload, 4)
      sock.emit('message', { data: buf.buffer } as MessageEvent)

      expect(onSyncBootstrap).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('routes bootstrap activeClientId and PresenceUpdate into activeClient and clears on close', async () => {
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      const ac = createActiveClientStore()
      useUserEvents({
        userId,
        activeClient: ac,
        buildWsUrl: () => 'ws://test/userevents',
      })
      await flushEffects()
      const sock = FakeSocket.instances[0]!

      sock.sendEvent(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: {
            userId: 'user-1',
            subscriberClientId: 'client-a',
            activeClientId: 'client-a',
            rev: 1n,
          },
        },
      }))
      expect(ac.active()).toBe('client-a')

      const pres = create(PresenceUpdateSchema, { activeClientId: 'client-b' })
      sock.sendEvent(create(WatchUserEventSchema, {
        event: { case: 'presence', value: pres },
      }))
      expect(ac.active()).toBe('client-b')

      sock.emit('close', { code: 1006, reason: 'network lost' } as unknown as Event)
      expect(ac.active()).toBe('')
      dispose()
    })
  })

  it('routes UserSyncDelta and AccountStateChanged frames to direct callbacks', async () => {
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      const onSyncDelta = vi.fn()
      const onAccountStateChanged = vi.fn()
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        onSyncDelta,
        onAccountStateChanged,
        buildWsUrl: () => 'ws://test/userevents',
      })
      await flushEffects()
      const sock = FakeSocket.instances[0]!

      sock.sendEvent(create(WatchUserEventSchema, {
        event: {
          case: 'delta',
          value: create(UserSyncDeltaSchema, {
            rev: 9n,
            ackedClientSeqs: { sections: 3n, layout: 4n },
            layout: create(LayoutStateSnapshotSchema, {
              userId: 'user-1',
              rev: 9n,
            }),
          }),
        },
      }))
      expect(onSyncDelta).toHaveBeenCalledTimes(1)
      expect(onSyncDelta.mock.calls[0]?.[0]).toMatchObject({
        rev: 9n,
        ackedClientSeqs: { sections: 3n, layout: 4n },
      })

      sock.sendEvent(create(WatchUserEventSchema, {
        event: {
          case: 'accountStateChanged',
          value: create(AccountStateChangedSchema, {
            domain: AccountStateDomain.PROFILE,
          }),
        },
      }))
      expect(onAccountStateChanged).toHaveBeenCalledTimes(1)
      expect(onAccountStateChanged.mock.calls[0]?.[0]).toMatchObject({
        domain: AccountStateDomain.PROFILE,
      })

      sock.sendEvent(create(WatchUserEventSchema, {
        event: {
          case: 'delta',
          value: create(UserSyncDeltaSchema, { rev: 10n }),
        },
      }))
      sock.sendEvent(create(WatchUserEventSchema, {
        event: {
          case: 'accountStateChanged',
          value: create(AccountStateChangedSchema, {
            domain: AccountStateDomain.ADMIN_SETTINGS,
          }),
        },
      }))
      expect(onSyncDelta).toHaveBeenCalledTimes(2)
      expect(onAccountStateChanged).toHaveBeenCalledTimes(2)

      dispose()
    })
  })

  it('ignores a message that arrives on a socket superseded by teardown', async () => {
    await createRoot(async (dispose) => {
      const [userId, setUserId] = createSignal('user-1')
      const onSyncBootstrap = vi.fn()
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        onSyncBootstrap,
        buildWsUrl: () => 'ws://test/userevents',
      })
      await flushEffects()
      const stale = FakeSocket.instances[0]!

      setUserId('user-2')
      await flushEffects()
      expect(FakeSocket.instances).toHaveLength(2)

      stale.sendEvent(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, {
            userId: 'user-2',
            rev: 99n,
          }),
        },
      }))

      expect(onSyncBootstrap).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('ignores short and malformed frames silently', async () => {
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      const onSyncBootstrap = vi.fn()
      const onSyncDelta = vi.fn()
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        onSyncBootstrap,
        onSyncDelta,
        buildWsUrl: () => 'ws://test/userevents',
      })
      await flushEffects()
      const sock = FakeSocket.instances[0]!

      // Frame shorter than the 4-byte length prefix.
      sock.emit('message', {
        data: new ArrayBuffer(2),
      } as MessageEvent)

      // Frame with length prefix but invalid proto payload.
      const buf = new ArrayBuffer(8)
      const view = new DataView(buf)
      view.setUint32(0, 4, false)
      view.setUint32(4, 0xDEADBEEF, false)
      sock.emit('message', { data: buf } as MessageEvent)

      expect(onSyncBootstrap).not.toHaveBeenCalled()
      expect(onSyncDelta).not.toHaveBeenCalled()
      dispose()
    })
  })

  it('clears bootstrapped on close so a reconnect re-bootstraps', async () => {
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      const hook = useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        buildWsUrl: () => 'ws://test/userevents',
      })
      await flushEffects()
      const sock = FakeSocket.instances[0]!

      sock.sendEvent(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, {
            userId: 'user-1',
            rev: 1n,
          }),
        },
      }))
      expect(hook.bootstrapped()).toBe(true)

      sock.emit('close', new Event('close'))
      expect(hook.bootstrapped()).toBe(false)
      dispose()
    })
  })

  it('reconnects after an unexpected close but not after intentional teardown', async () => {
    vi.useFakeTimers()
    try {
      await createRoot(async (dispose) => {
        const [userId, setUserId] = createSignal('user-1')
        useUserEvents({
          userId,
          activeClient: createActiveClientStore(),
          buildWsUrl: () => 'ws://test/userevents',
        })
        await flushEffects()
        FakeSocket.instances[0]!.emit('close', new Event('close'))

        // First reconnect delay is 250ms +/- 20% jitter (< 300ms); advance past
        // the jitter ceiling so the retry fires deterministically.
        await vi.advanceTimersByTimeAsync(300)
        await flushEffects()
        expect(FakeSocket.instances).toHaveLength(2)

        setUserId('user-2')
        await flushEffects()
        expect(FakeSocket.instances).toHaveLength(3)
        await vi.advanceTimersByTimeAsync(5_000)
        expect(FakeSocket.instances).toHaveLength(3)
        dispose()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('stops reconnecting on a terminal close code and reports it via onFatalClose', async () => {
    vi.useFakeTimers()
    try {
      await createRoot(async (dispose) => {
        const [userId] = createSignal('user-1')
        const onFatalClose = vi.fn()
        useUserEvents({
          userId,
          activeClient: createActiveClientStore(),
          buildWsUrl: () => 'ws://test/userevents',
          onFatalClose,
        })
        await flushEffects()
        // 1008 = policy violation (the Hub's /ws/userevents "forbidden" / auth
        // expiry): reconnecting would loop, so surface it and stop.
        FakeSocket.instances[0]!.emit('close', { code: 1008, reason: 'forbidden' } as unknown as CloseEvent)
        await vi.advanceTimersByTimeAsync(5_000)
        await flushEffects()
        expect(FakeSocket.instances).toHaveLength(1)
        expect(onFatalClose).toHaveBeenCalledWith({ code: 1008, reason: 'forbidden' })
        dispose()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('reports a final browser close following a socket error without reconnecting', async () => {
    vi.useFakeTimers()
    try {
      await createRoot(async (dispose) => {
        const [userId] = createSignal('user-1')
        const onFatalClose = vi.fn()
        useUserEvents({
          userId,
          activeClient: createActiveClientStore(),
          buildWsUrl: () => 'ws://test/userevents',
          onFatalClose,
        })
        await flushEffects()
        const sock = FakeSocket.instances[0]!
        sock.emit('error', new Event('error'))
        sock.emit('close', { code: 1008, reason: 'forbidden' } as unknown as CloseEvent)

        await vi.advanceTimersByTimeAsync(5_000)
        await flushEffects()
        expect(onFatalClose).toHaveBeenCalledWith({ code: 1008, reason: 'forbidden' })
        expect(FakeSocket.instances).toHaveLength(1)
        dispose()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('reconnects on an abnormal transport-drop close without firing onFatalClose', async () => {
    vi.useFakeTimers()
    try {
      await createRoot(async (dispose) => {
        const [userId] = createSignal('user-1')
        const onFatalClose = vi.fn()
        useUserEvents({
          userId,
          activeClient: createActiveClientStore(),
          buildWsUrl: () => 'ws://test/userevents',
          onFatalClose,
        })
        await flushEffects()
        // 1006 = abnormal closure (a transport drop with no close frame).
        FakeSocket.instances[0]!.emit('close', { code: 1006, reason: '' } as unknown as CloseEvent)
        await vi.advanceTimersByTimeAsync(300)
        await flushEffects()
        expect(FakeSocket.instances).toHaveLength(2)
        expect(onFatalClose).not.toHaveBeenCalled()
        dispose()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('attaches client_id and workspace_ids to the default WebSocket URL', async () => {
    const tabId = resetTabInstanceIdForTest('tab-ws-client-1')
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      useUserEvents({
        userId,
        allowedWorkspaceIds: () => ['ws-a', 'ws-b'],
        activeClient: createActiveClientStore(),
      })
      await flushEffects()
      expect(FakeSocket.instances).toHaveLength(1)
      const parsed = new URL(FakeSocket.instances[0]!.url)
      expect(parsed.searchParams.get(WS_PARAM_LAYOUT_SYNC)).toBe('full')
      expect(parsed.searchParams.get(WS_PARAM_CLIENT_ID)).toBe(tabId)
      expect(parsed.searchParams.get(WS_PARAM_WORKSPACE_IDS)).toBe('ws-a,ws-b')
      dispose()
    })
  })
})

describe('useUserEvents (desktop bridge path)', () => {
  async function settleBridge(): Promise<void> {
    for (let i = 0; i < 6; i++)
      await flushEffects()
  }

  it('opens a relay with one receiver, workspace filter, and clientId for the attempt', async () => {
    bridge.isTauri = true
    const tabId = resetTabInstanceIdForTest('tab-relay-client-1')
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      useUserEvents({
        userId,
        allowedWorkspaceIds: () => ['w1', 'w2'],
        activeClient: createActiveClientStore(),
      })
      await settleBridge()
      expect(bridge.openCalls).toBe(1)
      expect(bridge.receivers).toHaveLength(1)
      expect(bridge.openedWorkspaceIds).toEqual([
        ['w1', 'w2'],
      ])
      expect(bridge.openedClientIds).toEqual([tabId])
      expect(bridge.openedClientIds[0]).toBe(getTabInstanceId())
      dispose()
    })
  })

  it('closes the relay on a fatal close notification', async () => {
    bridge.isTauri = true
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      const onFatalClose = vi.fn()
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        onFatalClose,
      })
      await settleBridge()

      bridge.receivers[0]!.onMessage({ code: 1008, reason: 'forbidden', wasClean: false })
      await flushEffects()

      expect(onFatalClose).toHaveBeenCalledWith({ code: 1008, reason: 'forbidden' })
      expect(bridge.closeCalls).toBe(1)
      dispose()
    })
  })

  it('does not tear down the bridge on a recoverable close (reconnect path)', async () => {
    bridge.isTauri = true
    await createRoot(async (dispose) => {
      const [userId] = createSignal('user-1')
      const onFatalClose = vi.fn()
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        onFatalClose,
      })
      await settleBridge()

      bridge.receivers[0]!.onMessage({ code: 1006, reason: '', wasClean: false })
      await flushEffects()

      expect(onFatalClose).not.toHaveBeenCalled()
      expect(bridge.closeCalls).toBe(0)
      dispose()
    })
  })

  it('re-opens the relay after a recoverable close', async () => {
    bridge.isTauri = true
    vi.useFakeTimers()
    try {
      await createRoot(async (dispose) => {
        const [userId] = createSignal('user-1')
        const onFatalClose = vi.fn()
        useUserEvents({
          userId,
          activeClient: createActiveClientStore(),
          onFatalClose,
        })
        await settleBridge()
        expect(bridge.openCalls).toBe(1)

        bridge.receivers[0]!.onMessage({ code: 1006, reason: '', wasClean: false })
        await vi.advanceTimersByTimeAsync(1_000)
        await settleBridge()

        expect(bridge.openCalls).toBe(2)
        expect(onFatalClose).not.toHaveBeenCalled()
        dispose()
      })
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('skips opening an attempt superseded before the bridge is ready', async () => {
    bridge.isTauri = true
    const ready = deferred<void>()
    bridge.pauseOpen = ready.promise
    await createRoot(async (dispose) => {
      const [userId, setUserId] = createSignal('user-1')
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
      })
      await settleBridge()
      setUserId('user-2')
      ready.resolve()
      await settleBridge()

      expect(bridge.openedRelayIds).toHaveLength(1)
      expect(bridge.closedRelayIds).toHaveLength(1)
      expect(bridge.openedRelayIds[0]).not.toBe(bridge.closedRelayIds[0])
      dispose()
    })
  })

  it('ignores a queued close from a superseded receiver', async () => {
    bridge.isTauri = true
    await createRoot(async (dispose) => {
      const [userId, setUserId] = createSignal('user-1')
      const onFatalClose = vi.fn()
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        onFatalClose,
      })
      await settleBridge()
      setUserId('user-2')
      await settleBridge()
      expect(bridge.openedRelayIds).toHaveLength(2)
      const [predecessorId, successorId] = bridge.openedRelayIds

      bridge.receivers[0]!.onMessage({ code: 1008, reason: 'predecessor rejected', wasClean: false })
      expect(onFatalClose).not.toHaveBeenCalled()
      expect(bridge.closedRelayIds).toEqual([predecessorId])

      bridge.receivers[1]!.onMessage({ code: 1008, reason: 'forbidden', wasClean: false })
      expect(onFatalClose).toHaveBeenCalledExactlyOnceWith({ code: 1008, reason: 'forbidden' })
      expect(bridge.closedRelayIds).toEqual([predecessorId, successorId])
      dispose()
    })
  })

  it('ignores a message for an attempt a later userId change superseded', async () => {
    bridge.isTauri = true
    await createRoot(async (dispose) => {
      const [userId, setUserId] = createSignal('user-1')
      const onSyncBootstrap = vi.fn()
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
        onSyncBootstrap,
      })
      await settleBridge()
      const staleReceiver = bridge.receivers[0]!
      expect(bridge.openCalls).toBe(1)

      setUserId('user-2')
      await settleBridge()
      const liveReceiver = bridge.receivers[1]!

      const framed = frameEvent(create(WatchUserEventSchema, {
        event: {
          case: 'bootstrap',
          value: create(UserSyncBootstrapSchema, { userId: 'user-2', rev: 3n }),
        },
      }))
      staleReceiver.onMessage(framed)
      await settleBridge()

      expect(onSyncBootstrap).not.toHaveBeenCalled()
      liveReceiver.onMessage(framed)
      await settleBridge()
      expect(onSyncBootstrap).toHaveBeenCalledOnce()
      dispose()
    })
  })

  // The relay id the sidecar fences on must pair each attempt's open with its OWN
  // close: the two are separate RPCs run on unordered sidecar goroutines, so a close
  // carrying the successor's id would tear down the relay it identifies.
  it('closes the relay id it opened, and a fresh id per attempt', async () => {
    bridge.isTauri = true
    await createRoot(async (dispose) => {
      const [userId, setUserId] = createSignal('user-1')
      useUserEvents({
        userId,
        activeClient: createActiveClientStore(),
      })
      await settleBridge()
      const firstRelayId = bridge.openedRelayIds[0] ?? 0

      setUserId('user-2')
      await settleBridge()

      expect(bridge.closedRelayIds).toEqual([firstRelayId])
      const secondRelayId = bridge.openedRelayIds[1]
      expect(secondRelayId).toBeGreaterThan(firstRelayId)

      dispose()
      expect(bridge.closedRelayIds).toEqual([firstRelayId, secondRelayId])
    })
  })

  it('drops regressive deltas, reconnects on regressive bootstrap, and resets rev floor on accountKey switch', async () => {
    bridge.isTauri = true
    await createRoot(async (dispose) => {
      try {
        const [userId] = createSignal('user-1')
        const [accountKey, setAccountKey] = createSignal<string | null>('hub-a:user-1')
        const onSyncBootstrap = vi.fn()
        const onSyncDelta = vi.fn()
        const hook = useUserEvents({
          userId,
          accountKey,
          activeClient: createActiveClientStore(),
          onSyncBootstrap,
          onSyncDelta,
        })
        await settleBridge()

        // Accept bootstrap rev 5.
        bridge.receivers[0]!.onMessage(frameEvent(create(WatchUserEventSchema, {
          event: {
            case: 'bootstrap',
            value: create(UserSyncBootstrapSchema, { userId: 'user-1', rev: 5n }),
          },
        })))
        expect(hook.bootstrapped()).toBe(true)
        expect(onSyncBootstrap).toHaveBeenCalledTimes(1)

        // Foreign-tenant bootstrap with huge rev must NOT advance the rev floor.
        bridge.receivers[0]!.onMessage(frameEvent(create(WatchUserEventSchema, {
          event: {
            case: 'bootstrap',
            value: create(UserSyncBootstrapSchema, { userId: 'other-user', rev: 999n }),
          },
        })))
        expect(onSyncBootstrap).toHaveBeenCalledTimes(1)

        // Strictly older delta (rev 4) is dropped; equal delta (rev 5) and higher delta (rev 7) apply.
        bridge.receivers[0]!.onMessage(frameEvent(create(WatchUserEventSchema, {
          event: {
            case: 'delta',
            value: create(UserSyncDeltaSchema, { rev: 4n }),
          },
        })))
        bridge.receivers[0]!.onMessage(frameEvent(create(WatchUserEventSchema, {
          event: {
            case: 'delta',
            value: create(UserSyncDeltaSchema, { rev: 5n }),
          },
        })))
        bridge.receivers[0]!.onMessage(frameEvent(create(WatchUserEventSchema, {
          event: {
            case: 'delta',
            value: create(UserSyncDeltaSchema, { rev: 7n }),
          },
        })))
        expect(onSyncDelta).toHaveBeenCalledTimes(2)

        // Reconnect on same account preserves rev floor: stale bootstrap (rev 6) forces reconnect without bootstrapping.
        await hook.reconnect()
        await settleBridge()
        expect(bridge.openCalls).toBe(2)
        bridge.receivers[1]!.onMessage(frameEvent(create(WatchUserEventSchema, {
          event: {
            case: 'bootstrap',
            value: create(UserSyncBootstrapSchema, { userId: 'user-1', rev: 6n }),
          },
        })))
        expect(hook.bootstrapped()).toBe(false)
        expect(onSyncBootstrap).toHaveBeenCalledTimes(1)
        expect(bridge.closedRelayIds).toContain(bridge.openedRelayIds[1])

        // Switching accountKey (different Hub, same userId) resets rev floor so rev 1 is accepted.
        setAccountKey('hub-b:user-1')
        await settleBridge()
        bridge.receivers[bridge.receivers.length - 1]!.onMessage(frameEvent(create(WatchUserEventSchema, {
          event: {
            case: 'bootstrap',
            value: create(UserSyncBootstrapSchema, { userId: 'user-1', rev: 1n }),
          },
        })))
        expect(hook.bootstrapped()).toBe(true)
        expect(onSyncBootstrap).toHaveBeenCalledTimes(2)
      }
      finally {
        dispose()
      }
    })
  })
})

// The relay ids must stay ordered across webview reloads: the sidecar outlives
// the reload holding the previous page's owner id, and an open seeded below it
// refuses itself as superseded on every attempt -- user events silently never
// bootstrap. The persisted high-water mark carries the ordering through a reload.
describe('nextUserEventsRelayId', () => {
  it('hands out strictly increasing ids and persists the high-water mark', () => {
    const first = nextUserEventsRelayId()
    const markAfterFirst = localStorageGet<number>(KEY_USER_EVENTS_RELAY_SEQ)
    const second = nextUserEventsRelayId()
    const markAfterSecond = localStorageGet<number>(KEY_USER_EVENTS_RELAY_SEQ)
    expect(second).toBeGreaterThan(first)
    expect(markAfterFirst).toBeGreaterThan(0)
    expect(markAfterSecond).toBeGreaterThan(markAfterFirst!)
  })

  it('continues above the persisted mark across a reload', async () => {
    const staleOwner = 1_000_000
    localStorageSet(KEY_USER_EVENTS_RELAY_SEQ, staleOwner)
    await flushStorageWrites()
    vi.resetModules()
    const storage = await import('~/lib/browserStorage')
    await storage.hydrateStorageAccount(TEST_ACCOUNT)
    const fresh = await import('./useUserEvents')
    expect(fresh.nextUserEventsRelayId()).toBeGreaterThan(staleOwner)
  })

  it('honors a small persisted mark rather than seeding from the clock', async () => {
    localStorageSet(KEY_USER_EVENTS_RELAY_SEQ, 1234)
    await flushStorageWrites()
    vi.resetModules()
    const storage = await import('~/lib/browserStorage')
    await storage.hydrateStorageAccount(TEST_ACCOUNT)
    const fresh = await import('./useUserEvents')
    const id = fresh.nextUserEventsRelayId()
    expect(id).toBeLessThan(Date.now())
  })
})
