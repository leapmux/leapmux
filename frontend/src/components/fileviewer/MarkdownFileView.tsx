import type { JSX } from 'solid-js'
import type { NumberedFileLine } from '../chat/model/readFileResult'
import type { InlineLinesComposerState, TextSelectionOrigin } from './TextFileView'
import type { FileAttachment } from '~/components/chat/attachments'
import type { MarkdownRenderContext } from '~/components/chat/renderContext'
import type { RenderReadinessScope } from '~/components/chat/renderReadiness'
import type { SelectionCommentTarget } from '~/components/common/selectionComment'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { ViewerPositionController } from '~/components/common/viewerPosition'
import type { ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { FileNavigationTarget, LineRange } from '~/lib/linkFragments'
import type { FileDisplayMode } from '~/stores/tab.types'
import { createEffect, createMemo, createRenderEffect, createSignal, createUniqueId, on, onCleanup, Show, untrack } from 'solid-js'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { MarkdownToc } from '~/components/chat/markdownToc/MarkdownToc'
import { VIEWER_TOC_RIGHT_OFFSET } from '~/components/chat/markdownToc/MarkdownToc.css'
import { limitTextLinesForDisplay } from '~/components/chat/safeTextDisplay'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { showWarnToast } from '~/components/common/Toast'
import { FloatingCommentOverlay } from '~/components/review/FloatingCommentOverlay'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { bindElementSignal } from '~/lib/keyedElementRefs'
import {
  activateMarkdownAnchorTarget,
  clearMarkdownDocumentAttribute,
  findMarkdownAnchorElement,
  findMarkdownAnchorLine,
  findSourceLineBlocks,
  formatAnchorNotFoundMessage,
  MARKDOWN_ANCHOR_TARGET_ATTRIBUTE,
  MARKDOWN_DOCUMENT_ATTRIBUTE,
  MARKDOWN_LINE_SELECTED_ATTRIBUTE,
  MARKDOWN_LINE_START_ATTRIBUTE,
  resolveNavigationLineRange,
  scrollElementIntoViewWithClearance,
} from '~/lib/linkFragments'
import { requestMarkdownDocument } from '~/lib/renderMarkdown'
import { isEscapeBlockedByFocus } from '~/lib/textInputBehavior'
import * as styles from './FileViewer.css'
import { resolveDisplayedLineRange, splitNumberedLines, TextFileView } from './TextFileView'

type MarkdownSelectionOrigin = 'navigation' | 'gutter' | 'anchor' | null

interface ActiveNavigationTarget {
  source: 'external' | 'local'
  target: FileNavigationTarget
}

export function MarkdownFileView(props: {
  position?: ViewerPositionController | undefined
  viewerReadiness?: RenderReadinessScope | undefined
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
  workerId?: string | undefined
  draftComments?: readonly ReviewDraftComment[] | undefined
  activeLinesComposer?: InlineLinesComposerState | undefined
  pendingQuoteTarget?: Extract<SelectionCommentTarget, { kind: 'file_quote' }> | undefined
  onSaveQuoteComment?: ((body: string, attachments: readonly FileAttachment[]) => Promise<boolean>) | undefined
  onCancelQuoteComment?: (() => void) | undefined
  highlightedCommentId?: string | undefined
  onHighlightedCommentHandled?: (() => void) | undefined
  commentsDisabled?: boolean | undefined
}): JSX.Element {
  const [renderedSelectionActive, setRenderedSelectionActive] = createSignal(false)
  const [selectedLines, setSelectedLines] = createSignal<LineRange | null>(null)
  const [selectionOrigin, setSelectionOrigin] = createSignal<MarkdownSelectionOrigin>(null)
  const [scrollToLine, setScrollToLine] = createSignal<{ line: number, nonce: number } | undefined>(undefined)
  const [renderedRevision, setRenderedRevision] = createSignal(0)
  const [localTarget, setLocalTarget] = createSignal<FileNavigationTarget | undefined>(undefined)
  const [blockUiState, setBlockUiState] = createSignal<ReadonlyMap<string, string>>(new Map())
  let nextLocalNonce = 1
  let nextScrollNonce = 1
  let lastConsumedExternalNonce: number | undefined
  let lastConsumedLocalNonce: number | undefined
  let appliedLineHighlight: { range: LineRange, revision: number } | null = null

  const text = createMemo(() => new TextDecoder().decode(props.content))
  const lines = createMemo((): NumberedFileLine[] => splitNumberedLines(text()))
  const modeValue = createMemo(() => props.mode)

  const activeTarget = (): ActiveNavigationTarget | undefined => {
    // Always read both reactive sources before returning so downstream effects
    // stay subscribed to `localTarget` even while an external target is active.
    const external = props.navigationTarget
    const local = localTarget()
    if (external && external.nonce !== lastConsumedExternalNonce)
      return { source: 'external', target: external }
    if (local && local.nonce !== lastConsumedLocalNonce)
      return { source: 'local', target: local }
    return undefined
  }

  // Only invoke the off-thread Markdown worker in Source mode when an active
  // fragment target needs `doc.anchors`; pure `:line` jumps in Source mode
  // resolve immediately without paying for a full Markdown parse/highlight.
  const needsMarkdownDoc = createMemo(() => modeValue() !== 'source' || Boolean(activeTarget()?.target.fragment))
  const renderedDoc = createMemo(() => (needsMarkdownDoc()
    ? requestMarkdownDocument(text(), undefined, { sourceLines: true })
    : undefined))

  // Proportional scroll sync for side-by-side view with cancellable programmatic guard.
  const [renderedScrollEl, setRenderedScrollEl] = createSignal<HTMLDivElement | undefined>(undefined)
  const [renderedContentEl, setRenderedContentEl] = createSignal<HTMLDivElement | undefined>(undefined)
  let rightRef: HTMLDivElement | undefined
  let ignoreScroll = false
  let ignoreScrollFrame: number | undefined

  // Reset renderedRevision and release detached pane refs / stale scrollToLine
  // synchronously when the display mode or file text actually changes.
  createRenderEffect(on([
    modeValue,
    text,
  ], ([nextMode]) => {
    setRenderedRevision(0)
    appliedLineHighlight = null
    if (nextMode === 'source') {
      setRenderedScrollEl(undefined)
      setRenderedContentEl(undefined)
    }
    if (nextMode === 'render')
      rightRef = undefined
    // Clear stale scrollToLine when switching away from a view unless an unconsumed
    // navigation target is about to scroll the newly mounted Source pane.
    if (activeTarget() === undefined)
      setScrollToLine(undefined)
  }))

  // Reset per-block UI state (details/mermaid/carousel) when viewing a different file.
  createEffect(on(() => props.filePath, () => {
    setBlockUiState(new Map())
  }, { defer: true }))

  // Clear stale selections when file text reloads with no pending navigation target.
  createEffect(on(text, () => {
    if (activeTarget() !== undefined)
      return
    setSelectedLines(null)
    setSelectionOrigin(null)
    setScrollToLine(undefined)
  }, { defer: true }))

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
    rightRef = undefined
  })

  // Layout can still dispatch scroll events in the frame that settles both panes.
  createEffect(on(() => props.viewerReadiness?.measurable(), (measurable) => {
    if (measurable && modeValue() === 'split')
      pauseScrollSync()
  }, { defer: true }))

  const syncScroll = (source: HTMLDivElement | undefined, target: HTMLDivElement | undefined): void => {
    if (ignoreScroll || props.position?.restoring() || props.viewerReadiness?.measurable() === false || !source || !target)
      return
    pauseScrollSync()
    const max = source.scrollHeight - source.clientHeight
    const ratio = max > 0
      ? source.scrollTop / max
      : 0
    target.scrollTop = ratio * (target.scrollHeight - target.clientHeight)
  }

  const renderedRoot = (): HTMLElement | null =>
    untrack(renderedScrollEl)?.querySelector<HTMLElement>(`[${MARKDOWN_DOCUMENT_ATTRIBUTE}]`) ?? null

  const applyLineSelectionBlocks = (root: HTMLElement, blocks: readonly HTMLElement[], range: LineRange, revision: number): void => {
    clearMarkdownDocumentAttribute(root, MARKDOWN_LINE_SELECTED_ATTRIBUTE)
    clearMarkdownDocumentAttribute(root, MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)
    for (const block of blocks)
      block.setAttribute(MARKDOWN_LINE_SELECTED_ATTRIBUTE, '')
    appliedLineHighlight = { range, revision }
  }

  const viewInstanceId = createUniqueId()
  const pageVisible = useDocumentVisibility()
  const isViewVisible = createMemo(() => props.visible !== false && pageVisible())
  const [visibilityReentryGeneration, setVisibilityReentryGeneration] = createSignal(0)
  // Bump the image cache scope when the tab or document becomes visible again so
  // embedded local images revalidate silently in place even when `.md` bytes are
  // unchanged; mode toggles keep `isViewVisible()` steady and issue zero RPCs.
  createEffect(on(isViewVisible, (visible) => {
    if (visible)
      setVisibilityReentryGeneration(n => n + 1)
  }, { defer: true }))
  const contentGeneration = createMemo(
    on(
      [() => props.filePath, () => props.content, visibilityReentryGeneration],
      (_inputs, _prevInputs, prev: number | undefined) => (prev ?? 0) + 1,
    ),
    0,
  )
  const imageScope = () => `file:${viewInstanceId}:${contentGeneration()}`

  const renderedContext: MarkdownRenderContext = {
    keepPreviousWhileRendering: true,
    get readiness() { return props.viewerReadiness },
    get imageScope() { return imageScope() },
    textSelectionActive: renderedSelectionActive,
    sourceLines: true,
    getBlockUiState: key => blockUiState().get(key),
    setBlockUiState: (key, value) => {
      setBlockUiState((prev) => {
        if (prev.get(key) === value)
          return prev
        const next = new Map(prev)
        next.set(key, value)
        return next
      })
    },
    onContentApplied: () => setRenderedRevision(n => n + 1),
    onAnchorJump: (anchor) => {
      props.position?.cancelRestore()
      if (modeValue() === 'split') {
        pauseScrollSync()
        const doc = renderedDoc()
        const anchorLine = findMarkdownAnchorLine(doc?.anchors, anchor)
        const { lines: displayedLines } = limitTextLinesForDisplay(lines())
        if (anchorLine !== null && anchorLine <= displayedLines.length) {
          setSelectionOrigin('anchor')
          setSelectedLines({ startLine: anchorLine, endLine: anchorLine })
          setScrollToLine({ line: anchorLine, nonce: nextScrollNonce++ })
          return
        }
      }
      setSelectedLines(null)
      setSelectionOrigin(null)
      setScrollToLine(undefined)
    },
    onUnresolvedFragment: (fragment) => {
      if (!fragment)
        return
      props.position?.cancelRestore()
      setLocalTarget({ fragment, nonce: nextLocalNonce++ })
    },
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
    if (
      range !== null
      && origin !== 'anchor'
      && appliedLineHighlight !== null
      && appliedLineHighlight.revision === revision
      && appliedLineHighlight.range.startLine === range.startLine
      && appliedLineHighlight.range.endLine === range.endLine
    ) {
      return
    }
    appliedLineHighlight = null
    clearMarkdownDocumentAttribute(root, MARKDOWN_LINE_SELECTED_ATTRIBUTE)
    if (range !== null && origin !== 'anchor') {
      clearMarkdownDocumentAttribute(root, MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)
      for (const block of findSourceLineBlocks(root, range))
        block.setAttribute(MARKDOWN_LINE_SELECTED_ATTRIBUTE, '')
      appliedLineHighlight = { range, revision }
    }
  })

  // Single document Escape listener across render, split, and source modes
  // (controlled `TextFileView` defers Escape to this controller).
  createEffect(() => {
    if (props.visible === false)
      return
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape' || isEscapeBlockedByFocus(event))
        return
      setSelectedLines(null)
      setSelectionOrigin(null)
      setScrollToLine(undefined)
      appliedLineHighlight = null
      clearMarkdownDocumentAttribute(renderedRoot(), MARKDOWN_ANCHOR_TARGET_ATTRIBUTE)
    }
    document.addEventListener('keydown', handleKeyDown)
    onCleanup(() => document.removeEventListener('keydown', handleKeyDown))
  })

  // Resolve incoming navigation targets: real anchor first, then line-range fallback, else warn.
  createEffect(() => {
    const active = activeTarget()
    if (!active)
      return
    const { source, target } = active
    const mode = props.mode
    const doc = needsMarkdownDoc()
      ? renderedDoc()
      : undefined
    if (needsMarkdownDoc() && doc === undefined)
      return
    let root: HTMLElement | null = null
    let currentRevision = 0
    if (mode === 'render' || mode === 'split') {
      currentRevision = renderedRevision()
      if (currentRevision === 0)
        return
      root = renderedRoot()
      if (!root)
        return
    }

    const allLines = lines()
    const { lines: displayedLines, limited: displayLimited } = limitTextLinesForDisplay(allLines)
    const displayedCount = displayedLines.length

    const finish = () => {
      if (source === 'local') {
        lastConsumedLocalNonce = target.nonce
        if (localTarget()?.nonce === target.nonce)
          setLocalTarget(undefined)
        return
      }
      lastConsumedExternalNonce = target.nonce
      props.onNavigationConsumed?.(target.nonce)
    }

    // 1. Real anchor first.
    if (target.fragment) {
      if ((mode === 'render' || mode === 'split') && root) {
        const anchorEl = findMarkdownAnchorElement(root, target.fragment)
        if (anchorEl) {
          appliedLineHighlight = null
          activateMarkdownAnchorTarget(anchorEl, {
            docRoots: [root],
            beforeScroll: mode === 'split'
              ? pauseScrollSync
              : undefined,
          })
          if (mode === 'split') {
            const rawStart = Number(anchorEl.getAttribute(MARKDOWN_LINE_START_ATTRIBUTE))
            const anchorLine = Number.isSafeInteger(rawStart) && rawStart >= 1
              ? rawStart
              : findMarkdownAnchorLine(doc?.anchors, target.fragment)
            if (anchorLine !== null && anchorLine <= displayedCount) {
              setSelectionOrigin('anchor')
              setSelectedLines({ startLine: anchorLine, endLine: anchorLine })
              setScrollToLine({ line: anchorLine, nonce: nextScrollNonce++ })
            }
            else {
              setSelectedLines(null)
              setSelectionOrigin(null)
              setScrollToLine(undefined)
            }
          }
          else {
            setSelectedLines(null)
            setSelectionOrigin(null)
            setScrollToLine(undefined)
          }
          finish()
          return
        }
      }
      else if (mode === 'source') {
        const anchorLine = findMarkdownAnchorLine(doc?.anchors, target.fragment)
        if (anchorLine !== null) {
          const resolved = resolveDisplayedLineRange(
            { startLine: anchorLine, endLine: anchorLine },
            allLines.length,
            displayedCount,
            displayLimited,
            props.isTruncated === true,
          )
          if (resolved.errorMessage !== undefined) {
            showWarnToast(resolved.errorMessage)
            finish()
            return
          }
          setSelectionOrigin('navigation')
          setSelectedLines(resolved.range)
          setScrollToLine({ line: resolved.range.startLine, nonce: nextScrollNonce++ })
          finish()
          return
        }
      }
    }

    // 2. Line / range fallback.
    const range = resolveNavigationLineRange(target)
    if (range !== null) {
      const resolved = resolveDisplayedLineRange(
        range,
        allLines.length,
        displayedCount,
        displayLimited,
        props.isTruncated === true,
      )
      if (resolved.errorMessage !== undefined) {
        showWarnToast(resolved.errorMessage)
        finish()
        return
      }
      const clampedRange = resolved.range
      if (mode === 'render' && root) {
        const blocks = findSourceLineBlocks(root, clampedRange)
        if (blocks.length > 0) {
          applyLineSelectionBlocks(root, blocks, clampedRange, currentRevision)
          setSelectionOrigin('navigation')
          setSelectedLines(clampedRange)
          scrollElementIntoViewWithClearance(blocks[0]!)
          finish()
          return
        }
        // Unrendered line (blank line, reference definition, HTML comment):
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
        const blocks = root
          ? findSourceLineBlocks(root, clampedRange)
          : []
        if (root && blocks.length > 0)
          applyLineSelectionBlocks(root, blocks, clampedRange, currentRevision)
        setSelectionOrigin('navigation')
        setSelectedLines(clampedRange)
        setScrollToLine({ line: clampedRange.startLine, nonce: nextScrollNonce++ })
        if (blocks.length > 0)
          scrollElementIntoViewWithClearance(blocks[0]!)
        finish()
        return
      }
      setSelectionOrigin('navigation')
      setSelectedLines(clampedRange)
      setScrollToLine({ line: clampedRange.startLine, nonce: nextScrollNonce++ })
      finish()
      return
    }

    // 3. Neither real anchor nor valid line range.
    showWarnToast(formatAnchorNotFoundMessage(target.fragment))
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
    if (origin === 'gutter' || range === null)
      setScrollToLine(undefined)
  }

  const renderSourceView = (split: boolean): JSX.Element => (
    <TextFileView
      position={props.position}
      viewerReadiness={props.viewerReadiness}
      content={props.content}
      lines={lines()}
      filePath={props.filePath}
      totalSize={props.totalSize}
      visible={props.visible}
      isTruncated={props.isTruncated}
      selectedLines={selectedLines()}
      selectionOrigin={textSelectionOrigin()}
      onSelectedLinesChange={handleTextSelectedLinesChange}
      scrollToLine={scrollToLine()}
      onProgrammaticScroll={split
        ? pauseScrollSync
        : undefined}
      containerClass={split
        ? `${styles.splitPane} ${styles.splitPaneSource}`
        : undefined}
      containerRef={split
        ? (el) => {
            rightRef = el
          }
        : undefined}
      onScroll={split
        ? () => syncScroll(rightRef, untrack(renderedScrollEl))
        : undefined}
      selectionDestination={props.selectionDestination}
      workerId={props.workerId}
      draftComments={props.draftComments}
      activeComposer={props.activeLinesComposer}
      highlightedCommentId={props.highlightedCommentId}
      commentsDisabled={props.commentsDisabled}
    />
  )

  const bindRenderedScrollRef = bindElementSignal(setRenderedScrollEl)
  const bindRenderedContentRef = bindElementSignal(setRenderedContentEl)
  const quoteDrafts = createMemo(() =>
    (props.draftComments ?? []).filter(c => c.anchor?.target.case === 'fileQuote'),
  )

  const renderRenderedPane = (split: boolean): JSX.Element => (
    <>
      <div
        class={split
          ? `${styles.splitPane} ${styles.splitPaneMarkdown}`
          : styles.markdownContainer}
        ref={(el) => {
          bindRenderedScrollRef(el)
          props.position?.registerPane('rendered', { element: el, beforeRestore: pauseScrollSync })
        }}
        onScroll={(event) => {
          if (split)
            syncScroll(event.currentTarget, rightRef)
        }}
      >
        <div ref={bindRenderedContentRef} style={{ position: 'relative' }}>
          <SelectionQuotePopover
            active={props.visible !== false}
            destination={props.selectionDestination}
            sourceFilePath={props.filePath}
            onSelectionActiveChange={setRenderedSelectionActive}
          >
            <MarkdownText text={text()} context={renderedContext} />
          </SelectionQuotePopover>
          <Show when={quoteDrafts().length > 0 || props.pendingQuoteTarget !== undefined}>
            <FloatingCommentOverlay
              container={renderedContentEl}
              workerId={() => props.workerId ?? ''}
              comments={quoteDrafts}
              contentVersion={renderedRevision}
              contentReady={() => renderedRevision() > 0}
              pendingTarget={() => props.pendingQuoteTarget}
              onSavePending={props.onSaveQuoteComment}
              onCancelPending={props.onCancelQuoteComment}
              focusedCommentId={() => props.highlightedCommentId}
              onFocusedCommentHandled={props.onHighlightedCommentHandled}
              disabled={props.commentsDisabled}
            />
          </Show>
        </div>
      </div>
      <MarkdownToc
        mode="viewer"
        contentEl={renderedContentEl}
        scrollEl={renderedScrollEl}
        bottomClearancePx={split
          ? 12
          : 40}
        rightOffset={VIEWER_TOC_RIGHT_OFFSET}
        onAnchorJump={renderedContext.onAnchorJump}
      />
    </>
  )

  return (
    <div class={styles.toggleViewContainer}>
      <Show when={props.mode === 'render'}>
        {renderRenderedPane(false)}
      </Show>
      <Show when={props.mode === 'split'}>
        <div class={styles.splitContainer}>
          <div class={styles.splitPaneStage}>
            {renderRenderedPane(true)}
          </div>
          <div class={styles.splitDivider} />
          {renderSourceView(true)}
        </div>
      </Show>
      <Show when={props.mode === 'source'}>
        {renderSourceView(false)}
      </Show>
    </div>
  )
}
