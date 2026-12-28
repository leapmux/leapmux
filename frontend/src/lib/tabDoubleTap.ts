import { CLICK_AFTER_RELEASE_GRACE_MS, PRESS_SLOP_PX } from '~/components/common/contextMenuGesture'
import { EMBEDDED_UI_SELECTOR } from '~/lib/dragActivators'
import { monotonicNow } from '~/lib/monotonicNow'
import { MULTI_TAP_RADIUS_PX } from '~/lib/tapSelect'
import { motion } from '~/styles/tokens'

/**
 * How long a dismissing mobile overlay waits after Tap 1 before activating a
 * renamable tab row. Measuring from Tap 1 release to Tap 2 `pointerdown`
 * keeps single-tap latency short while catching normal finger double-taps.
 */
export const DOUBLE_TAP_DELAY_MS = 250

/**
 * Maximum inter-tap gap on non-deferred surfaces (where Tap 1 activates
 * immediately and costs zero latency) for a touch double-tap to trigger rename.
 */
export const TOUCH_DOUBLE_TAP_MS = 320

/**
 * Maximum press duration for a touch press to count as a tap rather than a
 * long-press context menu gesture. Matches `tapSelect.ts` and `contextMenuGesture.ts`.
 */
export const TAP_MAX_MS = motion.longPress

/** Maximum finger travel during one tap press, matching `contextMenuGesture.ts`. */
export const TAP_SLOP_PX = PRESS_SLOP_PX

/** Maximum distance between two touch taps of a double-tap, matching `tapSelect.ts`. */
export const DOUBLE_TAP_RADIUS_PX = MULTI_TAP_RADIUS_PX

function isEmbeddedRowControl(target: EventTarget | null): boolean {
  return target instanceof Element && Boolean(target.closest(EMBEDDED_UI_SELECTOR))
}

interface ActivePress {
  key: string
  pointerId: number
  pointerType: string
  startX: number
  startY: number
  downAt: number
  moved: boolean
  paired: boolean
}

interface CompletedPress {
  key: string
  pointerType: string
  x: number
  y: number
  at: number
  paired: boolean
}

interface PendingActivation {
  key: string
  x: number
  y: number
  rowEl: HTMLElement | undefined
  timer: ReturnType<typeof setTimeout>
  activate: () => void
  disarmDocumentCancel: () => void
}

interface LastTouchTap {
  key: string
  x: number
  y: number
  at: number
}

export interface TabRowClickOptions {
  key: string
  canRename: boolean
  /**
   * Defer single-tap/click activation so a second tap can land before a
   * dismissing overlay (mobile sidebar drawer or mobile tab sheet) closes.
   */
  deferSingleTap: boolean
  rowEl?: HTMLElement | undefined
  activate: () => void
  onDoubleTap: () => void
}

export interface TabRowDblClickOptions {
  key: string
  canRename: boolean
  onDoubleTap: () => void
}

export interface TabRowTapHandlersOptions {
  key: () => string
  canRename: () => boolean
  deferSingleTap: () => boolean
  rowEl?: () => HTMLElement | undefined
  shouldSuppressClick?: () => boolean
  activate: () => void
  onDoubleTap: () => void
}

export interface TabRowTapHandlers {
  onPointerDown: (e: PointerEvent) => void
  onPointerMove: (e: PointerEvent) => void
  onPointerUp: (e: PointerEvent) => void
  onPointerCancel: (e: PointerEvent) => void
  onClick: (e: MouseEvent) => void
  onDblClick: (e: MouseEvent) => void
}

/**
 * Bind a `TabTapController` to a tab row's six pointer/click/dblclick handlers
 * so `TabBar` and `WorkspaceTabTree` share one wiring path.
 */
export function bindTabRowTapHandlers(
  controller: TabTapController | (() => TabTapController),
  opts: TabRowTapHandlersOptions,
): TabRowTapHandlers {
  const resolveController = () => (typeof controller === 'function' ? controller() : controller)
  return {
    onPointerDown: e => resolveController().onRowPointerDown(e, opts.key()),
    onPointerMove: e => resolveController().onRowPointerMove(e),
    onPointerUp: e => resolveController().onRowPointerUp(e, opts.key()),
    onPointerCancel: e => resolveController().onRowPointerCancel(e),
    onClick: (e) => {
      const current = resolveController()
      if (opts.shouldSuppressClick?.()) {
        current.cancelPending()
        return
      }
      current.onRowClick(e, {
        key: opts.key(),
        canRename: opts.canRename(),
        deferSingleTap: opts.deferSingleTap(),
        rowEl: opts.rowEl?.(),
        activate: opts.activate,
        onDoubleTap: opts.onDoubleTap,
      })
    },
    onDblClick: (e) => {
      resolveController().onRowDblClick(e, {
        key: opts.key(),
        canRename: opts.canRename(),
        onDoubleTap: opts.onDoubleTap,
      })
    },
  }
}

export interface TabTapController {
  onRowPointerDown: (e: PointerEvent, key: string) => void
  onRowPointerMove: (e: PointerEvent) => void
  onRowPointerUp: (e: PointerEvent, key: string) => void
  onRowPointerCancel: (e: PointerEvent) => void
  onRowClick: (e: MouseEvent, opts: TabRowClickOptions) => void
  onRowDblClick: (e: MouseEvent, opts: TabRowDblClickOptions) => void
  /**
   * Record a click on a non-row control (such as a close button or disclosure
   * button) so cross-target rapid clicks never synthesize a rename and any
   * pending deferred tap is cancelled.
   */
  recordExternalClick: (tag: string) => void
  cancelPending: () => void
  dispose: () => void
}

/**
 * Coordinates single-tap/click activation and double-tap/click rename for a
 * list of tab rows (the desktop strip, mobile tab sheet, or sidebar tab tree).
 *
 * Handles:
 * - Touch double-tap recognition via pointer events on browsers (such as iOS
 *   WebKit) that do not synthesize `dblclick` from touch taps.
 * - Deferred single-tap activation in dismissing mobile overlays so a second
 *   tap can cancel the switch/close and open inline rename in place.
 * - Immediate activation for keyboard (`Enter`/`Space`), programmatic clicks,
 *   non-renamable rows, and non-dismissing desktop surfaces.
 * - Cross-tab rapid-click filtering so a neighbor sliding under the pointer
 *   after a close or scroll never triggers an unintended rename.
 */
export function createTabTapController(opts?: { now?: () => number }): TabTapController {
  const now = opts?.now ?? monotonicNow

  let activePress: ActivePress | null = null
  let lastCompletedPress: CompletedPress | null = null
  let pending: PendingActivation | null = null
  let lastTouchTap: LastTouchTap | null = null
  let prevClickKey: string | null = null
  let lastClickKey: string | null = null
  let suppressNativeDblClickKey: string | null = null

  const cancelPending = () => {
    if (!pending)
      return
    const current = pending
    pending = null
    clearTimeout(current.timer)
    current.disarmDocumentCancel()
  }

  const armPending = (
    key: string,
    x: number,
    y: number,
    rowEl: HTMLElement | undefined,
    activate: () => void,
  ) => {
    cancelPending()
    const onOutsidePointerDown = (event: PointerEvent) => {
      if (!event.isPrimary || event.button !== 0)
        return
      const target = event.target
      if (!rowEl || !(target instanceof Node) || !rowEl.contains(target) || isEmbeddedRowControl(target))
        cancelPending()
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape')
        cancelPending()
    }
    document.addEventListener('pointerdown', onOutsidePointerDown, true)
    document.addEventListener('keydown', onKeyDown, true)
    const disarmDocumentCancel = () => {
      document.removeEventListener('pointerdown', onOutsidePointerDown, true)
      document.removeEventListener('keydown', onKeyDown, true)
    }
    const timer = setTimeout(() => {
      if (!pending || pending.timer !== timer)
        return
      const run = pending.activate
      cancelPending()
      run()
    }, DOUBLE_TAP_DELAY_MS)
    pending = {
      key,
      x,
      y,
      rowEl,
      timer,
      activate,
      disarmDocumentCancel,
    }
  }

  const onRowPointerDown = (e: PointerEvent, key: string) => {
    if (!e.isPrimary || e.button !== 0)
      return
    if (isEmbeddedRowControl(e.target)) {
      cancelPending()
      lastTouchTap = null
      return
    }
    suppressNativeDblClickKey = null

    let paired = false
    if (pending !== null) {
      const sameKey = pending.key === key
      const withinRadius = e.pointerType !== 'touch'
        || Math.hypot(e.clientX - pending.x, e.clientY - pending.y) <= DOUBLE_TAP_RADIUS_PX
      // Cancel the pending single-tap timer immediately so the overlay cannot
      // close while the second press is in flight (or if it turns into a scroll
      // or long press).
      cancelPending()
      paired = sameKey && withinRadius
    }

    if (!paired && e.pointerType === 'touch' && lastTouchTap !== null) {
      const elapsed = now() - lastTouchTap.at
      const distance = Math.hypot(e.clientX - lastTouchTap.x, e.clientY - lastTouchTap.y)
      if (lastTouchTap.key === key && elapsed <= TOUCH_DOUBLE_TAP_MS && distance <= DOUBLE_TAP_RADIUS_PX)
        paired = true
      lastTouchTap = null
    }
    else if (e.pointerType !== 'touch') {
      lastTouchTap = null
    }

    activePress = {
      key,
      pointerId: e.pointerId,
      pointerType: e.pointerType,
      startX: e.clientX,
      startY: e.clientY,
      downAt: now(),
      moved: false,
      paired,
    }
  }

  const onRowPointerMove = (e: PointerEvent) => {
    if (!activePress || e.pointerId !== activePress.pointerId)
      return
    if (Math.hypot(e.clientX - activePress.startX, e.clientY - activePress.startY) > TAP_SLOP_PX)
      activePress.moved = true
  }

  const onRowPointerUp = (e: PointerEvent, key: string) => {
    if (!activePress || e.pointerId !== activePress.pointerId)
      return
    const press = activePress
    activePress = null
    const releasedAt = now()
    const drift = Math.hypot(e.clientX - press.startX, e.clientY - press.startY)
    const duration = releasedAt - press.downAt
    const validTouchTap = press.pointerType !== 'touch' || duration < TAP_MAX_MS
    if (press.key === key && !press.moved && drift <= TAP_SLOP_PX && validTouchTap) {
      lastCompletedPress = {
        key,
        pointerType: press.pointerType,
        x: e.clientX,
        y: e.clientY,
        at: releasedAt,
        paired: press.paired,
      }
    }
    else {
      lastCompletedPress = null
    }
  }

  const onRowPointerCancel = (e: PointerEvent) => {
    if (!activePress || e.pointerId !== activePress.pointerId)
      return
    activePress = null
    lastCompletedPress = null
  }

  const recordExternalClick = (tag: string) => {
    cancelPending()
    lastTouchTap = null
    suppressNativeDblClickKey = null
    prevClickKey = lastClickKey
    lastClickKey = tag
  }

  const onRowClick = (e: MouseEvent, clickOpts: TabRowClickOptions) => {
    if (isEmbeddedRowControl(e.target)) {
      recordExternalClick('__embedded__')
      return
    }
    const { key, canRename, deferSingleTap, rowEl, activate, onDoubleTap } = clickOpts
    const currentNow = now()
    const completed = lastCompletedPress
      && lastCompletedPress.key === key
      && currentNow - lastCompletedPress.at <= CLICK_AFTER_RELEASE_GRACE_MS
      ? lastCompletedPress
      : null
    lastCompletedPress = null

    prevClickKey = lastClickKey
    lastClickKey = key

    // Double-tap / double-click recognized from pointer tracking, or a synthetic
    // second click while a deferred click on the same row is pending.
    if (completed?.paired || (pending !== null && pending.key === key)) {
      cancelPending()
      lastTouchTap = null
      if (canRename) {
        suppressNativeDblClickKey = key
        onDoubleTap()
      }
      else {
        activate()
      }
      return
    }

    cancelPending()

    const isKeyboardOrProgrammatic = e.detail === 0 && !completed
    if (deferSingleTap && canRename && !isKeyboardOrProgrammatic) {
      const x = completed?.x ?? e.clientX
      const y = completed?.y ?? e.clientY
      armPending(key, x, y, rowEl, activate)
      return
    }

    if (completed?.pointerType === 'touch' && canRename) {
      lastTouchTap = {
        key,
        x: completed.x,
        y: completed.y,
        at: completed.at,
      }
    }
    else {
      lastTouchTap = null
    }
    activate()
  }

  const onRowDblClick = (e: MouseEvent, dblOpts: TabRowDblClickOptions) => {
    if (isEmbeddedRowControl(e.target)) {
      recordExternalClick('__embedded__')
      return
    }
    e.preventDefault()
    e.stopPropagation()
    if (suppressNativeDblClickKey === dblOpts.key) {
      suppressNativeDblClickKey = null
      return
    }
    cancelPending()
    lastTouchTap = null
    if ((prevClickKey !== null && prevClickKey !== dblOpts.key)
      || (lastClickKey !== null && lastClickKey !== dblOpts.key)) {
      return
    }
    if (dblOpts.canRename)
      dblOpts.onDoubleTap()
  }

  const dispose = () => {
    cancelPending()
    activePress = null
    lastCompletedPress = null
    lastTouchTap = null
    suppressNativeDblClickKey = null
  }

  return {
    onRowPointerDown,
    onRowPointerMove,
    onRowPointerUp,
    onRowPointerCancel,
    onRowClick,
    onRowDblClick,
    recordExternalClick,
    cancelPending,
    dispose,
  }
}
