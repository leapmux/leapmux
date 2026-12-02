import type { JSX } from 'solid-js'
import type { MarkdownRenderContext } from '../renderContext'
import type { ComputedDiff, WholeReplacementReason } from './diffCompute'
import type { DiffOriginalContext } from './diffTypes'
import type { PlainDiffCell, PlainDiffNoNewlineKind } from './pierreDiffMetadata'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import type { PierreDiffMetadata } from '~/lib/pierreSurface'
import { createEffect, createMemo, createRenderEffect, createSignal, For, Show, untrack } from 'solid-js'
import { highlightsStatus } from '~/lib/highlightsEngine'
import { guessLanguage } from '~/lib/languageMap'
import {
  canUsePierreWorkerPool,
  PIERRE_COLLAPSED_CONTEXT_THRESHOLD,
  PIERRE_DIFFS_TAG_NAME,
} from '~/lib/pierreConstants'
import { pierreSurfaceLoadStatus, pierreSurfaceModule, usePierreRuntime } from '~/lib/pierreSurfaceLoader'
import { pluralize } from '~/lib/plural'
import { shouldPauseSyntaxHighlighting } from '../renderContext'
import { useRenderReadiness } from '../renderReadiness'
import { limitDiffLines, sameHunks } from './diffBuilder'
import {
  diffContainer,
  diffPlainAdded,
  diffPlainContent,
  diffPlainContentBuffer,
  diffPlainContentLeftSide,
  diffPlainExpandLine,
  diffPlainGutter,
  diffPlainGutterAdded,
  diffPlainGutterBuffer,
  diffPlainGutterHidden,
  diffPlainGutterNumber,
  diffPlainGutterRemoved,
  diffPlainGutterRightSide,
  diffPlainNoNewline,
  diffPlainNoNewlineText,
  diffPlainRemoved,
  diffPlainRow,
  diffPlainSeparator,
  diffPlainSeparatorPill,
  diffPlainSplitGrid,
  diffPlainUnifiedGrid,
  diffPrePaintHost,
  diffReplacementNotice,
  diffTruncationNotice,
} from './diffStyles.css'
import { buildPlainDiffLayout, structuredHunksToFileDiffMetadata } from './pierreDiffMetadata'

/** What the notice above a whole replacement states, by its reason. */
const WHOLE_REPLACEMENT_NOTICES: Record<WholeReplacementReason, string> = {
  'too-many-edits': 'Too many lines changed to compare them one by one. This diff removes every old line and adds every new line.',
  'not-computed': 'The line-by-line comparison did not finish. This diff removes every old line and adds every new line.',
}

const GAP_EXPAND_STEP = 10

function PierreDiffBody(props: {
  fileDiff: PierreDiffMetadata
  view: DiffViewPreference
  showLineNumbers: boolean | undefined
  context: MarkdownRenderContext | undefined
  prePaint: boolean
  onPainted: (renderedCacheKey: string | undefined) => void
}): JSX.Element {
  const host = document.createElement(PIERRE_DIFFS_TAG_NAME)
  createRenderEffect(() => {
    if (props.prePaint) {
      host.className = diffPrePaintHost
      host.setAttribute('aria-hidden', 'true')
    }
    else {
      host.className = ''
      host.removeAttribute('aria-hidden')
    }
  })

  const { createPierreDiffSurface } = untrack(pierreSurfaceModule)!
  createPierreDiffSurface({
    container: () => host,
    fileDiff: () => props.fileDiff,
    options: () => ({
      diffStyle: props.view,
      diffIndicators: 'bars',
      lineDiffType: 'word-alt',
      disableBackground: false,
      overflow: 'wrap',
      disableLineNumbers: props.showLineNumbers === false,
      disableFileHeader: true,
      hunkSeparators: 'line-info',
      collapsedContextThreshold: PIERRE_COLLAPSED_CONTEXT_THRESHOLD,
      expansionLineCount: GAP_EXPAND_STEP,
    }),
    paused: () => shouldPauseSyntaxHighlighting(props.context),
    selecting: () => props.context?.textSelectionActive?.() === true,
    onPostRender: (_el, inst) => props.onPainted(inst.renderedTarget()?.cacheKey),
  })
  return host
}

function gutterClass(
  changeKind: PlainDiffCell['changeKind'],
  showLineNumbers: boolean,
  isRightSplitSide: boolean,
): string {
  const base = showLineNumbers
    ? diffPlainGutter
    : diffPlainGutterHidden
  const change = changeKind === 'addition'
    ? ` ${diffPlainGutterAdded}`
    : changeKind === 'deletion'
      ? ` ${diffPlainGutterRemoved}`
      : ''
  const border = isRightSplitSide
    ? ` ${diffPlainGutterRightSide}`
    : ''
  return `${base}${change}${border}`
}

function bufferGutterClass(
  lineKind: PlainDiffNoNewlineKind | undefined,
  showLineNumbers: boolean,
  isRightSplitSide: boolean,
): string {
  const base = showLineNumbers
    ? diffPlainGutterBuffer
    : diffPlainGutterHidden
  const tint = lineKind === 'addition'
    ? ` ${diffPlainAdded}`
    : lineKind === 'deletion'
      ? ` ${diffPlainRemoved}`
      : ''
  const border = isRightSplitSide
    ? ` ${diffPlainGutterRightSide}`
    : ''
  return `${base}${tint}${border}`
}

function contentClass(
  changeKind: PlainDiffCell['changeKind'],
  isLeftSplitSide: boolean,
): string {
  const change = changeKind === 'addition'
    ? ` ${diffPlainAdded}`
    : changeKind === 'deletion'
      ? ` ${diffPlainRemoved}`
      : ''
  const border = isLeftSplitSide
    ? ` ${diffPlainContentLeftSide}`
    : ''
  return `${diffPlainContent}${change}${border}`
}

function noNewlineContentClass(
  lineKind: PlainDiffNoNewlineKind,
  isLeftSplitSide: boolean,
): string {
  const tint = lineKind === 'addition'
    ? ` ${diffPlainAdded}`
    : lineKind === 'deletion'
      ? ` ${diffPlainRemoved}`
      : ''
  const border = isLeftSplitSide
    ? ` ${diffPlainContentLeftSide}`
    : ''
  return `${diffPlainNoNewline}${tint}${border}`
}

function PlainDiffCells(props: {
  cell: PlainDiffCell | null
  showLineNumbers: boolean
  side: 'unified' | 'left' | 'right'
}): JSX.Element {
  const isLeft = () => props.side === 'left'
  const isRight = () => props.side === 'right'
  return (
    <Show
      when={props.cell}
      fallback={(
        <>
          <div
            class={bufferGutterClass(undefined, props.showLineNumbers, isRight())}
            aria-hidden="true"
          />
          <div
            class={isLeft()
              ? `${diffPlainContentBuffer} ${diffPlainContentLeftSide}`
              : diffPlainContentBuffer}
            aria-hidden="true"
          />
        </>
      )}
    >
      {cell => (
        <>
          <Show
            when={props.showLineNumbers}
            fallback={(
              <div
                class={gutterClass(cell().changeKind, false, isRight())}
                aria-hidden="true"
              />
            )}
          >
            <div
              class={gutterClass(cell().changeKind, true, isRight())}
              data-gutter=""
            >
              <span class={diffPlainGutterNumber}>{cell().lineNumber}</span>
            </div>
          </Show>
          <div
            class={contentClass(cell().changeKind, isLeft())}
            data-plain-diff-change={cell().changeKind}
          >
            {cell().text === '' && !cell().cut
              ? '\n'
              : cell().text}
            <Show when={cell().cut}>
              <span class={diffPlainExpandLine} aria-hidden="true" />
            </Show>
          </div>
        </>
      )}
    </Show>
  )
}

function PlainNoNewlineCells(props: {
  lineKind: PlainDiffNoNewlineKind | null
  showLineNumbers: boolean
  side: 'unified' | 'left' | 'right'
}): JSX.Element {
  const isLeft = () => props.side === 'left'
  const isRight = () => props.side === 'right'
  return (
    <Show
      when={props.lineKind}
      fallback={(
        <>
          <div
            class={bufferGutterClass(undefined, props.showLineNumbers, isRight())}
            aria-hidden="true"
          />
          <div
            class={isLeft()
              ? `${diffPlainContentBuffer} ${diffPlainContentLeftSide}`
              : diffPlainContentBuffer}
            aria-hidden="true"
          />
        </>
      )}
    >
      {kind => (
        <>
          <div
            class={bufferGutterClass(kind(), props.showLineNumbers, isRight())}
            aria-hidden="true"
          />
          <div
            class={noNewlineContentClass(kind(), isLeft())}
            data-no-newline=""
          >
            <span class={diffPlainNoNewlineText}>No newline at end of file</span>
          </div>
        </>
      )}
    </Show>
  )
}

/**
 * Lightweight plain light-DOM diff rows used during hidden chat premeasurement,
 * while Pierre initializes, and when `@pierre/highlights` WASM is unavailable.
 * Derives its layout from the same `FileDiffMetadata` as `PierreDiffBody` and
 * mirrors Pierre's CSS grid geometry, bars, separators, `noEOFCR` markers, and
 * long-line cuts so dimensions and text positions never drift on upgrade.
 */
function PlainDiffBody(props: {
  fileDiff: PierreDiffMetadata
  view: DiffViewPreference
  showLineNumbers: boolean | undefined
  isAnsi: boolean
}): JSX.Element {
  const showLineNumbers = () => props.showLineNumbers !== false
  const layout = createMemo(() => buildPlainDiffLayout(props.fileDiff, props.view, props.isAnsi))

  return (
    <div
      class={layout().isSplit
        ? diffPlainSplitGrid
        : diffPlainUnifiedGrid}
      data-plain-diff-type={layout().isSplit
        ? 'split'
        : 'unified'}
      style={{ '--diffs-min-number-column-width': layout().lineNumWidth }}
    >
      <For each={layout().items}>
        {(item) => {
          if (item.kind === 'separator') {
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
          if (item.kind === 'no-newline-unified') {
            return (
              <div class={diffPlainRow}>
                <PlainNoNewlineCells
                  lineKind={item.lineKind}
                  showLineNumbers={showLineNumbers()}
                  side="unified"
                />
              </div>
            )
          }
          if (item.kind === 'no-newline-split') {
            return (
              <div class={diffPlainRow}>
                <PlainNoNewlineCells
                  lineKind={item.left}
                  showLineNumbers={showLineNumbers()}
                  side="left"
                />
                <PlainNoNewlineCells
                  lineKind={item.right}
                  showLineNumbers={showLineNumbers()}
                  side="right"
                />
              </div>
            )
          }
          if (item.kind === 'split') {
            return (
              <div class={diffPlainRow} data-plain-split-row="">
                <PlainDiffCells
                  cell={item.left}
                  showLineNumbers={showLineNumbers()}
                  side="left"
                />
                <PlainDiffCells
                  cell={item.right}
                  showLineNumbers={showLineNumbers()}
                  side="right"
                />
              </div>
            )
          }
          return (
            <div class={diffPlainRow}>
              <PlainDiffCells
                cell={item.cell}
                showLineNumbers={showLineNumbers()}
                side="unified"
              />
            </div>
          )
        }}
      </For>
    </div>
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
  originalFile?: string | DiffOriginalContext
  showLineNumbers?: boolean
  context?: MarkdownRenderContext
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

  const isPremeasure = () => props.context?.premeasureMode === true
  const canEnterPierre = (): boolean =>
    !isPremeasure()
    && hasLines()
    && highlightsStatus() === 'ready'
    && canUsePierreWorkerPool()
    && pierreSurfaceModule() !== undefined
    && !shouldPauseSyntaxHighlighting(props.context)
    && props.context?.textSelectionActive?.() !== true

  const [hasEnteredPierre, setHasEnteredPierre] = createSignal(untrack(canEnterPierre))

  createEffect(() => {
    if (!hasEnteredPierre() && canEnterPierre())
      setHasEnteredPierre(true)
  })

  const usePierre = createMemo(() =>
    hasEnteredPierre()
    && !isPremeasure()
    && hasLines()
    && highlightsStatus() === 'ready'
    && canUsePierreWorkerPool()
    && pierreSurfaceModule() !== undefined,
  )

  usePierreRuntime(() => !isPremeasure() && hasLines())

  const fileDiff = createMemo((): PierreDiffMetadata | undefined => {
    if (!hasLines())
      return undefined
    return structuredHunksToFileDiffMetadata({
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
    })
  })

  const activePierreDiff = createMemo(() => (usePierre()
    ? fileDiff()
    : undefined))

  const [pierrePainted, setPierrePainted] = createSignal(false)
  const [paintedCacheKey, setPaintedCacheKey] = createSignal<string | undefined>(undefined)
  createEffect(() => {
    if (!usePierre()) {
      setPierrePainted(false)
      setPaintedCacheKey(undefined)
    }
  })

  useRenderReadiness(() => props.context, () => {
    if (isPremeasure() || !hasLines() || !canUsePierreWorkerPool())
      return false
    if (highlightsStatus() !== 'ready')
      return false
    if (pierreSurfaceModule() === undefined)
      return pierreSurfaceLoadStatus() === 'loading'
    const active = activePierreDiff()
    return active !== undefined && paintedCacheKey() !== active.cacheKey
  })

  return (
    <>
      <Show when={props.diff.wholeReplacement}>
        {reason => (
          <div class={diffReplacementNotice} data-testid="diff-replacement-notice">
            {WHOLE_REPLACEMENT_NOTICES[reason()]}
          </div>
        )}
      </Show>
      <div class={diffContainer} data-file-diff data-file-path={props.filePath}>
        <Show when={fileDiff()}>
          {meta => (
            <>
              <Show when={!usePierre() || !pierrePainted()}>
                <PlainDiffBody
                  fileDiff={meta()}
                  view={props.view}
                  showLineNumbers={props.showLineNumbers}
                  isAnsi={resolvedLang() === 'ansi'}
                />
              </Show>
              <Show when={activePierreDiff()}>
                {activeDiff => (
                  <PierreDiffBody
                    fileDiff={activeDiff()}
                    view={props.view}
                    showLineNumbers={props.showLineNumbers}
                    context={props.context}
                    prePaint={!pierrePainted()}
                    onPainted={(key) => {
                      setPaintedCacheKey(key)
                      setPierrePainted(true)
                    }}
                  />
                )}
              </Show>
            </>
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
