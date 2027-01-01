import type { LineAnnotation } from '@pierre/diffs'
import type { JSX } from 'solid-js'
import type { NumberedFileLine } from '../chat/model/readFileResult'
import type { SideChatPlace } from './fileViewerComments'
import type { MarkdownRenderContext } from '~/components/chat/renderContext'
import type { RenderReadiness } from '~/components/chat/renderReadiness'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { SelectedLineExcerpt } from '~/components/common/SelectionQuotePopover'
import type { ViewerPositionController } from '~/components/common/viewerPosition'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { FileNavigationTarget, LineRange } from '~/lib/linkFragments'
import { getLineAnnotationName } from '@pierre/diffs'
import { createComputed, createEffect, createMemo, createSignal, createUniqueId, on, onCleanup, useContext } from 'solid-js'
import { ReadResultView } from '~/components/chat/results/ReadResultView'
import { limitTextLinesForDisplay } from '~/components/chat/safeTextDisplay'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { showWarnToast } from '~/components/common/Toast'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'
import { ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { formatBytes } from '~/lib/formatBytes'
import { guessLanguage } from '~/lib/languageMap'
import { formatAnchorNotFoundMessage, resolveNavigationLineRange } from '~/lib/linkFragments'
import { splitNumberedLines } from '~/lib/readWorkerFile'
import { isEscapeBlockedByFocus } from '~/lib/textInputBehavior'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { isCodeGutterEventPath } from './codeGutter'
import { createFileLinesCommentTargetResolver } from './fileCommentTargets'
import * as styles from './FileViewer.css'
import { FileViewerCommentsContext, renderInlineAnnotationSlot } from './fileViewerComments'

export type TextSelectionOrigin = 'navigation' | 'gutter' | null

export { splitNumberedLines }

/** Build the user-facing toast message when a requested line exceeds the displayed preview or file length. */
export function formatLineOutOfBoundsMessage(
  startLine: number,
  totalLines: number,
  displayedCount: number,
  displayLimited: boolean,
  isTruncated: boolean,
): string {
  if (startLine > totalLines && isTruncated)
    return `Line ${startLine} is past the loaded preview (${totalLines} lines loaded; file truncated at ${formatBytes(FILE_READ_LIMIT_BYTES)})`
  if (displayLimited && startLine <= totalLines)
    return `Line ${startLine} is past the displayed preview (${displayedCount} lines displayed)`
  return `Line ${startLine} is out of range (file has ${totalLines} lines)`
}

/** Validate `range.startLine` against displayed line bounds and clamp `endLine`, or return the out-of-bounds message. */
export function resolveDisplayedLineRange(
  range: LineRange,
  totalLines: number,
  displayedCount: number,
  displayLimited: boolean,
  isTruncated: boolean,
  displayedStartLine = 1,
  displayedEndLine = displayedCount,
): { range: LineRange, errorMessage?: undefined } | { range?: undefined, errorMessage: string } {
  if (range.startLine < displayedStartLine || range.startLine > displayedEndLine) {
    return {
      errorMessage: formatLineOutOfBoundsMessage(
        range.startLine,
        totalLines,
        displayedCount,
        displayLimited,
        isTruncated,
      ),
    }
  }
  return {
    range: {
      startLine: range.startLine,
      endLine: Math.min(range.endLine, displayedEndLine),
    },
  }
}

export function TextFileView(props: {
  position?: ViewerPositionController | undefined
  viewerReadiness?: RenderReadiness | undefined
  content: Uint8Array
  /** Optional pre-split lines from a parent controller (e.g. `MarkdownFileView`) to avoid decoding/splitting twice. */
  lines?: NumberedFileLine[] | undefined
  filePath: string
  totalSize: number
  selectionDestination?: SelectionDestination | undefined
  visible?: boolean | undefined
  isTruncated?: boolean | undefined
  navigationTarget?: FileNavigationTarget | undefined
  onNavigationConsumed?: ((nonce: number) => void) | undefined
  selectedLines?: LineRange | null | undefined
  selectionOrigin?: TextSelectionOrigin | undefined
  onSelectedLinesChange?: ((range: LineRange | null, origin: TextSelectionOrigin) => void) | undefined
  scrollToLine?: { line: number, nonce: number } | undefined
  onProgrammaticScroll?: (() => void) | undefined
  containerClass?: string | undefined
  containerRef?: ((el: HTMLDivElement) => void) | undefined
  onScroll?: ((event: Event) => void) | undefined
  onPostRender?: (() => void) | undefined
}): JSX.Element {
  const comments = useContext(FileViewerCommentsContext)
  const draftCommentsStore = useContext(DraftCommentsContext)
  const overlayKey = `text-file:${createUniqueId()}`
  onCleanup(() => draftCommentsStore?.clearOverlayAnchors(overlayKey))
  onCleanup(() => comments?.reportSideChats?.(overlayKey, undefined))
  const [textSelectionActive, setTextSelectionActive] = createSignal(false)
  const readContext: MarkdownRenderContext = { textSelectionActive }
  const decodedLines = createMemo((): NumberedFileLine[] => {
    if (props.lines !== undefined)
      return props.lines
    return splitNumberedLines(new TextDecoder().decode(props.content))
  })
  const lines = () => decodedLines()

  const [internalSelectedLines, setInternalSelectedLines] = createSignal<LineRange | null>(null)
  const [internalSelectionOrigin, setInternalSelectionOrigin] = createSignal<TextSelectionOrigin>(null)
  const [internalScrollToLine, setInternalScrollToLine] = createSignal<{ line: number, nonce: number } | undefined>(undefined)
  const [gutterAnchorRect, setGutterAnchorRect] = createSignal<(() => DOMRect | null) | undefined>(undefined)

  const isControlled = () => props.onSelectedLinesChange !== undefined
  const effectiveSelectedLines = (): LineRange | null => (isControlled()
    ? (props.selectedLines ?? null)
    : internalSelectedLines())
  const effectiveSelectionOrigin = (): TextSelectionOrigin => (isControlled()
    ? (props.selectionOrigin ?? null)
    : internalSelectionOrigin())
  const effectiveScrollToLine = () => props.scrollToLine ?? internalScrollToLine()

  const updateSelection = (range: LineRange | null, origin: TextSelectionOrigin): void => {
    if (isControlled()) {
      props.onSelectedLinesChange!(range, origin)
      return
    }
    setInternalSelectedLines(range)
    setInternalSelectionOrigin(origin)
  }

  // Clear stale manual gutter anchor whenever selection origin leaves `'gutter'`
  // (e.g., a link jump arrives after a manual gutter click).
  createEffect(() => {
    if (effectiveSelectionOrigin() !== 'gutter')
      setGutterAnchorRect(undefined)
  })

  const handleUserSelectLines = (range: LineRange | null, anchorRect: () => DOMRect | null): void => {
    if (range === null) {
      setGutterAnchorRect(undefined)
      updateSelection(null, null)
      return
    }
    setGutterAnchorRect(() => anchorRect)
    updateSelection(range, 'gutter')
  }

  const selectedLineExcerpt = createMemo<SelectedLineExcerpt | undefined>(() => {
    if (effectiveSelectionOrigin() !== 'gutter')
      return undefined
    const range = effectiveSelectedLines()
    const anchorRect = gutterAnchorRect()
    if (range === null || anchorRect === undefined)
      return undefined
    const staticStartLine = range.startLine
    const staticEndLine = range.endLine
    return {
      lines: { startLine: staticStartLine, endLine: staticEndLine },
      getText: () => {
        const currentLines = lines()
        return currentLines
          .filter(line => line.num !== null && line.num >= staticStartLine && line.num <= staticEndLine)
          .map(line => line.text)
          .join('\n')
      },
      language: guessLanguage(props.filePath) ?? '',
      anchorRect,
      preserveOnMouseDown: isCodeGutterEventPath,
      onClear: () => {
        setGutterAnchorRect(undefined)
        updateSelection(null, null)
      },
    }
  })

  // Pressing Escape while visible clears active line selection when uncontrolled
  // (parent controllers such as `MarkdownFileView` own Escape across all their panes).
  createEffect(() => {
    if (isControlled() || props.visible === false || effectiveSelectedLines() === null)
      return
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || isEscapeBlockedByFocus(event))
        return
      setGutterAnchorRect(undefined)
      updateSelection(null, null)
    }
    document.addEventListener('keydown', handleKeyDown)
    onCleanup(() => document.removeEventListener('keydown', handleKeyDown))
  })

  // Uncontrolled navigation target handling (skipped when parent controls selection, e.g. MarkdownFileView).
  let lastHandledNonce = 0

  // Clear stale line selections when underlying file content reloads in uncontrolled mode.
  createEffect(on(lines, () => {
    if (isControlled())
      return
    const pending = props.navigationTarget
    if (pending && pending.nonce !== lastHandledNonce)
      return
    setGutterAnchorRect(undefined)
    setInternalSelectedLines(null)
    setInternalSelectionOrigin(null)
    setInternalScrollToLine(undefined)
  }, { defer: true }))

  createEffect(() => {
    if (isControlled())
      return
    const target = props.navigationTarget
    if (!target || target.nonce === lastHandledNonce)
      return
    lastHandledNonce = target.nonce

    const range = resolveNavigationLineRange(target)
    if (range === null) {
      if (target.origin !== 'history')
        showWarnToast(formatAnchorNotFoundMessage(target.fragment))
      props.onNavigationConsumed?.(target.nonce)
      return
    }

    const allLines = lines()
    const { lines: displayedLines, limited: displayLimited } = limitTextLinesForDisplay(allLines)
    let minDisplayed = 1
    let maxDisplayed = displayedLines.length
    let sawNum = false
    for (const ln of displayedLines) {
      if (ln.num !== null) {
        if (!sawNum || ln.num < minDisplayed)
          minDisplayed = ln.num
        if (!sawNum || ln.num > maxDisplayed)
          maxDisplayed = ln.num
        sawNum = true
      }
    }
    const resolved = resolveDisplayedLineRange(
      range,
      allLines.length,
      displayedLines.length,
      displayLimited,
      props.isTruncated === true,
      sawNum ? minDisplayed : 1,
      sawNum ? maxDisplayed : displayedLines.length,
    )
    if (resolved.errorMessage !== undefined) {
      if (target.origin !== 'history')
        showWarnToast(resolved.errorMessage)
      props.onNavigationConsumed?.(target.nonce)
      return
    }

    setGutterAnchorRect(undefined)
    updateSelection(resolved.range, 'navigation')
    setInternalScrollToLine({ line: resolved.range.startLine, nonce: target.nonce })
    props.onNavigationConsumed?.(target.nonce)
  })

  /** Where each side chat about this version shows. */
  const sideChatPlaces = createMemo(() => {
    const places = new Map<string, SideChatPlace>()
    const { lines: displayedLines, limited } = limitTextLinesForDisplay(lines())
    const numbers = new Set<number>()
    for (const line of displayedLines) {
      if (line.num !== null)
        numbers.add(line.num)
    }
    for (const { id, anchor } of comments?.sideChats?.() ?? []) {
      // A selection in rendered Markdown or HTML has no line.
      if (anchor.target.case !== 'fileLines')
        continue
      const { startLine, endLine } = anchor.target.value
      places.set(id, numbers.has(endLine || startLine)
        ? 'placed'
        : props.isTruncated || limited ? 'past' : 'missing')
    }
    return places
  })
  // A computation, because the jump of the viewer reads the places in an effect, and the effects of a parent run first.
  createComputed(() => comments?.reportSideChats?.(overlayKey, sideChatPlaces()))

  const lineDraftsBySlot = createMemo(() => {
    const map = new Map<string, ReviewDraftComment[]>()
    const commented = new Set<number>()
    const annotations: LineAnnotation[] = []
    const seenSlots = new Set<string>()

    const registerSlot = (lineNumber: number): string => {
      const slotName = getLineAnnotationName({ lineNumber })
      if (!seenSlots.has(slotName)) {
        seenSlots.add(slotName)
        annotations.push({ lineNumber })
      }
      return slotName
    }

    for (const comment of comments?.draftComments() ?? []) {
      const target = comment.anchor?.target
      let startLine: number
      let endLine: number
      if (target?.case === 'fileLines') {
        startLine = target.value.startLine
        endLine = target.value.endLine
      }
      else if (target?.case === 'fileDiff') {
        const a = target.value
        if (a.side === ReviewCommentSide.OLD) {
          startLine = a.oldStartLine
          endLine = a.oldEndLine
        }
        else {
          startLine = a.newStartLine || a.oldStartLine
          endLine = a.newEndLine || a.newStartLine || a.oldEndLine || a.oldStartLine
        }
      }
      else {
        continue
      }
      const anchorLine = endLine || startLine
      if (anchorLine < 1)
        continue
      const slotName = registerSlot(anchorLine)
      const list = map.get(slotName) ?? []
      list.push(comment)
      map.set(slotName, list)
      if (startLine >= 1) {
        for (let l = startLine; l <= Math.max(startLine, endLine); l++)
          commented.add(l)
      }
    }

    const sideChats = new Map<string, string[]>()
    for (const { id, anchor } of comments?.sideChats?.() ?? []) {
      if (anchor.target.case !== 'fileLines' || sideChatPlaces().get(id) !== 'placed')
        continue
      const { startLine, endLine } = anchor.target.value
      const slotName = registerSlot(endLine || startLine)
      sideChats.set(slotName, [...sideChats.get(slotName) ?? [], id])
      for (let l = startLine; l <= Math.max(startLine, endLine); l++)
        commented.add(l)
    }

    let composerSlot: string | undefined
    const composer = comments?.activeLinesComposer?.()
    if (composer) {
      const a = composer.target.anchor.target.value
      const lineNum = a.endLine || a.startLine
      if (lineNum >= 1)
        composerSlot = registerSlot(lineNum)
    }

    return { map, sideChats, commented, annotations, composerSlot }
  })

  createEffect(() => {
    if (!draftCommentsStore)
      return
    const normalizeRefBase = (base: string) =>
      (!base || base === 'working' ? 'working' : base === 'base' ? 'merge-base' : base)
    const activeBase = comments?.activeDiffBase?.()
    const normalizedActive = activeBase ? normalizeRefBase(activeBase) : undefined
    const allLines = lines()
    const { lines: displayedLines, limited: displayLimited } = limitTextLinesForDisplay(allLines)

    const states = new Map<string, boolean>()
    for (const comment of comments?.draftComments() ?? []) {
      const target = comment.anchor?.target
      if (target?.case !== 'fileLines')
        continue
      const a = target.value
      if (normalizedActive && normalizeRefBase(a.diffBase) !== normalizedActive)
        continue
      const anchorLine = a.endLine || a.startLine
      if (anchorLine < 1) {
        states.set(comment.id, true)
        continue
      }
      if ((props.isTruncated || displayLimited) && anchorLine > displayedLines.length)
        continue
      states.set(comment.id, anchorLine > allLines.length)
    }
    draftCommentsStore.reportOverlayAnchors(overlayKey, states)
  })

  const renderAnnotationSlot = (slotName: string): JSX.Element => renderInlineAnnotationSlot({
    slotName,
    workerId: () => comments?.workerId(),
    comments: () => lineDraftsBySlot().map.get(slotName) ?? [],
    sideChatIds: () => lineDraftsBySlot().sideChats.get(slotName) ?? [],
    highlightedCommentId: () => comments?.highlightedCommentId?.(),
    disabled: () => comments?.disabled?.(),
    activeComposer: () => comments?.activeLinesComposer?.(),
    composerSlot: () => lineDraftsBySlot().composerSlot,
  })

  const resolveLineCommentTarget = createFileLinesCommentTargetResolver(() =>
    comments?.fileAnchorMeta?.() ?? { filePath: props.filePath, workingDir: '', diffBase: 'working' },
  )

  return (
    <div
      class={props.containerClass ?? styles.textViewContainer}
      ref={(element) => {
        props.containerRef?.(element)
        props.position?.registerPane('source', { element, beforeRestore: props.onProgrammaticScroll })
      }}
      onScroll={event => props.onScroll?.(event)}
    >
      <SelectionQuotePopover
        active={props.visible !== false}
        destination={props.selectionDestination}
        sourceFilePath={props.filePath}
        selectedLineExcerpt={selectedLineExcerpt()}
        resolveCommentTarget={resolveLineCommentTarget}
        onSelectionActiveChange={setTextSelectionActive}
      >
        <ReadResultView
          viewerReadiness={props.viewerReadiness}
          lines={lines()}
          filePath={props.filePath}
          context={readContext}
          selectedLines={effectiveSelectedLines()}
          selectableLines={true}
          onUserSelectLines={handleUserSelectLines}
          lineAnnotations={lineDraftsBySlot().annotations}
          renderAnnotationSlot={lineDraftsBySlot().annotations.length > 0 ? renderAnnotationSlot : undefined}
          commentedLines={lineDraftsBySlot().commented}
          scrollToLine={effectiveScrollToLine()}
          onProgrammaticScroll={props.onProgrammaticScroll}
          onPostRender={props.onPostRender}
        />
      </SelectionQuotePopover>
    </div>
  )
}
