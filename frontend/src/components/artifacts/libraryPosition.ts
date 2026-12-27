import type { Accessor } from 'solid-js'
import { createComputed, on, onCleanup, onMount } from 'solid-js'
import { artifactEntryKey } from './artifactCatalog'

export interface LibraryFocus {
  key: string
  action: string
}

interface LibraryAnchor {
  order: string[]
  key?: string | undefined
  offset: number
  top: number
  left: number
  focus?: LibraryFocus | undefined
}

const rowSelector = '[data-artifact-row], [data-artifact-mobile-row]'
function keyOf(row: HTMLElement) {
  return artifactEntryKey(row.dataset.artifactWorker!, row.dataset.artifactRow ?? row.dataset.artifactMobileRow!)
}

export function focusedLibraryAction(container: HTMLElement | null): LibraryFocus | undefined {
  const active = document.activeElement
  const action = active?.getAttribute('data-artifact-row-action')
  const row = action && active?.closest<HTMLElement>(rowSelector)
  return action && row && container?.contains(row)
    ? {
        key: keyOf(row),
        action,
      }
    : undefined
}

export function createLibraryPosition(options: {
  body: Accessor<HTMLElement | undefined>
  takeFocus?: (() => LibraryFocus | undefined) | undefined
  order: Accessor<string[]>
  awaitingRows: Accessor<boolean>
  visible: Accessor<boolean>
  mobile: Accessor<boolean>
}) {
  let incoming: LibraryFocus | undefined
  let cancelFocus: AbortController | undefined
  function clearIncoming() {
    cancelFocus?.abort()
    cancelFocus = undefined
    incoming = undefined
  }
  let anchor: LibraryAnchor | undefined
  let cancel: (() => void) | undefined
  function reset() {
    cancel?.()
    cancel = undefined
    anchor = undefined
    clearIncoming()
  }

  function capture() {
    const body = options.body()
    if (!body || anchor || !body.clientHeight)
      return
    const top = body.getBoundingClientRect().top
    const rows = body.querySelectorAll<HTMLElement>(rowSelector)
    anchor = {
      order: options.order(),
      top: body.scrollTop,
      left: body.scrollLeft,
      offset: 0,
      focus: focusedLibraryAction(body),
    }
    if (body.scrollTop === 0)
      return
    for (const row of rows) {
      const rect = row.getBoundingClientRect()
      if (rect.bottom > top && rect.top < top + body.clientHeight) {
        anchor.key = keyOf(row)
        anchor.offset = rect.top - top
        break
      }
    }
  }

  function restore() {
    const body = options.body()
    const saved = anchor
    if (!body || !saved || !options.visible())
      return
    cancel?.()
    const frame = requestAnimationFrame(() => {
      cancel = undefined
      if (!options.visible() || saved !== anchor || options.awaitingRows())
        return
      anchor = undefined
      const rows = new Map([
        ...body.querySelectorAll<HTMLElement>(rowSelector),
      ].map(row => [
        keyOf(row),
        row,
      ]))
      let row = saved.key && rows.get(saved.key)
      if (!row && saved.key) {
        const index = saved.order.indexOf(saved.key)
        for (let i = index + 1; i < saved.order.length && !row; i++)
          row = rows.get(saved.order[i]!)
        for (let i = index - 1; i >= 0 && !row; i--)
          row = rows.get(saved.order[i]!)
      }
      body.scrollTop = row
        ? body.scrollTop + row.getBoundingClientRect().top - body.getBoundingClientRect().top - saved.offset
        : saved.top
      body.scrollLeft = saved.left
      const focus = saved.focus ?? incoming
      clearIncoming()
      if (focus && document.activeElement === document.body) {
        const { key, action } = focus
        const target = rows.get(key)
        const selector = `[data-artifact-row-action="${CSS.escape(action)}"]`
        // A row of the table takes the focus itself while the arrow keys move it.
        const control = (target?.matches(selector)
          ? target
          : target?.querySelector<HTMLElement>(selector))
        ?? target?.querySelector<HTMLElement>('[data-artifact-row-action="open-title"]')
        control?.focus({ preventScroll: true })
      }
    })
    cancel = () => cancelAnimationFrame(frame)
  }

  createComputed(on([options.visible, options.mobile], ([visible], previous) => {
    if (!visible)
      clearIncoming()
    if (previous?.[0])
      capture()
    if (visible)
      restore()
    else
      cancel?.()
  }))
  onMount(() => {
    const body = options.body()!
    if (options.visible())
      incoming = options.takeFocus?.()
    const events = [
      'wheel',
      'pointerdown',
      'touchstart',
      'keydown',
    ]
    if (incoming) {
      cancelFocus = new AbortController()
      for (const event of [...events, 'focusin'])
        document.addEventListener(event, clearIncoming, { capture: true, signal: cancelFocus.signal })
    }
    for (const event of events)
      body.addEventListener(event, reset, true)
    onCleanup(() => {
      for (const event of events)
        body.removeEventListener(event, reset, true)
    })
  })
  onCleanup(reset)
  return { capture, restore, reset }
}
