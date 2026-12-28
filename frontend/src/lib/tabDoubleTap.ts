import { CLICK_AFTER_RELEASE_GRACE_MS, PRESS_SLOP_PX } from '~/components/common/contextMenuGesture'
import { EMBEDDED_UI_SELECTOR } from '~/lib/dragActivators'
import { monotonicNow } from '~/lib/monotonicNow'
import { MULTI_TAP_RADIUS_PX } from '~/lib/tapSelect'
import { motion } from '~/styles/tokens'

/**
 * Maximum inter-tap gap for a touch double-tap to trigger inline rename on
 * non-dismissing surfaces.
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

export function isEmbeddedRowControl(target: EventTarget | null): boolean {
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
  activatedOnDown: boolean
}

interface CompletedPress {
  key: string
  pointerType: string
  x: number
  y: number
  at: number
  paired: boolean
  activatedOnDown: boolean
}

interface LastTouchTap {
  key: string
  x: number
  y: number
  at: number
}

export interface TabRowPointerDownOptions {
  /**
   * Activate immediately on primary-button fine-pointer `pointerdown`
   * (desktop strip tabs). The subsequent `click` for that press updates
   * double-click tracking without calling `activate()` a second time.
   */
  activateOnPointerDown?: boolean
  activate?: () => void
}

export interface TabRowClickOptions {
  key: string
  canRename: boolean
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
  activateOnPointerDown?: () => boolean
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
 * so `TabBar`, `WorkspaceTabTree`, `WorkspaceSectionContent`, and
 * `WorkerSectionContent` share one wiring path.
 */
export function bindTabRowTapHandlers(
  controller: TabTapController | (() => TabTapController),
  opts: TabRowTapHandlersOptions,
): TabRowTapHandlers {
  const resolveController = () => (typeof controller === 'function' ? controller() : controller)
  return {
    onPointerDown: (e) => {
      const activateOnDown = opts.activateOnPointerDown?.() ?? false
      resolveController().onRowPointerDown(
        e,
        opts.key(),
        activateOnDown
          ? { activateOnPointerDown: true, activate: opts.activate }
          : undefined,
      )
    },
    onPointerMove: e => resolveController().onRowPointerMove(e),
    onPointerUp: e => resolveController().onRowPointerUp(e, opts.key()),
    onPointerCancel: e => resolveController().onRowPointerCancel(e),
    onClick: (e) => {
      if (opts.shouldSuppressClick?.())
        return
      resolveController().onRowClick(e, {
        key: opts.key(),
        canRename: opts.canRename(),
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
  onRowPointerDown: (e: PointerEvent, key: string, opts?: TabRowPointerDownOptions) => void
  onRowPointerMove: (e: PointerEvent) => void
  onRowPointerUp: (e: PointerEvent, key: string) => void
  onRowPointerCancel: (e: PointerEvent) => void
  onRowClick: (e: MouseEvent, opts: TabRowClickOptions) => void
  onRowDblClick: (e: MouseEvent, opts: TabRowDblClickOptions) => void
  /**
   * Record a click on a non-row control (such as a close button or disclosure
   * button) so cross-target rapid clicks never synthesize a rename.
   */
  recordExternalClick: (tag: string) => void
  dispose: () => void
}

/**
 * Coordinates single-tap/click activation and double-tap/click rename for a
 * list of tab rows (the desktop strip, mobile tab sheet, or sidebar trees).
 *
 * Handles:
 * - Immediate fine-pointer `pointerdown` activation on the desktop tab strip
 *   with duplicate-`click` suppression while keeping `dblclick` tracking live.
 * - Touch double-tap recognition via pointer events on browsers (such as iOS
 *   WebKit) that do not synthesize `dblclick` from touch taps.
 * - Immediate activation on all taps, keyboard (`Enter`/`Space`), and
 *   programmatic clicks.
 * - Cross-tab rapid-click filtering so a neighbor sliding under the pointer
 *   after a close or scroll never triggers an unintended rename.
 */
export function createTabTapController(opts?: { now?: () => number }): TabTapController {
  const now = opts?.now ?? monotonicNow

  let activePress: ActivePress | null = null
  let lastCompletedPress: CompletedPress | null = null
  let activatedOnPointerDown: { key: string } | null = null
  let lastTouchTap: LastTouchTap | null = null
  let prevClickKey: string | null = null
  let lastClickKey: string | null = null
  let suppressNativeDblClickKey: string | null = null

  const onRowPointerDown = (e: PointerEvent, key: string, pointerDownOpts?: TabRowPointerDownOptions) => {
    if (!e.isPrimary || e.button !== 0)
      return
    if (isEmbeddedRowControl(e.target)) {
      activatedOnPointerDown = null
      lastTouchTap = null
      return
    }
    suppressNativeDblClickKey = null
    activatedOnPointerDown = null

    let paired = false
    if (e.pointerType === 'touch' && lastTouchTap !== null) {
      const elapsed = now() - lastTouchTap.at
      const distance = Math.hypot(e.clientX - lastTouchTap.x, e.clientY - lastTouchTap.y)
      if (lastTouchTap.key === key && elapsed <= TOUCH_DOUBLE_TAP_MS && distance <= DOUBLE_TAP_RADIUS_PX)
        paired = true
      lastTouchTap = null
    }
    else if (e.pointerType !== 'touch') {
      lastTouchTap = null
    }

    let activatedOnDown = false
    if (pointerDownOpts?.activateOnPointerDown && (e.pointerType === 'mouse' || e.pointerType === 'pen')) {
      activatedOnDown = true
      activatedOnPointerDown = { key }
      pointerDownOpts.activate?.()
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
      activatedOnDown,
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
        activatedOnDown: press.activatedOnDown,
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
    activatedOnPointerDown = null
  }

  const recordExternalClick = (tag: string) => {
    activatedOnPointerDown = null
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
    const { key, canRename, activate, onDoubleTap } = clickOpts
    const currentNow = now()
    const completed = lastCompletedPress
      && lastCompletedPress.key === key
      && currentNow - lastCompletedPress.at <= CLICK_AFTER_RELEASE_GRACE_MS
      ? lastCompletedPress
      : null
    lastCompletedPress = null
    const pointerActivated = activatedOnPointerDown
    activatedOnPointerDown = null

    prevClickKey = lastClickKey
    lastClickKey = key

    // Double-tap recognized from touch pointer tracking.
    if (completed?.paired) {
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

    const alreadyActivatedOnDown = Boolean(
      completed?.activatedOnDown
      || (e.detail > 0 && pointerActivated?.key === key),
    )
    if (!alreadyActivatedOnDown)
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
    lastTouchTap = null
    if ((prevClickKey !== null && prevClickKey !== dblOpts.key)
      || (lastClickKey !== null && lastClickKey !== dblOpts.key)) {
      return
    }
    if (dblOpts.canRename)
      dblOpts.onDoubleTap()
  }

  const dispose = () => {
    activePress = null
    lastCompletedPress = null
    activatedOnPointerDown = null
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
    dispose,
  }
}
