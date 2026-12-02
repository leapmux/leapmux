import type {
  ChangeContent,
  ContextContent,
  FileDiffMetadata,
  Hunk,
  SupportedLanguages,
} from '@pierre/diffs'
import type { Lang } from '@pierre/highlights/core'
import type { DiffOriginalContext, StructuredPatchHunk } from './diffTypes'
import type { PierreDiffMetadata } from '~/lib/pierreSurface'
import { sanitizePierreLine } from '~/lib/pierreConstants'
import { dualFnv1a32 } from '~/lib/stringDigest'

export interface NormalizedPlainHunk {
  deletionStart: number
  deletionCount: number
  additionStart: number
  additionCount: number
  collapsedBefore: number
  lines: readonly string[]
}

export interface PlainDiffGapLayout {
  hunks: NormalizedPlainHunk[]
  trailingCollapsed: number
}

/**
 * Normalize hunks and compute collapsed unmodified-line separator counts
 * (leading, inter-hunk, and trailing) using the same boundary rules as
 * {@link structuredHunksToFileDiffMetadata}, so `PlainDiffBody` matches Pierre's
 * gap structure in premeasure and fallback modes.
 */
export function computePlainDiffGapLayout(
  hunks: readonly StructuredPatchHunk[],
  originalFile: string | DiffOriginalContext | undefined,
  truncated: boolean,
): PlainDiffGapLayout {
  const normalized = normalizeHunks(hunks)
  const orig = normalizeOriginalFile(originalFile)
  const canUseFull = canUseFullOriginalFile(normalized, orig)

  let lastHunkEnd = 0
  const built: NormalizedPlainHunk[] = normalized.map((hunk) => {
    const collapsedBefore = Math.max(
      getHunkSideStartBoundary(hunk.additionStart, hunk.additionCount) - lastHunkEnd,
      0,
    )
    lastHunkEnd = getHunkSideEndBoundary(hunk.additionStart, hunk.additionCount)
    return {
      ...hunk,
      collapsedBefore,
    }
  })

  let trailingCollapsed = 0
  if (canUseFull && !truncated && normalized.length > 0) {
    const lastHunk = normalized[normalized.length - 1]!
    const lastOldEnd = getHunkSideEndBoundary(lastHunk.deletionStart, lastHunk.deletionCount)
    trailingCollapsed = Math.max(orig.lines.length - lastOldEnd, 0)
  }

  return {
    hunks: built,
    trailingCollapsed,
  }
}

export interface StructuredHunksToFileDiffParams {
  hunks: readonly StructuredPatchHunk[]
  unpairedChanges?: boolean
  truncated: boolean
  filePath?: string
  originalFile?: string | DiffOriginalContext
  resolvedLang?: Lang
}

interface NormalizedOriginalContext {
  startLineNumber: number
  lines: readonly string[]
  hasNoTrailingNewline: boolean
}

interface NormalizedHunk {
  deletionStart: number
  deletionCount: number
  additionStart: number
  additionCount: number
  lines: readonly string[]
}

/** Matches `@pierre/diffs`'s `getHunkSideStartBoundary`. */
function getHunkSideStartBoundary(start: number, count: number): number {
  return start - (count === 0
    ? 0
    : 1)
}

/** Matches `@pierre/diffs`'s `getHunkSideEndBoundary`. */
function getHunkSideEndBoundary(start: number, count: number): number {
  return getHunkSideStartBoundary(start, count) + count
}

function normalizeOriginalFile(
  originalFile: string | DiffOriginalContext | undefined,
): NormalizedOriginalContext | undefined {
  if (originalFile === undefined)
    return undefined
  if (typeof originalFile === 'string') {
    if (originalFile === '') {
      return {
        startLineNumber: 1,
        lines: [],
        hasNoTrailingNewline: false,
      }
    }
    const hasTrailingNewline = originalFile.endsWith('\n')
    const trimmed = hasTrailingNewline
      ? originalFile.slice(0, -1)
      : originalFile
    return {
      startLineNumber: 1,
      lines: trimmed.split('\n'),
      hasNoTrailingNewline: !hasTrailingNewline,
    }
  }
  return {
    startLineNumber: originalFile.startLineNumber,
    lines: originalFile.lines,
    hasNoTrailingNewline: false,
  }
}

function normalizeHunks(hunks: readonly StructuredPatchHunk[]): NormalizedHunk[] {
  return hunks.map((hunk, hunkIndex) => {
    let deletionCount = 0
    let additionCount = 0
    const filteredLines: string[] = []
    for (const line of hunk.lines) {
      const prefix = line[0]
      if (prefix === ' ') {
        deletionCount++
        additionCount++
        filteredLines.push(line)
      }
      else if (prefix === '-') {
        deletionCount++
        filteredLines.push(line)
      }
      else if (prefix === '+') {
        additionCount++
        filteredLines.push(line)
      }
    }

    let deletionStart = hunk.oldStart
    let additionStart = hunk.newStart
    // `replacedWholeHunks` emits `oldStart: 1, newStart: 1` for newly created
    // or deleted files. Normalize the empty side to `0` ONLY on that exact
    // shape so zero-context edits after line 1 (e.g. `@@ -2,1 +1,0 @@` or
    // `@@ -1,0 +2,1 @@`) stay untouched.
    if (hunkIndex === 0 && hunk.oldStart === 1 && hunk.newStart === 1) {
      if (deletionCount === 0)
        deletionStart = 0
      if (additionCount === 0)
        additionStart = 0
    }

    return {
      deletionStart,
      deletionCount,
      additionStart,
      additionCount,
      lines: filteredLines,
    }
  })
}

/**
 * Verify that `orig` aligns with every hunk under Pierre's boundary arithmetic
 * before allowing `isPartial: false` (expandable context gaps). Any mismatch
 * falls back to `isPartial: true` so Pierre never throws a trailing context
 * mismatch error.
 */
function canUseFullOriginalFile(
  hunks: readonly NormalizedHunk[],
  orig: NormalizedOriginalContext | undefined,
): orig is NormalizedOriginalContext {
  if (orig === undefined || orig.startLineNumber !== 1 || hunks.length === 0)
    return false

  let prevOldEnd = 0
  let prevNewEnd = 0
  for (const hunk of hunks) {
    const oldStartB = getHunkSideStartBoundary(hunk.deletionStart, hunk.deletionCount)
    const newStartB = getHunkSideStartBoundary(hunk.additionStart, hunk.additionCount)
    const oldEndB = getHunkSideEndBoundary(hunk.deletionStart, hunk.deletionCount)
    const newEndB = getHunkSideEndBoundary(hunk.additionStart, hunk.additionCount)

    if (oldStartB < prevOldEnd || newStartB < prevNewEnd)
      return false
    if (oldStartB - prevOldEnd !== newStartB - prevNewEnd)
      return false
    if (oldEndB > orig.lines.length)
      return false

    prevOldEnd = oldEndB
    prevNewEnd = newEndB
  }

  return true
}

function formatLine(text: string, stripFinalNewline: boolean): string {
  const sanitized = sanitizePierreLine(text)
  return stripFinalNewline
    ? sanitized
    : `${sanitized}\n`
}

function ensureChangeContent(
  hunkContent: Array<ContextContent | ChangeContent>,
  currentContent: ContextContent | ChangeContent | undefined,
  deletionLineIndex: number,
  additionLineIndex: number,
  startNewBlock: boolean,
): ChangeContent {
  if (currentContent === undefined || currentContent.type !== 'change' || startNewBlock) {
    const next: ChangeContent = {
      type: 'change',
      deletions: 0,
      deletionLineIndex,
      additions: 0,
      additionLineIndex,
    }
    hunkContent.push(next)
    return next
  }
  return currentContent
}

function computeCacheKey(
  name: string,
  lang: string,
  isPartial: boolean,
  unpairedChanges: boolean,
  hunks: readonly Hunk[],
  deletionLines: readonly string[],
  additionLines: readonly string[],
): string {
  const hunkSig = hunks.map(h =>
    `${h.deletionStart},${h.deletionCount}:${h.additionStart},${h.additionCount}:${h.collapsedBefore}:${h.hunkContent.map(c => c.type === 'context'
      ? `c${c.lines}`
      : `x${c.deletions}/${c.additions}`).join('.')}`,
  ).join('|')
  const delContent = deletionLines.map(l => `${l.length}:${l}`).join('')
  const addContent = additionLines.map(l => `${l.length}:${l}`).join('')
  const delHash = dualFnv1a32(delContent)
  const addHash = dualFnv1a32(addContent)
  const payload = [
    name,
    lang,
    isPartial ? '1' : '0',
    unpairedChanges ? '1' : '0',
    hunkSig,
    String(deletionLines.length),
    delHash,
    String(delContent.length),
    String(additionLines.length),
    addHash,
    String(addContent.length),
  ].join('\0')
  return `lm-diff:${dualFnv1a32(payload)}:${delHash}:${addHash}`
}

/**
 * Convert LeapMux's `StructuredPatchHunk[]` + optional `originalFile` into a
 * `@pierre/diffs` `FileDiffMetadata` object suitable for `FileDiff`.
 */
export function structuredHunksToFileDiffMetadata(
  params: StructuredHunksToFileDiffParams,
): PierreDiffMetadata {
  const name = params.filePath ?? 'file'
  const lang = (params.resolvedLang ?? 'text') as SupportedLanguages
  const normalizedHunks = normalizeHunks(params.hunks)
  const orig = normalizeOriginalFile(params.originalFile)
  const isPartial = !canUseFullOriginalFile(normalizedHunks, orig)
  // Emit deletions and additions as separate unpaired ChangeContent blocks for
  // whole replacements and ANSI `.log` diffs so Pierre skips `word-alt` pairing
  // and inline mark alignment.
  const keepChangesUnpaired = params.unpairedChanges === true || params.resolvedLang === 'ansi'

  const deletionLines: string[] = []
  const additionLines: string[] = []
  const builtHunks: Hunk[] = []

  let prevOldEnd = 0
  let lastHunkEnd = 0
  let splitLineCount = 0
  let unifiedLineCount = 0

  for (let hunkIndex = 0; hunkIndex < normalizedHunks.length; hunkIndex++) {
    const hunk = normalizedHunks[hunkIndex]!
    const isLastHunk = hunkIndex === normalizedHunks.length - 1
    const oldStartB = getHunkSideStartBoundary(hunk.deletionStart, hunk.deletionCount)
    const oldEndB = getHunkSideEndBoundary(hunk.deletionStart, hunk.deletionCount)

    if (!isPartial && orig !== undefined) {
      for (let i = prevOldEnd; i < oldStartB; i++) {
        const lineText = formatLine(orig.lines[i] ?? '', false)
        deletionLines.push(lineText)
        additionLines.push(lineText)
      }
      prevOldEnd = oldEndB
    }

    const hunkDeletionLineIndex = deletionLines.length
    const hunkAdditionLineIndex = additionLines.length
    const hunkContent: Array<ContextContent | ChangeContent> = []
    let currentContent: ContextContent | ChangeContent | undefined
    let hunkDeletionOnlyLines = 0
    let hunkAdditionOnlyLines = 0
    let noEOFCRDeletions = false
    let noEOFCRAdditions = false

    const hunkReachesOrigEof = !isPartial
      && !params.truncated
      && orig !== undefined
      && isLastHunk
      && orig.hasNoTrailingNewline
      && oldEndB === orig.lines.length

    for (let lineIdx = 0; lineIdx < hunk.lines.length; lineIdx++) {
      const rawLine = hunk.lines[lineIdx]!
      const prefix = rawLine[0]
      const body = rawLine.slice(1)
      const isLastLineInHunk = lineIdx === hunk.lines.length - 1

      if (prefix === ' ') {
        const stripDeletionEof = hunkReachesOrigEof && deletionLines.length + 1 === orig.lines.length
        const stripAdditionEof = stripDeletionEof && isLastLineInHunk
        if (stripDeletionEof)
          noEOFCRDeletions = true
        if (stripAdditionEof)
          noEOFCRAdditions = true
        if (currentContent === undefined || currentContent.type !== 'context') {
          currentContent = {
            type: 'context',
            lines: 0,
            deletionLineIndex: deletionLines.length,
            additionLineIndex: additionLines.length,
          }
          hunkContent.push(currentContent)
        }
        deletionLines.push(formatLine(body, stripDeletionEof))
        additionLines.push(formatLine(body, stripAdditionEof))
        currentContent.lines++
      }
      else if (prefix === '-') {
        const isLastDeletionAtEof = hunkReachesOrigEof
          && deletionLines.length + 1 === orig.lines.length
        if (isLastDeletionAtEof)
          noEOFCRDeletions = true
        const change = ensureChangeContent(
          hunkContent,
          currentContent,
          deletionLines.length,
          additionLines.length,
          keepChangesUnpaired && currentContent?.type === 'change' && currentContent.additions > 0,
        )
        currentContent = change
        deletionLines.push(formatLine(body, isLastDeletionAtEof))
        change.deletions++
        hunkDeletionOnlyLines++
      }
      else if (prefix === '+') {
        const change = ensureChangeContent(
          hunkContent,
          currentContent,
          deletionLines.length,
          additionLines.length,
          keepChangesUnpaired && currentContent?.type === 'change' && currentContent.deletions > 0,
        )
        currentContent = change
        additionLines.push(formatLine(body, false))
        change.additions++
        hunkAdditionOnlyLines++
      }
    }

    let hunkSplitCount = 0
    let hunkUnifiedCount = 0
    for (const content of hunkContent) {
      if (content.type === 'context') {
        hunkSplitCount += content.lines
        hunkUnifiedCount += content.lines
      }
      else {
        hunkSplitCount += Math.max(content.additions, content.deletions)
        hunkUnifiedCount += content.deletions + content.additions
      }
    }

    const collapsedBefore = Math.max(
      getHunkSideStartBoundary(hunk.additionStart, hunk.additionCount) - lastHunkEnd,
      0,
    )
    lastHunkEnd = getHunkSideEndBoundary(hunk.additionStart, hunk.additionCount)

    const splitLineStart = splitLineCount + collapsedBefore
    const unifiedLineStart = unifiedLineCount + collapsedBefore
    splitLineCount += collapsedBefore + hunkSplitCount
    unifiedLineCount += collapsedBefore + hunkUnifiedCount

    builtHunks.push({
      collapsedBefore,
      additionStart: hunk.additionStart,
      additionCount: hunk.additionCount,
      additionLines: hunkAdditionOnlyLines,
      additionLineIndex: hunkAdditionLineIndex,
      deletionStart: hunk.deletionStart,
      deletionCount: hunk.deletionCount,
      deletionLines: hunkDeletionOnlyLines,
      deletionLineIndex: hunkDeletionLineIndex,
      hunkContent,
      hunkSpecs: `@@ -${hunk.deletionStart},${hunk.deletionCount} +${hunk.additionStart},${hunk.additionCount} @@`,
      splitLineStart,
      splitLineCount: hunkSplitCount,
      unifiedLineStart,
      unifiedLineCount: hunkUnifiedCount,
      noEOFCRDeletions,
      noEOFCRAdditions,
    })
  }

  // Truncated diffs keep pre-cut gaps expandable while omitting trailing lines
  // past the cut so Pierre renders no misleading trailing expand separator.
  if (!isPartial && !params.truncated && orig !== undefined) {
    for (let i = prevOldEnd; i < orig.lines.length; i++) {
      const stripEof = orig.hasNoTrailingNewline && i === orig.lines.length - 1
      const lineText = formatLine(orig.lines[i] ?? '', stripEof)
      deletionLines.push(lineText)
      additionLines.push(lineText)
    }
    if (builtHunks.length > 0 && additionLines.length > 0 && deletionLines.length > 0) {
      const lastHunk = builtHunks[builtHunks.length - 1]!
      const collapsedAfter = Math.max(
        additionLines.length - getHunkSideEndBoundary(lastHunk.additionStart, lastHunk.additionCount),
        0,
      )
      splitLineCount += collapsedAfter
      unifiedLineCount += collapsedAfter
    }
  }

  let deletionCharacterCount = 0
  for (const line of deletionLines)
    deletionCharacterCount += line.length
  let additionCharacterCount = 0
  for (const line of additionLines)
    additionCharacterCount += line.length

  const type: FileDiffMetadata['type']
    = deletionLines.length === 0 && additionLines.length > 0
      ? 'new'
      : deletionLines.length > 0 && additionLines.length === 0
        ? 'deleted'
        : 'change'

  const cacheKey = computeCacheKey(
    name,
    lang,
    isPartial,
    keepChangesUnpaired,
    builtHunks,
    deletionLines,
    additionLines,
  )

  return {
    name,
    type,
    lang,
    cacheKey,
    deletionLines,
    additionLines,
    deletionCharacterCount,
    additionCharacterCount,
    hunks: builtHunks,
    splitLineCount,
    unifiedLineCount,
    isPartial,
  }
}
