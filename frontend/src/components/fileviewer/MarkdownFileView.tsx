import type { JSX } from 'solid-js'
import type { NumberedFileLine } from '../chat/model/readFileResult'
import type { TextSelectionOrigin } from './TextFileView'
import type { MarkdownRenderContext } from '~/components/chat/renderContext'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { FileNavigationTarget, LineRange } from '~/lib/linkFragments'
import type { FileDisplayMode } from '~/stores/tab.types'
import { createEffect, createMemo, createRenderEffect, createSignal, on, onCleanup, Show } from 'solid-js'
import { markdownContent } from '~/components/chat/markdownEditor/markdownContent.css'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { limitTextLinesForDisplay } from '~/components/chat/safeTextDisplay'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { showWarnToast } from '~/components/common/Toast'
import {
  decodeFragment,
  findMarkdownAnchorElement,
  findMarkdownAnchorLine,
  findSourceLineBlocks,
  MARKDOWN_ANCHOR_TARGET_ATTRIBUTE,
  MARKDOWN_DOCUMENT_ATTRIBUTE,
  MARKDOWN_LINE_SELECTED_ATTRIBUTE,
  MARKDOWN_LINE_START_ATTRIBUTE,
  parseLineFragment,
  scrollElementIntoViewWithClearance,
} from '~/lib/linkFragments'
import { requestMarkdownDocument } from '~/lib/renderMarkdown'
import { floatingToolbarClearancePx } from '~/styles/tokens'
import * as styles from './FileViewer.css'
import { formatLineOutOfBoundsMessage, isEscapeBlockedByFocus, splitNumberedLines, TextFileView } from './TextFileView'

type MarkdownSelectionOrigin = 'navigation' | 'gutter' | 'anchor' | null

function clearAttribute(root: Element | null, attribute: string): void {
  if (!root)
    return
  for (const el of root.querySelectorAll(`[${attribute}]`))
    el.removeAttribute(attribute)
}

export function MarkdownFileView(props: {
  content: Uint8Array
  filePath: string
  totalSize: number
  /** Controlled view mode (render / source / split). */
  mode: FileDisplayMode
  visible?: boolean | undefined
  isTruncated?: boolean | undefined
  navigationTarget?: FileNavigationTarget | undefined
  onRequestDisplayMode?: ((mode: FileDisplayMode) => void) | undefined
  onNavigationConsumed?: ((nonce: number) => void) | undefined
  selectionDestination?: SelectionDestination | undefined
}): JSX.Element {
  const [renderedSelectionActive, setRenderedSelectionActive] = createSignal(false)
  const [selectedLines, setSelectedLines] = createSignal<LineRange | null>(null)
  const [selectionOrigin, setSelectionOrigin] = createSignal<MarkdownSelectionOrigin>(null)
  const [scrollToLine, setScrollToLine] = createSignal<{ line: number, nonce: number } | undefined>(undefined)
  const [renderedRevision, setRenderedRevision] = createSignal(0)
  const [localTarget, setLocalTarget] = createSignal<FileNavigationTarget | undefined>(undefined)
  let nextLocalNonce = -1

  const text = createMemo(() => new TextDecoder().decode(props.content))
  const lines = createMemo((): NumberedFileLine[] => splitNumberedLines(text()))
  const display = createMemo(() => limitTextLinesForDisplay(lines()))
  const renderedDoc = createMemo(() => requestMarkdownDocument(text(), undefined, false, true))

  const modeValue = createMemo(() => props.mode)

  // Reset renderedRevision synchronously only when the display mode or file text
  // actually changes, so navigation waits for the newly mounted MarkdownText to
  // apply its DOM without resetting on unrelated parent prop notifications.
  createRenderEffect(on([
    modeValue,
    text,
  ], () => {
    setRenderedRevision(0)
  }))

  // Proportional scroll sync for side-by-side view with cancellable programmatic guard.
  let renderedContainerRef: HTMLDivElement | undefined
  let rightRef: HTMLDivElement | undefined
  let ignoreScroll = false
  let ignoreScrollFrame: number | undefined

  const pauseScrollSync = (): void => {
    if (ignoreScrollFrame !== undefined)
      cancelAnimationFrame(ignoreScrollFrame)
    ignoreScroll = true
    ignoreScrollFrame = requestAnimationFrame(() => {
      ignoreScrollFrame = undefined
      ignoreScroll = false
    })
  }

  onCleanup(() => {
    if (ignoreScrollFrame !== undefined) {
      cancelAnimationFrame(ignoreScrollFrame)
      ignoreScrollFrame = undefined
    }
  })

  const syncScroll = (source: HTMLDivElement | undefined, target: HTMLDivElement | undefined): void => {
    if (ignoreScroll || !source || !target)
      return
    pauseScrollSync()
    const max = source.scrollHeight - source.clientHeight
    const ratio = max > 0
      ? source.scrollTop / max
      : 0
    target.scrollTop = ratio * (target.scrollHeight - target.clientHeight)
  }

  const renderedRoot = (): HTMLElement | null =>
    renderedContainerRef?.querySelector<HTMLElement>(`[${MARKDOWN_DOCUMENT_ATTRIBUTE}]`) ?? null

  const renderedContext: MarkdownRenderContext = {
    textSelectionActive: renderedSelectionActive,
    sourceLines: true,
    anchorScrollClearancePx: floatingToolbarClearancePx,
    onContentApplied: () => setRenderedRevision(n => n + 1),
    onAnchorJump: () => {
      setSelectedLines(null)
      setSelectionOrigin(null)
    },
    onUnresolvedFragment: (rawFragment) => {
      const decoded = decodeFragment(rawFragment)
      if (!decoded)
        return
      setLocalTarget({ fragment: decoded, nonce: nextLocalNonce-- })
    },
  }

  const consumeTarget = (nonce: number): void => {
    if (nonce < 0) {
      if (localTarget()?.nonce === nonce)
        setLocalTarget(undefined)
      return
    }
    props.onNavigationConsumed?.(nonce)
  }

  // Keep `[data-md-line-selected]` synchronized across mode toggles, theme re-renders,
  // and anchor-then-line jumps while preserving `[data-md-anchor-target]` during split
  // real-anchor jumps (`selectionOrigin === 'anchor'`).
  createEffect(() => {
    const mode = props.mode
    const range = selectedLines()
    const origin = selectionOrigin()
    const revision = renderedRevision()
    if ((mode !== 'render' && mode !== 'split') || revision === 0)
      return
    const root = renderedRoot()
    if (!root)
      return
    clearAttribute(root, MARKDOWN_LINE_SELECTED_ATTRIBUTE)
    if (range !== null && origin !== 'anchor') {
      clearAttribute(root, MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)
      for (const block of findSourceLineBlocks(root, range))
        block.setAttribute(MARKDOWN_LINE_SELECTED_ATTRIBUTE, '')
    }
  })

  // Pressing Escape in render or split mode clears line selections and anchor targets.
  createEffect(() => {
    if ((props.mode !== 'render' && props.mode !== 'split') || props.visible === false)
      return
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || isEscapeBlockedByFocus(event))
        return
      setSelectedLines(null)
      setSelectionOrigin(null)
      clearAttribute(renderedContainerRef ?? null, MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)
    }
    document.addEventListener('keydown', handleKeyDown)
    onCleanup(() => document.removeEventListener('keydown', handleKeyDown))
  })

  const activeTarget = (): FileNavigationTarget | undefined => props.navigationTarget ?? localTarget()

  // Resolve incoming navigation targets: real anchor first, then line-range fallback, else warn.
  let lastConsumedTargetNonce: number | undefined
  createEffect(() => {
    const target = activeTarget()
    if (!target || target.nonce === lastConsumedTargetNonce)
      return
    const doc = renderedDoc()
    if (doc === undefined)
      return
    const mode = props.mode
    let root: HTMLElement | null = null
    if (mode === 'render' || mode === 'split') {
      if (renderedRevision() === 0)
        return
      root = renderedRoot()
      if (!root)
        return
    }

    const totalLines = lines().length
    const { lines: displayedLines, limited: displayLimited } = display()
    const displayedCount = displayedLines.length

    const finish = () => {
      lastConsumedTargetNonce = target.nonce
      consumeTarget(target.nonce)
    }

    // 1. Real anchor first.
    if (target.fragment) {
      if ((mode === 'render' || mode === 'split') && root) {
        const anchorEl = findMarkdownAnchorElement(root, target.fragment)
        if (anchorEl) {
          clearAttribute(root, MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)
          clearAttribute(root, MARKDOWN_LINE_SELECTED_ATTRIBUTE)
          anchorEl.setAttribute(MARKDOWN_ANCHOR_TARGET_ATTRIBUTE, '')
          if (mode === 'split')
            pauseScrollSync()
          scrollElementIntoViewWithClearance(anchorEl, floatingToolbarClearancePx)
          if (mode === 'split') {
            const rawStart = Number(anchorEl.getAttribute(MARKDOWN_LINE_START_ATTRIBUTE))
            const anchorLine = Number.isSafeInteger(rawStart) && rawStart >= 1
              ? rawStart
              : findMarkdownAnchorLine(doc.anchors, target.fragment)
            if (anchorLine !== null && anchorLine <= displayedCount) {
              setSelectionOrigin('anchor')
              setSelectedLines({ startLine: anchorLine, endLine: anchorLine })
              setScrollToLine({ line: anchorLine, nonce: target.nonce })
            }
            else {
              setSelectedLines(null)
              setSelectionOrigin(null)
            }
          }
          else {
            setSelectedLines(null)
            setSelectionOrigin(null)
          }
          finish()
          return
        }
      }
      else if (mode === 'source') {
        const anchorLine = findMarkdownAnchorLine(doc.anchors, target.fragment)
        if (anchorLine !== null) {
          if (anchorLine > displayedCount) {
            showWarnToast(formatLineOutOfBoundsMessage(
              anchorLine,
              totalLines,
              displayedCount,
              displayLimited,
              props.isTruncated === true,
            ))
            finish()
            return
          }
          setSelectionOrigin('navigation')
          setSelectedLines({ startLine: anchorLine, endLine: anchorLine })
          setScrollToLine({ line: anchorLine, nonce: target.nonce })
          finish()
          return
        }
      }
    }

    // 2. Line / range fallback.
    const range = target.lineRange ?? (target.fragment
      ? parseLineFragment(target.fragment)
      : null)
    if (range !== null) {
      if (range.startLine > displayedCount) {
        showWarnToast(formatLineOutOfBoundsMessage(
          range.startLine,
          totalLines,
          displayedCount,
          displayLimited,
          props.isTruncated === true,
        ))
        finish()
        return
      }
      const clampedRange: LineRange = {
        startLine: range.startLine,
        endLine: Math.min(range.endLine, displayedCount),
      }
      if (mode === 'render' && root) {
        const blocks = findSourceLineBlocks(root, clampedRange)
        if (blocks.length > 0) {
          setSelectionOrigin('navigation')
          setSelectedLines(clampedRange)
          scrollElementIntoViewWithClearance(blocks[0]!, floatingToolbarClearancePx)
          finish()
          return
        }
        // Unrendered line (frontmatter, blank line, reference definition, HTML comment):
        // switch to Source without consuming so Source scrolls & consumes on mode change.
        setSelectionOrigin('navigation')
        setSelectedLines(clampedRange)
        if (props.onRequestDisplayMode)
          props.onRequestDisplayMode('source')
        else
          finish()
        return
      }
      if (mode === 'split') {
        pauseScrollSync()
        setSelectionOrigin('navigation')
        setSelectedLines(clampedRange)
        setScrollToLine({ line: clampedRange.startLine, nonce: target.nonce })
        const blocks = root
          ? findSourceLineBlocks(root, clampedRange)
          : []
        if (blocks.length > 0)
          scrollElementIntoViewWithClearance(blocks[0]!, floatingToolbarClearancePx)
        finish()
        return
      }
      setSelectionOrigin('navigation')
      setSelectedLines(clampedRange)
      setScrollToLine({ line: clampedRange.startLine, nonce: target.nonce })
      finish()
      return
    }

    // 3. Neither real anchor nor valid line range.
    showWarnToast(`Anchor "#${target.fragment ?? ''}" not found`)
    finish()
  })

  const textSelectionOrigin = (): TextSelectionOrigin => {
    const origin = selectionOrigin()
    return origin === 'anchor'
      ? 'navigation'
      : origin
  }

  const handleTextSelectedLinesChange = (range: LineRange | null, origin: TextSelectionOrigin): void => {
    setSelectedLines(range)
    setSelectionOrigin(origin)
  }

  return (
    <div class={styles.toggleViewContainer}>
      <Show when={props.mode === 'render'}>
        <div
          class={styles.markdownContainer}
          ref={(el) => {
            renderedContainerRef = el
          }}
        >
          <SelectionQuotePopover
            active={props.visible !== false}
            destination={props.selectionDestination}
            sourceFilePath={props.filePath}
            onSelectionActiveChange={setRenderedSelectionActive}
          >
            <MarkdownText text={text()} context={renderedContext} />
          </SelectionQuotePopover>
        </div>
      </Show>
      <Show when={props.mode === 'split'}>
        <div class={styles.splitContainer}>
          <div
            class={styles.splitPane}
            ref={(el) => {
              renderedContainerRef = el
            }}
            onScroll={() => syncScroll(renderedContainerRef, rightRef)}
          >
            <SelectionQuotePopover
              active={props.visible !== false}
              destination={props.selectionDestination}
              sourceFilePath={props.filePath}
              onSelectionActiveChange={setRenderedSelectionActive}
            >
              <MarkdownText text={text()} class={`${styles.splitPaneMarkdown} ${markdownContent}`} context={renderedContext} />
            </SelectionQuotePopover>
          </div>
          <div class={styles.splitDivider} />
          <TextFileView
            content={props.content}
            filePath={props.filePath}
            totalSize={props.totalSize}
            visible={props.visible}
            isTruncated={props.isTruncated}
            selectedLines={selectedLines()}
            selectionOrigin={textSelectionOrigin()}
            onSelectedLinesChange={handleTextSelectedLinesChange}
            scrollToLine={scrollToLine()}
            onProgrammaticScroll={pauseScrollSync}
            containerClass={`${styles.splitPane} ${styles.splitPaneSource}`}
            containerRef={(el) => {
              rightRef = el
            }}
            onScroll={() => syncScroll(rightRef, renderedContainerRef)}
            selectionDestination={props.selectionDestination}
          />
        </div>
      </Show>
      <Show when={props.mode === 'source'}>
        <TextFileView
          content={props.content}
          filePath={props.filePath}
          totalSize={props.totalSize}
          visible={props.visible}
          isTruncated={props.isTruncated}
          selectedLines={selectedLines()}
          selectionOrigin={textSelectionOrigin()}
          onSelectedLinesChange={handleTextSelectedLinesChange}
          scrollToLine={scrollToLine()}
          selectionDestination={props.selectionDestination}
        />
      </Show>
    </div>
  )
}
