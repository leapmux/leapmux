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

export type ViewerPane = 'outer' | 'rendered' | 'source' | 'hex' | 'preview' | 'table'
export type ViewerPosition = { outer: ScrollOffset } & Partial<Record<ViewerPane, ScrollOffset>>

interface Pane {
  element: HTMLElement
  beforeRestore?: (() => void) | undefined
  afterRestore?: (() => void) | undefined
}

export interface ViewerPositionController {
  registerPane: (role: ViewerPane, pane: Pane) => void
  capture: () => void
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

  // Capture under the outgoing key before Solid replaces the old DOM.
  function capture() {
    const root = options.root()
    if (!root || shown === undefined || !measured || restoring())
      return
    const position: ViewerPosition = {
      outer: offset(root),
    }
    for (const [role, pane] of panes(root)) {
      if (root.contains(pane.element))
        position[role] = offset(pane.element)
    }
    options.writePosition(shown, position)
  }

  function beforeReplacement() {
    capture()
    shown = undefined
  }

  function cancelRestore() {
    if (frame?.id !== undefined)
      cancelAnimationFrame(frame.id)
    frame = undefined
    pending = undefined
    setRestoring(false)
  }

  createComputed(on([options.key, options.identity, options.visible], ([key, , visible]) => {
    capture()
    cancelRestore()
    measured = false
    shown = visible ? key : undefined
    if (shown !== undefined) {
      pending = options.readPosition(shown)
      setRestoring(!options.navigating?.())
    }
  }))

  createEffect(() => {
    void options.identity()
    void options.key()
    const ready = options.measurable()
    measured = ready && !options.navigating?.()
    if (options.navigating?.()) {
      cancelRestore()
      return
    }
    if (!restoring() || !ready)
      return
    const root = options.root()
    if (!root)
      return
    const request: { id?: number } = {}
    frame = request
    request.id = requestAnimationFrame(() => {
      if (frame !== request)
        return
      frame = undefined
      if (!options.measurable())
        return
      if (pending) {
        for (const [role, pane] of panes(root)) {
          const saved = pending[role]
          if (!saved || !root.contains(pane.element))
            continue
          pane.beforeRestore?.()
          pane.element.scrollTop = saved.top
          pane.element.scrollLeft = saved.left
          pane.afterRestore?.()
        }
      }
      else {
        options.initial?.(root)
      }
      pending = undefined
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
      if (untrack(restoring))
        cancelRestore()
    }
    const events = [
      'wheel',
      'touchstart',
      'pointerdown',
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
    capture()
    cancelRestore()
  })
  return {
    capture,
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
