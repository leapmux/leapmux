import { createEffect, onCleanup, untrack } from 'solid-js'
import { layoutClient } from '~/api/clients'
import { monotonicNow } from '~/lib/monotonicNow'
import { getTabInstanceId } from '~/lib/sync/clientId'

/**
 * Throttle window for input-driven presence claims when `isActiveLeader` is not
 * supplied, and a shorter burst guard when reclaiming leadership after another
 * client took over.
 */
const HEARTBEAT_THROTTLE_MS = 5_000
const RECLAIM_THROTTLE_MS = 1_000

export interface HeartbeatOpts {
  /**
   * Whether presence claims are enabled (e.g. `/ws/userevents` is bootstrapped).
   * Returning false suppresses all outgoing `UpdatePresence` RPCs.
   */
  enabled: () => boolean
  /**
   * Whether this client is already the hub-reported active leader. When true,
   * routine input, focus, and visibility events skip redundant RPCs; when
   * false, input events reclaim leadership without waiting for the 5s window.
   */
  isActiveLeader?: () => boolean
  /** Per-tab client instance ID. Defaults to `getTabInstanceId()`. */
  clientId?: () => string
  /** Optional override for sending the UpdatePresence RPC (tests). */
  sender?: (clientId: string) => Promise<void> | void
}

/**
 * Handle returned by `mountPresenceHeartbeat`. Callers invoke `pingNow()` on
 * `/ws/userevents` bootstrap when this client is visible and focused.
 */
export interface HeartbeatHandle {
  /** Force an immediate presence claim, bypassing throttle and leader checks. */
  pingNow: () => void
  /** Detach DOM listeners. */
  stop: () => void
}

/**
 * mountPresenceHeartbeat wires document input listeners (`keydown`,
 * `pointerdown`, `wheel`), `visibilitychange`, and `window` `focus`.
 *
 * No periodic keepalive is needed: the hub holds the client's presence for the
 * lifetime of its `/ws/userevents` connection (plus a grace window on abnormal
 * disconnect). While this client already leads, input events send nothing;
 * when another client has taken over, focus, visibility, or input reclaims
 * leadership promptly.
 */
export function mountPresenceHeartbeat(opts: HeartbeatOpts): HeartbeatHandle {
  // undefined = never sent. A numeric zero would throttle the first input
  // after page load because performance.now() starts near 0.
  let lastSent: number | undefined

  const send = (force = false) => {
    if (!opts.enabled())
      return
    const clientId = (opts.clientId ?? getTabInstanceId)()
    if (!clientId)
      return
    const now = monotonicNow()
    if (!force) {
      if (opts.isActiveLeader?.())
        return
      const throttleMs = opts.isActiveLeader
        ? RECLAIM_THROTTLE_MS
        : HEARTBEAT_THROTTLE_MS
      if (lastSent !== undefined && now - lastSent < throttleMs)
        return
    }
    lastSent = now
    const sender = opts.sender ?? defaultSender
    void Promise.resolve(sender(clientId)).catch(() => {})
  }

  const reclaimNow = () => {
    if (opts.isActiveLeader?.())
      return
    send(true)
  }

  const onInput = () => send(false)
  const onFocus = () => reclaimNow()
  const onVisibilityChange = () => {
    if (document.visibilityState === 'visible')
      reclaimNow()
  }

  if (typeof document !== 'undefined') {
    document.addEventListener('keydown', onInput, { passive: true })
    document.addEventListener('pointerdown', onInput, { passive: true })
    document.addEventListener('wheel', onInput, { passive: true })
    document.addEventListener('visibilitychange', onVisibilityChange)
  }
  if (typeof window !== 'undefined') {
    window.addEventListener('focus', onFocus)
  }

  const stop = () => {
    if (typeof document !== 'undefined') {
      document.removeEventListener('keydown', onInput)
      document.removeEventListener('pointerdown', onInput)
      document.removeEventListener('wheel', onInput)
      document.removeEventListener('visibilitychange', onVisibilityChange)
    }
    if (typeof window !== 'undefined') {
      window.removeEventListener('focus', onFocus)
    }
  }

  // When invoked inside a Solid root, register cleanup automatically.
  // Outside one this is a no-op and callers must call the returned fn.
  try {
    onCleanup(stop)
  }
  catch {
    // not in a reactive scope
  }
  return {
    pingNow: () => send(true),
    stop,
  }
}

/** What {@link claimPresenceWhenReady} reads, and the claim that it sends. */
export interface PresenceClaimOpts {
  /** Whether the `/ws/userevents` stream completed its bootstrap. */
  bootstrapped: () => boolean
  /** Send the claim for this client, as `HeartbeatHandle.pingNow` does. */
  pingNow: () => void
  /** Override for visibility check (tests). */
  isVisible?: () => boolean
  /** Override for focus check (tests). */
  isFocused?: () => boolean
}

function defaultIsVisible(): boolean {
  return typeof document === 'undefined' || document.visibilityState === 'visible'
}

function defaultIsFocused(): boolean {
  return typeof document === 'undefined' || typeof document.hasFocus !== 'function' || document.hasFocus()
}

/**
 * Claim presence whenever `/ws/userevents` finishes bootstrapping AND this
 * document is currently visible and focused.
 *
 * Background or unfocused tabs that reconnect after a network blip or laptop
 * wake must not steal leadership from the client the user is actively using;
 * when no client leads at all, the Hub's `OnConnect` auto-elects the
 * connecting client without requiring a client-side claim.
 */
export function claimPresenceWhenReady(opts: PresenceClaimOpts): void {
  let claimedForStream = false
  const isVisible = opts.isVisible ?? defaultIsVisible
  const isFocused = opts.isFocused ?? defaultIsFocused
  createEffect(() => {
    if (!opts.bootstrapped()) {
      claimedForStream = false
      return
    }
    if (claimedForStream)
      return
    claimedForStream = true
    if (isVisible() && isFocused())
      untrack(() => opts.pingNow())
  })
}

async function defaultSender(clientId: string): Promise<void> {
  await layoutClient.updatePresence({ clientId })
}
