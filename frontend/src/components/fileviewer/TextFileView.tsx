import type { JSX } from 'solid-js'
import type { NumberedFileLine } from '../chat/model/readFileResult'
import type { MarkdownRenderContext } from '~/components/chat/renderContext'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { SelectedLineExcerpt } from '~/components/common/SelectionQuotePopover'
import type { FileNavigationTarget, LineRange } from '~/lib/linkFragments'
import { createEffect, createMemo, createSignal, onCleanup } from 'solid-js'
import { ReadResultView } from '~/components/chat/results/ReadResultView'
import { limitTextLinesForDisplay } from '~/components/chat/safeTextDisplay'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { showWarnToast } from '~/components/common/Toast'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'
import { formatBytes } from '~/lib/formatBytes'
import { guessLanguage } from '~/lib/languageMap'
import { parseLineFragment } from '~/lib/linkFragments'
import { floatingToolbarClearancePx } from '~/styles/tokens'
import * as styles from './FileViewer.css'

export type TextSelectionOrigin = 'navigation' | 'gutter' | null

/** Split decoded file text into 1-based numbered lines, dropping a trailing empty line after a final `\n`. */
export function splitNumberedLines(text: string): NumberedFileLine[] {
  if (!text)
    return []
  const split = text.split('\n')
  if (split.length > 0 && split.at(-1) === '')
    split.pop()
  return split.map((line, i) => ({ num: i + 1, text: line }))
}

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

const OPEN_DIALOG_SELECTOR = '[role="dialog"]:not([aria-hidden="true"]), dialog[open]:not([aria-hidden="true"])'

function isEditableOrDialogElement(node: EventTarget | null): boolean {
  if (!(node instanceof Element))
    return false
  const tag = node.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA')
    return true
  if (node instanceof HTMLElement && node.isContentEditable)
    return true
  return node.closest(`[contenteditable="true"], [contenteditable=""], ${OPEN_DIALOG_SELECTOR}`) !== null
}

/** True when an Escape keydown should be left to an editable input or an open dialog. */
export function isEscapeBlockedByFocus(event: KeyboardEvent): boolean {
  if (event.defaultPrevented)
    return true
  if (isEditableOrDialogElement(event.target))
    return true
  let active: Element | null = document.activeElement
  while (active?.shadowRoot?.activeElement)
    active = active.shadowRoot.activeElement
  if (isEditableOrDialogElement(active))
    return true
  return document.querySelector(OPEN_DIALOG_SELECTOR) !== null
}

export function TextFileView(props: {
  content: Uint8Array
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
}): JSX.Element {
  const [textSelectionActive, setTextSelectionActive] = createSignal(false)
  const readContext: MarkdownRenderContext = { textSelectionActive }
  const text = createMemo(() => new TextDecoder().decode(props.content))
  const lines = createMemo((): NumberedFileLine[] => splitNumberedLines(text()))
  const display = createMemo(() => limitTextLinesForDisplay(lines()))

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
    const allLines = lines()
    const startIdx = Math.max(0, range.startLine - 1)
    const endIdx = Math.min(allLines.length, range.endLine)
    const excerptText = allLines.slice(startIdx, endIdx).map(line => line.text).join('\n')
    return {
      startLine: range.startLine,
      endLine: range.endLine,
      text: excerptText,
      language: guessLanguage(props.filePath) ?? '',
      anchorRect,
      onClear: () => {
        setGutterAnchorRect(undefined)
        updateSelection(null, null)
      },
    }
  })

  // Pressing Escape while visible clears active line selection (including quiet navigation highlights).
  createEffect(() => {
    if (props.visible === false || effectiveSelectedLines() === null)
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
  createEffect(() => {
    if (isControlled())
      return
    const target = props.navigationTarget
    if (!target || target.nonce === lastHandledNonce)
      return
    lastHandledNonce = target.nonce

    const range = target.lineRange ?? (target.fragment
      ? parseLineFragment(target.fragment)
      : null)
    if (range === null) {
      showWarnToast(`Anchor "#${target.fragment ?? ''}" not found`)
      props.onNavigationConsumed?.(target.nonce)
      return
    }

    const totalLines = lines().length
    const { lines: displayedLines, limited: displayLimited } = display()
    const displayedCount = displayedLines.length
    if (range.startLine > displayedCount) {
      showWarnToast(formatLineOutOfBoundsMessage(
        range.startLine,
        totalLines,
        displayedCount,
        displayLimited,
        props.isTruncated === true,
      ))
      props.onNavigationConsumed?.(target.nonce)
      return
    }

    const clamped: LineRange = {
      startLine: range.startLine,
      endLine: Math.min(range.endLine, displayedCount),
    }
    setGutterAnchorRect(undefined)
    updateSelection(clamped, 'navigation')
    setInternalScrollToLine({ line: clamped.startLine, nonce: target.nonce })
    props.onNavigationConsumed?.(target.nonce)
  })

  return (
    <div
      class={props.containerClass ?? styles.textViewContainer}
      ref={props.containerRef}
      onScroll={event => props.onScroll?.(event)}
    >
      <SelectionQuotePopover
        active={props.visible !== false}
        destination={props.selectionDestination}
        sourceFilePath={props.filePath}
        selectedLineExcerpt={selectedLineExcerpt()}
        onSelectionActiveChange={setTextSelectionActive}
      >
        <ReadResultView
          lines={lines()}
          filePath={props.filePath}
          context={readContext}
          selectedLines={effectiveSelectedLines()}
          selectableLines={true}
          onUserSelectLines={handleUserSelectLines}
          scrollToLine={effectiveScrollToLine()}
          scrollClearancePx={floatingToolbarClearancePx}
          onProgrammaticScroll={props.onProgrammaticScroll}
        />
      </SelectionQuotePopover>
    </div>
  )
}
