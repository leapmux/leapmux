import type { TerminalInstance } from './terminal'
import { createLogger } from './logger'
import { monotonicNow } from './monotonicNow'
import { attachWebgl, detachWebgl } from './terminal'

const log = createLogger('webgl-pool')

/**
 * Maximum number of terminals that may hold a live WebGL context at once.
 *
 * Browsers cap simultaneous WebGL contexts (~16 on Chrome/Blink, stricter on
 * WKWebView/Safari) and force-drop the oldest past the cap, which corrupts the
 * evicted terminal's glyphs. We keep well under that ceiling to leave headroom
 * for the transient double-context that exists during an eviction hand-off and
 * for any other WebGL in the app.
 */
export const MAX_WEBGL_TERMINAL_CONTEXTS = 8

/**
 * Maximum number of off-screen (warm background) terminals that may retain an
 * already-attached WebGL context across tab switches. On-screen and focused
 * terminals strictly outrank retained background terminals, and total live
 * contexts never exceed `MAX_WEBGL_TERMINAL_CONTEXTS`.
 */
export const MAX_BACKGROUND_WEBGL_CONTEXTS = 4

/**
 * How many times a terminal may have its WebGL context force-dropped by the
 * browser before the pool stops re-attaching and leaves it on the DOM
 * renderer.
 */
const MAX_CONTEXT_LOSS_RETRIES = 2

/**
 * How long (ms) a WebGL context must stay continuously attached before a
 * subsequent loss is treated as a fresh storm rather than a continuation of the
 * previous one.
 */
const CONTEXT_LOSS_BUDGET_RESET_MS = 30_000

export interface WebglTerminalPool {
  /**
   * Mark a terminal as on-screen and wanting a WebGL context. Idempotent.
   * `focused` pins the terminal to the top priority so the one the user is
   * typing in is never the eviction victim.
   */
  acquire: (id: string, instance: TerminalInstance, opts?: { focused?: boolean }) => void
  /**
   * Relinquish a terminal's on-screen claim on a WebGL context.
   *
   * Without `{ dispose: true }`, an already-attached WebGL context moves into
   * the capped warm background LRU so quick tab switches avoid re-creating the
   * WebGL context and glyph atlas. With `{ dispose: true }`, the context
   * detaches synchronously and drops its slot immediately.
   */
  release: (id: string, opts?: { dispose?: boolean }) => void
  /** True when the terminal currently holds a live WebGL context. */
  has: (id: string) => boolean
  /** Number of terminals currently holding a live WebGL context. */
  size: () => number
  /** Detach every context, remove listeners, and reset all state. For HMR teardown and tests. */
  disposeAll: () => void
}

export interface WebglTerminalPoolDeps {
  capacity: number
  /** Cap on warm background WebGL contexts. Defaults to `MAX_BACKGROUND_WEBGL_CONTEXTS`. */
  maxBackground?: number
  /**
   * Attach a WebGL renderer to the instance, wiring `onContextLoss` to the
   * supplied callback. Returns whether the attach succeeded (false when WebGL
   * is unavailable, e.g. jsdom). Must be synchronous -- the pool has already
   * awaited font readiness before calling it.
   */
  attach: (instance: TerminalInstance, onContextLoss: () => void) => boolean
  /** Detach the WebGL renderer, reverting the instance to the DOM renderer. */
  detach: (instance: TerminalInstance) => void
  /**
   * Monotonic clock source (ms) for the context-loss decay window. Injected so
   * tests can drive it deterministically; defaults to monotonicNow.
   */
  now?: () => number
  /** Document observed for `visibilitychange` background eviction. Defaults to global `document`. */
  document?: Document | undefined
}

type SlotState = 'dom' | 'pending' | 'webgl'

interface Slot {
  instance: TerminalInstance
  state: SlotState
  epoch: number
  ineligible: boolean
  contextLossCount: number
  attachedAt?: number
}

/**
 * Limits the number of live WebGL contexts across an unbounded number of
 * terminals. On-screen terminals (`desired`, with `focusedId` pinned first)
 * always win slots ahead of warm background terminals (`retained`, capped at
 * `maxBackground`). Total attached contexts never exceed `capacity`.
 */
export function createWebglTerminalPool(deps: WebglTerminalPoolDeps): WebglTerminalPool {
  const { capacity, attach, detach } = deps
  const maxBackground = Math.max(0, Math.min(capacity, deps.maxBackground ?? MAX_BACKGROUND_WEBGL_CONTEXTS))
  const now = deps.now ?? monotonicNow
  const doc = 'document' in deps
    ? deps.document
    : (typeof document !== 'undefined' ? document : undefined)

  const slots = new Map<string, Slot>()
  // On-screen ids, ordered cold -> hot (hot end == most recently touched).
  const order: string[] = []
  const desired = new Set<string>()
  // Warm background ids that keep their already-attached WebGL context, cold -> hot.
  const retainedOrder: string[] = []
  const retained = new Set<string>()
  let focusedId: string | null = null
  let reconcileScheduled = false
  let visibilityListenerAttached = false

  function holdsContext(slot: Slot): boolean {
    return slot.state === 'webgl' || slot.state === 'pending'
  }

  function safeDetach(id: string) {
    const slot = slots.get(id)
    if (!slot)
      return
    try {
      detach(slot.instance)
    }
    catch (error) {
      log.warn('webgl_detach_failed', { error })
    }
  }

  function removeFromList(list: string[], id: string) {
    const i = list.indexOf(id)
    if (i !== -1)
      list.splice(i, 1)
  }

  function touchOrder(id: string) {
    removeFromList(order, id)
    order.push(id)
  }

  function removeRetained(id: string) {
    retained.delete(id)
    removeFromList(retainedOrder, id)
  }

  function touchRetained(id: string) {
    removeFromList(retainedOrder, id)
    retainedOrder.push(id)
    retained.add(id)
  }

  function clearRetained() {
    retained.clear()
    retainedOrder.length = 0
  }

  function isEligible(id: string): boolean {
    return !slots.get(id)?.ineligible
  }

  function isDocumentHidden(): boolean {
    return doc?.visibilityState === 'hidden'
  }

  function handleVisibilityChange() {
    if (!isDocumentHidden() || retained.size === 0)
      return
    clearRetained()
    reconcile()
  }

  function ensureVisibilityListener() {
    if (!doc || visibilityListenerAttached)
      return
    doc.addEventListener('visibilitychange', handleVisibilityChange)
    visibilityListenerAttached = true
  }

  function removeVisibilityListener() {
    if (!doc || !visibilityListenerAttached)
      return
    doc.removeEventListener('visibilitychange', handleVisibilityChange)
    visibilityListenerAttached = false
  }

  ensureVisibilityListener()

  // The set of ids that should hold a WebGL context right now:
  // 1) focused on-screen terminal,
  // 2) hottest on-screen desired terminals up to `capacity`,
  // 3) hottest warm background retained terminals up to `min(maxBackground, capacity - target.size)`.
  function computeTarget(): Set<string> {
    const target = new Set<string>()
    if (focusedId && desired.has(focusedId) && isEligible(focusedId))
      target.add(focusedId)
    for (let i = order.length - 1; i >= 0 && target.size < capacity; i--) {
      const id = order[i]
      if (id !== undefined && isEligible(id))
        target.add(id)
    }
    if (!isDocumentHidden() && maxBackground > 0 && target.size < capacity) {
      let bgSlots = Math.min(maxBackground, capacity - target.size)
      for (let i = retainedOrder.length - 1; i >= 0 && bgSlots > 0 && target.size < capacity; i--) {
        const id = retainedOrder[i]
        if (id === undefined || target.has(id))
          continue
        const slot = slots.get(id)
        if (slot && !slot.ineligible && slot.state === 'webgl' && slot.instance.terminal.element?.isConnected) {
          target.add(id)
          bgSlots--
        }
      }
    }
    return target
  }

  function scheduleReconcile() {
    if (reconcileScheduled)
      return
    reconcileScheduled = true
    queueMicrotask(() => {
      reconcileScheduled = false
      reconcile()
    })
  }

  function reconcile() {
    const target = computeTarget()

    // Detach anything attached or mid-attach that no longer belongs.
    for (const [id, slot] of slots) {
      if (holdsContext(slot) && !target.has(id)) {
        removeRetained(id)
        doDetach(id)
      }
    }

    // Attach any target id not already attached or mid-attach.
    for (const id of target) {
      if ((slots.get(id)?.state ?? 'dom') === 'dom')
        doAttach(id)
    }

    // Drop the slot for ids that are neither desired nor retained and have settled on DOM.
    for (const [id, slot] of [...slots]) {
      if (!desired.has(id) && !retained.has(id) && slot.state === 'dom')
        slots.delete(id)
    }
  }

  function doDetach(id: string) {
    const slot = slots.get(id)
    if (!slot)
      return
    slot.epoch++ // invalidate any in-flight attach for this id
    safeDetach(id)
    slot.state = 'dom'
    delete slot.attachedAt
  }

  function doAttach(id: string) {
    const slot = slots.get(id)
    if (!slot || !slot.instance.webglAllowed || slot.ineligible) {
      if (slot)
        slot.state = 'dom'
      return
    }
    const instance = slot.instance
    slot.state = 'pending'
    const myEpoch = slot.epoch
    void (async () => {
      try {
        let ready = instance.fontsReady
        await ready
        while (instance.fontsReady !== ready) {
          ready = instance.fontsReady
          await ready
        }

        const live = slots.get(id)
        if (!live || live.epoch !== myEpoch || live.instance !== instance || live.state !== 'pending')
          return
        if (!instance.terminal.element?.isConnected) {
          live.state = 'dom'
          return
        }
        if (instance.webglAddon) {
          live.state = 'webgl'
          return
        }

        if (attach(instance, () => onContextLoss(id))) {
          live.state = 'webgl'
          live.attachedAt = now()
        }
        else {
          live.state = 'dom'
          live.ineligible = true
        }
      }
      catch (error) {
        log.warn('webgl_attach_failed', { error })
        const live = slots.get(id)
        if (live && live.state === 'pending')
          live.state = 'dom'
      }
    })()
  }

  function onContextLoss(id: string) {
    const slot = slots.get(id)
    if (slot?.attachedAt !== undefined && now() - slot.attachedAt > CONTEXT_LOSS_BUDGET_RESET_MS)
      slot.contextLossCount = 0

    // Under GPU pressure, drop all warm background slots so hidden terminals
    // release their contexts immediately and never re-attach.
    clearRetained()
    doDetach(id)
    if (!slot) {
      scheduleReconcile()
      return
    }
    slot.contextLossCount++
    if (slot.contextLossCount > MAX_CONTEXT_LOSS_RETRIES) {
      slot.ineligible = true
      log.warn('terminal_renderer_webgl_giving_up', { losses: slot.contextLossCount })
    }
    scheduleReconcile()
  }

  return {
    acquire(id, instance, opts) {
      ensureVisibilityListener()
      removeRetained(id)
      const existing = slots.get(id)
      if (!existing) {
        slots.set(id, {
          instance,
          state: 'dom',
          epoch: 0,
          ineligible: false,
          contextLossCount: 0,
        })
      }
      else if (existing.instance !== instance) {
        if (holdsContext(existing))
          doDetach(id)
        else
          existing.epoch++
        existing.instance = instance
        existing.ineligible = false
        existing.contextLossCount = 0
      }
      desired.add(id)
      touchOrder(id)
      if (opts?.focused)
        focusedId = id
      else if (focusedId === id)
        focusedId = null
      scheduleReconcile()
    },

    release(id, opts) {
      desired.delete(id)
      removeFromList(order, id)
      if (focusedId === id)
        focusedId = null

      const slot = slots.get(id)
      if (opts?.dispose) {
        removeRetained(id)
        if (slot) {
          if (holdsContext(slot))
            doDetach(id)
          else
            slot.epoch++
          slots.delete(id)
        }
        scheduleReconcile()
        return
      }

      if (slot) {
        slot.ineligible = false
        slot.contextLossCount = 0
        if (
          slot.state === 'webgl'
          && maxBackground > 0
          && !isDocumentHidden()
          && slot.instance.terminal.element?.isConnected
        ) {
          touchRetained(id)
        }
        else {
          removeRetained(id)
        }
      }
      else {
        removeRetained(id)
      }
      scheduleReconcile()
    },

    has(id) {
      return slots.get(id)?.state === 'webgl'
    },

    size() {
      let count = 0
      for (const slot of slots.values()) {
        if (slot.state === 'webgl')
          count++
      }
      return count
    },

    disposeAll() {
      removeVisibilityListener()
      for (const [id, slot] of slots) {
        if (holdsContext(slot))
          safeDetach(id)
      }
      slots.clear()
      order.length = 0
      desired.clear()
      clearRetained()
      focusedId = null
      reconcileScheduled = false
    },
  }
}

export const webglPool: WebglTerminalPool = createWebglTerminalPool({
  capacity: MAX_WEBGL_TERMINAL_CONTEXTS,
  attach: attachWebgl,
  detach: detachWebgl,
})

if (import.meta.hot) {
  import.meta.hot.dispose(() => {
    webglPool.disposeAll()
  })
}
