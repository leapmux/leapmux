import type { DiffLineAnnotation, SelectedLineRange } from '@pierre/diffs'
import type { JSX } from 'solid-js'
import type { ShownVersionDiff } from './versionDiff'
import type { MarkdownRenderContext } from '~/components/chat/renderContext'
import type { RenderReadinessScope } from '~/components/chat/renderReadiness'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { SelectedLineExcerpt } from '~/components/common/SelectionQuotePopover'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import { getLineAnnotationName } from '@pierre/diffs'
import { createEffect, createMemo, createSignal, createUniqueId, on, onCleanup, Show, useContext } from 'solid-js'
import { DiffView } from '~/components/chat/diff'
import { diffTruncationNotice } from '~/components/chat/diff/diffStyles.css'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { formatBytes } from '~/lib/formatBytes'
import { guessLanguage } from '~/lib/languageMap'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { diffGutterCell, isCodeGutterEventPath } from './codeGutter'
import { diffLineExcerpt, diffRows } from './diffLineSelection'
import { createFileDiffCommentTargetResolver } from './fileCommentTargets'
import { FileViewerCommentsContext, renderInlineAnnotationSlot } from './fileViewerComments'
import { equalVersionsNotice, versionDiffMounting } from './VersionDiffView.css'

function diffAnchorPosition(
  side: ReviewCommentSide,
  oldStart: number,
  oldEnd: number,
  newStart: number,
  newEnd: number,
): { side: 'deletions' | 'additions', lineNumber: number } | undefined {
  if (side === ReviewCommentSide.OLD) {
    const line = oldEnd || oldStart
    return line >= 1 ? { side: 'deletions', lineNumber: line } : undefined
  }
  const line = newEnd || newStart || oldEnd || oldStart
  return line >= 1 ? { side: 'additions', lineNumber: line } : undefined
}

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
  const draftCommentsStore = useContext(DraftCommentsContext)
  const overlayKey = `version-diff:${createUniqueId()}`
  onCleanup(() => draftCommentsStore?.clearOverlayAnchors(overlayKey))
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
  const diffDraftsBySlot = createMemo(() => {
    const map = new Map<string, ReviewDraftComment[]>()
    const keys = new Set<string>()
    const annotations: DiffLineAnnotation[] = []
    const seenSlots = new Set<string>()

    const registerSlot = (pos: { side: 'deletions' | 'additions', lineNumber: number }): string => {
      const slotName = getLineAnnotationName(pos)
      if (!seenSlots.has(slotName)) {
        seenSlots.add(slotName)
        annotations.push({ side: pos.side, lineNumber: pos.lineNumber })
      }
      return slotName
    }

    for (const comment of comments?.draftComments() ?? []) {
      const target = comment.anchor?.target
      if (target?.case === 'fileDiff') {
        const a = target.value
        const pos = diffAnchorPosition(a.side, a.oldStartLine, a.oldEndLine, a.newStartLine, a.newEndLine)
        if (!pos)
          continue
        const slotName = registerSlot(pos)
        const list = map.get(slotName) ?? []
        list.push(comment)
        map.set(slotName, list)
        if (a.oldStartLine >= 1) {
          for (let l = a.oldStartLine; l <= Math.max(a.oldStartLine, a.oldEndLine); l++)
            keys.add(`deletions:${l}`)
        }
        if (a.newStartLine >= 1) {
          for (let l = a.newStartLine; l <= Math.max(a.newStartLine, a.newEndLine); l++)
            keys.add(`additions:${l}`)
        }
      }
      else if (target?.case === 'fileLines') {
        const a = target.value
        const line = a.endLine || a.startLine
        if (line < 1)
          continue
        const side: 'deletions' | 'additions' = a.diffBase === 'merge-base' || a.diffBase === 'base'
          ? 'deletions'
          : 'additions'
        const slotName = registerSlot({ side, lineNumber: line })
        const list = map.get(slotName) ?? []
        list.push(comment)
        map.set(slotName, list)
        if (a.startLine >= 1) {
          for (let l = a.startLine; l <= Math.max(a.startLine, a.endLine); l++)
            keys.add(`${side}:${l}`)
        }
      }
    }

    let composerSlot: string | undefined
    const composer = comments?.activeDiffComposer?.()
    if (composer) {
      const a = composer.target.anchor.target.value
      const pos = diffAnchorPosition(
        a.side,
        a.oldStartLine,
        a.oldEndLine,
        a.newStartLine,
        a.newEndLine,
      )
      if (pos)
        composerSlot = registerSlot(pos)
    }

    return { map, keys, annotations, composerSlot }
  })

  createEffect(() => {
    if (!draftCommentsStore)
      return
    const activeBase = comments?.activeDiffBase?.()
    const currentRows = rows()
    const hasHunks = props.shown.diff.hunks.length > 0
    const oldLinesPresent = new Set<number>()
    const newLinesPresent = new Set<number>()
    let maxOldLine = 0
    let maxNewLine = 0
    for (const row of currentRows) {
      if (row.oldLine !== undefined) {
        oldLinesPresent.add(row.oldLine)
        if (row.oldLine > maxOldLine)
          maxOldLine = row.oldLine
      }
      if (row.newLine !== undefined) {
        newLinesPresent.add(row.newLine)
        if (row.newLine > maxNewLine)
          maxNewLine = row.newLine
      }
    }

    const states = new Map<string, boolean>()
    for (const comment of comments?.draftComments() ?? []) {
      const target = comment.anchor?.target
      if (target?.case !== 'fileDiff')
        continue
      const a = target.value
      if (a.diffBase && activeBase && a.diffBase !== activeBase)
        continue
      const pos = diffAnchorPosition(a.side, a.oldStartLine, a.oldEndLine, a.newStartLine, a.newEndLine)
      if (!pos) {
        states.set(comment.id, true)
        continue
      }
      if (!hasHunks) {
        if (!props.shown.stopsAtCut)
          states.set(comment.id, true)
        continue
      }
      const present = pos.side === 'deletions'
        ? oldLinesPresent.has(pos.lineNumber)
        : newLinesPresent.has(pos.lineNumber)
      if (!present && props.shown.stopsAtCut) {
        const limit = pos.side === 'deletions' ? maxOldLine : maxNewLine
        if (pos.lineNumber > limit)
          continue
      }
      states.set(comment.id, !present)
    }
    draftCommentsStore.reportOverlayAnchors(overlayKey, states)
  })

  const renderAnnotationSlot = (slotName: string): JSX.Element => renderInlineAnnotationSlot({
    slotName,
    workerId: () => comments?.workerId(),
    comments: () => diffDraftsBySlot().map.get(slotName) ?? [],
    highlightedCommentId: () => comments?.highlightedCommentId?.(),
    disabled: () => comments?.disabled?.(),
    activeComposer: () => comments?.activeDiffComposer?.(),
    composerSlot: () => diffDraftsBySlot().composerSlot,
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
            lineAnnotations={diffDraftsBySlot().annotations}
            renderAnnotationSlot={diffDraftsBySlot().annotations.length > 0 ? renderAnnotationSlot : undefined}
            commentedLineKeys={diffDraftsBySlot().keys}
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
