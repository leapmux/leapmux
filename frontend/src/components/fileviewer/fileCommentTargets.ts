import type { SelectionCommentInput, SelectionCommentTargetOf } from '~/components/common/selectionComment'
import { create } from '@bufbuild/protobuf'
import { showWarnToast } from '~/components/common/Toast'
import { ReviewCommentAnchorSchema, ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { extractMarkdownSourceLines, extractQuoteContextFromRanges } from '~/lib/quoteUtils'

export interface FileCommentAnchorMeta {
  filePath: string
  workingDir: string
  diffBase: string
}

/** Surface-owned comment target resolver for `VersionDiffView` (`fileDiff` anchors). */
export function createFileDiffCommentTargetResolver(meta: () => FileCommentAnchorMeta) {
  return (input: SelectionCommentInput): SelectionCommentTargetOf<'fileDiff'> | undefined => {
    const info = meta()
    if (input.kind === 'lines') {
      const lineExcerpt = input.lineExcerpt
      const side = lineExcerpt.patch
        ? ReviewCommentSide.BOTH
        : lineExcerpt.beforeChange
          ? ReviewCommentSide.OLD
          : ReviewCommentSide.NEW
      const oldLines = lineExcerpt.oldLines ?? (side === ReviewCommentSide.OLD ? lineExcerpt.lines : undefined)
      const newLines = lineExcerpt.newLines ?? (side === ReviewCommentSide.NEW ? lineExcerpt.lines : undefined)
      if (
        (side === ReviewCommentSide.OLD && !oldLines)
        || (side === ReviewCommentSide.NEW && !newLines)
        || (side === ReviewCommentSide.BOTH && (!oldLines || !newLines))
      ) {
        showWarnToast('Select lines to comment on them.')
        return undefined
      }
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
      return {
        anchor: anchor as SelectionCommentTargetOf<'fileDiff'>['anchor'],
        quotedHunk: lineExcerpt.getText(),
      }
    }
    if (input.kind !== 'text')
      return undefined
    if (input.excerpt.some(part => part.source?.isDiff) && input.excerpt.length > 1) {
      showWarnToast('Select lines within a single diff hunk to comment.')
      return undefined
    }
    const part = input.excerpt.length === 1 ? input.excerpt[0] : undefined
    const src = part?.source
    if (!part || !src || (!src.isDiff && !src.lines)) {
      showWarnToast('Select lines to comment on them.')
      return undefined
    }
    const side = src.patch
      ? ReviewCommentSide.BOTH
      : src.beforeChange
        ? ReviewCommentSide.OLD
        : ReviewCommentSide.NEW
    const oldLines = src.oldLines ?? (side === ReviewCommentSide.OLD ? src.lines : undefined)
    const newLines = src.newLines ?? (side === ReviewCommentSide.NEW ? src.lines : undefined)
    if (
      (side === ReviewCommentSide.OLD && !oldLines)
      || (side === ReviewCommentSide.NEW && !newLines)
      || (side === ReviewCommentSide.BOTH && (!oldLines || !newLines))
    ) {
      showWarnToast('Select lines to comment on them.')
      return undefined
    }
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
    return {
      anchor: anchor as SelectionCommentTargetOf<'fileDiff'>['anchor'],
      quotedHunk: src.rawText ?? part.markdown,
    }
  }
}

/** Surface-owned comment target resolver for `TextFileView` (`fileLines` anchors). */
export function createFileLinesCommentTargetResolver(meta: () => FileCommentAnchorMeta) {
  return (input: SelectionCommentInput): SelectionCommentTargetOf<'fileLines'> | undefined => {
    const info = meta()
    if (input.kind === 'lines') {
      const lines = input.lineExcerpt.lines
      if (!lines) {
        showWarnToast('Select lines to comment on them.')
        return undefined
      }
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
      return {
        anchor: anchor as SelectionCommentTargetOf<'fileLines'>['anchor'],
        quotedHunk: input.lineExcerpt.getText(),
      }
    }
    if (input.kind !== 'text')
      return undefined
    const part = input.excerpt.length === 1 ? input.excerpt[0] : undefined
    const lines = part?.source?.lines
    if (!part || !lines) {
      showWarnToast('Select lines to comment on them.')
      return undefined
    }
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
    return {
      anchor: anchor as SelectionCommentTargetOf<'fileLines'>['anchor'],
      quotedHunk: part.source?.rawText ?? part.markdown,
    }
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
