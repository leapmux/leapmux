/** Show as many children as fit below their parent. Only the tree itself scrolls. */
export function scrollExpandedRows(scroller: HTMLElement, parent: Element, end: Element): void {
  const height = scroller.clientHeight
  if (height <= 0)
    return
  const top = scroller.getBoundingClientRect().top + scroller.clientTop
  const bottom = top + height
  const overflow = end.getBoundingClientRect().bottom - bottom
  if (overflow <= 0)
    return
  const covered = Number.parseFloat(getComputedStyle(scroller).scrollPaddingTop) || 0
  const available = parent.getBoundingClientRect().top - top - covered
  if (available > 0)
    scroller.scrollTop += Math.min(overflow, available)
}
