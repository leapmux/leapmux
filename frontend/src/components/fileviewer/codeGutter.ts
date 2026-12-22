import type { SelectedLineRange } from '@pierre/diffs'

/**
 * Whether an event passed through the line numbers of a code view, as Pierre marks them. A click there
 * extends or keeps a line selection, so the selection toolbar keeps the selection alive.
 */
export function isCodeGutterEventPath(path: readonly EventTarget[]): boolean {
  return path.some(node => node instanceof Element && node.closest('[data-gutter], [data-column-number]') !== null)
}

/**
 * The line-number cell of a diff that Pierre identifies by a line number and a side, inside
 * `container`. A deletion, and a row of the old version's column of a split diff, state the old line
 * number. Every other row states the new line number. The cell is null when no such row is drawn.
 */
export function diffGutterCell(container: Element | undefined, line: number, side: SelectedLineRange['side']): HTMLElement | null {
  if (!container)
    return null
  for (const host of container.querySelectorAll('diffs-container')) {
    const cells = host.shadowRoot?.querySelectorAll<HTMLElement>(`[data-column-number="${line}"]`) ?? []
    for (const cell of cells) {
      const oldVersion = cell.getAttribute('data-line-type') === 'change-deletion' || cell.closest('[data-deletions]') !== null
      if (oldVersion === (side === 'deletions'))
        return cell
    }
  }
  return null
}
