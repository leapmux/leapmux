import type { LayoutRuntime } from './useLayoutRuntime'
import type {
  AccountStateChanged,
  UserSyncBootstrap,
  UserSyncDelta,
  WatchUserEvent,
} from '~/generated/proto/leapmux/v1/user_sync_pb'
import type { LayoutBaseline } from '~/lib/layout/layoutSync'
import type { ActiveClientStore } from '~/lib/presence/activeClient'
import type { FatalCloseInfo } from '~/lib/wsCloseCodes'
import { fromBinary } from '@bufbuild/protobuf'
import { batch, createEffect, createSignal, on, onCleanup } from 'solid-js'
import { isTauriApp, platformBridge } from '~/api/platformBridge'
import {
  DEFAULT_MAX_MESSAGE_SIZE,
  WS_PARAM_CLIENT_ID,
  WS_PARAM_LAYOUT_SYNC,
  WS_PARAM_WORKSPACE_IDS,
  WS_SUBPROTOCOL_USER_EVENTS_RELAY,
  WS_USER_EVENTS_ROUTE,
} from '~/generated/contracts/wire'
import { WatchUserEventSchema } from '~/generated/proto/leapmux/v1/user_sync_pb'
import { KEY_USER_EVENTS_RELAY_SEQ } from '~/lib/browserStorage'
import { unframeBytes } from '~/lib/channelFraming'
import { applyLayoutRecords, decodeLayoutRecords } from '~/lib/layout/layoutSync'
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

export interface UseUserEventsOpts {
  /** Reactive accessor for the user id. Empty disables the connection. */
  userId: () => string
  /** Optional account scope key (e.g. hub + user) for resetting rev watermarks across Hub switches. */
  accountKey?: () => string | null
  /** Optional workspace allowlist filter; empty array subscribes to all owned workspaces. */
  allowedWorkspaceIds?: () => string[]
  /** Active-client store fed by PresenceUpdate events. */
  activeClient: ActiveClientStore
  /** Optional readiness gate before opening the WebSocket. */
  ready?: () => boolean
  /** Optional override for the WebSocket URL builder (tests). */
  buildWsUrl?: (workspaceIds: string[], clientId: string, layoutSync: string) => string
  layoutStream?: LayoutRuntime['layoutStream']
  /** Called when the Hub pushes the initial authoritative sync bootstrap. */
  onSyncBootstrap?: (bootstrap: UserSyncBootstrap, next?: LayoutBaseline) => void
  /** Called when the Hub pushes a coalesced sync delta. */
  onSyncDelta?: (delta: UserSyncDelta, next?: LayoutBaseline) => void
  /** Called when the Hub notifies that a secondary account-state domain changed. */
  onAccountStateChanged?: (changed: AccountStateChanged) => void
  /** Called whenever bootstrap carries `subscriber_client_id`. */
  onSubscriberClientId?: (clientId: string) => void
  /** Called when the stream closes with a non-retryable final close code. */
  onFatalClose?: (info: FatalCloseInfo) => void
}

export interface UserEventsHook {
  /** True once the initial UserSyncBootstrap has been accepted. */
  bootstrapped: () => boolean
  /** Tears down the current connection and immediately opens a fresh subscription. */
  reconnect: () => Promise<void>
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
  let lastObservedRev: bigint | null = null
  let activeScope = ''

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

  const closeActiveTransport = () => {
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
    opts.activeClient.clear()
  }

  const tearDown = () => {
    connectionGeneration++
    if (reconnectPending) {
      reconnectBackoff.reset(RECONNECT_KEY)
      reconnectPending = false
    }
    closeActiveTransport()
  }

  const dispatchEvent = (evt: WatchUserEvent, current: () => boolean, next?: LayoutBaseline): 'ok' | 'stale-bootstrap' => {
    const e = evt.event
    switch (e.case) {
      case 'bootstrap': {
        if (!isOwnTenant(opts.userId(), e.value.userId, 'sync bootstrap'))
          return 'ok'
        if (lastObservedRev !== null && e.value.rev < lastObservedRev) {
          log.warn('rejecting regressive sync bootstrap rev and reconnecting', {
            expectedAtLeast: lastObservedRev.toString(),
            got: e.value.rev.toString(),
          })
          return 'stale-bootstrap'
        }
        batch(() => {
          if (e.value.subscriberClientId) {
            safeCallListener('subscriberClientId', () => opts.onSubscriberClientId?.(e.value.subscriberClientId))
            if (!current())
              return
          }
          opts.activeClient.update(e.value.activeClientId)
          opts.onSyncBootstrap?.(e.value, next)
          if (!current())
            return
          if (next)
            opts.layoutStream?.accept(next)
          lastObservedRev = e.value.rev
          reconnectBackoff.reset(RECONNECT_KEY)
          setBootstrapped(true)
        })
        return 'ok'
      }
      case 'delta': {
        if (lastObservedRev !== null && e.value.rev < lastObservedRev) {
          if (next)
            return 'stale-bootstrap'
          log.warn('dropping regressive sync delta rev', {
            expectedAtLeast: lastObservedRev.toString(),
            got: e.value.rev.toString(),
          })
          return 'ok'
        }
        batch(() => {
          opts.onSyncDelta?.(e.value, next)
          if (!current())
            return
          if (next)
            opts.layoutStream?.accept(next)
          lastObservedRev = e.value.rev
        })
        return 'ok'
      }
      case 'presence':
        opts.activeClient.update(e.value.activeClientId)
        return 'ok'
      case 'accountStateChanged':
        safeCallListener('accountStateChanged', () => opts.onAccountStateChanged?.(e.value))
        return 'ok'
      case 'layoutEvents':
        // Consumed by the Control CLI layout watch stream, not the browser shell.
        return 'ok'
      case undefined:
        break
    }
    return 'ok'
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
  const accountScope = () => {
    const uid = opts.userId()
    if (!uid)
      return ''
    return opts.accountKey
      ? (opts.accountKey() ?? '')
      : uid
  }
  const filterKey = () => JSON.stringify([...new Set(opts.allowedWorkspaceIds?.())].sort())
  createEffect(on([
    opts.userId,
    accountScope,
    reconnectKey,
    readyGate,
    filterKey,
  ], ([userId, scope, , , filter]) => {
    tearDown()
    const subscription = JSON.stringify([userId, scope, filter])
    if (!userId || !scope || subscription !== activeScope) {
      if (activeScope)
        opts.layoutStream?.discard('scope')
      lastObservedRev = null
      activeScope = userId && scope ? subscription : ''
    }
    if (!userId || !scope || !readyGate())
      return
    const generation = connectionGeneration
    const workspaceIds = opts.allowedWorkspaceIds?.() ?? []
    const clientId = getTabInstanceId()

    const layoutAttempt = opts.layoutStream?.beginAttempt()
    const isLayoutAttemptValid = layoutAttempt?.isValid
    let standaloneBaseline: LayoutBaseline | undefined
    const layoutSync = layoutAttempt?.baseline?.id ?? 'full'
    let pendingBytes = 0
    let pending: Promise<void> | undefined
    let pendingClose: FatalCloseInfo | undefined
    let closed = false
    const current = () => !disposed && !closed && generation === connectionGeneration
      && opts.userId() === userId && accountScope() === scope && filterKey() === filter
    const currentLayout = () => current() && (isLayoutAttemptValid?.() ?? true)

    function fail() {
      if (!current())
        return
      if (pendingClose && isFinalCloseCode(pendingClose.code)) {
        finishClose(pendingClose)
        return
      }
      closed = true
      opts.layoutStream?.discard('invalid')
      closeActiveTransport()
      scheduleReconnect(userId, generation)
    }

    function deliver(raw: Uint8Array): void | Promise<void> {
      if (!current())
        return
      const evt = decodeFrame(raw)
      if (!evt) {
        fail()
        return
      }
      const event = evt.event
      if (event.case === 'bootstrap' || event.case === 'delta') {
        const message = event.value
        const sync = message.layoutSync
        if (opts.layoutStream && (message.layout || (event.case === 'bootstrap' && (!sync || event.value.userId !== userId))
          || (event.case === 'delta' && !bootstrapped()))) {
          fail()
          return
        }
        if (sync) {
          return decodeLayoutRecords(sync).then((records) => {
            if (!currentLayout()) {
              fail()
              return
            }
            const next = applyLayoutRecords(sync, records, userId, layoutAttempt?.baseline ?? standaloneBaseline)
            if (dispatchEvent(evt, currentLayout, next) !== 'ok' || !currentLayout()) {
              fail()
              return
            }
            if (!layoutAttempt)
              standaloneBaseline = next
          })
        }
      }
      if (dispatchEvent(evt, current) !== 'ok')
        fail()
    }

    // A compressed graph can yield to the browser. Later frames and a
    // transport close must wait until this graph has been accepted or refused.
    const handleFrame = (raw: Uint8Array) => {
      if (!current() || pendingClose)
        return
      pendingBytes += raw.byteLength
      if (pendingBytes > DEFAULT_MAX_MESSAGE_SIZE) {
        fail()
        return
      }
      try {
        const job = pending ? pending.then(() => deliver(raw)) : deliver(raw)
        if (!job) {
          pendingBytes -= raw.byteLength
          return
        }
        const tail = job.catch(fail).finally(() => {
          pendingBytes -= raw.byteLength
          if (pending === tail)
            pending = undefined
        })
        pending = tail
      }
      catch {
        fail()
      }
    }

    function finishClose(info: FatalCloseInfo) {
      if (!current())
        return
      closed = true
      setBootstrapped(false)
      opts.activeClient.clear()
      if (isFinalCloseCode(info.code)) {
        opts.layoutStream?.discard('invalid')
        lastObservedRev = null
        activeScope = ''
        tearDown()
        opts.onFatalClose?.(info)
        return
      }
      scheduleReconnect(userId, generation)
    }

    const handleClose = (code: number, reason: string) => {
      if (!current() || pendingClose)
        return
      const info = { code, reason }
      pendingClose = info
      if (pending)
        void pending.then(() => finishClose(info))
      else
        finishClose(info)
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
      }, workspaceIds, { clientId, layoutSync }).catch(() => {
        scheduleReconnect(userId, generation)
      })
      bridgeCleanup = () => {
        attemptDisposed = true
        platformBridge.closeUserEventsRelay(relayId).catch(() => {})
      }
      return
    }

    const builder = opts.buildWsUrl ?? defaultBuildWsUrl
    const url = builder(workspaceIds, clientId, layoutSync)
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
    // The browser follows a socket error with close. The close code controls retries.
    ws.addEventListener('close', (ev) => {
      if (socket !== ws || generation !== connectionGeneration)
        return
      socket = undefined
      handleClose(ev.code, ev.reason)
    })
  }))

  onCleanup(() => {
    disposed = true
    lastObservedRev = null
    activeScope = ''
    tearDown()
    reconnectBackoff.cancelAll()
  })

  const reconnect = (): Promise<void> => {
    tearDown()
    setReconnectKey(k => k + 1)
    return Promise.resolve()
  }

  return {
    bootstrapped,
    reconnect,
  }
}

function defaultBuildWsUrl(workspaceIds: string[], clientId: string, layoutSync: string): string {
  const base = window.location.origin.replace(/^http/, 'ws')
  const params = new URLSearchParams()
  params.set(WS_PARAM_LAYOUT_SYNC, layoutSync)
  if (workspaceIds.length > 0)
    params.set(WS_PARAM_WORKSPACE_IDS, workspaceIds.join(','))
  if (clientId)
    params.set(WS_PARAM_CLIENT_ID, clientId)
  const qs = params.toString()
  return `${base}${WS_USER_EVENTS_ROUTE}${qs
    ? `?${qs}`
    : ''}`
}

function safeCallListener(label: string, fn: () => void): void {
  try {
    fn()
  }
  catch (err) {
    log.warn(`userEvents listener threw during ${label}`, { err })
  }
}
