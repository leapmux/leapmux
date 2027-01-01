import type { DiffLineAnnotation, SelectedLineRange } from '@pierre/diffs'
import type { JSX } from 'solid-js'
import type { FileSideChat, SideChatPlace } from './fileViewerComments'
import type { ShownVersionDiff } from './versionDiff'
import type { MarkdownRenderContext } from '~/components/chat/renderContext'
import type { RenderReadinessScope } from '~/components/chat/renderReadiness'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { SelectedLineExcerpt } from '~/components/common/SelectionQuotePopover'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import type { FileDiffAnchor, ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { PierreDiffLine } from '~/lib/pierreSurface'
import { getLineAnnotationName } from '@pierre/diffs'
import { createComputed, createEffect, createMemo, createSignal, createUniqueId, on, onCleanup, Show, useContext } from 'solid-js'
import { DiffView } from '~/components/chat/diff'
import { diffTruncationNotice } from '~/components/chat/diff/diffStyles.css'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { boundingBox } from '~/lib/boundingBox'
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
  onCleanup(() => comments?.reportSideChats?.(overlayKey, undefined))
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
      linesRect: () => boundingBox([
        diffGutterCell(diffRoot, staticRange.start, staticRange.side),
        diffGutterCell(diffRoot, staticRange.end, endSide),
      ].flatMap(cell => cell?.getBoundingClientRect() ?? [])),
      preserveOnMouseDown: isCodeGutterEventPath,
      onClear: () => setSelectedLines(null),
    }
  })
  const shownLines = createMemo(() => {
    const lines = { deletions: new Set<number>(), additions: new Set<number>() }
    for (const row of rows()) {
      if (row.oldLine !== undefined)
        lines.deletions.add(row.oldLine)
      if (row.newLine !== undefined)
        lines.additions.add(row.newLine)
    }
    const last = (numbers: Set<number>) => {
      let max = 0
      for (const line of numbers)
        max = Math.max(max, line)
      return max
    }
    return { ...lines, last: { deletions: last(lines.deletions), additions: last(lines.additions) } }
  })
  const placeOfLine = (pos: DiffLineAnnotation): SideChatPlace => {
    const lines = shownLines()
    if (lines[pos.side].has(pos.lineNumber))
      return 'placed'
    return props.shown.stopsAtCut && pos.lineNumber > lines.last[pos.side] ? 'past' : 'missing'
  }
  const sideChatPosition = ({ anchor: { target } }: FileSideChat) => target.case === 'fileDiff'
    ? diffAnchorPosition(target.value.side, target.value.oldStartLine, target.value.oldEndLine, target.value.newStartLine, target.value.newEndLine)
    : undefined
  /** Where each side chat about this diff shows. A diff without hunks draws no line. */
  const sideChatPlaces = createMemo(() => new Map((comments?.sideChats?.() ?? []).map((chat): [string, SideChatPlace] => {
    const pos = sideChatPosition(chat)
    const place = pos ? placeOfLine(pos) : 'missing'
    return [chat.id, place === 'placed' && props.shown.diff.hunks.length === 0 ? 'missing' : place]
  })))
  // A computation, because the jump of the viewer reads the places in an effect, and the effects of a parent run first.
  createComputed(() => comments?.reportSideChats?.(overlayKey, sideChatPlaces()))
  /**
   * The lines that a side chat needs. `placeOfLine` counts a line in a collapsed gap as shown, so the gap must open.
   * The comments do not open theirs, because their list also holds the comments of other versions, whose line numbers
   * mean nothing here. The same lines keep their list, because a new one builds the plain rows again.
   */
  const revealLines = createMemo(() => (comments?.sideChats?.() ?? []).flatMap((chat): PierreDiffLine[] => {
    const pos = sideChatPosition(chat)
    return pos && sideChatPlaces().get(chat.id) === 'placed' ? [pos] : []
  }), [], {
    equals: (a, b) => a.length === b.length
      && a.every((line, index) => line.side === b[index]?.side && line.lineNumber === b[index]?.lineNumber),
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

    /** Marks the lines of an anchor on both sides. */
    const addLineKeys = (a: Pick<FileDiffAnchor, 'oldStartLine' | 'oldEndLine' | 'newStartLine' | 'newEndLine'>) => {
      for (let l = a.oldStartLine; l >= 1 && l <= Math.max(a.oldStartLine, a.oldEndLine); l++)
        keys.add(`deletions:${l}`)
      for (let l = a.newStartLine; l >= 1 && l <= Math.max(a.newStartLine, a.newEndLine); l++)
        keys.add(`additions:${l}`)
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
        addLineKeys(a)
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

    const sideChats = new Map<string, string[]>()
    for (const chat of comments?.sideChats?.() ?? []) {
      const pos = sideChatPosition(chat)
      const { target } = chat.anchor
      if (!pos || target.case !== 'fileDiff' || sideChatPlaces().get(chat.id) !== 'placed')
        continue
      const slotName = registerSlot(pos)
      sideChats.set(slotName, [...sideChats.get(slotName) ?? [], chat.id])
      addLineKeys(target.value)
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

    return { map, sideChats, keys, annotations, composerSlot }
  })

  createEffect(() => {
    if (!draftCommentsStore)
      return
    const activeBase = comments?.activeDiffBase?.()
    const hasHunks = props.shown.diff.hunks.length > 0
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
      const place = placeOfLine(pos)
      if (place !== 'past')
        states.set(comment.id, place === 'missing')
    }
    draftCommentsStore.reportOverlayAnchors(overlayKey, states)
  })

  const renderAnnotationSlot = (slotName: string): JSX.Element => renderInlineAnnotationSlot({
    slotName,
    workerId: () => comments?.workerId(),
    comments: () => diffDraftsBySlot().map.get(slotName) ?? [],
    sideChatIds: () => diffDraftsBySlot().sideChats.get(slotName) ?? [],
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
            revealLines={revealLines()}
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
