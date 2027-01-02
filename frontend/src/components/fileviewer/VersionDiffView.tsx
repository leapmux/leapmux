import type { DiffLineAnnotation, SelectedLineRange } from '@pierre/diffs'
import type { JSX } from 'solid-js'
import type { ShownVersionDiff } from './versionDiff'
import type { MarkdownRenderContext } from '~/components/chat/renderContext'
import type { RenderReadinessScope } from '~/components/chat/renderReadiness'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { SelectedLineExcerpt } from '~/components/common/SelectionQuotePopover'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import type { PierreDiffLine } from '~/lib/pierreSurface'
import { createEffect, createMemo, createSignal, on, Show, useContext } from 'solid-js'
import { DiffView } from '~/components/chat/diff'
import { diffTruncationNotice } from '~/components/chat/diff/diffStyles.css'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { holdsQuote, writtenView } from '~/lib/anchorPlacement'
import { formatBytes } from '~/lib/formatBytes'
import { guessLanguage } from '~/lib/languageMap'
import { diffGutterCell, isCodeGutterEventPath } from './codeGutter'
import { diffLineExcerpt, diffRows } from './diffLineSelection'
import { createFileDiffCommentTargetResolver } from './fileCommentTargets'
import { createCardSlots, FileViewerCommentsContext } from './fileViewerComments'
import { equalVersionsNotice, versionDiffMounting } from './VersionDiffView.css'

/**
 * The diff of two versions of a file in the file viewer's diff mode.
 *
 * It draws every line, because compareVersions sets the line limit of the diff
 * to Infinity. When the diff stops where the read of one version stops, a notice
 * under it says so. A diff that finds no change states that in place of an empty
 * pane.
 *
 * The diff reports `pending` to `readiness` until `DiffView`'s first paint
 * completes, staying invisible until ready so the viewer shows it once at full
 * height. In-place diff replacements keep the previous diff visible and report
 * `replacing`; switching between unified and split updates the `FileDiff`
 * instance in place.
 *
 * A drag down the line numbers selects whole lines, and the selection toolbar
 * quotes them (see diffLineExcerpt). The toolbar shows at the line number where
 * the drag ended. A new diff clears the selection, because its rows differ.
 */
export function VersionDiffView(props: {
  shown: ShownVersionDiff
  view: DiffViewPreference
  filePath: string
  /** The most bytes that the viewer reads of each version. */
  readLimit: number
  /** Where the diff reports that its initial paint is pending. */
  readiness: RenderReadinessScope
  selectionDestination?: SelectionDestination | undefined
}): JSX.Element {
  const comments = useContext(FileViewerCommentsContext)
  const readLimitNote = () => `It reads only the first ${formatBytes(props.readLimit)} of each version.`
  const [textSelectionActive, setTextSelectionActive] = createSignal(false)
  const context: MarkdownRenderContext = {
    get readiness() { return props.readiness },
    textSelectionActive,
  }
  let diffRoot: HTMLDivElement | undefined
  const [selectedLines, setSelectedLines] = createSignal<SelectedLineRange | null>(null)
  createEffect(on(() => props.shown, () => setSelectedLines(null), { defer: true }))
  const rows = createMemo(() => diffRows(props.shown.diff.hunks, props.shown.originalFile))
  // Each range builds its own excerpt, so the closures keep the range and the excerpt of their memo run.
  const selectedLineExcerpt = createMemo<SelectedLineExcerpt | undefined>(() => {
    const staticRange = selectedLines()
    if (staticRange === null)
      return undefined
    const staticExcerpt = diffLineExcerpt(rows(), staticRange, guessLanguage(props.filePath) ?? '')
    if (staticExcerpt === undefined)
      return undefined
    const endSide = staticRange.endSide ?? staticRange.side
    return {
      lines: staticExcerpt.lines,
      beforeChange: staticExcerpt.beforeChange,
      isDiff: true,
      patch: staticExcerpt.patch,
      oldLines: staticExcerpt.oldLines,
      newLines: staticExcerpt.newLines,
      getText: () => staticExcerpt.text,
      language: staticExcerpt.language,
      anchorRect: () => diffGutterCell(diffRoot, staticRange.end, endSide)?.getBoundingClientRect() ?? null,
      preserveOnMouseDown: isCodeGutterEventPath,
      onClear: () => setSelectedLines(null),
    }
  })
  /** The text of each line on both sides, and the last line of each side. */
  const shownLines = createMemo(() => {
    const lines = { deletions: new Map<number, string>(), additions: new Map<number, string>() }
    for (const row of rows()) {
      if (row.oldLine !== undefined)
        lines.deletions.set(row.oldLine, row.text)
      if (row.newLine !== undefined)
        lines.additions.set(row.newLine, row.text)
    }
    const last = (texts: Map<number, string>) => {
      let max = 0
      for (const line of texts.keys())
        max = Math.max(max, line)
      return max
    }
    return { ...lines, last: { deletions: last(lines.deletions), additions: last(lines.additions) } }
  })
  const cards = createCardSlots({
    placeOf: ({ anchor, quote, placement }) => {
      const shown = shownLines()
      const isCut = props.shown.stopsAtCut
      const { side, lineNumber } = placement
      if (!shown[side].has(lineNumber))
        return isCut && lineNumber > shown.last[side] ? 'past' : 'missing'
      if (props.shown.diff.hunks.length > 0) {
        return holdsQuote(quote, placement, {
          // The end of the read can split the last line, when the version has no other line.
          lineAt: (lineSide, line) => isCut && line === shown.last[lineSide] ? undefined : shown[lineSide].get(line),
          isCut,
        })
          ? 'placed'
          : 'moved'
      }
      // Two equal versions draw no line. The change that the user wrote about in this view is gone. A card of another
      // view says nothing about a change here.
      return !isCut && writtenView(anchor) === comments?.shownView().view ? 'missing' : undefined
    },
    annotationOf: ({ side, lineNumber }): DiffLineAnnotation => ({ side, lineNumber }),
    lineKeyOf: (side, line) => `${side}:${line}`,
  })
  /** Whether the diff shows a line without opening a gap. */
  const isInHunk = ({ side, lineNumber }: PierreDiffLine) => props.shown.diff.hunks.some(({ oldStart, oldLines, newStart, newLines }) =>
    side === 'deletions'
      ? lineNumber >= oldStart && lineNumber < oldStart + oldLines
      : lineNumber >= newStart && lineNumber < newStart + newLines)
  /**
   * The lines in a collapsed gap that the cards need. Such a line counts as shown, so the gap must open. The same
   * lines keep their list, because a new one builds the plain rows again. A card on a line of a hunk, which is where
   * a user normally comments, therefore adds nothing.
   */
  const revealLines = createMemo(() => cards.placed().flatMap(({ placement: { side, lineNumber } }): PierreDiffLine[] =>
    isInHunk({ side, lineNumber }) ? [] : [{ side, lineNumber }]), [], {
    equals: (a, b) => a.length === b.length
      && a.every((line, index) => line.side === b[index]?.side && line.lineNumber === b[index]?.lineNumber),
  })

  const resolveDiffCommentTarget = createFileDiffCommentTargetResolver(() =>
    comments?.fileAnchorMeta?.() ?? { filePath: props.filePath, workingDir: '', diffBase: 'merge-base-vs-working' },
  )

  return (
    <Show
      when={props.shown.diff.hunks.length > 0}
      fallback={(
        <div class={equalVersionsNotice} data-testid="equal-versions-notice">
          {props.shown.stopsAtCut
            ? `No changes up to where the viewer stops reading one of the versions. ${readLimitNote()}`
            : 'The two versions have the same text.'}
        </div>
      )}
    >
      <div
        ref={diffRoot}
        classList={{
          [versionDiffMounting]: props.readiness.pending(),
        }}
        aria-busy={props.readiness.pending()
          ? 'true'
          : undefined}
      >
        <SelectionQuotePopover
          destination={props.selectionDestination}
          sourceFilePath={props.filePath}
          selectedLineExcerpt={selectedLineExcerpt()}
          resolveCommentTarget={resolveDiffCommentTarget}
          onSelectionActiveChange={setTextSelectionActive}
        >
          <DiffView
            diff={props.shown.diff}
            view={props.view}
            filePath={props.filePath}
            originalFile={props.shown.originalFile}
            context={context}
            lineSelection={{
              selected: selectedLines,
              onSelectionEnd: range => setSelectedLines(range),
            }}
            lineAnnotations={cards.annotations()}
            revealLines={revealLines()}
            renderAnnotationSlot={cards.renderAnnotationSlot()}
            commentedLineKeys={cards.markedLines()}
          />
        </SelectionQuotePopover>
        <Show when={props.shown.stopsAtCut}>
          <div class={diffTruncationNotice} data-testid="diff-stop-notice">
            {`The diff stops where the viewer stops reading one of the versions. ${readLimitNote()}`}
          </div>
        </Show>
      </div>
    </Show>
  )
}
