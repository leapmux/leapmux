import type { FileDiffMetadata } from '@pierre/diffs'
import type { PlainDiffSource, StructuredHunksToFileDiffParams } from './pierreDiffMetadata'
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

  const pushContextRow = (delIndex: number, delNum: number, addIndex: number, addNum: number): void => {
    const after = makeLineSlot(source.readAdditionLine(addIndex), addNum, 'context')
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
    addStartIndex: number,
    addStartNum: number,
    edge: { first: boolean, last: boolean },
  ): void => {
    if (count <= 0)
      return
    if (!source.isPartial && count <= PIERRE_COLLAPSED_CONTEXT_THRESHOLD) {
      for (let k = 0; k < count; k++)
        pushContextRow(delStartIndex + k, delStartNum + k, addStartIndex + k, addStartNum + k)
    }
    else {
      pushSeparator(count, edge.first, edge.last)
      nextUnifiedIndex += count
    }
  }

  let endDelIndex = 0
  let endAddIndex = 0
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
      addIndex - hunk.collapsedBefore,
      addNum - hunk.collapsedBefore,
      { first: hunkIndex === 0, last: false },
    )

    for (let blockIndex = 0; blockIndex < hunk.hunkContent.length; blockIndex++) {
      const block = hunk.hunkContent[blockIndex]!
      const isLastBlock = blockIndex === hunk.hunkContent.length - 1

      if (block.type === 'context') {
        for (let i = 0; i < block.lines; i++)
          pushContextRow(delIndex + i, delNum + i, addIndex + i, addNum + i)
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
    endAddIndex = addIndex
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
    pushCollapsedGap(trailing, endDelIndex, endDelNum, endAddIndex, endAddNum, { first: false, last: true })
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
    buildPlainDiffSourceFromHunks(params, PIERRE_COLLAPSED_CONTEXT_THRESHOLD),
    view,
    options,
  )
}
