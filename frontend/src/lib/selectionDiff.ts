import { serializePierreNodeText, SKIPPED_SELECTION_SELECTOR } from './shadowDomSelection'

type DiffSide = 'before' | 'after'
type ChangeMarker = ' ' | '-' | '+'

export interface DiffSelectionRun {
  text: string
  beforeChange?: boolean
  patch?: boolean
  lines?: { startLine: number, endLine: number }
  oldLines?: { startLine: number, endLine: number }
  newLines?: { startLine: number, endLine: number }
}

/** Stands for text of a row that lies between two selected parts and is not selected itself. */
const OMISSION = '…'

/** One selected part of a row. */
interface RowFragment {
  /** Where the part starts in the text of the row. */
  start: number
  text: string
  /** Whether the part reaches the end of the row. */
  reachesEnd: boolean
}

interface SelectedDiffRow {
  order: number | undefined
  pane: DiffSide | undefined
  marker: ChangeMarker
  beforeLine: number | undefined
  afterLine: number | undefined
  fragments: RowFragment[]
}

const DIFF_ROW_SELECTOR = '[data-line], [data-plain-line][data-line-num]'

function elementOf(node: Node): Element | null {
  return node instanceof Element
    ? node
    : node.parentElement
}

function diffPane(element: Element | null): DiffSide | undefined {
  if (element?.closest('[data-deletions], [data-selection-diff-side="before"]'))
    return 'before'
  if (element?.closest('[data-additions], [data-selection-diff-side="after"]'))
    return 'after'
  return undefined
}

function changeMarker(line: Element): ChangeMarker {
  const kind = line.getAttribute('data-line-type') ?? line.getAttribute('data-plain-diff-change')
  if (kind === 'change-deletion' || kind === 'deletion')
    return '-'
  if (kind === 'change-addition' || kind === 'addition')
    return '+'
  return ' '
}

function followingNode(node: Node, container: Element): Node | null {
  for (let current: Node | null = node; current && current !== container; current = current.parentNode) {
    if (current.nextSibling)
      return current.nextSibling
  }
  return null
}

/** Start at the selection boundary, so a small excerpt need not visit the whole diff. */
function* diffRowsInRange(container: Element, range: Range): Generator<Element> {
  const { startContainer, startOffset } = range
  const startRow = elementOf(startContainer)?.closest(DIFF_ROW_SELECTOR)
  let node: Node | null = startRow ?? startContainer.childNodes[startOffset] ?? followingNode(startContainer, container)
  while (node && range.comparePoint(node, 0) <= 0) {
    if (node instanceof Element) {
      if (node.matches(SKIPPED_SELECTION_SELECTOR)) {
        node = followingNode(node, container)
        continue
      }
      if (node.matches(DIFF_ROW_SELECTOR)) {
        yield node
        node = followingNode(node, container)
        continue
      }
    }
    node = node.firstChild ?? followingNode(node, container)
  }
}

function rowFragment(row: Element, range: Range): RowFragment | undefined {
  const rowRange = row.ownerDocument.createRange()
  rowRange.selectNodeContents(row)
  const clipped = range.cloneRange()
  if (range.compareBoundaryPoints(Range.START_TO_START, rowRange) < 0)
    clipped.setStart(row, 0)
  if (range.compareBoundaryPoints(Range.END_TO_END, rowRange) > 0)
    clipped.setEnd(row, row.childNodes.length)

  const text = serializePierreNodeText(clipped.cloneContents())
  // Different DOM positions can still enclose zero text, such as a row's
  // start and offset zero in its first token. Empty rows carry a newline.
  if (text === '')
    return undefined
  const rest = row.ownerDocument.createRange()
  rest.selectNodeContents(row)
  rest.setStart(clipped.endContainer, clipped.endOffset)
  rowRange.setEnd(clipped.startContainer, clipped.startOffset)
  return {
    start: serializePierreNodeText(rowRange.cloneContents()).length,
    text: text.replace(/\n$/, ''),
    // The line feed of a row is no text that somebody can miss.
    reachesEnd: serializePierreNodeText(rest.cloneContents()).replace(/\n$/, '') === '',
  }
}

function rowNumber(value: string | null | undefined): number | undefined {
  if (value == null || value === '')
    return undefined
  const number = Number(value)
  return Number.isSafeInteger(number) && number >= 0
    ? number
    : undefined
}

function selectedDiffRows(container: Element, ranges: readonly Range[]): SelectedDiffRow[] {
  const byElement = new Map<Element, SelectedDiffRow>()
  const byOrder = new Map<number, SelectedDiffRow>()
  for (const range of ranges) {
    const startPane = diffPane(elementOf(range.startContainer))
    const endPane = diffPane(elementOf(range.endContainer))
    const pane = startPane === endPane
      ? startPane
      : undefined
    for (const element of diffRowsInRange(container, range)) {
      const rowPane = diffPane(element)
      if (pane && rowPane !== pane)
        continue
      const fragment = rowFragment(element, range)
      if (!fragment)
        continue
      // Pierre stores unified order first and split visual order second.
      const order = rowNumber(element.getAttribute('data-line-index')?.split(',')[0])
      const existing = order === undefined
        ? byElement.get(element)
        : byOrder.get(order)
      if (existing) {
        if (existing.pane !== rowPane)
          existing.pane = undefined
        existing.fragments.push(fragment)
        continue
      }
      const marker = changeMarker(element)
      const primary = rowNumber(element.getAttribute('data-line-num') ?? element.getAttribute('data-line'))
      const alternate = rowNumber(element.getAttribute('data-alt-line'))
      const row: SelectedDiffRow = {
        order,
        pane: rowPane,
        marker,
        beforeLine: marker === '+'
          ? undefined
          : rowPane === 'before'
            ? primary
            : alternate ?? primary,
        afterLine: marker === '-'
          ? undefined
          : rowPane === 'before'
            ? alternate ?? primary
            : primary,
        fragments: [fragment],
      }
      byElement.set(element, row)
      if (order !== undefined)
        byOrder.set(order, row)
    }
  }
  const rows = [
    ...byElement.values(),
  ]
  return rows.every(row => row.order !== undefined)
    ? rows.sort((left, right) => left.order! - right.order!)
    : rows
}

/** Merge overlapping character intervals from the two copies of a context line. */
function rowText(row: SelectedDiffRow): string {
  let end = 0
  let text = ''
  for (const fragment of row.fragments.sort((left, right) => left.start - right.start)) {
    if (text && fragment.start > end)
      text += OMISSION
    text += fragment.text.slice(Math.max(0, end - fragment.start))
    end = Math.max(end, fragment.start + fragment.text.length)
  }
  return text
}

export function diffSelectionRuns(container: Element, ranges: readonly Range[], hasFileCoordinates: boolean): DiffSelectionRun[] {
  const rows = selectedDiffRows(container, ranges)
  const hasDeletions = rows.some(row => row.marker === '-')
  const hasAdditions = rows.some(row => row.marker === '+')
  const patch = hasDeletions && hasAdditions
  const beforeChange = !hasAdditions && (hasDeletions || rows.every(row => row.pane === 'before'))
  const numberOf = (row: SelectedDiffRow) => beforeChange ? row.beforeLine : row.afterLine

  const result: DiffSelectionRun[] = []
  let text: string[] = []
  let start: number | undefined
  let firstOld: number | undefined
  let lastOld: number | undefined
  let firstNew: number | undefined
  let lastNew: number | undefined
  let previous: SelectedDiffRow | undefined
  const flush = () => {
    if (text.length === 0)
      return
    const end = previous && numberOf(previous)
    const singleLines = hasFileCoordinates && !patch && start !== undefined && end !== undefined
      ? { startLine: start, endLine: end }
      : undefined
    const oldLines = hasFileCoordinates && (patch || beforeChange) && firstOld !== undefined && lastOld !== undefined
      ? { startLine: firstOld, endLine: lastOld }
      : undefined
    const newLines = hasFileCoordinates && (patch || !beforeChange) && firstNew !== undefined && lastNew !== undefined
      ? { startLine: firstNew, endLine: lastNew }
      : undefined
    result.push({
      text: text.join('\n'),
      ...(beforeChange
        ? { beforeChange }
        : {}),
      ...(patch
        ? { patch }
        : {}),
      ...(singleLines
        ? { lines: singleLines }
        : {}),
      ...(oldLines
        ? { oldLines }
        : {}),
      ...(newLines
        ? { newLines }
        : {}),
    })
    text = []
    start = undefined
    firstOld = undefined
    lastOld = undefined
    firstNew = undefined
    lastNew = undefined
  }

  for (const row of rows) {
    const number = numberOf(row)
    const previousNumber = previous && numberOf(previous)
    const hasGap = patch
      ? row.order !== undefined && previous?.order !== undefined && row.order > previous.order + 1
      : number !== undefined && previousNumber !== undefined && number !== previousNumber + 1
    if (hasGap)
      flush()
    if (text.length === 0)
      start = number
    if (row.beforeLine !== undefined) {
      if (firstOld === undefined)
        firstOld = row.beforeLine
      lastOld = row.beforeLine
    }
    if (row.afterLine !== undefined) {
      if (firstNew === undefined)
        firstNew = row.afterLine
      lastNew = row.afterLine
    }
    // A selection from the left half of a split diff to a higher row in the right half leaves text out between two rows.
    const isFirst = text.length === 0
    if (!isFirst && previous && !previous.fragments.some(fragment => fragment.reachesEnd))
      text.push(text.pop() + OMISSION)
    const startsLate = !isFirst && row.fragments.every(fragment => fragment.start > 0)
    text.push((patch ? row.marker : '') + (startsLate ? OMISSION : '') + rowText(row))
    previous = row
  }
  flush()
  return result
}
