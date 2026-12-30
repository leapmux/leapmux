import type { DiffLineAnnotation, SelectedLineRange } from '@pierre/diffs'
import type { Accessor, JSX } from 'solid-js'
import type { MarkdownRenderContext } from '../renderContext'
import type { ComputedDiff, WholeReplacementReason } from './diffCompute'
import type { DiffOriginalContext } from './diffTypes'
import type { StructuredHunksToFileDiffParams } from './pierreDiffMetadata'
import type { PlainDiffLineKind, PlainDiffSlot } from './plainDiffLayout'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import type { PierreDiffMetadata } from '~/lib/pierreSurface'
import { getLineAnnotationName } from '@pierre/diffs'
import { createEffect, createMemo, createSignal, For, on, Show, untrack } from 'solid-js'
import { insert } from 'solid-js/web'
import { joinClassNames } from '~/lib/classNames'
import { highlightsStatus } from '~/lib/highlightsEngine'
import { guessLanguage } from '~/lib/languageMap'
import {
  canUsePierreWorkerPool,
  PIERRE_COLLAPSED_CONTEXT_THRESHOLD,
} from '~/lib/pierreConstants'
import { pierreSurfaceLoadStatus, pierreSurfaceModule } from '~/lib/pierreSurfaceLoader'
import { pluralize } from '~/lib/plural'
import {
  plainCodeAnnotationRow,
  plainCodeExpandLine,
  plainCodeGrid,
  plainCodeGutterNumber,
  plainCodeRow,
} from '../pierrePlainStyles.css'
import { shouldPauseSyntaxHighlighting } from '../renderContext'
import { useRenderReadiness, useReplacingReadiness } from '../renderReadiness'
import { createPierrePrePaintHost, usePierreSurfaceLifecycle } from '../usePierreSurfaceLifecycle'
import { limitDiffLines, sameHunks } from './diffBuilder'
import {
  diffContainer,
  diffPlainAdded,
  diffPlainContent,
  diffPlainContentBuffer,
  diffPlainContentLeftSide,
  diffPlainGutter,
  diffPlainGutterAdded,
  diffPlainGutterBuffer,
  diffPlainGutterBufferHidden,
  diffPlainGutterHidden,
  diffPlainGutterRemoved,
  diffPlainGutterRightSide,
  diffPlainHeader,
  diffPlainNoNewline,
  diffPlainNoNewlineText,
  diffPlainRemoved,
  diffPlainSeparator,
  diffPlainSeparatorPill,
  diffPlainSplitGrid,
  diffReplacementNotice,
  diffTruncationNotice,
} from './diffStyles.css'
import { structuredHunksToFileDiffMetadata } from './pierreDiffMetadata'
import { buildPlainDiffLayout, buildPlainDiffLayoutFromHunks } from './plainDiffLayout'

/** What the notice above a whole replacement states, by its reason. */
const WHOLE_REPLACEMENT_NOTICES: Record<WholeReplacementReason, string> = {
  'too-many-edits': 'Too many lines changed to compare them one by one. This diff removes every old line and adds every new line.',
  'not-computed': 'The line-by-line comparison did not finish. This diff removes every old line and adds every new line.',
}

const GAP_EXPAND_STEP = 10

/**
 * The selection of whole lines by a drag down the line numbers of a diff. The owner holds the range:
 * the diff reports the range that a drag ends with, and clears its highlighted lines when the owner's
 * range becomes null. The plain rows that show before Pierre paints select no lines.
 */
export interface DiffLineSelection {
  selected: Accessor<SelectedLineRange | null>
  onSelectionEnd: (range: SelectedLineRange | null) => void
}

function sameSlotNames(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((name, idx) => name === b[idx])
}

function uniqueDiffSlotNames(annotations: readonly DiffLineAnnotation[] | undefined): string[] {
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

function applyDiffCommentedGutter(container: HTMLElement, commentedKeys: ReadonlySet<string> | undefined): void {
  const shadow = container.shadowRoot
  if (!shadow)
    return
  for (const cell of shadow.querySelectorAll<HTMLElement>('[data-column-number]')) {
    const num = cell.getAttribute('data-column-number')
    if (!num)
      continue
    const inDeletions = cell.closest('[data-deletions]') !== null
    const lineType = cell.getAttribute('data-line-type')
    const side = inDeletions || lineType === 'change-deletion' ? 'deletions' : 'additions'
    const key = `${side}:${num}`
    if (commentedKeys?.has(key)) {
      if (!cell.hasAttribute('data-commented-line'))
        cell.setAttribute('data-commented-line', '')
    }
    else if (cell.hasAttribute('data-commented-line')) {
      cell.removeAttribute('data-commented-line')
    }
  }
}

function PierreDiffBody(props: {
  fileDiff: PierreDiffMetadata
  view: DiffViewPreference
  showLineNumbers: boolean | undefined
  showFileHeader: boolean | undefined
  context: MarkdownRenderContext | undefined
  lineSelection: DiffLineSelection | undefined
  lineAnnotations: readonly DiffLineAnnotation[] | undefined
  renderAnnotationSlot: ((slotName: string) => JSX.Element) | undefined
  commentedLineKeys: ReadonlySet<string> | undefined
  prePaint: boolean
  onPainted: (renderedCacheKey: string | undefined, highlighted: boolean) => void
  onInitialRenderSettled: () => void
}): JSX.Element {
  const host = createPierrePrePaintHost(() => props.prePaint)
  const slotNames = createMemo(() => uniqueDiffSlotNames(props.lineAnnotations), [], { equals: sameSlotNames })

  // Mount direct Light-DOM slot elements onto `<diffs-container>` without `<Portal>`
  // so Shadow DOM `<slot name={slotName}>` distributes them natively, and key by
  // primitive `slotName` so sibling draft changes never remount an open editor.
  const annotationMarker = document.createComment('pierre-diff-annotations')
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

  // One callback for every read of the options, so that `areOptionsEqual` in `pierreSurface.ts` sees
  // the same options and starts no full render.
  const handleLineSelectionEnd = (range: SelectedLineRange | null) => props.lineSelection?.onSelectionEnd(range)

  const { createPierreDiffSurface } = untrack(pierreSurfaceModule)!
  const surface = createPierreDiffSurface({
    container: () => host,
    fileDiff: () => props.fileDiff,
    lineAnnotations: () => props.lineAnnotations,
    options: () => ({
      diffStyle: props.view,
      diffIndicators: 'bars',
      lineDiffType: 'word-alt',
      disableBackground: false,
      overflow: 'wrap',
      disableLineNumbers: props.showLineNumbers === false,
      disableFileHeader: props.showFileHeader !== true,
      hunkSeparators: 'line-info',
      collapsedContextThreshold: PIERRE_COLLAPSED_CONTEXT_THRESHOLD,
      expansionLineCount: GAP_EXPAND_STEP,
      ...(props.lineSelection
        ? {
            enableLineSelection: true,
            onLineSelectionEnd: handleLineSelectionEnd,
          }
        : {}),
    }),
    paused: () => shouldPauseSyntaxHighlighting(props.context),
    selecting: () => props.context?.textSelectionActive?.() === true,
    onPostRender: (el, inst) => {
      applyDiffCommentedGutter(el, untrack(() => props.commentedLineKeys))
      props.onPainted(
        inst.renderedTarget()?.cacheKey,
        el.getAttribute('data-pierre-highlighted') === 'true',
      )
    },
  })

  createEffect(() => {
    applyDiffCommentedGutter(host, props.commentedLineKeys)
  })

  // Runs right after `createPierreDiffSurface`'s initial effect in the same
  // synchronous flush: if Pierre did not paint synchronously (cold worker pool
  // or ANSI awaiting worker highlight), mount `PlainDiffBody` before frame 1.
  createEffect(() => {
    props.onInitialRenderSettled()
  })

  // A quote or a dismissal clears the owner's range, and the highlighted lines go with it.
  createEffect(on(() => props.lineSelection?.selected() ?? null, (range) => {
    if (range === null)
      surface.instance()?.setSelectedLines(null)
  }, { defer: true }))

  return host
}

function diffTintClass(lineKind: PlainDiffLineKind): string | undefined {
  if (lineKind === 'addition')
    return diffPlainAdded
  if (lineKind === 'deletion')
    return diffPlainRemoved
  return undefined
}

function gutterClass(lineKind: PlainDiffLineKind, showLineNumbers: boolean, isRight: boolean): string {
  return joinClassNames(
    showLineNumbers
      ? diffPlainGutter
      : diffPlainGutterHidden,
    lineKind === 'addition'
      ? diffPlainGutterAdded
      : lineKind === 'deletion'
        ? diffPlainGutterRemoved
        : undefined,
    isRight
      ? diffPlainGutterRightSide
      : undefined,
  )
}

function bufferGutterClass(
  lineKind: PlainDiffLineKind | undefined,
  showLineNumbers: boolean,
  isRight: boolean,
): string {
  return joinClassNames(
    showLineNumbers
      ? diffPlainGutterBuffer
      : diffPlainGutterBufferHidden,
    lineKind !== undefined
      ? diffTintClass(lineKind)
      : undefined,
    isRight
      ? diffPlainGutterRightSide
      : undefined,
  )
}

function cellContentClass(base: string, lineKind: PlainDiffLineKind, isLeft: boolean): string {
  return joinClassNames(
    base,
    diffTintClass(lineKind),
    isLeft
      ? diffPlainContentLeftSide
      : undefined,
  )
}

/**
 * Render one unified or split half-row slot (`line`, `no-newline`, or `buffer`)
 * as plain grid cells. Keeps reactivity strictly on `showLineNumbers` so static
 * immutable `<For>` slot data allocates zero per-cell `<Show>` memos.
 */
function renderPlainDiffSlot(
  slot: PlainDiffSlot,
  showLineNumbers: () => boolean,
  side: 'unified' | 'left' | 'right',
  commentedLineKeys?: () => ReadonlySet<string> | undefined,
): JSX.Element {
  const isLeft = side === 'left'
  const isRight = side === 'right'

  if (slot.kind === 'buffer') {
    return (
      <>
        <div
          class={bufferGutterClass(undefined, showLineNumbers(), isRight)}
          aria-hidden="true"
        />
        <div
          class={joinClassNames(diffPlainContentBuffer, isLeft ? diffPlainContentLeftSide : undefined)}
          aria-hidden="true"
        />
      </>
    )
  }

  if (slot.kind === 'no-newline') {
    return (
      <>
        <div
          class={bufferGutterClass(slot.lineKind, showLineNumbers(), isRight)}
          aria-hidden="true"
        />
        <div
          class={cellContentClass(diffPlainNoNewline, slot.lineKind, isLeft)}
          data-no-newline=""
        >
          <span class={diffPlainNoNewlineText}>No newline at end of file</span>
        </div>
      </>
    )
  }

  const changeAttr = slot.lineKind === 'context'
    ? undefined
    : slot.lineKind
  const annotationSide = isLeft || slot.lineKind === 'deletion' ? 'deletions' : 'additions'
  const isCommented = () => commentedLineKeys?.()?.has(`${annotationSide}:${slot.lineNumber}`) === true

  return (
    <>
      {showLineNumbers()
        ? (
            <div
              class={gutterClass(slot.lineKind, true, isRight)}
              data-gutter=""
              data-commented-line={isCommented() ? '' : undefined}
            >
              <span class={plainCodeGutterNumber}>{slot.lineNumber}</span>
            </div>
          )
        : (
            <div
              class={gutterClass(slot.lineKind, false, isRight)}
              aria-hidden="true"
            />
          )}
      <div
        class={cellContentClass(diffPlainContent, slot.lineKind, isLeft)}
        data-plain-line=""
        data-line-num={slot.lineNumber}
        data-alt-line={slot.alternateLineNumber}
        data-line-index={slot.unifiedIndex}
        data-selection-diff-side={isLeft
          ? 'before'
          : isRight ? 'after' : undefined}
        data-plain-diff-change={changeAttr}
      >
        {slot.text === '' && !slot.cut
          ? '\n'
          : slot.text}
        {slot.cut
          ? <span class={plainCodeExpandLine} aria-hidden="true" />
          : null}
      </div>
    </>
  )
}

function renderSeparatorItem(item: { count: number, first: boolean, last: boolean }): JSX.Element {
  return (
    <div
      class={diffPlainSeparator}
      data-separator="line-info"
      data-plain-diff-separator=""
      data-separator-first={item.first
        ? ''
        : undefined}
      data-separator-last={item.last
        ? ''
        : undefined}
    >
      <div class={diffPlainSeparatorPill}>
        {pluralize(item.count, 'unmodified line')}
      </div>
    </div>
  )
}

/**
 * Lightweight plain light-DOM diff rows used during hidden chat premeasurement,
 * while Pierre initializes, and when `@pierre/highlights` WASM is unavailable.
 * Mirrors Pierre's CSS grid geometry, bars, separators, `noEOFCR` markers, and
 * long-line cuts so dimensions and text positions never drift on upgrade.
 */
function PlainDiffBody(props: {
  fileDiff: PierreDiffMetadata | undefined
  hunkParams: StructuredHunksToFileDiffParams
  view: DiffViewPreference
  showLineNumbers: boolean | undefined
  showFileHeader: boolean | undefined
  cutLongLines: boolean
  lineAnnotations: readonly DiffLineAnnotation[] | undefined
  renderAnnotationSlot: ((slotName: string) => JSX.Element) | undefined
  commentedLineKeys: ReadonlySet<string> | undefined
}): JSX.Element {
  const showLineNumbers = () => props.showLineNumbers !== false
  const commentedKeys = () => props.commentedLineKeys
  const slotNameSet = createMemo(() => new Set(uniqueDiffSlotNames(props.lineAnnotations)))
  const layout = createMemo(() => {
    const opts = { cutLongLines: props.cutLongLines }
    return props.fileDiff !== undefined
      ? buildPlainDiffLayout(props.fileDiff, props.view, opts)
      : buildPlainDiffLayoutFromHunks(props.hunkParams, props.view, opts)
  })

  const renderPlainSlotAnnotation = (slotName: string | undefined) => (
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
  )

  return (
    <>
      <Show when={props.showFileHeader === true && props.hunkParams.filePath}>
        {filePath => (
          <div class={diffPlainHeader} data-plain-diff-header="">
            {filePath()}
          </div>
        )}
      </Show>
      <Show
        when={layout().mode === 'split'
          ? layout()
          : undefined}
        fallback={(
          <div
            class={plainCodeGrid}
            data-plain-diff-type="unified"
            style={{ '--diffs-min-number-column-width': layout().lineNumWidth }}
          >
            <For each={layout().mode === 'unified'
              ? (layout() as Extract<ReturnType<typeof layout>, { mode: 'unified' }>).items
              : []}
            >
              {(item) => {
                if (item.kind === 'separator')
                  return renderSeparatorItem(item)
                if (item.slot.kind === 'no-newline')
                  return renderPlainDiffSlot(item.slot, showLineNumbers, 'unified', commentedKeys)
                const unifiedSide = item.slot.lineKind === 'deletion' ? 'deletions' : 'additions'
                const slotLineNum = item.slot.kind === 'line' ? Number(item.slot.lineNumber) : Number.NaN
                const slotName = Number.isFinite(slotLineNum)
                  ? getLineAnnotationName({ side: unifiedSide, lineNumber: slotLineNum })
                  : undefined
                const altLineNum = item.slot.kind === 'line' && item.slot.lineKind === 'context' && item.slot.alternateLineNumber !== undefined
                  ? Number(item.slot.alternateLineNumber)
                  : Number.NaN
                const altSlotName = Number.isFinite(altLineNum)
                  ? getLineAnnotationName({ side: 'deletions', lineNumber: altLineNum })
                  : undefined
                return (
                  <>
                    <div class={plainCodeRow}>
                      {renderPlainDiffSlot(item.slot, showLineNumbers, 'unified', commentedKeys)}
                    </div>
                    {renderPlainSlotAnnotation(altSlotName)}
                    {renderPlainSlotAnnotation(slotName)}
                  </>
                )
              }}
            </For>
          </div>
        )}
      >
        {splitLayout => (
          <div
            class={diffPlainSplitGrid}
            data-plain-diff-type="split"
            style={{ '--diffs-min-number-column-width': splitLayout().lineNumWidth }}
          >
            <For each={(splitLayout() as Extract<ReturnType<typeof layout>, { mode: 'split' }>).items}>
              {(item) => {
                if (item.kind === 'separator')
                  return renderSeparatorItem(item)
                if (item.left.kind !== 'line' && item.right.kind !== 'line') {
                  return (
                    <>
                      {renderPlainDiffSlot(item.left, showLineNumbers, 'left', commentedKeys)}
                      {renderPlainDiffSlot(item.right, showLineNumbers, 'right', commentedKeys)}
                    </>
                  )
                }
                const leftLineNum = item.left.kind === 'line' ? Number(item.left.lineNumber) : Number.NaN
                const leftSlot = Number.isFinite(leftLineNum)
                  ? getLineAnnotationName({ side: 'deletions', lineNumber: leftLineNum })
                  : undefined
                const rightLineNum = item.right.kind === 'line' ? Number(item.right.lineNumber) : Number.NaN
                const rightSlot = Number.isFinite(rightLineNum)
                  ? getLineAnnotationName({ side: 'additions', lineNumber: rightLineNum })
                  : undefined
                return (
                  <>
                    <div class={plainCodeRow} data-plain-split-row="">
                      {renderPlainDiffSlot(item.left, showLineNumbers, 'left', commentedKeys)}
                      {renderPlainDiffSlot(item.right, showLineNumbers, 'right', commentedKeys)}
                    </div>
                    {renderPlainSlotAnnotation(leftSlot)}
                    {renderPlainSlotAnnotation(rightSlot)}
                  </>
                )
              }}
            </For>
          </div>
        )}
      </Show>
    </>
  )
}

/**
 * Renders a computed diff (unified or split) via `@pierre/diffs` `FileDiff`
 * backed by `@pierre/highlights` in the worker pool.
 *
 * Applies `limitDiffLines` at `diff.drawnLineLimit` while keeping `diff.hunks`
 * uncut for stats and Copy text. Falls back to plain light-DOM rows in
 * `premeasureMode` or when WASM is not ready, upgrading automatically once
 * WASM settles to `'ready'`.
 */
export function DiffView(props: {
  diff: ComputedDiff
  view: DiffViewPreference
  filePath?: string
  previousFilePath?: string | undefined
  hasFileCoordinates?: boolean
  originalFile?: string | DiffOriginalContext
  showLineNumbers?: boolean
  showFileHeader?: boolean
  context?: MarkdownRenderContext
  /** Select whole lines by a drag down the line numbers (see DiffLineSelection). */
  lineSelection?: DiffLineSelection
  lineAnnotations?: readonly DiffLineAnnotation[] | undefined
  renderAnnotationSlot?: ((slotName: string) => JSX.Element) | undefined
  commentedLineKeys?: ReadonlySet<string> | undefined
}): JSX.Element {
  const hunks = createMemo(() => props.diff.hunks, undefined, { equals: sameHunks })
  const drawnLineLimit = createMemo(() => props.diff.drawnLineLimit)
  const drawn = createMemo(() => limitDiffLines(hunks(), drawnLineLimit()))
  const drawnHunks = createMemo(() => drawn().hunks)
  const truncated = createMemo(() => drawn().hiddenLines > 0)
  const hasLines = createMemo(() => drawnHunks().some(h => h.lines.length > 0))
  const resolvedLang = createMemo(() => (props.filePath
    ? guessLanguage(props.filePath)
    : undefined))
  const isAnsi = () => resolvedLang() === 'ansi'

  // Plain-AST first paint (`forcePlainText: true`) renders raw ANSI escapes, so
  // ANSI diffs containing ESC bytes wait for `data-pierre-highlighted="true"`.
  const needsAnsiHighlightBeforeReveal = createMemo(() => {
    if (!isAnsi())
      return false
    return drawnHunks().some(h => h.lines.some(line => line.includes('\x1B')))
  })

  const pierre = usePierreSurfaceLifecycle({
    hasContent: hasLines,
    context: () => props.context,
    needsHighlightBeforeReveal: needsAnsiHighlightBeforeReveal,
  })

  const hunkParams = createMemo((): StructuredHunksToFileDiffParams => ({
    hunks: drawnHunks(),
    unpairedChanges: props.diff.wholeReplacement !== null,
    truncated: truncated(),
    ...(props.filePath !== undefined
      ? { filePath: props.filePath }
      : {}),
    ...(props.originalFile !== undefined
      ? { originalFile: props.originalFile }
      : {}),
    ...(resolvedLang() !== undefined
      ? {
          resolvedLang: resolvedLang()!,
        }
      : {}),
  }))

  // Build full `FileDiffMetadata` (with full-file line arrays and cache key
  // hashes) only when Pierre is active, avoiding O(file size) work during
  // `premeasureMode` and permanent fallback.
  const activePierreDiff = createMemo((): PierreDiffMetadata | undefined => {
    if (!pierre.active())
      return undefined
    return structuredHunksToFileDiffMetadata(hunkParams())
  })

  const isFallbackSettledTrigger = (): boolean =>
    highlightsStatus() !== 'ready'
    || pierre.isHeld()
    || pierreSurfaceLoadStatus() === 'failed'

  // Latch set once `PlainDiffBody` has settled visibly (while WASM loads,
  // highlighting is paused/selecting, or chunk loading failed) so a later
  // plain-to-Pierre upgrade never flips readiness back to pending.
  const [settledAsPlain, setSettledAsPlain] = createSignal(
    untrack(() => !pierre.isPremeasure() && hasLines() && !pierre.active() && isFallbackSettledTrigger()),
  )

  createEffect(() => {
    if (!hasLines() || pierre.revealed()) {
      setSettledAsPlain(false)
      return
    }
    if (!pierre.active() && !pierre.isPremeasure() && isFallbackSettledTrigger())
      setSettledAsPlain(true)
  })

  const isReadinessPending = (): boolean => {
    if (pierre.isPremeasure() || !hasLines() || !canUsePierreWorkerPool())
      return false
    if (pierre.revealed() || settledAsPlain())
      return false
    if (highlightsStatus() !== 'ready')
      return false
    if (pierreSurfaceModule() === undefined)
      return pierreSurfaceLoadStatus() === 'loading'
    return activePierreDiff() !== undefined
  }

  const isReadinessReplacing = (): boolean => {
    if (pierre.isPremeasure() || !hasLines() || !pierre.revealed())
      return false
    const active = activePierreDiff()
    return active !== undefined && pierre.paintedKey() !== active.cacheKey
  }

  useRenderReadiness(() => props.context, isReadinessPending)
  useReplacingReadiness(() => props.context, isReadinessReplacing)

  // Skip mounting `PlainDiffBody` when a readiness scope already conceals the
  // initial mount behind a loading placeholder, preventing wasted DOM work
  // and premature plain-DOM matches before Pierre paints.
  const concealedByReadiness = () => props.context?.readiness !== undefined && isReadinessPending()
  const showPlainFallback = () => pierre.showPlain() && !concealedByReadiness()

  return (
    <>
      <Show when={props.diff.wholeReplacement}>
        {reason => (
          <div class={diffReplacementNotice} data-testid="diff-replacement-notice">
            {WHOLE_REPLACEMENT_NOTICES[reason()]}
          </div>
        )}
      </Show>
      <div
        class={diffContainer}
        data-file-diff
        data-file-path={props.filePath}
        data-selection-previous-path={props.previousFilePath}
        data-selection-snippet={props.hasFileCoordinates === false
          ? ''
          : undefined}
      >
        <Show when={showPlainFallback()}>
          <PlainDiffBody
            fileDiff={activePierreDiff()}
            hunkParams={hunkParams()}
            view={props.view}
            showLineNumbers={props.showLineNumbers}
            showFileHeader={props.showFileHeader}
            cutLongLines={!pierre.unavailable()}
            lineAnnotations={props.lineAnnotations}
            renderAnnotationSlot={props.renderAnnotationSlot}
            commentedLineKeys={props.commentedLineKeys}
          />
        </Show>
        <Show when={activePierreDiff()}>
          {activeDiff => (
            <PierreDiffBody
              fileDiff={activeDiff()}
              view={props.view}
              showLineNumbers={props.showLineNumbers}
              showFileHeader={props.showFileHeader}
              context={props.context}
              lineSelection={props.lineSelection}
              lineAnnotations={props.lineAnnotations}
              renderAnnotationSlot={props.renderAnnotationSlot}
              commentedLineKeys={props.commentedLineKeys}
              prePaint={!pierre.revealed()}
              onPainted={pierre.markPainted}
              onInitialRenderSettled={pierre.markInitialRenderSettled}
            />
          )}
        </Show>
      </div>
      <Show when={drawn().hiddenLines > 0}>
        <div class={diffTruncationNotice} data-testid="diff-truncation-notice">
          {`${pluralize(drawn().hiddenLines, 'more line')} of this diff ${drawn().hiddenLines === 1
            ? 'is'
            : 'are'} not shown.`}
        </div>
      </Show>
    </>
  )
}
