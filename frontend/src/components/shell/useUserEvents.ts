import type {
  AccountStateChanged,
  UserSyncBootstrap,
  UserSyncDelta,
  WatchUserEvent,
} from '~/generated/proto/leapmux/v1/user_sync_pb'
import type { ActiveClientStore } from '~/lib/presence/activeClient'
import type { FatalCloseInfo } from '~/lib/wsCloseCodes'
import { fromBinary } from '@bufbuild/protobuf'
import { batch, createEffect, createSignal, on, onCleanup } from 'solid-js'
import { isTauriApp, platformBridge } from '~/api/platformBridge'
import {
  WS_PARAM_CLIENT_ID,
  WS_PARAM_WORKSPACE_IDS,
  WS_SUBPROTOCOL_USER_EVENTS_RELAY,
  WS_USER_EVENTS_ROUTE,
} from '~/generated/contracts/wire'
import { WatchUserEventSchema } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { KEY_USER_EVENTS_RELAY_SEQ } from '~/lib/browserStorage'
import { unframeBytes } from '~/lib/channelFraming'
import { createLogger } from '~/lib/logger'
import { createPersistedSeq } from '~/lib/persistedSeq'
import { createExponentialBackoff } from '~/lib/retry'
import { getTabInstanceId } from '~/lib/sync/clientId'
import { isFinalCloseCode } from '~/lib/wsCloseCodes'

const log = createLogger('useUserEvents')

/**
 * Fail-closed tenant verification for incoming Hub bootstrap frames.
 * An empty local userId always refuses; a non-empty frame userId must match.
 */
function isOwnTenant(ownUserID: string, frameUserID: string, what: string): boolean {
  if (!ownUserID || (frameUserID && frameUserID !== ownUserID)) {
    log.warn(`refusing a ${what} for another tenant`, { expected: ownUserID, got: frameUserID })
    return false
  }
  return true
}

const RECONNECT_BASE_DELAY_MS = 250
const RECONNECT_MAX_DELAY_MS = 5_000
const RECONNECT_KEY = 'userevents'

/** Exported for tests; production code reaches it only through useUserEvents. */
export const nextUserEventsRelayId = createPersistedSeq(KEY_USER_EVENTS_RELAY_SEQ)

export interface AccountEventHandlers {
  onSyncBootstrap?: (bootstrap: UserSyncBootstrap) => void
  onSyncDelta?: (delta: UserSyncDelta) => void
  onAccountStateChanged?: (changed: AccountStateChanged) => void
}

export interface UseUserEventsOpts {
  /** Reactive accessor for the user id. Empty disables the connection. */
  userId: () => string
  /** Optional workspace allowlist filter; empty array subscribes to all owned workspaces. */
  allowedWorkspaceIds?: () => string[]
  /** Active-client store fed by PresenceUpdate events. */
  activeClient: ActiveClientStore
  /** Optional readiness gate before opening the WebSocket. */
  ready?: () => boolean
  /** Optional override for the WebSocket URL builder (tests). */
  buildWsUrl?: (workspaceIds: string[], clientId: string) => string
  /** Called when the Hub pushes the initial authoritative sync bootstrap. */
  onSyncBootstrap?: (bootstrap: UserSyncBootstrap) => void
  /** Called when the Hub pushes a coalesced sync delta. */
  onSyncDelta?: (delta: UserSyncDelta) => void
  /** Called when the Hub notifies that a secondary account-state domain changed. */
  onAccountStateChanged?: (changed: AccountStateChanged) => void
  /** Called whenever bootstrap carries `subscriber_client_id`. */
  onSubscriberClientId?: (clientId: string) => void
  /** Called when the stream closes with a non-retryable terminal close code. */
  onFatalClose?: (info: FatalCloseInfo) => void
}

export interface UserEventsHook {
  /** True once the initial UserSyncBootstrap has been accepted. */
  bootstrapped: () => boolean
  /** Tears down the current connection and immediately opens a fresh subscription. */
  reconnect: () => Promise<void>
  /** Registers listeners for Hub-pushed sync/account-state events. */
  subscribeAccountEvents: (handlers: AccountEventHandlers) => () => void
}

export function useUserEvents(opts: UseUserEventsOpts): UserEventsHook {
  const [bootstrapped, setBootstrapped] = createSignal(false)
  const [reconnectKey, setReconnectKey] = createSignal(0)

  let socket: WebSocket | undefined
  let bridgeCleanup: (() => void) | undefined
  const reconnectBackoff = createExponentialBackoff<string>({
    initialMs: RECONNECT_BASE_DELAY_MS,
    maxMs: RECONNECT_MAX_DELAY_MS,
  })
  let reconnectPending = false
  let connectionGeneration = 0
  let disposed = false
  const accountListeners = new Set<AccountEventHandlers>()

  const decodeFrame = (raw: Uint8Array): WatchUserEvent | null => {
    const framed = unframeBytes(raw)
    if (!framed.ok) {
      if (framed.failure.kind === 'short') {
        log.warn('dropping userevents frame shorter than its length prefix', { length: framed.failure.length })
      }
      else {
        log.warn('dropping userevents frame with a mismatched length prefix', {
          declared: framed.failure.declared,
          actual: framed.failure.actual,
        })
      }
      return null
    }
    try {
      return fromBinary(WatchUserEventSchema, framed.payload)
    }
    catch {
      return null
    }
  }

  const tearDown = () => {
    connectionGeneration++
    if (reconnectPending) {
      reconnectBackoff.reset(RECONNECT_KEY)
      reconnectPending = false
    }
    const closingSocket = socket
    socket = undefined
    if (closingSocket) {
      try {
        closingSocket.close()
      }
      catch {}
    }
    if (bridgeCleanup) {
      bridgeCleanup()
      bridgeCleanup = undefined
    }
    setBootstrapped(false)
  }

  const scheduleReconnect = (userId: string, generation: number) => {
    if (disposed || generation !== connectionGeneration || opts.userId() !== userId)
      return
    reconnectPending = true
    reconnectBackoff.schedule(RECONNECT_KEY, () => {
      reconnectPending = false
      if (!disposed && generation === connectionGeneration && opts.userId() === userId)
        setReconnectKey(key => key + 1)
    })
  }

  const readyGate = opts.ready ?? (() => true)
  createEffect(on([opts.userId, reconnectKey, readyGate], ([userId]) => {
    tearDown()
    if (!userId || !readyGate())
      return
    const generation = connectionGeneration
    const workspaceIds = opts.allowedWorkspaceIds?.() ?? []
    const clientId = getTabInstanceId()

    const handleFrame = (raw: Uint8Array) => {
      const evt = decodeFrame(raw)
      if (!evt)
        return
      if (evt.event.case === 'bootstrap')
        reconnectBackoff.reset(RECONNECT_KEY)
      dispatchEvent(opts, evt, setBootstrapped, accountListeners)
    }

    const handleClose = (code: number, reason: string) => {
      setBootstrapped(false)
      if (isFinalCloseCode(code)) {
        tearDown()
        opts.onFatalClose?.({ code, reason })
        return
      }
      scheduleReconnect(userId, generation)
    }

    if (isTauriApp() && !opts.buildWsUrl) {
      const relayId = nextUserEventsRelayId()
      let attemptDisposed = false
      const isStaleAttempt = () => attemptDisposed || generation !== connectionGeneration
      platformBridge.openUserEventsRelay(relayId, {
        isAbandoned: isStaleAttempt,
        onMessage: (message) => {
          if (isStaleAttempt())
            return
          if (message instanceof ArrayBuffer)
            handleFrame(new Uint8Array(message))
          else
            handleClose(message.code, message.reason)
        },
      }, workspaceIds, { clientId }).catch(() => {
        scheduleReconnect(userId, generation)
      })
      bridgeCleanup = () => {
        attemptDisposed = true
        platformBridge.closeUserEventsRelay(relayId).catch(() => {})
      }
      return
    }

    const builder = opts.buildWsUrl ?? defaultBuildWsUrl
    const url = builder(workspaceIds, clientId)
    let ws: WebSocket
    try {
      ws = new WebSocket(url, [WS_SUBPROTOCOL_USER_EVENTS_RELAY])
    }
    catch {
      scheduleReconnect(userId, generation)
      return
    }
    ws.binaryType = 'arraybuffer'
    socket = ws
    ws.addEventListener('message', (ev) => {
      if (socket !== ws || generation !== connectionGeneration)
        return
      if (!(ev.data instanceof ArrayBuffer))
        return
      handleFrame(new Uint8Array(ev.data))
    })
    ws.addEventListener('close', (ev) => {
      if (socket !== ws || generation !== connectionGeneration)
        return
      socket = undefined
      handleClose(ev.code, ev.reason)
    })
    ws.addEventListener('error', () => {
      if (socket !== ws || generation !== connectionGeneration)
        return
      setBootstrapped(false)
      scheduleReconnect(userId, generation)
      try {
        ws.close()
      }
      catch {}
    })
  }))

  onCleanup(() => {
    disposed = true
    tearDown()
    reconnectBackoff.cancelAll()
    accountListeners.clear()
  })

  const reconnect = (): Promise<void> => {
    tearDown()
    setReconnectKey(k => k + 1)
    return Promise.resolve()
  }

  const subscribeAccountEvents = (handlers: AccountEventHandlers): (() => void) => {
    accountListeners.add(handlers)
    return () => {
      accountListeners.delete(handlers)
    }
  }

  return {
    bootstrapped,
    reconnect,
    subscribeAccountEvents,
  }
}

function defaultBuildWsUrl(workspaceIds: string[], clientId: string): string {
  const base = window.location.origin.replace(/^http/, 'ws')
  const params = new URLSearchParams()
  if (workspaceIds.length > 0)
    params.set(WS_PARAM_WORKSPACE_IDS, workspaceIds.join(','))
  if (clientId)
    params.set(WS_PARAM_CLIENT_ID, clientId)
  const qs = params.toString()
  return `${base}${WS_USER_EVENTS_ROUTE}${qs
    ? `?${qs}`
    : ''}`
}

function dispatchEvent(
  opts: UseUserEventsOpts,
  evt: WatchUserEvent,
  setBootstrapped: (b: boolean) => void,
  accountListeners: ReadonlySet<AccountEventHandlers>,
): void {
  const e = evt.event
  switch (e.case) {
    case 'bootstrap':
      if (!isOwnTenant(opts.userId(), e.value.userId, 'sync bootstrap'))
        break
      batch(() => {
        if (e.value.subscriberClientId)
          opts.onSubscriberClientId?.(e.value.subscriberClientId)
        opts.onSyncBootstrap?.(e.value)
        for (const listener of accountListeners)
          listener.onSyncBootstrap?.(e.value)
        setBootstrapped(true)
      })
      break
    case 'delta':
      batch(() => {
        opts.onSyncDelta?.(e.value)
        for (const listener of accountListeners)
          listener.onSyncDelta?.(e.value)
      })
      break
    case 'presence':
      opts.activeClient.update(e.value.workspaceId, e.value.activeClientId)
      break
    case 'accountStateChanged':
      opts.onAccountStateChanged?.(e.value)
      for (const listener of accountListeners)
        listener.onAccountStateChanged?.(e.value)
      break
    case 'layoutEvents':
      // Consumed by the Control CLI layout watch stream, not the browser shell.
      break
  }
}
