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

export interface PlainDiffSourceHunk {
  collapsedBefore: number
  additionStart: number
  additionCount: number
  additionLineIndex: number
  deletionStart: number
  deletionCount: number
  deletionLineIndex: number
  hunkContent: readonly (ContextContent | ChangeContent)[]
  noEOFCRDeletions: boolean
  noEOFCRAdditions: boolean
}

export interface PlainDiffSource {
  type: FileDiffMetadata['type']
  isPartial: boolean
  isAnsi: boolean
  hunks: readonly PlainDiffSourceHunk[]
  totalDeletionLines: number
  totalAdditionLines: number
  readDeletionLine: (index: number) => string
  readAdditionLine: (index: number) => string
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
export function getHunkSideStartBoundary(start: number, count: number): number {
  return start - (count === 0
    ? 0
    : 1)
}

/** Matches `@pierre/diffs`'s `getHunkSideEndBoundary`. */
export function getHunkSideEndBoundary(start: number, count: number): number {
  return getHunkSideStartBoundary(start, count) + count
}

function classifyDiffType(
  totalDeletionLines: number,
  totalAdditionLines: number,
): FileDiffMetadata['type'] {
  if (totalDeletionLines === 0 && totalAdditionLines > 0)
    return 'new'
  if (totalDeletionLines > 0 && totalAdditionLines === 0)
    return 'deleted'
  return 'change'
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
interface ParsedHunkLinesResult {
  hunkContent: Array<ContextContent | ChangeContent>
  delCursor: number
  addCursor: number
  hunkDeletionOnlyLines: number
  hunkAdditionOnlyLines: number
  noEOFCRDeletions: boolean
  noEOFCRAdditions: boolean
}

function parseHunkLines(params: {
  hunk: NormalizedHunk
  hunkReachesOrigEof: boolean
  origLineCount: number
  keepChangesUnpaired: boolean
  delStart: number
  addStart: number
  onContext: (delIndex: number, addIndex: number, body: string, stripDeletionEof: boolean, stripAdditionEof: boolean) => void
  onDeletion: (delIndex: number, body: string, stripEof: boolean) => void
  onAddition: (addIndex: number, body: string) => void
}): ParsedHunkLinesResult {
  const { hunk, hunkReachesOrigEof, origLineCount, keepChangesUnpaired } = params
  let delCursor = params.delStart
  let addCursor = params.addStart
  const hunkContent: Array<ContextContent | ChangeContent> = []
  let currentContent: ContextContent | ChangeContent | undefined
  let hunkDeletionOnlyLines = 0
  let hunkAdditionOnlyLines = 0
  let noEOFCRDeletions = false
  let noEOFCRAdditions = false

  for (let lineIdx = 0; lineIdx < hunk.lines.length; lineIdx++) {
    const rawLine = hunk.lines[lineIdx]!
    const prefix = rawLine[0]
    const body = sanitizePierreLine(rawLine.slice(1))
    const isLastLineInHunk = lineIdx === hunk.lines.length - 1

    if (prefix === ' ') {
      const stripDeletionEof = hunkReachesOrigEof && delCursor + 1 === origLineCount
      const stripAdditionEof = stripDeletionEof && isLastLineInHunk
      if (stripDeletionEof)
        noEOFCRDeletions = true
      if (stripAdditionEof)
        noEOFCRAdditions = true
      if (currentContent === undefined || currentContent.type !== 'context') {
        currentContent = {
          type: 'context',
          lines: 0,
          deletionLineIndex: delCursor,
          additionLineIndex: addCursor,
        }
        hunkContent.push(currentContent)
      }
      params.onContext(delCursor, addCursor, body, stripDeletionEof, stripAdditionEof)
      delCursor++
      addCursor++
      currentContent.lines++
    }
    else if (prefix === '-') {
      const isLastDeletionAtEof = hunkReachesOrigEof && delCursor + 1 === origLineCount
      if (isLastDeletionAtEof)
        noEOFCRDeletions = true
      const change = ensureChangeContent(
        hunkContent,
        currentContent,
        delCursor,
        addCursor,
        keepChangesUnpaired && currentContent?.type === 'change' && currentContent.additions > 0,
      )
      currentContent = change
      params.onDeletion(delCursor, body, isLastDeletionAtEof)
      delCursor++
      change.deletions++
      hunkDeletionOnlyLines++
    }
    else if (prefix === '+') {
      const change = ensureChangeContent(
        hunkContent,
        currentContent,
        delCursor,
        addCursor,
        keepChangesUnpaired && currentContent?.type === 'change' && currentContent.deletions > 0,
      )
      currentContent = change
      params.onAddition(addCursor, body)
      addCursor++
      change.additions++
      hunkAdditionOnlyLines++
    }
  }

  return {
    hunkContent,
    delCursor,
    addCursor,
    hunkDeletionOnlyLines,
    hunkAdditionOnlyLines,
    noEOFCRDeletions,
    noEOFCRAdditions,
  }
}

/**
 * Build a lightweight `PlainDiffSource` from raw `StructuredPatchHunk[]`
 * without copying collapsed unchanged lines or computing `cacheKey` hashes.
 */
export function buildPlainDiffSourceFromHunks(
  params: StructuredHunksToFileDiffParams,
  autoExpandThreshold: number,
): PlainDiffSource {
  const normalizedHunks = normalizeHunks(params.hunks)
  const orig = normalizeOriginalFile(params.originalFile)
  const isPartial = !canUseFullOriginalFile(normalizedHunks, orig)
  const keepChangesUnpaired = params.unpairedChanges === true || params.resolvedLang === 'ansi'

  const deletionMap = new Map<number, string>()
  const additionMap = new Map<number, string>()
  const builtHunks: PlainDiffSourceHunk[] = []

  let lastHunkEnd = 0
  let partialDelLen = 0
  let partialAddLen = 0

  for (let hunkIndex = 0; hunkIndex < normalizedHunks.length; hunkIndex++) {
    const hunk = normalizedHunks[hunkIndex]!
    const isLastHunk = hunkIndex === normalizedHunks.length - 1
    const oldStartB = getHunkSideStartBoundary(hunk.deletionStart, hunk.deletionCount)
    const oldEndB = getHunkSideEndBoundary(hunk.deletionStart, hunk.deletionCount)
    const newStartB = getHunkSideStartBoundary(hunk.additionStart, hunk.additionCount)

    const hunkDeletionLineIndex = isPartial
      ? partialDelLen
      : oldStartB
    const hunkAdditionLineIndex = isPartial
      ? partialAddLen
      : newStartB

    const hunkReachesOrigEof = !isPartial
      && !params.truncated
      && orig !== undefined
      && isLastHunk
      && orig.hasNoTrailingNewline
      && oldEndB === orig.lines.length

    const parsed = parseHunkLines({
      hunk,
      hunkReachesOrigEof,
      origLineCount: orig?.lines.length ?? 0,
      keepChangesUnpaired,
      delStart: hunkDeletionLineIndex,
      addStart: hunkAdditionLineIndex,
      onContext: (delIndex, addIndex, body) => {
        deletionMap.set(delIndex, body)
        additionMap.set(addIndex, body)
      },
      onDeletion: (delIndex, body) => {
        deletionMap.set(delIndex, body)
      },
      onAddition: (addIndex, body) => {
        additionMap.set(addIndex, body)
      },
    })

    if (isPartial) {
      partialDelLen = parsed.delCursor
      partialAddLen = parsed.addCursor
    }

    const collapsedBefore = Math.max(
      getHunkSideStartBoundary(hunk.additionStart, hunk.additionCount) - lastHunkEnd,
      0,
    )
    lastHunkEnd = getHunkSideEndBoundary(hunk.additionStart, hunk.additionCount)

    // Populate only auto-expanded leading/interior gap lines into the sparse lookup.
    if (!isPartial && orig !== undefined && collapsedBefore > 0 && collapsedBefore <= autoExpandThreshold) {
      for (let k = 0; k < collapsedBefore; k++) {
        const origIdx = oldStartB - collapsedBefore + k
        const addIdx = newStartB - collapsedBefore + k
        const text = sanitizePierreLine(orig.lines[origIdx] ?? '')
        deletionMap.set(origIdx, text)
        additionMap.set(addIdx, text)
      }
    }

    builtHunks.push({
      collapsedBefore,
      additionStart: hunk.additionStart,
      additionCount: hunk.additionCount,
      additionLineIndex: hunkAdditionLineIndex,
      deletionStart: hunk.deletionStart,
      deletionCount: hunk.deletionCount,
      deletionLineIndex: hunkDeletionLineIndex,
      hunkContent: parsed.hunkContent,
      noEOFCRDeletions: parsed.noEOFCRDeletions,
      noEOFCRAdditions: parsed.noEOFCRAdditions,
    })
  }

  let totalDeletionLines: number
  let totalAdditionLines: number
  const lastNormHunk = normalizedHunks.at(-1)
  if (!isPartial && orig !== undefined && lastNormHunk !== undefined) {
    const lastOldEnd = getHunkSideEndBoundary(lastNormHunk.deletionStart, lastNormHunk.deletionCount)
    const lastNewEnd = getHunkSideEndBoundary(lastNormHunk.additionStart, lastNormHunk.additionCount)
    const trailing = !params.truncated
      ? Math.max(orig.lines.length - lastOldEnd, 0)
      : 0
    totalDeletionLines = lastOldEnd + trailing
    totalAdditionLines = lastNewEnd + trailing
    if (trailing > 0 && trailing <= autoExpandThreshold) {
      for (let k = 0; k < trailing; k++) {
        const text = sanitizePierreLine(orig.lines[lastOldEnd + k] ?? '')
        deletionMap.set(lastOldEnd + k, text)
        additionMap.set(lastNewEnd + k, text)
      }
    }
  }
  else {
    totalDeletionLines = partialDelLen
    totalAdditionLines = partialAddLen
  }

  return {
    type: classifyDiffType(totalDeletionLines, totalAdditionLines),
    isPartial,
    isAnsi: params.resolvedLang === 'ansi',
    hunks: builtHunks,
    totalDeletionLines,
    totalAdditionLines,
    readDeletionLine: index => deletionMap.get(index) ?? '',
    readAdditionLine: index => additionMap.get(index) ?? '',
  }
}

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

    const hunkReachesOrigEof = !isPartial
      && !params.truncated
      && orig !== undefined
      && isLastHunk
      && orig.hasNoTrailingNewline
      && oldEndB === orig.lines.length

    const parsed = parseHunkLines({
      hunk,
      hunkReachesOrigEof,
      origLineCount: orig?.lines.length ?? 0,
      keepChangesUnpaired,
      delStart: hunkDeletionLineIndex,
      addStart: hunkAdditionLineIndex,
      onContext: (_delIndex, _addIndex, body, stripDeletionEof, stripAdditionEof) => {
        deletionLines.push(stripDeletionEof
          ? body
          : `${body}\n`)
        additionLines.push(stripAdditionEof
          ? body
          : `${body}\n`)
      },
      onDeletion: (_delIndex, body, stripEof) => {
        deletionLines.push(stripEof
          ? body
          : `${body}\n`)
      },
      onAddition: (_addIndex, body) => {
        additionLines.push(`${body}\n`)
      },
    })

    let hunkSplitCount = 0
    let hunkUnifiedCount = 0
    for (const content of parsed.hunkContent) {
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
      additionLines: parsed.hunkAdditionOnlyLines,
      additionLineIndex: hunkAdditionLineIndex,
      deletionStart: hunk.deletionStart,
      deletionCount: hunk.deletionCount,
      deletionLines: parsed.hunkDeletionOnlyLines,
      deletionLineIndex: hunkDeletionLineIndex,
      hunkContent: parsed.hunkContent,
      hunkSpecs: `@@ -${hunk.deletionStart},${hunk.deletionCount} +${hunk.additionStart},${hunk.additionCount} @@`,
      splitLineStart,
      splitLineCount: hunkSplitCount,
      unifiedLineStart,
      unifiedLineCount: hunkUnifiedCount,
      noEOFCRDeletions: parsed.noEOFCRDeletions,
      noEOFCRAdditions: parsed.noEOFCRAdditions,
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

  const type = classifyDiffType(deletionLines.length, additionLines.length)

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
