import type { FileDiffMetadata } from '@pierre/diffs'
import type { PlainDiffSource, StructuredHunksToFileDiffParams } from './pierreDiffMetadata'
import type { PierreDiffLine } from '~/lib/pierreSurface'
import { stripAnsiPrefix } from '~/lib/ansiControls'
import {
  formatPierrePlainLine,
  PIERRE_COLLAPSED_CONTEXT_THRESHOLD,
  PIERRE_TOKENIZE_MAX_LINE_LENGTH,
} from '~/lib/pierreConstants'
import {
  buildPlainDiffSourceFromHunks,
  getHunkSideEndBoundary,
  getHunkSideStartBoundary,
} from './pierreDiffMetadata'

export type PlainDiffLineKind = 'context' | 'addition' | 'deletion'

export interface PlainDiffLineSlot {
  kind: 'line'
  lineNumber: string
  alternateLineNumber?: string
  unifiedIndex: number
  lineKind: PlainDiffLineKind
  text: string
  cut: boolean
}

export interface PlainDiffNoNewlineSlot {
  kind: 'no-newline'
  lineKind: PlainDiffLineKind
}

export interface PlainDiffBufferSlot {
  kind: 'buffer'
}

export type PlainDiffSlot = PlainDiffLineSlot | PlainDiffNoNewlineSlot | PlainDiffBufferSlot

export type PlainDiffUnifiedSlot = PlainDiffLineSlot | PlainDiffNoNewlineSlot

export interface PlainDiffSeparatorItem {
  kind: 'separator'
  count: number
  first: boolean
  last: boolean
}

export type PlainDiffUnifiedItem
  = | PlainDiffSeparatorItem
    | { kind: 'row', slot: PlainDiffUnifiedSlot }

export type PlainDiffSplitItem
  = | PlainDiffSeparatorItem
    | { kind: 'row', left: PlainDiffSlot, right: PlainDiffSlot }

export type PlainDiffLayout
  = | { mode: 'unified', items: PlainDiffUnifiedItem[], lineNumWidth: string }
    | { mode: 'split', items: PlainDiffSplitItem[], lineNumWidth: string }

export interface PlainDiffLayoutOptions {
  /** Truncate lines at `PIERRE_TOKENIZE_MAX_LINE_LENGTH` (default `true`). Set `false` when Pierre is permanently unavailable. */
  cutLongLines?: boolean
  /** The lines that must show. A collapsed gap that holds one opens, as `FileDiff.revealLine` of Pierre opens it. */
  revealLines?: readonly PierreDiffLine[] | undefined
}

/** How many more lines of a collapsed gap show after each step that opens it. */
export const GAP_EXPAND_STEP = 10

/**
 * How many lines of a collapsed gap of `count` lines show at its start and at its end, so that the line at each of
 * `offsets` shows. The gap opens from its closer end, and from its start only when it ends the file.
 */
function openedGapEnds(count: number, offsets: readonly number[], endsFile: boolean): { fromStart: number, fromEnd: number } {
  if (count <= PIERRE_COLLAPSED_CONTEXT_THRESHOLD)
    return { fromStart: count, fromEnd: 0 }
  let fromStart = 0
  let fromEnd = 0
  for (const offset of offsets) {
    if (offset < fromStart || offset >= count - fromEnd)
      continue
    const startDistance = offset - fromStart + 1
    const endDistance = count - fromEnd - offset
    if (endsFile || startDistance <= endDistance)
      fromStart += startDistance + GAP_EXPAND_STEP
    else
      fromEnd += endDistance + GAP_EXPAND_STEP
  }
  return fromStart + fromEnd >= count
    ? { fromStart: count, fromEnd: 0 }
    : { fromStart, fromEnd }
}

function stripTrailingLf(raw: string): string {
  return raw.endsWith('\n')
    ? raw.slice(0, -1)
    : raw
}

function projectDiffToPlainLayout(
  source: PlainDiffSource,
  view: 'unified' | 'split',
  options?: PlainDiffLayoutOptions,
): PlainDiffLayout {
  const isSplit = view === 'split' && source.type !== 'deleted' && source.type !== 'new'
  const lineLimit = options?.cutLongLines === false
    ? Number.POSITIVE_INFINITY
    : PIERRE_TOKENIZE_MAX_LINE_LENGTH
  const stripPrefix = source.isAnsi
    ? stripAnsiPrefix
    : undefined

  const lastHunk = source.hunks.at(-1)
  const hunkTotal = lastHunk === undefined
    ? 0
    : Math.max(
        getHunkSideEndBoundary(lastHunk.additionStart, lastHunk.additionCount),
        getHunkSideEndBoundary(lastHunk.deletionStart, lastHunk.deletionCount),
      )
  const totalLines = Math.max(hunkTotal, source.totalAdditionLines, source.totalDeletionLines)
  const lineNumWidth = `${String(totalLines).length}ch`

  const formatLine = (raw: string): { text: string, cut: boolean } =>
    formatPierrePlainLine(stripTrailingLf(raw), lineLimit, stripPrefix)

  let nextUnifiedIndex = 0
  const makeLineSlot = (
    raw: string,
    lineNumber: number,
    lineKind: PlainDiffLineKind,
    unifiedIndex = nextUnifiedIndex++,
  ): PlainDiffLineSlot => {
    const { text, cut } = formatLine(raw)
    return {
      kind: 'line',
      lineNumber: String(lineNumber),
      unifiedIndex,
      lineKind,
      text,
      cut,
    }
  }

  const unifiedItems: PlainDiffUnifiedItem[] = []
  const splitItems: PlainDiffSplitItem[] = []

  const pushSeparator = (count: number, first: boolean, last: boolean): void => {
    const sep: PlainDiffSeparatorItem = {
      kind: 'separator',
      count,
      first,
      last,
    }
    if (isSplit)
      splitItems.push(sep)
    else
      unifiedItems.push(sep)
  }

  const pushContextRow = (raw: string, delNum: number, addNum: number): void => {
    const after = makeLineSlot(raw, addNum, 'context')
    const alternateLineNumber = String(delNum)
    if (isSplit) {
      splitItems.push({
        kind: 'row',
        left: {
          ...after,
          lineNumber: alternateLineNumber,
          alternateLineNumber: after.lineNumber,
        },
        right: {
          ...after,
          alternateLineNumber,
        },
      })
    }
    else {
      unifiedItems.push({
        kind: 'row',
        slot: {
          ...after,
          alternateLineNumber,
        },
      })
    }
  }

  const pushCollapsedGap = (
    count: number,
    delStartIndex: number,
    delStartNum: number,
    addStartNum: number,
    edge: { first: boolean, last: boolean },
  ): void => {
    if (count <= 0)
      return
    const offsets = (options?.revealLines ?? [])
      .map(({ side, lineNumber }) => lineNumber - (side === 'deletions' ? delStartNum : addStartNum))
      .filter(offset => offset >= 0 && offset < count)
    // Nobody knows the lines of a gap in a partial diff.
    const { fromStart, fromEnd } = source.isPartial
      ? { fromStart: 0, fromEnd: 0 }
      : openedGapEnds(count, offsets, edge.last)
    const pushRows = (from: number, until: number) => {
      for (let k = from; k < until; k++)
        pushContextRow(source.readDeletionLine(delStartIndex + k), delStartNum + k, addStartNum + k)
    }
    pushRows(0, fromStart)
    const collapsed = count - fromStart - fromEnd
    if (collapsed > 0) {
      pushSeparator(collapsed, edge.first, edge.last)
      nextUnifiedIndex += collapsed
    }
    pushRows(count - fromEnd, count)
  }

  let endDelIndex = 0
  let endDelNum = 1
  let endAddNum = 1

  for (let hunkIndex = 0; hunkIndex < source.hunks.length; hunkIndex++) {
    const hunk = source.hunks[hunkIndex]!
    const delBoundary = getHunkSideStartBoundary(hunk.deletionStart, hunk.deletionCount)
    const addBoundary = getHunkSideStartBoundary(hunk.additionStart, hunk.additionCount)
    let delIndex = !source.isPartial && hunk.deletionCount === 0
      ? delBoundary
      : hunk.deletionLineIndex
    let addIndex = !source.isPartial && hunk.additionCount === 0
      ? addBoundary
      : hunk.additionLineIndex
    let delNum = delBoundary + 1
    let addNum = addBoundary + 1

    pushCollapsedGap(
      hunk.collapsedBefore,
      delIndex - hunk.collapsedBefore,
      delNum - hunk.collapsedBefore,
      addNum - hunk.collapsedBefore,
      { first: hunkIndex === 0, last: false },
    )

    for (let blockIndex = 0; blockIndex < hunk.hunkContent.length; blockIndex++) {
      const block = hunk.hunkContent[blockIndex]!
      const isLastBlock = blockIndex === hunk.hunkContent.length - 1

      if (block.type === 'context') {
        for (let i = 0; i < block.lines; i++)
          pushContextRow(source.readAdditionLine(addIndex + i), delNum + i, addNum + i)
        delIndex += block.lines
        addIndex += block.lines
        delNum += block.lines
        addNum += block.lines

        if (isLastBlock && (hunk.noEOFCRDeletions || hunk.noEOFCRAdditions)) {
          if (isSplit) {
            splitItems.push({
              kind: 'row',
              left: hunk.noEOFCRDeletions
                ? { kind: 'no-newline', lineKind: 'context' }
                : { kind: 'buffer' },
              right: hunk.noEOFCRAdditions
                ? { kind: 'no-newline', lineKind: 'context' }
                : { kind: 'buffer' },
            })
          }
          else {
            unifiedItems.push({
              kind: 'row',
              slot: { kind: 'no-newline', lineKind: 'context' },
            })
          }
        }
      }
      else {
        if (!isSplit) {
          for (let i = 0; i < block.deletions; i++) {
            unifiedItems.push({
              kind: 'row',
              slot: makeLineSlot(source.readDeletionLine(delIndex + i), delNum + i, 'deletion'),
            })
          }
          if (isLastBlock && block.deletions > 0 && hunk.noEOFCRDeletions) {
            unifiedItems.push({
              kind: 'row',
              slot: { kind: 'no-newline', lineKind: 'deletion' },
            })
          }

          for (let i = 0; i < block.additions; i++) {
            unifiedItems.push({
              kind: 'row',
              slot: makeLineSlot(source.readAdditionLine(addIndex + i), addNum + i, 'addition'),
            })
          }
          if (isLastBlock && block.additions > 0 && hunk.noEOFCRAdditions) {
            unifiedItems.push({
              kind: 'row',
              slot: { kind: 'no-newline', lineKind: 'addition' },
            })
          }
        }
        else {
          const rows = Math.max(block.deletions, block.additions)
          const firstDeletion = nextUnifiedIndex
          const firstAddition = firstDeletion + block.deletions
          nextUnifiedIndex = firstAddition + block.additions
          for (let i = 0; i < rows; i++) {
            splitItems.push({
              kind: 'row',
              left: i < block.deletions
                ? makeLineSlot(source.readDeletionLine(delIndex + i), delNum + i, 'deletion', firstDeletion + i)
                : { kind: 'buffer' },
              right: i < block.additions
                ? makeLineSlot(source.readAdditionLine(addIndex + i), addNum + i, 'addition', firstAddition + i)
                : { kind: 'buffer' },
            })
          }
          if (isLastBlock && (hunk.noEOFCRDeletions || hunk.noEOFCRAdditions)) {
            splitItems.push({
              kind: 'row',
              left: hunk.noEOFCRDeletions
                ? { kind: 'no-newline', lineKind: 'deletion' }
                : { kind: 'buffer' },
              right: hunk.noEOFCRAdditions
                ? { kind: 'no-newline', lineKind: 'addition' }
                : { kind: 'buffer' },
            })
          }
        }
        delIndex += block.deletions
        delNum += block.deletions
        addIndex += block.additions
        addNum += block.additions
      }
    }

    endDelIndex = delIndex
    endDelNum = delNum
    endAddNum = addNum
  }

  if (
    !source.isPartial
    && lastHunk !== undefined
    && source.totalAdditionLines > 0
    && source.totalDeletionLines > 0
  ) {
    const addRemaining = source.totalAdditionLines - getHunkSideEndBoundary(lastHunk.additionStart, lastHunk.additionCount)
    const delRemaining = source.totalDeletionLines - getHunkSideEndBoundary(lastHunk.deletionStart, lastHunk.deletionCount)
    const trailing = addRemaining > 0 && delRemaining > 0 && addRemaining === delRemaining
      ? addRemaining
      : 0
    pushCollapsedGap(trailing, endDelIndex, endDelNum, endAddNum, { first: false, last: true })
  }

  return isSplit
    ? { mode: 'split', items: splitItems, lineNumWidth }
    : { mode: 'unified', items: unifiedItems, lineNumWidth }
}

/**
 * Project a `@pierre/diffs` `FileDiffMetadata` into plain light-DOM rows using
 * the exact same column, gutter-width, 1-line gap expansion, `noEOFCR`, and
 * long-line cut rules as Pierre's `DiffLayout`, so `PlainDiffBody` and
 * `PierreDiffBody` share one source of truth and identical dimensions.
 */
export function buildPlainDiffLayout(
  fileDiff: FileDiffMetadata,
  view: 'unified' | 'split',
  options?: PlainDiffLayoutOptions,
): PlainDiffLayout {
  return projectDiffToPlainLayout(
    {
      type: fileDiff.type,
      isPartial: fileDiff.isPartial,
      isAnsi: fileDiff.lang === 'ansi',
      hunks: fileDiff.hunks,
      totalDeletionLines: fileDiff.deletionLines.length,
      totalAdditionLines: fileDiff.additionLines.length,
      readDeletionLine: index => fileDiff.deletionLines[index] ?? '',
      readAdditionLine: index => fileDiff.additionLines[index] ?? '',
    },
    view,
    options,
  )
}

/**
 * Project raw `StructuredPatchHunk[]` into a `PlainDiffLayout` without cloning
 * collapsed unchanged lines or computing full-file `FileDiffMetadata` cache keys.
 * Used during `premeasureMode` and when Pierre is not active.
 */
export function buildPlainDiffLayoutFromHunks(
  params: StructuredHunksToFileDiffParams,
  view: 'unified' | 'split',
  options?: PlainDiffLayoutOptions,
): PlainDiffLayout {
  return projectDiffToPlainLayout(
    buildPlainDiffSourceFromHunks(params),
    view,
    options,
  )
}
