import type { SelectionCommentInput, SelectionCommentRefusal, SelectionCommentResult, SelectionCommentTargetOf } from '~/components/common/selectionComment'
import type { SelectedLineExcerpt } from '~/components/common/SelectionQuotePopover'
import type { LineRange } from '~/lib/linkFragments'
import { create } from '@bufbuild/protobuf'
import { ReviewCommentAnchorSchema, ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { extractMarkdownSourceLines, extractQuoteContextFromRanges } from '~/lib/quoteUtils'

export interface FileCommentAnchorMeta {
  filePath: string
  workingDir: string
  diffBase: string
}

/** Why a comment cannot start on a selection without the lines that its anchor needs. */
export const SELECT_LINES_REFUSAL = 'Select lines to comment on them.'

/** The lines of a selection in a diff. Without the lines of each side, `lines` are the ones of the only side. */
type DiffSelection = Partial<Pick<SelectedLineExcerpt, 'lines' | 'beforeChange' | 'patch' | 'oldLines' | 'newLines'>>

function fileDiffTarget(
  info: FileCommentAnchorMeta,
  selection: DiffSelection,
  quotedHunk: () => string,
): SelectionCommentTargetOf<'fileDiff'> | SelectionCommentRefusal {
  const side = selection.patch
    ? ReviewCommentSide.BOTH
    : selection.beforeChange
      ? ReviewCommentSide.OLD
      : ReviewCommentSide.NEW
  const oldLines = selection.oldLines ?? (side === ReviewCommentSide.OLD ? selection.lines : undefined)
  const newLines = selection.newLines ?? (side === ReviewCommentSide.NEW ? selection.lines : undefined)
  if ((side !== ReviewCommentSide.NEW && !oldLines) || (side !== ReviewCommentSide.OLD && !newLines))
    return { refusal: SELECT_LINES_REFUSAL }
  const anchor = create(ReviewCommentAnchorSchema, {
    target: {
      case: 'fileDiff',
      value: {
        filePath: info.filePath,
        workingDir: info.workingDir,
        diffBase: info.diffBase,
        side,
        oldStartLine: oldLines?.startLine ?? 0,
        oldEndLine: oldLines?.endLine ?? 0,
        newStartLine: newLines?.startLine ?? 0,
        newEndLine: newLines?.endLine ?? 0,
      },
    },
  })
  return { anchor: anchor as SelectionCommentTargetOf<'fileDiff'>['anchor'], quotedHunk: quotedHunk() }
}

/** Surface-owned comment target resolver for `VersionDiffView` (`fileDiff` anchors). */
export function createFileDiffCommentTargetResolver(meta: () => FileCommentAnchorMeta) {
  return (input: SelectionCommentInput): SelectionCommentResult<SelectionCommentTargetOf<'fileDiff'>> => {
    const info = meta()
    if (input.kind === 'lines')
      return fileDiffTarget(info, input.lineExcerpt, () => input.lineExcerpt.getText())
    if (input.kind !== 'text')
      return undefined
    if (input.excerpt.some(part => part.source?.isDiff) && input.excerpt.length > 1)
      return { refusal: 'Select lines within a single diff hunk to comment.' }
    const part = input.excerpt.length === 1 ? input.excerpt[0] : undefined
    const src = part?.source
    if (!part || !src || (!src.isDiff && !src.lines))
      return { refusal: SELECT_LINES_REFUSAL }
    return fileDiffTarget(info, src, () => src.rawText ?? part.markdown)
  }
}

function fileLinesTarget(
  info: FileCommentAnchorMeta,
  lines: LineRange | undefined,
  quotedHunk: () => string,
): SelectionCommentTargetOf<'fileLines'> | SelectionCommentRefusal {
  if (!lines)
    return { refusal: SELECT_LINES_REFUSAL }
  const anchor = create(ReviewCommentAnchorSchema, {
    target: {
      case: 'fileLines',
      value: {
        filePath: info.filePath,
        workingDir: info.workingDir,
        diffBase: info.diffBase,
        startLine: lines.startLine,
        endLine: lines.endLine,
      },
    },
  })
  return { anchor: anchor as SelectionCommentTargetOf<'fileLines'>['anchor'], quotedHunk: quotedHunk() }
}

/** Surface-owned comment target resolver for `TextFileView` (`fileLines` anchors). */
export function createFileLinesCommentTargetResolver(meta: () => FileCommentAnchorMeta) {
  return (input: SelectionCommentInput): SelectionCommentResult<SelectionCommentTargetOf<'fileLines'>> => {
    const info = meta()
    if (input.kind === 'lines')
      return fileLinesTarget(info, input.lineExcerpt.lines, () => input.lineExcerpt.getText())
    if (input.kind !== 'text')
      return undefined
    const part = input.excerpt.length === 1 ? input.excerpt[0] : undefined
    const src = part?.source
    return fileLinesTarget(info, src?.lines, () => src?.rawText ?? part?.markdown ?? '')
  }
}

/** Surface-owned comment target resolver for rendered `MarkdownFileView` and `HtmlFileView` (`fileQuote` anchors). */
export function createFileQuoteCommentTargetResolver(meta: () => FileCommentAnchorMeta) {
  return (input: SelectionCommentInput): SelectionCommentTargetOf<'fileQuote'> | undefined => {
    if (input.kind !== 'text')
      return undefined
    const info = meta()
    const snippet = extractQuoteContextFromRanges(input.ranges, input.container)
    const mdLines = extractMarkdownSourceLines(input.ranges)
    const quotedHunk = snippet.exact || input.excerpt.map(p => p.markdown).join('\n\n')
    if (!quotedHunk)
      return undefined
    const anchor = create(ReviewCommentAnchorSchema, {
      target: {
        case: 'fileQuote',
        value: {
          filePath: info.filePath,
          workingDir: info.workingDir,
          quoteExact: snippet.exact || quotedHunk,
          quotePrefix: snippet.prefix,
          quoteSuffix: snippet.suffix,
          startLine: mdLines?.startLine ?? 0,
          endLine: mdLines?.endLine ?? 0,
        },
      },
    })
    return {
      anchor: anchor as SelectionCommentTargetOf<'fileQuote'>['anchor'],
      quotedHunk,
    }
  }
}
