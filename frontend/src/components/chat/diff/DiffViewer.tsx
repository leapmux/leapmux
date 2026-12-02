import type { JSX } from 'solid-js'
import type { MarkdownRenderContext } from '../renderContext'
import type { ComputedDiff, WholeReplacementReason } from './diffCompute'
import type { DiffOriginalContext, StructuredPatchHunk } from './diffTypes'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import type { PierreDiffMetadata } from '~/lib/pierreSurface'
import { createEffect, createMemo, createSignal, For, Show, untrack } from 'solid-js'
import { highlightsStatus } from '~/lib/highlightsEngine'
import { guessLanguage } from '~/lib/languageMap'
import { canUsePierreWorkerPool, PIERRE_DIFFS_TAG_NAME } from '~/lib/pierreConstants'
import { pierreSurfaceLoadStatus, pierreSurfaceModule, usePierreRuntime } from '~/lib/pierreSurfaceLoader'
import { pluralize } from '~/lib/plural'
import { stripAnsi } from '~/lib/renderAnsi'
import { shouldPauseSyntaxHighlighting } from '../renderContext'
import { useRenderReadiness } from '../renderReadiness'
import { limitDiffLines, sameHunks } from './diffBuilder'
import {
  diffContainer,
  diffPlainAdded,
  diffPlainContent,
  diffPlainEmpty,
  diffPlainLine,
  diffPlainLineNumber,
  diffPlainRemoved,
  diffPlainSeparator,
  diffPlainSplitRow,
  diffReplacementNotice,
  diffTruncationNotice,
} from './diffStyles.css'
import { computePlainDiffGapLayout, structuredHunksToFileDiffMetadata } from './pierreDiffMetadata'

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
  onPainted: (renderedCacheKey: string | undefined) => void
}): JSX.Element {
  const host = document.createElement(PIERRE_DIFFS_TAG_NAME)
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
      expansionLineCount: GAP_EXPAND_STEP,
    }),
    paused: () => shouldPauseSyntaxHighlighting(props.context),
    selecting: () => props.context?.textSelectionActive?.() === true,
    onPostRender: (_el, inst) => props.onPainted(inst.renderedTarget()?.cacheKey),
  })
  return host
}

interface PlainDiffCell {
  lineNumber: string
  changeKind: 'addition' | 'deletion' | undefined
  text: string
}

type PlainDiffItem
  = | { kind: 'separator', count: number }
    | { kind: 'unified', cell: PlainDiffCell }
    | { kind: 'split', left: PlainDiffCell | null, right: PlainDiffCell | null }

function plainDiffCellClass(changeKind: PlainDiffCell['changeKind']): string {
  return changeKind === 'addition'
    ? `${diffPlainLine} ${diffPlainAdded}`
    : changeKind === 'deletion'
      ? `${diffPlainLine} ${diffPlainRemoved}`
      : diffPlainLine
}

function PlainDiffCellView(props: {
  cell: PlainDiffCell | null
  showLineNumbers: boolean
  lineNumWidth: string
}): JSX.Element {
  return (
    <Show
      when={props.cell}
      fallback={<div class={`${diffPlainLine} ${diffPlainEmpty}`} aria-hidden="true" />}
    >
      {cell => (
        <div
          class={plainDiffCellClass(cell().changeKind)}
          data-plain-diff-change={cell().changeKind}
        >
          <Show when={props.showLineNumbers}>
            <span
              class={diffPlainLineNumber}
              data-gutter=""
              style={{ 'min-width': props.lineNumWidth }}
            >
              {cell().lineNumber}
            </span>
          </Show>
          <span class={diffPlainContent}>{cell().text}</span>
        </div>
      )}
    </Show>
  )
}

/**
 * Lightweight plain light-DOM diff rows used during hidden chat premeasurement
 * and when `@pierre/highlights` WASM is loading, transiently failed, or
 * permanently unavailable. Mirrors Pierre's unified/split row geometry and hunk
 * gap separators so premeasure height estimates and fallback views stay accurate.
 */
function PlainDiffBody(props: {
  hunks: readonly StructuredPatchHunk[]
  view: DiffViewPreference
  unpairedChanges: boolean
  truncated: boolean
  originalFile: string | DiffOriginalContext | undefined
  showLineNumbers: boolean | undefined
  isAnsi: boolean
}): JSX.Element {
  const showLineNumbers = () => props.showLineNumbers !== false
  const layout = createMemo(() => {
    const gapLayout = computePlainDiffGapLayout(props.hunks, props.originalFile, props.truncated)
    const hasDeletions = gapLayout.hunks.some(h => h.deletionCount > 0)
    const hasAdditions = gapLayout.hunks.some(h => h.additionCount > 0)
    const isSplit = props.view === 'split' && hasDeletions && hasAdditions

    const items: PlainDiffItem[] = []
    let maxNum = 0
    const recordNum = (n: number): string => {
      if (n > maxNum)
        maxNum = n
      return String(n)
    }
    const formatText = (rawLine: string, prefix: string): string => (
      props.isAnsi
        ? `${prefix}${stripAnsi(rawLine.slice(1))}`
        : rawLine
    )

    const flushChanges = (dels: PlainDiffCell[], adds: PlainDiffCell[]): void => {
      if (dels.length === 0 && adds.length === 0)
        return
      if (!isSplit) {
        for (const cell of dels)
          items.push({ kind: 'unified', cell })
        for (const cell of adds)
          items.push({ kind: 'unified', cell })
      }
      else if (props.unpairedChanges) {
        for (const cell of dels)
          items.push({ kind: 'split', left: cell, right: null })
        for (const cell of adds)
          items.push({ kind: 'split', left: null, right: cell })
      }
      else {
        const count = Math.max(dels.length, adds.length)
        for (let i = 0; i < count; i++)
          items.push({ kind: 'split', left: dels[i] ?? null, right: adds[i] ?? null })
      }
      dels.length = 0
      adds.length = 0
    }

    for (const hunk of gapLayout.hunks) {
      if (hunk.collapsedBefore > 0)
        items.push({ kind: 'separator', count: hunk.collapsedBefore })

      let oldLine = hunk.deletionStart
      let newLine = hunk.additionStart
      const dels: PlainDiffCell[] = []
      const adds: PlainDiffCell[] = []

      for (const rawLine of hunk.lines) {
        const prefix = rawLine[0]
        if (prefix === '-') {
          if (adds.length > 0)
            flushChanges(dels, adds)
          dels.push({
            lineNumber: recordNum(oldLine),
            changeKind: 'deletion',
            text: formatText(rawLine, '-'),
          })
          oldLine += 1
        }
        else if (prefix === '+') {
          adds.push({
            lineNumber: recordNum(newLine),
            changeKind: 'addition',
            text: formatText(rawLine, '+'),
          })
          newLine += 1
        }
        else if (prefix === ' ') {
          flushChanges(dels, adds)
          const text = formatText(rawLine, ' ')
          if (isSplit) {
            items.push({
              kind: 'split',
              left: {
                lineNumber: recordNum(oldLine),
                changeKind: undefined,
                text,
              },
              right: {
                lineNumber: recordNum(newLine),
                changeKind: undefined,
                text,
              },
            })
          }
          else {
            items.push({
              kind: 'unified',
              cell: {
                lineNumber: recordNum(newLine),
                changeKind: undefined,
                text,
              },
            })
          }
          oldLine += 1
          newLine += 1
        }
      }
      flushChanges(dels, adds)
    }

    if (gapLayout.trailingCollapsed > 0)
      items.push({ kind: 'separator', count: gapLayout.trailingCollapsed })

    return {
      items,
      isSplit,
      lineNumWidth: `${Math.max(String(maxNum).length, 1)}ch`,
    }
  })

  return (
    <div data-plain-diff-type={layout().isSplit
      ? 'split'
      : 'unified'}
    >
      <For each={layout().items}>
        {(item) => {
          if (item.kind === 'separator') {
            return (
              <div
                class={diffPlainSeparator}
                data-separator=""
                data-plain-diff-separator=""
              >
                {pluralize(item.count, 'unmodified line')}
              </div>
            )
          }
          if (item.kind === 'split') {
            return (
              <div class={diffPlainSplitRow} data-plain-split-row="">
                <PlainDiffCellView
                  cell={item.left}
                  showLineNumbers={showLineNumbers()}
                  lineNumWidth={layout().lineNumWidth}
                />
                <PlainDiffCellView
                  cell={item.right}
                  showLineNumbers={showLineNumbers()}
                  lineNumWidth={layout().lineNumWidth}
                />
              </div>
            )
          }
          return (
            <PlainDiffCellView
              cell={item.cell}
              showLineNumbers={showLineNumbers()}
              lineNumWidth={layout().lineNumWidth}
            />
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
    if (!usePierre())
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

  const [paintedCacheKey, setPaintedCacheKey] = createSignal<string | undefined>(undefined)
  createEffect(() => {
    if (!usePierre())
      setPaintedCacheKey(undefined)
  })

  useRenderReadiness(() => props.context, () => {
    if (isPremeasure() || !hasLines() || !canUsePierreWorkerPool())
      return false
    if (highlightsStatus() !== 'ready')
      return false
    if (pierreSurfaceModule() === undefined)
      return pierreSurfaceLoadStatus() === 'loading'
    const active = fileDiff()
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
        <Show when={hasLines()}>
          <Show
            when={fileDiff()}
            fallback={(
              <PlainDiffBody
                hunks={drawnHunks()}
                view={props.view}
                unpairedChanges={props.diff.wholeReplacement !== null}
                truncated={truncated()}
                originalFile={props.originalFile}
                showLineNumbers={props.showLineNumbers}
                isAnsi={resolvedLang() === 'ansi'}
              />
            )}
          >
            {activeDiff => (
              <PierreDiffBody
                fileDiff={activeDiff()}
                view={props.view}
                showLineNumbers={props.showLineNumbers}
                context={props.context}
                onPainted={setPaintedCacheKey}
              />
            )}
          </Show>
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
