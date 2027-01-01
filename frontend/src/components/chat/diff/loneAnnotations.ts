/**
 * Marks each annotation of a split diff whose row has no annotation in the other half.
 *
 * Pierre renders one `[data-line-annotation]` cell in each half for the same row, and both cells
 * have the same attribute value. Only a cell with a `<slot>` shows something. A narrow split diff
 * lets a marked annotation cover both halves (`PIERRE_DIFF_UNSAFE_CSS`). Two annotations in one row
 * must stay in their halves, because one would cover the other. CSS cannot compare the two
 * attribute values, so this function sets the mark.
 */
export function markLoneAnnotations(container: HTMLElement): void {
  const filled = new Map<string, HTMLElement[]>()
  const cells = container.shadowRoot?.querySelectorAll<HTMLElement>('[data-diff-type="split"] [data-line-annotation]') ?? []
  for (const cell of cells) {
    cell.removeAttribute('data-lone-annotation')
    if (!cell.querySelector('slot'))
      continue
    const row = cell.getAttribute('data-line-annotation') ?? ''
    filled.set(row, [...(filled.get(row) ?? []), cell])
  }
  for (const [cell, other] of filled.values()) {
    if (cell && !other)
      cell.setAttribute('data-lone-annotation', '')
  }
}
