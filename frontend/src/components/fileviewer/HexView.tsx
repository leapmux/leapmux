import type { JSX } from 'solid-js'
import type { ViewerPositionController } from '~/components/common/viewerPosition'
import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount } from 'solid-js'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import * as styles from './FileViewer.css'

const FALLBACK_ROW_HEIGHT = 20
const BASE_VPAD = 4 // matches var(--space-1)
const OVERSCAN = 20

/** Format a single hex row: offset | hex bytes | ASCII */
function formatRow(bytes: Uint8Array, offset: number): { offsetStr: string, hex: string, ascii: string } {
  const offsetStr = offset.toString(16).padStart(8, '0')
  const hexParts: string[] = []
  const asciiParts: string[] = []

  for (let i = 0; i < 16; i++) {
    if (i === 8)
      hexParts.push('')
    const b = i < bytes.length
      ? bytes[i]
      : undefined
    if (b !== undefined) {
      hexParts.push(b.toString(16).padStart(2, '0'))
      asciiParts.push(b >= 0x20 && b <= 0x7E
        ? String.fromCharCode(b)
        : '.')
    }
    else {
      hexParts.push('  ')
      asciiParts.push(' ')
    }
  }

  return {
    offsetStr,
    hex: hexParts.join(' '),
    ascii: asciiParts.join(''),
  }
}

export function HexView(props: {
  position?: ViewerPositionController | undefined
  content: Uint8Array
  totalSize: number
  topOffset?: number
}): JSX.Element {
  let scrollRef!: HTMLDivElement
  const [scrollTop, setScrollTop] = createSignal(0)
  const [viewHeight, setViewHeight] = createSignal(400)
  const [rowHeight, setRowHeight] = createSignal(FALLBACK_ROW_HEIGHT)

  const totalRows = createMemo(() => Math.max(1, Math.ceil(props.content.length / 16)))
  const topOffset = () => props.topOffset ?? 0

  const startIdx = createMemo(() =>
    Math.min(totalRows() - 1, Math.max(0, Math.floor(Math.max(0, scrollTop() - topOffset()) / rowHeight()) - OVERSCAN)),
  )

  const endIdx = createMemo(() =>
    Math.min(totalRows(), Math.ceil(Math.max(0, scrollTop() - topOffset() + viewHeight()) / rowHeight()) + OVERSCAN),
  )

  const visibleRows = createMemo(() => {
    const s = startIdx()
    const e = endIdx()
    const result: Array<{ offset: number, bytes: Uint8Array }> = []
    for (let i = s; i < e; i++) {
      const off = i * 16
      result.push({
        offset: off,
        bytes: props.content.subarray(off, Math.min(off + 16, props.content.length)),
      })
    }
    return result
  })

  const syncWindow = () => setScrollTop(scrollRef.scrollTop)
  createEffect(on(totalRows, syncWindow))

  onMount(() => {
    props.position?.registerPane('hex', { element: scrollRef, afterRestore: syncWindow })
    const obs = createRafResizeObserver(([entry]) => {
      if (entry && entry.contentRect.height > 0)
        setViewHeight(entry.contentRect.height)
    })
    obs?.observe(scrollRef)
    onCleanup(() => obs?.disconnect())

    // Measure actual row height from a rendered row
    const frame = requestAnimationFrame(() => {
      const row = scrollRef.querySelector('[data-hex-row]') as HTMLElement
      if (row?.offsetHeight > 0)
        setRowHeight(row.offsetHeight)
    })
    onCleanup(() => cancelAnimationFrame(frame))
  })

  const topPad = () => `${topOffset() + BASE_VPAD + startIdx() * rowHeight()}px`
  const bottomPad = () => `${BASE_VPAD + Math.max(0, totalRows() - endIdx()) * rowHeight()}px`

  return (
    <div
      ref={scrollRef}
      class={styles.hexScroll}
      onScroll={() => setScrollTop(scrollRef.scrollTop)}
    >
      <div
        class={styles.hexContainer}
        style={{
          'padding-top': topPad(),
          'padding-bottom': bottomPad(),
        }}
      >
        <For each={visibleRows()}>
          {(row) => {
            const formatted = formatRow(row.bytes, row.offset)
            return (
              <div data-hex-row>
                <span class={styles.hexOffset}>{formatted.offsetStr}</span>
                <span class={styles.hexSeparator}>{'  '}</span>
                <span>{formatted.hex}</span>
                <span class={styles.hexSeparator}>{'  '}</span>
                <span class={styles.hexAscii}>{`\u2502${formatted.ascii}\u2502`}</span>
              </div>
            )
          }}
        </For>
      </div>
    </div>
  )
}

/** Export the row formatter for testing. */
export { formatRow }
