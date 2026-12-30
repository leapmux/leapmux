import type { LineAnnotation, SelectedLineRange, SupportedLanguages } from '@pierre/diffs'
import type { JSX } from 'solid-js'
import type { NumberedFileLine } from '../model/readFileResult'
import type { MarkdownRenderContext } from '../renderContext'
import type { RenderReadiness } from '../renderReadiness'
import type { TextDisplayLimits } from '../safeTextDisplay'
import type { LineRange } from '~/lib/linkFragments'
import type { PierreFileContents } from '~/lib/pierreSurface'
import { getLineAnnotationName } from '@pierre/diffs'
import { createEffect, createMemo, For, onCleanup, Show, untrack } from 'solid-js'
import { insert } from 'solid-js/web'
import { stripAnsiPrefix } from '~/lib/ansiControls'
import { joinClassNames } from '~/lib/classNames'
import { guessLanguage } from '~/lib/languageMap'
import {
  formatPierrePlainLine,
  PIERRE_TOKENIZE_MAX_LINE_LENGTH,
  sanitizePierreLine,
} from '~/lib/pierreConstants'
import { pierreSurfaceModule } from '~/lib/pierreSurfaceLoader'
import { dualFnv1a32 } from '~/lib/stringDigest'
import {
  codeViewContainer,
  codeViewContent,
  codeViewElision,
  codeViewLineNumber,
} from '../markdownEditor/codeViewStyles.css'
import {
  plainCodeAnnotationRow,
  plainCodeExpandLine,
  plainCodeGrid,
  plainCodeGutterNumber,
  plainCodeRow,
} from '../pierrePlainStyles.css'
import { shouldPauseSyntaxHighlighting } from '../renderContext'
import { useRenderReadiness, useReplacingReadiness } from '../renderReadiness'
import { LIMITED_TEXT_DISPLAY_NOTICE, limitTextLinesForDisplay } from '../safeTextDisplay'
import { toolResultPrompt } from '../toolStyles.css'
import { createPierrePrePaintHost, usePierreSurfaceLifecycle } from '../usePierreSurfaceLifecycle'
import { useReadResultScrollToLine } from './useReadResultScrollToLine'

interface ReadDomMetadata {
  lines: readonly NumberedFileLine[]
  lineNumWidth: string
  outputPreview: boolean
}

function setBooleanAttribute(el: HTMLElement, name: string, present: boolean): void {
  if (present) {
    if (!el.hasAttribute(name))
      el.setAttribute(name, '')
  }
  else if (el.hasAttribute(name)) {
    el.removeAttribute(name)
  }
}

/**
 * Reconcile LeapMux's `NumberedFileLine[]` gutter numbers, elision attributes,
 * column width, and `data-tool-output-preview` onto Pierre `File`'s Shadow DOM.
 */
function reconcilePierreFileDom(
  fileContainer: HTMLElement,
  shownLines: readonly NumberedFileLine[],
  lineNumWidth: string,
  outputPreview: boolean,
): void {
  if (fileContainer.style.getPropertyValue('--diffs-min-number-column-width') !== lineNumWidth)
    fileContainer.style.setProperty('--diffs-min-number-column-width', lineNumWidth)
  const shadow = fileContainer.shadowRoot
  if (shadow === null)
    return

  const numCols = shadow.querySelectorAll<HTMLElement>('[data-column-number]')
  const codeLines = shadow.querySelectorAll<HTMLElement>('[data-line]')
  const total = Math.max(shownLines.length, numCols.length, codeLines.length)

  for (let i = 0; i < total; i++) {
    const line = shownLines[i]
    const numCol = numCols[i]
    const codeLine = codeLines[i]

    if (line === undefined) {
      if (numCol !== undefined) {
        const contentEl = numCol.querySelector<HTMLElement>('[data-line-number-content]')
        if (contentEl !== null && contentEl.textContent !== '')
          contentEl.textContent = ''
        setBooleanAttribute(numCol, 'data-elision-row', false)
      }
      if (codeLine !== undefined) {
        codeLine.removeAttribute('data-line-num')
        setBooleanAttribute(codeLine, 'data-elision-row', false)
        setBooleanAttribute(codeLine, 'data-tool-output-preview', false)
      }
      continue
    }

    if (line.num !== null) {
      const label = String(line.num)
      if (numCol !== undefined) {
        const contentEl = numCol.querySelector<HTMLElement>('[data-line-number-content]')
        if (contentEl !== null && contentEl.textContent !== label)
          contentEl.textContent = label
        setBooleanAttribute(numCol, 'data-elision-row', false)
      }
      if (codeLine !== undefined) {
        if (codeLine.getAttribute('data-line-num') !== label)
          codeLine.setAttribute('data-line-num', label)
        setBooleanAttribute(codeLine, 'data-elision-row', false)
      }
    }
    else {
      if (numCol !== undefined) {
        const contentEl = numCol.querySelector<HTMLElement>('[data-line-number-content]')
        if (contentEl !== null && contentEl.textContent !== '')
          contentEl.textContent = ''
        setBooleanAttribute(numCol, 'data-elision-row', true)
      }
      if (codeLine !== undefined) {
        if (codeLine.hasAttribute('data-line-num'))
          codeLine.removeAttribute('data-line-num')
        setBooleanAttribute(codeLine, 'data-elision-row', true)
      }
    }

    if (codeLine !== undefined)
      setBooleanAttribute(codeLine, 'data-tool-output-preview', outputPreview)
  }
}

/** Map a Pierre 1-based visual row selection to normalized logical `NumberedFileLine.num` bounds, skipping elision rows (`num === null`). */
export function normalizePierreLineSelection(
  lines: readonly NumberedFileLine[],
  range: SelectedLineRange | null,
): LineRange | null {
  if (range === null)
    return null
  const lo = Math.min(range.start, range.end)
  const hi = Math.max(range.start, range.end)
  if (lo < 1)
    return null
  let firstNum: number | null = null
  let lastNum: number | null = null
  const maxIdx = Math.min(hi, lines.length)
  for (let row = lo; row <= maxIdx; row++) {
    const num = lines[row - 1]?.num ?? null
    if (num === null)
      continue
    if (firstNum === null)
      firstNum = num
    lastNum = num
  }
  if (firstNum === null || lastNum === null)
    return null
  return firstNum <= lastNum
    ? { startLine: firstNum, endLine: lastNum }
    : { startLine: lastNum, endLine: firstNum }
}

/** Map a logical `LineRange` to Pierre's 1-based visual row bounds, skipping elision rows. */
export function mapLineRangeToPierreRows(
  lines: readonly NumberedFileLine[],
  range: LineRange,
): SelectedLineRange | null {
  let startRow: number | null = null
  let endRow: number | null = null
  for (let i = 0; i < lines.length; i++) {
    const num = lines[i]!.num
    if (num === null || num < range.startLine || num > range.endLine)
      continue
    if (startRow === null)
      startRow = i + 1
    endRow = i + 1
  }
  if (startRow === null || endRow === null)
    return null
  return { start: startRow, end: endRow }
}

function sameSlotNames(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((name, idx) => name === b[idx])
}

function uniqueFileSlotNames(annotations: readonly LineAnnotation[] | undefined): string[] {
  if (!annotations || annotations.length === 0)
    return []
  const seen = new Set<string>()
  const names: string[] = []
  for (const ann of annotations) {
    const name = getLineAnnotationName(ann)
    if (!seen.has(name)) {
      seen.add(name)
      names.push(name)
    }
  }
  return names
}

function applyFileCommentedGutter(
  fileContainer: HTMLElement,
  shownLines: readonly NumberedFileLine[],
  commentedLines: ReadonlySet<number> | undefined,
): void {
  const shadow = fileContainer.shadowRoot
  if (!shadow)
    return
  const numCols = shadow.querySelectorAll<HTMLElement>('[data-column-number]')
  for (let i = 0; i < numCols.length; i++) {
    const col = numCols[i]!
    const lineNum = shownLines[i]?.num ?? null
    setBooleanAttribute(col, 'data-commented-line', lineNum !== null && commentedLines?.has(lineNum) === true)
  }
}

function PierreReadBody(props: {
  file: PierreFileContents
  lines: readonly NumberedFileLine[]
  lineNumWidth: string
  outputPreview: boolean
  paused: () => boolean
  selecting: () => boolean
  prePaint: boolean
  selectedLines: () => LineRange | null | undefined
  selectableLines: () => boolean
  lineAnnotations: readonly LineAnnotation[] | undefined
  renderAnnotationSlot: ((slotName: string) => JSX.Element) | undefined
  commentedLines: ReadonlySet<number> | undefined
  /** `endLine` is the line where the drag ended, which the selection toolbar shows at. */
  onUserSelectLines: (range: LineRange | null, endLine: number | undefined) => void
  onHostRef: (el: HTMLElement | undefined) => void
  onPainted: (renderedCacheKey: string | undefined, highlighted: boolean) => void
  onFailed: () => void
  onInitialRenderSettled: () => void
}): JSX.Element {
  const host = createPierrePrePaintHost(() => props.prePaint)
  untrack(() => props.onHostRef(host))
  onCleanup(() => props.onHostRef(undefined))

  const slotNames = createMemo(() => uniqueFileSlotNames(props.lineAnnotations), [], { equals: sameSlotNames })
  const annotationMarker = document.createComment('pierre-file-annotations')
  host.appendChild(annotationMarker)
  insert(host, () => (
    <Show when={props.renderAnnotationSlot}>
      {renderSlot => (
        <For each={slotNames()}>
          {slotName => (
            <div
              data-annotation-slot=""
              data-inline-comment-overlay=""
              data-selection-skip=""
              data-no-tap-select=""
              slot={slotName}
              style={{ 'white-space': 'normal' }}
            >
              {renderSlot()(slotName)}
            </div>
          )}
        </For>
      )}
    </Show>
  ), annotationMarker)

  const metadataByCacheKey = new Map<string, ReadDomMetadata>()
  let lastReconciled: ({ key: string } & ReadDomMetadata) | null = null
  let appliedSelectedLines = false

  const rememberMetadata = (key: string, meta: ReadDomMetadata): void => {
    metadataByCacheKey.set(key, meta)
    if (metadataByCacheKey.size > 2) {
      const keepRendered = lastReconciled?.key
      for (const existingKey of metadataByCacheKey.keys()) {
        if (existingKey !== key && existingKey !== keepRendered)
          metadataByCacheKey.delete(existingKey)
      }
    }
  }

  // Keep a single stable callback reference across reactive option reads so
  // `areOptionsEqual` in `pierreSurface.ts` never triggers redundant full re-renders.
  const handleLineSelectionEnd = (range: SelectedLineRange | null) => {
    const lines = untrack(() => props.lines)
    props.onUserSelectLines(normalizePierreLineSelection(lines, range), range === null
      ? undefined
      : lines[range.end - 1]?.num ?? undefined)
  }

  const syncSelectedLines = (inst: { setSelectedLines: (range: SelectedLineRange | null) => void }, range: LineRange | null | undefined) => {
    const mapped = range
      ? mapLineRangeToPierreRows(untrack(() => props.lines), range)
      : null
    if (mapped) {
      appliedSelectedLines = true
      inst.setSelectedLines(mapped)
    }
    else if (appliedSelectedLines) {
      appliedSelectedLines = false
      inst.setSelectedLines(null)
    }
  }

  const { createPierreFileSurface } = untrack(pierreSurfaceModule)!
  const surface = createPierreFileSurface({
    container: () => host,
    file: () => props.file,
    lineAnnotations: () => props.lineAnnotations,
    options: () => ({
      overflow: 'wrap',
      disableLineNumbers: false,
      disableFileHeader: true,
      ...(props.selectableLines()
        ? {
            enableLineSelection: true,
            onLineSelectionEnd: handleLineSelectionEnd,
          }
        : {}),
    }),
    paused: () => props.paused(),
    selecting: () => props.selecting(),
    onPostRender: (fileContainer, inst) => {
      if (inst.hasError()) {
        props.onFailed()
        return
      }
      const renderedKey = inst.renderedTarget()?.cacheKey ?? props.file.cacheKey
      const meta = renderedKey === props.file.cacheKey
        ? { lines: props.lines, lineNumWidth: props.lineNumWidth, outputPreview: props.outputPreview }
        : metadataByCacheKey.get(renderedKey)
      if (meta !== undefined) {
        reconcilePierreFileDom(fileContainer, meta.lines, meta.lineNumWidth, meta.outputPreview)
        applyFileCommentedGutter(fileContainer, meta.lines, untrack(() => props.commentedLines))
        lastReconciled = { key: renderedKey, ...meta }
        rememberMetadata(renderedKey, meta)
      }
      syncSelectedLines(inst, untrack(props.selectedLines))
      props.onPainted(
        inst.hasPre() && meta !== undefined
          ? renderedKey
          : undefined,
        fileContainer.getAttribute('data-pierre-highlighted') === 'true',
      )
    },
  })

  createEffect(() => {
    applyFileCommentedGutter(host, props.lines, props.commentedLines)
  })

  // Keep programmatic line selection synchronized with Pierre's Shadow DOM.
  createEffect(() => {
    const range = props.selectedLines()
    const inst = surface.instance()
    if (inst)
      syncSelectedLines(inst, range)
  })

  // Keep gutter numbers, elision flags, and preview markers in sync when
  // metadata props change for the ALREADY-COMMITTED file. Skip while paused,
  // selecting, or while a replacement file's highlight is still in flight so
  // old code rows never receive the replacement file's line numbers.
  createEffect(() => {
    const key = props.file.cacheKey
    const meta: ReadDomMetadata = {
      lines: props.lines,
      lineNumWidth: props.lineNumWidth,
      outputPreview: props.outputPreview,
    }
    rememberMetadata(key, meta)
    if (props.paused() || props.selecting())
      return
    const renderedKey = surface.instance()?.renderedTarget()?.cacheKey
    if (renderedKey === undefined || renderedKey !== key)
      return
    if (
      lastReconciled !== null
      && lastReconciled.key === renderedKey
      && lastReconciled.lines === meta.lines
      && lastReconciled.lineNumWidth === meta.lineNumWidth
      && lastReconciled.outputPreview === meta.outputPreview
    ) {
      return
    }
    reconcilePierreFileDom(host, meta.lines, meta.lineNumWidth, meta.outputPreview)
    lastReconciled = { key: renderedKey, ...meta }
  })

  // Runs right after `createPierreFileSurface`'s initial effect in the same
  // synchronous flush: if Pierre did not reveal synchronously, mount
  // `PlainReadBody` before frame 1.
  createEffect(() => {
    props.onInitialRenderSettled()
  })

  return host
}

function PlainReadBody(props: {
  lines: readonly NumberedFileLine[]
  lineNumWidth: string
  outputPreview: boolean
  isAnsi: boolean
  cutLongLines: boolean
  selectedLines?: LineRange | null | undefined
  selectableLines?: boolean | undefined
  lineAnnotations?: readonly LineAnnotation[] | undefined
  renderAnnotationSlot?: ((slotName: string) => JSX.Element) | undefined
  commentedLines?: ReadonlySet<number> | undefined
  onGutterClick?: ((lineNum: number, shiftKey: boolean) => void) | undefined
}): JSX.Element {
  const slotNameSet = createMemo(() => new Set(uniqueFileSlotNames(props.lineAnnotations)))
  const rowCellsByLineNum = new Map<number, { gutter?: HTMLElement, content?: HTMLElement }>()
  let markedNodes: HTMLElement[] = []

  // Update `data-selected-line` in O(changed lines) rather than subscribing 2*N
  // per-row computations to `props.selectedLines` on up to 16,384-line files.
  createEffect(() => {
    const range = props.selectedLines
    const currentLines = props.lines
    for (const node of markedNodes)
      node.removeAttribute('data-selected-line')
    markedNodes = []
    if (!range || currentLines.length === 0)
      return
    for (const line of currentLines) {
      if (line.num === null || line.num < range.startLine || line.num > range.endLine)
        continue
      const pair = rowCellsByLineNum.get(line.num)
      if (!pair)
        continue
      if (pair.gutter) {
        pair.gutter.setAttribute('data-selected-line', '')
        markedNodes.push(pair.gutter)
      }
      if (pair.content) {
        pair.content.setAttribute('data-selected-line', '')
        markedNodes.push(pair.content)
      }
    }
  })

  onCleanup(() => {
    markedNodes = []
    rowCellsByLineNum.clear()
  })

  const handleGridClick = (event: MouseEvent) => {
    if (!props.selectableLines || !(event.target instanceof Element))
      return
    const gutter = event.target.closest<HTMLElement>('[data-gutter]')
    if (!gutter || gutter.hasAttribute('data-elision-row'))
      return
    const rawNum = gutter.getAttribute('data-gutter-line-num')
    if (!rawNum)
      return
    const lineNum = Number(rawNum)
    if (!Number.isSafeInteger(lineNum) || lineNum < 1)
      return
    event.preventDefault()
    props.onGutterClick?.(lineNum, event.shiftKey)
  }

  return (
    <div
      class={plainCodeGrid}
      data-plain-read-grid=""
      data-selectable-gutter={props.selectableLines
        ? ''
        : undefined}
      style={{ '--diffs-min-number-column-width': props.lineNumWidth }}
      onClick={handleGridClick}
    >
      <For each={props.lines}>
        {(line) => {
          const sanitized = sanitizePierreLine(line.text)
          const formatted = createMemo(() => formatPierrePlainLine(
            sanitized,
            props.cutLongLines
              ? PIERRE_TOKENIZE_MAX_LINE_LENGTH
              : Number.POSITIVE_INFINITY,
            props.isAnsi
              ? stripAnsiPrefix
              : undefined,
          ))
          const isElision = line.num === null
          const registerCell = (role: 'gutter' | 'content', el: HTMLDivElement) => {
            if (line.num === null)
              return
            const lineNum = line.num
            let pair = rowCellsByLineNum.get(lineNum)
            if (!pair) {
              pair = {}
              rowCellsByLineNum.set(lineNum, pair)
            }
            pair[role] = el
            const currentRange = untrack(() => props.selectedLines)
            if (currentRange && lineNum >= currentRange.startLine && lineNum <= currentRange.endLine) {
              el.setAttribute('data-selected-line', '')
              markedNodes.push(el)
            }
            onCleanup(() => {
              const existing = rowCellsByLineNum.get(lineNum)
              if (existing && existing[role] === el) {
                delete existing[role]
                if (!existing.gutter && !existing.content)
                  rowCellsByLineNum.delete(lineNum)
              }
            })
          }
          const slotName = line.num !== null
            ? getLineAnnotationName({ lineNumber: line.num })
            : undefined
          return (
            <>
              <div class={plainCodeRow} data-plain-row="">
                <div
                  ref={el => registerCell('gutter', el)}
                  class={joinClassNames(codeViewLineNumber, isElision ? codeViewElision : undefined)}
                  data-gutter=""
                  data-gutter-line-num={line.num ?? undefined}
                  data-commented-line={line.num !== null && props.commentedLines?.has(line.num) ? '' : undefined}
                  data-elision-row={isElision
                    ? ''
                    : undefined}
                >
                  <span class={plainCodeGutterNumber}>
                    {isElision
                      ? ''
                      : String(line.num)}
                  </span>
                </div>
                <div
                  ref={el => registerCell('content', el)}
                  class={joinClassNames(codeViewContent, isElision ? codeViewElision : undefined)}
                  data-plain-line=""
                  data-line-num={line.num ?? undefined}
                  data-elision-row={isElision
                    ? ''
                    : undefined}
                  data-tool-output-preview={props.outputPreview ? '' : undefined}
                >
                  {formatted().text === '' && !formatted().cut
                    ? '\n'
                    : formatted().text}
                  {formatted().cut
                    ? <span class={plainCodeExpandLine} aria-hidden="true" />
                    : null}
                </div>
              </div>
              <Show when={slotName && props.renderAnnotationSlot && slotNameSet().has(slotName)}>
                <div
                  class={plainCodeAnnotationRow}
                  data-annotation-slot=""
                  data-inline-comment-overlay=""
                  data-selection-skip=""
                  data-no-tap-select=""
                >
                  {props.renderAnnotationSlot!(slotName!)}
                </div>
              </Show>
            </>
          )
        }}
      </For>
    </div>
  )
}

/**
 * Syntax-highlighted code view for single-file source views and Read tool
 * results. Renders through `@pierre/diffs` `File` backed by `@pierre/highlights`
 * in the worker pool, with a plain light-DOM fallback for premeasurement,
 * initial pause/selection holds, and unavailable WASM.
 */
export function ReadResultView(props: {
  viewerReadiness?: RenderReadiness | undefined
  lines: NumberedFileLine[]
  filePath?: string
  context?: MarkdownRenderContext
  /** When true, each line's content carries data-tool-output-preview. Set only for returned tool output. */
  outputPreview?: boolean
  displayLimits?: TextDisplayLimits | undefined
  selectedLines?: LineRange | null | undefined
  selectableLines?: boolean | undefined
  onUserSelectLines?: ((range: LineRange | null, anchorRect: () => DOMRect | null) => void) | undefined
  lineAnnotations?: readonly LineAnnotation[] | undefined
  renderAnnotationSlot?: ((slotName: string) => JSX.Element) | undefined
  commentedLines?: ReadonlySet<number> | undefined
  scrollToLine?: { line: number, nonce: number } | undefined
  scrollClearancePx?: number | undefined
  onProgrammaticScroll?: (() => void) | undefined
}): JSX.Element {
  const display = createMemo(() => limitTextLinesForDisplay<NumberedFileLine>(props.lines, props.displayLimits))
  const lines = () => display().lines
  const displayLimited = () => display().limited

  let containerEl: HTMLDivElement | undefined
  let pierreHostEl: HTMLElement | undefined
  let plainAnchorLine: number | null = null

  const guessedLang = createMemo(() => (props.filePath
    ? guessLanguage(props.filePath)
    : undefined))
  const isAnsiFile = () => guessedLang() === 'ansi'

  // Dynamic line number column width based on the largest line number. An elision
  // row has no number, and it can be the last row, so the width comes from the
  // largest number rather than from the last row.
  const lineNumWidth = createMemo(() => {
    let maxNum = 0
    for (const line of lines()) {
      if (line.num !== null && line.num > maxNum)
        maxNum = line.num
    }
    return `${Math.max(String(maxNum).length, 1)}ch`
  })

  const needsAnsiHighlightBeforeReveal = createMemo(() => {
    if (!isAnsiFile())
      return false
    return lines().some(line => line.text.includes('\x1B'))
  })

  const pierre = usePierreSurfaceLifecycle({
    hasContent: () => lines().length > 0,
    context: () => props.context,
    needsHighlightBeforeReveal: needsAnsiHighlightBeforeReveal,
  })

  const resolveLineElement = (lineNum: number): HTMLElement | null => {
    if (pierre.revealed() && pierreHostEl?.shadowRoot) {
      const pierreLine = pierreHostEl.shadowRoot.querySelector<HTMLElement>(
        `[data-line][data-line-num="${lineNum}"]`,
      )
      if (pierreLine?.isConnected)
        return pierreLine
    }
    const plainLine = containerEl?.querySelector<HTMLElement>(
      `[data-plain-line][data-line-num="${lineNum}"]`,
    )
    return plainLine?.isConnected
      ? plainLine
      : null
  }

  /** The line-number cell of a line, which a gutter selection starts and ends on. */
  const resolveGutterElement = (lineNum: number): HTMLElement | null => {
    if (pierre.revealed() && pierreHostEl?.shadowRoot) {
      const pierreGutter = pierreHostEl.shadowRoot.querySelector<HTMLElement>(`[data-column-number="${lineNum}"]`)
      if (pierreGutter?.isConnected)
        return pierreGutter
    }
    const plainGutter = containerEl?.querySelector<HTMLElement>(`[data-gutter][data-gutter-line-num="${lineNum}"]`)
    return plainGutter?.isConnected
      ? plainGutter
      : null
  }

  /**
   * Where the selection toolbar shows: the line number of `lineNum`, where the gesture ended. The box
   * of the whole line ends at the right edge of the view, so the toolbar would show far from the
   * pointer. A line with no line number anchors at its own box.
   */
  const makeAnchorRect = (lineNum: number): (() => DOMRect | null) => {
    let cachedEl: HTMLElement | null = null
    let cachedRevealed = false
    return () => {
      const revealed = pierre.revealed()
      if (!cachedEl || !cachedEl.isConnected || cachedRevealed !== revealed) {
        cachedEl = resolveGutterElement(lineNum) ?? resolveLineElement(lineNum)
        cachedRevealed = revealed
      }
      if (!cachedEl || !cachedEl.isConnected)
        return null
      return cachedEl.getBoundingClientRect()
    }
  }

  // Keep `plainAnchorLine` aligned when selection is cleared externally or lines reload.
  createEffect(() => {
    const _currentLines = lines()
    const currentSelection = props.selectedLines
    if (currentSelection == null)
      plainAnchorLine = null
    else if (plainAnchorLine !== null && (plainAnchorLine < currentSelection.startLine || plainAnchorLine > currentSelection.endLine))
      plainAnchorLine = currentSelection.startLine
  })

  const handlePierreUserSelect = (range: LineRange | null, endLine: number | undefined) => {
    if (range === null) {
      plainAnchorLine = null
      props.onUserSelectLines?.(null, () => null)
      return
    }
    plainAnchorLine = range.startLine
    props.onUserSelectLines?.(range, makeAnchorRect(endLine ?? range.endLine))
  }

  const handlePlainGutterClick = (lineNum: number, shiftKey: boolean) => {
    const current = props.selectedLines
    if (shiftKey && (plainAnchorLine !== null || current != null)) {
      const anchor = plainAnchorLine ?? current!.startLine
      const next: LineRange = {
        startLine: Math.min(anchor, lineNum),
        endLine: Math.max(anchor, lineNum),
      }
      props.onUserSelectLines?.(next, makeAnchorRect(lineNum))
      return
    }
    if (!shiftKey && current != null && current.startLine === lineNum && current.endLine === lineNum) {
      plainAnchorLine = null
      props.onUserSelectLines?.(null, () => null)
      return
    }
    plainAnchorLine = lineNum
    const next: LineRange = { startLine: lineNum, endLine: lineNum }
    props.onUserSelectLines?.(next, makeAnchorRect(lineNum))
  }

  const fileContents = createMemo<PierreFileContents | undefined>(() => {
    if (!pierre.active())
      return undefined
    const contents = lines().map(line => sanitizePierreLine(line.text)).join('\n')
    const lang = (guessedLang() ?? 'text') as SupportedLanguages
    return {
      name: props.filePath ?? 'file',
      contents,
      lang,
      cacheKey: `file:${lang}:${contents.length}:${dualFnv1a32(contents)}`,
    }
  })

  useRenderReadiness(() => ({ readiness: props.viewerReadiness }), () => lines().length > 0 && !pierre.showPlain() && !pierre.revealed())
  useReplacingReadiness(() => ({ readiness: props.viewerReadiness }), () => pierre.active() && pierre.revealed() && pierre.paintedKey() !== fileContents()?.cacheKey)

  useReadResultScrollToLine({
    scrollToLine: () => props.scrollToLine,
    hasLines: () => lines().length > 0,
    showPlain: pierre.showPlain,
    revealed: pierre.revealed,
    paintedKey: pierre.paintedKey,
    targetKey: () => fileContents()?.cacheKey,
    scrollClearancePx: () => props.scrollClearancePx ?? 0,
    resolveLineElement,
    onProgrammaticScroll: () => props.onProgrammaticScroll?.(),
  })

  return (
    <div ref={containerEl} class={codeViewContainer} data-code-view="" data-file-path={props.filePath}>
      <Show when={lines().length > 0}>
        <Show when={pierre.showPlain()}>
          <PlainReadBody
            lines={lines()}
            lineNumWidth={lineNumWidth()}
            outputPreview={props.outputPreview === true}
            isAnsi={isAnsiFile()}
            cutLongLines={!pierre.unavailable()}
            selectedLines={props.selectedLines}
            selectableLines={props.selectableLines}
            lineAnnotations={props.lineAnnotations}
            renderAnnotationSlot={props.renderAnnotationSlot}
            commentedLines={props.commentedLines}
            onGutterClick={handlePlainGutterClick}
          />
        </Show>
        <Show when={fileContents()}>
          {activeFile => (
            <PierreReadBody
              file={activeFile()}
              lines={lines()}
              lineNumWidth={lineNumWidth()}
              outputPreview={props.outputPreview === true}
              paused={() => shouldPauseSyntaxHighlighting(props.context)}
              selecting={() => props.context?.textSelectionActive?.() === true}
              prePaint={!pierre.revealed()}
              selectedLines={() => props.selectedLines}
              selectableLines={() => props.selectableLines === true}
              lineAnnotations={props.lineAnnotations}
              renderAnnotationSlot={props.renderAnnotationSlot}
              commentedLines={props.commentedLines}
              onUserSelectLines={handlePierreUserSelect}
              onHostRef={(el) => {
                pierreHostEl = el
              }}
              onPainted={pierre.markPainted}
              onFailed={pierre.markFailed}
              onInitialRenderSettled={pierre.markInitialRenderSettled}
            />
          )}
        </Show>
      </Show>
      <Show when={displayLimited()}>
        <div class={toolResultPrompt}>{LIMITED_TEXT_DISPLAY_NOTICE}</div>
      </Show>
    </div>
  )
}
