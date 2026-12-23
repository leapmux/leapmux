// ─────────────────────────────────────────────────────────────────────────
// E2E helpers for the long-lived `/ws/userevents` unified sync stream.
// Worker-owned tab creation publishes canonical records through the Hub.
// These subscriptions observe workspace roots and sync revisions across
// publication.
//
// The browser holds ONE long-lived `/ws/userevents` subscription per
// authenticated session and discovers `workspaces[wsID].rootNodeId` from
// `UserSyncBootstrap` / `UserSyncDelta`. The test fixtures mirror that:
// open the subscription BEFORE creating any workspace so workspace-create
// deltas broadcast through the production subscription path.
// ─────────────────────────────────────────────────────────────────────────

import { fromBinary } from '@bufbuild/protobuf'
import { WatchUserEventSchema } from '../../../src/generated/proto/leapmux/v1/user_sync_pb'
import { hubTransportUrl } from './hubTransport'

const HTTP_TO_WS_RE = /^http/i

/**
 * UserEventsSubscription is the test-side analogue of the browser's
 * `useUserEvents` hook. It opens one long-lived `/ws/userevents`
 * WebSocket and accumulates workspace root and revision observations:
 *
 *   - `workspaces[wsID].rootNodeId` — populated either by the
 *     initial `UserSyncBootstrap` (for workspaces that existed at
 *     subscribe time) or by a subsequent `UserSyncDelta` carrying
 *     `layout.workspaces` when a new workspace is created.
 *   - `currentRev` — read from the initial bootstrap and updated on
 *     every `UserSyncDelta`.
 */
export interface UserEventsSubscription {
  /** Resolves with the workspace's rootNodeId once any inbound event sets it. */
  awaitRootNodeId: (workspaceId: string, timeoutMs?: number) => Promise<string>
  /** Latest sync revision seen on the stream. */
  currentRev: () => bigint
  /** Whether the underlying WebSocket has closed (locally or remotely). */
  isClosed: () => boolean
  close: () => void
}

/**
 * Open a long-lived `/ws/userevents` subscription and start
 * accumulating workspace root_node_ids from inbound events. Resolves
 * once the initial `UserSyncBootstrap` frame lands so callers can rely
 * on a stable bootstrap before triggering further hub state changes.
 */
async function openUserEventsSubscription(
  hubUrl: string,
  cookie: string,
): Promise<UserEventsSubscription> {
  const wsUrl = `${hubUrl.replace(HTTP_TO_WS_RE, 'ws')}/ws/userevents`
  const transportUrl = hubTransportUrl(wsUrl)
  const ws = new WebSocket(transportUrl, {
    headers: { Cookie: cookie },
  } as any)
  ws.binaryType = 'arraybuffer'

  // workspaceId -> rootNodeId once observed.
  const roots = new Map<string, string>()
  // workspaceId -> waiters awaiting rootNodeId resolution.
  const waiters = new Map<string, Array<(rootNodeId: string) => void>>()
  let rev = 0n
  let closed = false

  const setRoot = (wsId: string, rootNodeId: string) => {
    if (!wsId || !rootNodeId)
      return
    if (roots.get(wsId) === rootNodeId)
      return
    roots.set(wsId, rootNodeId)
    const pending = waiters.get(wsId)
    if (pending) {
      waiters.delete(wsId)
      for (const fn of pending)
        fn(rootNodeId)
    }
  }

  const close = () => {
    if (closed)
      return
    closed = true
    try {
      ws.close()
    }
    catch {
      // best-effort
    }
  }

  await new Promise<void>((resolve, reject) => {
    const openTimer = setTimeout(() => {
      close()
      reject(new Error('openUserEventsSubscription: timeout waiting for initial UserSyncBootstrap'))
    }, 10_000)

    ws.addEventListener('error', () => {
      clearTimeout(openTimer)
      close()
      reject(new Error('openUserEventsSubscription: WS error'))
    })

    ws.addEventListener('message', (ev) => {
      const buf = ev.data instanceof ArrayBuffer
        ? new Uint8Array(ev.data)
        : null
      if (!buf || buf.length < 4)
        return
      let len: number
      let evt: ReturnType<typeof fromBinary<typeof WatchUserEventSchema>>
      try {
        len = new DataView(buf.buffer, buf.byteOffset, 4).getUint32(0, false)
        evt = fromBinary(WatchUserEventSchema, buf.slice(4, 4 + len))
      }
      catch (err) {
        clearTimeout(openTimer)
        close()
        reject(err)
        return
      }
      const e = evt.event
      switch (e?.case) {
        case 'bootstrap': {
          const bootstrap = e.value
          rev = bootstrap.rev
          for (const wsSummary of bootstrap.layout?.workspaces ?? []) {
            if (wsSummary.workspaceId && wsSummary.rootNodeId)
              setRoot(wsSummary.workspaceId, wsSummary.rootNodeId)
          }
          clearTimeout(openTimer)
          resolve()
          break
        }
        case 'delta': {
          const delta = e.value
          if (delta.rev > rev)
            rev = delta.rev
          for (const wsSummary of delta.layout?.workspaces ?? []) {
            if (wsSummary.workspaceId && wsSummary.rootNodeId)
              setRoot(wsSummary.workspaceId, wsSummary.rootNodeId)
          }
          break
        }
        default:
          break
      }
    })
  })

  const awaitRootNodeId = (workspaceId: string, timeoutMs = 10_000): Promise<string> => {
    const existing = roots.get(workspaceId)
    if (existing)
      return Promise.resolve(existing)
    if (closed)
      return Promise.reject(new Error(`UserEventsSubscription closed before workspace ${workspaceId} root_node_id arrived`))
    return new Promise((resolve, reject) => {
      let timer: ReturnType<typeof setTimeout>
      const onArrive = (rootNodeId: string) => {
        clearTimeout(timer)
        resolve(rootNodeId)
      }
      timer = setTimeout(() => {
        // Detach the waiter so a late event doesn't fire the rejected promise.
        const arr = waiters.get(workspaceId)
        if (arr) {
          const idx = arr.indexOf(onArrive)
          if (idx >= 0)
            arr.splice(idx, 1)
        }
        reject(new Error(`awaitRootNodeId(${workspaceId}): timed out after ${timeoutMs}ms — the hub did not broadcast layout workspace root to this subscription.`))
      }, timeoutMs)
      const arr = waiters.get(workspaceId)
      if (arr)
        arr.push(onArrive)
      else
        waiters.set(workspaceId, [onArrive])
    })
  }

  ws.addEventListener('close', () => {
    closed = true
  })

  return {
    awaitRootNodeId,
    currentRev: () => rev,
    isClosed: () => closed,
    close,
  }
}

// Process-wide cache keyed by (hubUrl, cookie). Each Playwright worker is
// its own Node.js process and gets one subscription per (hub, session) --
// matching how a single browser session holds one long-lived
// `/ws/userevents` for the user.
const userEventsSubs = new Map<string, Promise<UserEventsSubscription>>()

function userEventsCacheKey(hubUrl: string, cookie: string): string {
  return `${hubUrl}\x1F${cookie}`
}

/**
 * Return the cached `UserEventsSubscription` for (hubUrl, cookie),
 * opening one if none exists. `createWorkspaceViaAPI` warms this BEFORE
 * dispatching the create RPC so the subscription is already attached
 * when the hub broadcasts the layout delta.
 */
export function getUserEventsSubscription(
  hubUrl: string,
  cookie: string,
): Promise<UserEventsSubscription> {
  const key = userEventsCacheKey(hubUrl, cookie)
  const existing = userEventsSubs.get(key)
  if (existing) {
    return existing.then((sub) => {
      if (!sub.isClosed())
        return sub
      userEventsSubs.delete(key)
      return getUserEventsSubscription(hubUrl, cookie)
    }, () => {
      userEventsSubs.delete(key)
      return getUserEventsSubscription(hubUrl, cookie)
    })
  }
  const p = openUserEventsSubscription(hubUrl, cookie).catch((err: unknown) => {
    userEventsSubs.delete(key)
    throw err
  })
  userEventsSubs.set(key, p)
  return p
}

/** Close every cached subscription. Called from the global afterAll hook. */
export async function closeAllUserEventsSubscriptions(): Promise<void> {
  const entries = [
    ...userEventsSubs.values(),
  ]
  userEventsSubs.clear()
  for (const p of entries) {
    try {
      const sub = await p
      sub.close()
    }
    catch {
      // best-effort
    }
  }
}
