import type { Accessor } from 'solid-js'
import { createComputed, on, onCleanup, onMount } from 'solid-js'
import { artifactEntryKey } from './artifactCatalog'

interface LibraryAnchor {
  order: string[]
  key?: string | undefined
  offset: number
  top: number
  left: number
  focus?: { key: string, action: string } | undefined
}

const rowSelector = '[data-artifact-row], [data-artifact-mobile-row]'
function keyOf(row: HTMLElement) {
  return artifactEntryKey(row.dataset.artifactWorker!, row.dataset.artifactRow ?? row.dataset.artifactMobileRow!)
}

export function createLibraryPosition(options: {
  body: Accessor<HTMLElement | undefined>
  order: Accessor<string[]>
  awaitingRows: Accessor<boolean>
  visible: Accessor<boolean>
  mobile: Accessor<boolean>
}) {
  let anchor: LibraryAnchor | undefined
  let cancel: (() => void) | undefined
  function reset() {
    cancel?.()
    cancel = undefined
    anchor = undefined
  }

  function capture() {
    const body = options.body()
    if (!body || anchor || !body.clientHeight)
      return
    const top = body.getBoundingClientRect().top
    const rows = body.querySelectorAll<HTMLElement>(rowSelector)
    const active = document.activeElement
    const action = active?.getAttribute('data-artifact-row-action')
    const focusedRow = action && active?.closest<HTMLElement>(rowSelector)
    const focus = action && focusedRow && body.contains(focusedRow)
      ? {
          key: keyOf(focusedRow),
          action,
        }
      : undefined
    anchor = {
      order: options.order(),
      top: body.scrollTop,
      left: body.scrollLeft,
      offset: 0,
      focus,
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
      if (saved.focus && document.activeElement === document.body) {
        const { key, action } = saved.focus
        rows.get(key)?.querySelector<HTMLElement>(`[data-artifact-row-action="${CSS.escape(action)}"]`)?.focus({ preventScroll: true })
      }
    })
    cancel = () => cancelAnimationFrame(frame)
  }

  createComputed(on([options.visible, options.mobile], ([visible], previous) => {
    if (previous?.[0])
      capture()
    if (visible)
      restore()
    else
      cancel?.()
  }))
  onMount(() => {
    const body = options.body()!
    const events = [
      'wheel',
      'pointerdown',
      'touchstart',
      'keydown',
    ]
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
