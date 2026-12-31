import type { Accessor } from 'solid-js'
import { createComputed, createEffect, createSignal, on, onCleanup, onMount, untrack } from 'solid-js'
import { onStorageAccountChange } from '~/lib/browserStorage'

// A new storage session can reuse every address in a mounted viewer.
// Dispose the old owner, including all pending requests, before reading again.
export function createViewerSession() {
  const [session, setSession] = createSignal({ active: true })
  onCleanup(onStorageAccountChange(() => {
    session().active = false
    setSession({ active: true })
  }))
  return session
}

export interface ScrollOffset {
  top: number
  left: number
}

export const INNER_VIEWER_PANES = ['rendered', 'source', 'hex', 'preview', 'table'] as const
export type InnerViewerPane = (typeof INNER_VIEWER_PANES)[number]
export type ViewerPane = 'outer' | InnerViewerPane
export type ViewerPosition = { outer: ScrollOffset } & Partial<Record<ViewerPane, ScrollOffset>>

type PaneOffsets = Map<ViewerPane, { element: HTMLElement, offset: ScrollOffset }>

interface Pane {
  element: HTMLElement
  beforeRestore?: (() => void) | undefined
  afterRestore?: (() => void) | undefined
}

export interface ViewerPositionController {
  registerPane: (role: ViewerPane, pane: Pane) => void
  capture: () => void
  readCurrent: () => ViewerPosition | undefined
  restoreNow: (position: ViewerPosition) => void
  beforeReplacement: () => void
  cancelRestore: () => void
  restoring: Accessor<boolean>
}

function offset(element: HTMLElement): ScrollOffset {
  return {
    top: Math.max(0, element.scrollTop),
    left: Math.max(0, element.scrollLeft),
  }
}

export function createViewerPosition<K>(options: {
  root: Accessor<HTMLElement | undefined>
  key: Accessor<K | undefined>
  identity: Accessor<unknown>
  visible: Accessor<boolean>
  measurable: Accessor<boolean>
  readPosition: (key: K) => ViewerPosition | undefined
  onRestored?: (key: K, position: ViewerPosition) => void
  writePosition: (key: K, position: ViewerPosition) => void
  resolvePanes?: (root: HTMLElement) => Partial<Record<ViewerPane, HTMLElement | null>>
  initial?: (root: HTMLElement) => void
  navigating?: Accessor<boolean>
}): ViewerPositionController {
  const registered = new Map<ViewerPane, Pane>()
  const [restoring, setRestoring] = createSignal(false)
  let shown: K | undefined
  let frame: { id?: number } | undefined
  let pending: ViewerPosition | undefined
  let override: ViewerPosition | undefined
  let skipOnRestored = false
  let interrupted: {
    saved: ViewerPosition | undefined
    beforeScroll?: PaneOffsets
    settledAfterPress?: PaneOffsets
  } | undefined
  let measured = false

  function panes(root: HTMLElement) {
    const result = new Map(registered)
    result.set('outer', { element: root })
    const resolved = options.resolvePanes?.(root)
    if (resolved) {
      for (const role of Object.keys(resolved) as ViewerPane[]) {
        const element = resolved[role]
        if (element)
          result.set(role, { element })
      }
    }
    return result
  }

  function measurePanes(root: HTMLElement): PaneOffsets {
    const offsets: PaneOffsets = new Map()
    for (const [role, pane] of panes(root)) {
      if (root.contains(pane.element)) {
        offsets.set(role, {
          element: pane.element,
          offset: offset(pane.element),
        })
      }
    }
    return offsets
  }

  function collectPosition(root: HTMLElement): ViewerPosition {
    const position: ViewerPosition = {
      outer: offset(root),
    }
    for (const [role, pane] of panes(root)) {
      if (root.contains(pane.element))
        position[role] = offset(pane.element)
    }
    return position
  }

  // Capture under the outgoing key before Solid replaces the old DOM.
  function capture() {
    const root = options.root()
    if (!root || !root.isConnected || root.closest('[hidden]') || shown === undefined || restoring())
      return
    if (interrupted) {
      const baseline = interrupted.beforeScroll ?? interrupted.settledAfterPress
      if (!baseline)
        return
      const position: ViewerPosition = {
        outer: { top: 0, left: 0 },
        ...interrupted.saved,
      }
      let changed = false
      for (const [role, before] of baseline) {
        if (!root.contains(before.element))
          continue
        const current = offset(before.element)
        if (current.top === before.offset.top && current.left === before.offset.left)
          continue
        const saved = position[role] ?? before.offset
        position[role] = {
          top: current.top === before.offset.top
            ? saved.top
            : current.top,
          left: current.left === before.offset.left
            ? saved.left
            : current.left,
        }
        changed = true
      }
      if (changed)
        options.writePosition(shown, position)
      return
    }
    if (!measured)
      return
    options.writePosition(shown, collectPosition(root))
  }

  function applyPosition(root: HTMLElement, pos: ViewerPosition): void {
    for (const [role, pane] of panes(root)) {
      const saved = pos[role]
      if (!saved || !root.contains(pane.element))
        continue
      pane.beforeRestore?.()
      pane.element.scrollTop = saved.top
      pane.element.scrollLeft = saved.left
      pane.afterRestore?.()
    }
  }

  function readCurrent(): ViewerPosition | undefined {
    const root = untrack(options.root)
    if (!root || !root.isConnected || root.closest('[hidden]') || !untrack(options.visible) || shown === undefined || untrack(restoring) || !measured)
      return undefined
    return collectPosition(root)
  }

  function restoreNow(position: ViewerPosition): void {
    if (frame?.id !== undefined)
      cancelAnimationFrame(frame.id)
    frame = undefined
    interrupted = undefined
    const root = untrack(options.root)
    if (
      shown !== undefined
      && root?.isConnected
      && !root.closest('[hidden]')
      && untrack(options.visible)
      && untrack(options.measurable)
      && !untrack(() => options.navigating?.())
    ) {
      applyPosition(root, position)
      override = undefined
      resetRestore()
      return
    }
    override = position
    if (shown !== undefined) {
      pending = override
      skipOnRestored = true
      setRestoring(true)
    }
  }

  function beforeReplacement() {
    capture()
    shown = undefined
  }

  function resetRestore() {
    if (frame?.id !== undefined)
      cancelAnimationFrame(frame.id)
    frame = undefined
    pending = undefined
    skipOnRestored = false
    setRestoring(false)
  }

  function interruptRestore(scrollIntent: boolean) {
    untrack(() => {
      override = undefined
      const root = options.root()
      if (!root || shown === undefined)
        return
      if (restoring()) {
        interrupted = { saved: pending }
        if (scrollIntent)
          interrupted.beforeScroll = measurePanes(root)
        resetRestore()
      }
      else if (scrollIntent && interrupted) {
        if (measured)
          interrupted = undefined
        else
          interrupted.beforeScroll ??= measurePanes(root)
      }
    })
  }

  function cancelRestore() {
    override = undefined
    interruptRestore(true)
  }

  createComputed(on([options.key, options.identity, options.visible], ([key, , visible], prev) => {
    capture()
    resetRestore()
    interrupted = undefined
    measured = false
    if (prev !== undefined) {
      const [prevKey, , prevVisible] = prev
      if ((prevVisible && !visible) || (prevKey !== undefined && key !== undefined && prevKey !== key))
        override = undefined
    }
    shown = visible ? key : undefined
    if (shown !== undefined) {
      if (override !== undefined) {
        pending = override
        skipOnRestored = true
      }
      else {
        pending = options.readPosition(shown)
        skipOnRestored = false
      }
      setRestoring(!options.navigating?.())
    }
  }))

  createEffect(() => {
    void options.identity()
    void options.key()
    const ready = options.measurable()
    const navigating = options.navigating?.()
    measured = ready && !navigating
    if (navigating) {
      override = undefined
      interrupted = undefined
      resetRestore()
      return
    }
    const root = options.root()
    if (!root)
      return
    const restore = restoring()
    if (!ready) {
      if (interrupted)
        delete interrupted.settledAfterPress
      return
    }
    if (interrupted?.beforeScroll)
      interrupted = undefined
    if (!restore && (!interrupted || interrupted.settledAfterPress))
      return
    const request: { id?: number } = {}
    frame = request
    request.id = requestAnimationFrame(() => {
      if (frame !== request)
        return
      frame = undefined
      if (shown === undefined || !options.measurable() || options.navigating?.())
        return
      if (!restore) {
        // A press cancels restoration without necessarily scrolling. Layout
        // can still clamp the offsets between readiness and this frame.
        if (interrupted)
          interrupted.settledAfterPress = measurePanes(root)
        return
      }
      if (pending) {
        applyPosition(root, pending)
        if (!skipOnRestored)
          options.onRestored?.(shown, pending)
        if (pending === override)
          override = undefined
      }
      else {
        options.initial?.(root)
      }
      pending = undefined
      skipOnRestored = false
      setRestoring(false)
    })
    onCleanup(() => {
      if (frame === request && request.id !== undefined) {
        cancelAnimationFrame(request.id)
        frame = undefined
      }
    })
  })

  onMount(() => {
    const root = options.root()
    if (!root)
      return
    const interrupt = (event: Event) => {
      if (event instanceof KeyboardEvent && ![
        'ArrowDown',
        'ArrowUp',
        'ArrowRight',
        'ArrowLeft',
        'PageDown',
        'PageUp',
        'Home',
        'End',
        ' ',
      ].includes(event.key)) {
        return
      }
      if (event.type === 'pointermove' && !(event as PointerEvent).buttons)
        return
      // A press starts an interaction. Movement or a scroll command
      // identifies intent before the next layout can change the offsets.
      interruptRestore(event.type !== 'pointerdown' && event.type !== 'touchstart')
    }
    const events = [
      'wheel',
      'touchstart',
      'touchmove',
      'pointerdown',
      'pointermove',
      'keydown',
    ]
    for (const event of events)
      root.addEventListener(event, interrupt, true)
    onCleanup(() => {
      for (const event of events)
        root.removeEventListener(event, interrupt, true)
    })
  })
  onCleanup(() => {
    if (untrack(options.visible))
      capture()
    resetRestore()
  })
  return {
    capture,
    readCurrent,
    restoreNow,
    cancelRestore,
    restoring,
    beforeReplacement,
    registerPane(role, pane) {
      registered.set(role, pane)
      onCleanup(() => {
        if (registered.get(role) === pane) {
          // Solid disposes child owners first. Save all siblings while
          // their pane registrations still belong to the outgoing view.
          if (!restoring())
            beforeReplacement()
          registered.delete(role)
        }
      })
    },
  }
}
