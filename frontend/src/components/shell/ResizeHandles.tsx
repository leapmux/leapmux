import type { JSX } from 'solid-js'
import { For } from 'solid-js'
import * as styles from './ResizeHandles.css'

const RESIZE_HANDLES = [
  { dir: 'n', class: styles.resizeN },
  { dir: 's', class: styles.resizeS },
  { dir: 'e', class: styles.resizeE },
  { dir: 'w', class: styles.resizeW },
  { dir: 'ne', class: styles.resizeNE },
  { dir: 'nw', class: styles.resizeNW },
  { dir: 'se', class: styles.resizeSE },
  { dir: 'sw', class: styles.resizeSW },
] as const

export type ResizeDir = typeof RESIZE_HANDLES[number]['dir']

export interface ResizeRect {
  left: number
  top: number
  width: number
  height: number
}

/** The rectangle after the pointer moved a handle by `dx` and `dy`. The opposite edge stays where it is. */
export function resizeRect(
  dir: ResizeDir,
  start: ResizeRect,
  dx: number,
  dy: number,
  min: { width: number, height: number },
): ResizeRect {
  const rect = { ...start }
  if (dir.includes('e'))
    rect.width = Math.max(start.width + dx, min.width)
  if (dir.includes('w')) {
    rect.width = Math.max(start.width - dx, min.width)
    rect.left = start.left + start.width - rect.width
  }
  if (dir.includes('s'))
    rect.height = Math.max(start.height + dy, min.height)
  if (dir.includes('n')) {
    rect.height = Math.max(start.height - dy, min.height)
    rect.top = start.top + start.height - rect.height
  }
  return rect
}

/** The handles at the edges and the corners of a positioned surface. */
export function ResizeHandles(props: { onStart: (dir: ResizeDir, event: PointerEvent) => void }): JSX.Element {
  return (
    <For each={RESIZE_HANDLES}>
      {handle => <div class={handle.class} data-resize-handle={handle.dir} onPointerDown={event => props.onStart(handle.dir, event)} />}
    </For>
  )
}
