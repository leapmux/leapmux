import type { FileDiffMetadata } from '@pierre/diffs'
import type { JSX } from 'solid-js'
import type { MarkdownRenderContext } from '../renderContext'
import type { ComputedDiff, WholeReplacementReason } from './diffCompute'
import type { DiffOriginalContext, StructuredPatchHunk } from './diffTypes'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import { DIFFS_TAG_NAME } from '@pierre/diffs'
import { createEffect, createMemo, createSignal, For, on, Show, untrack } from 'solid-js'
import { ensureHighlightsWasm, highlightsStatus } from '~/lib/highlightsEngine'
import { guessLanguage } from '~/lib/languageMap'
import { createPierreDiffSurface } from '~/lib/pierreSurface'
import { pluralize } from '~/lib/plural'
import { shouldPauseSyntaxHighlighting } from '../renderContext'
import { useRenderReadiness } from '../renderReadiness'
import { limitDiffLines, sameHunks } from './diffBuilder'
import {
  diffContainer,
  diffPlainAdded,
  diffPlainContent,
  diffPlainLine,
  diffPlainLineNumber,
  diffPlainRemoved,
  diffReplacementNotice,
  diffTruncationNotice,
} from './diffStyles.css'
import { structuredHunksToFileDiffMetadata } from './pierreDiffMetadata'

const PIERRE_CHANGE_LINE_SELECTOR
  = '[data-line][data-line-type="change-addition"], [data-line][data-line-type="change-deletion"]'

/** What the notice above a whole replacement states, by its reason. */
const WHOLE_REPLACEMENT_NOTICES: Record<WholeReplacementReason, string> = {
  'too-many-edits': 'Too many lines changed to compare them one by one. This diff removes every old line and adds every new line.',
  'not-computed': 'The line-by-line comparison did not finish. This diff removes every old line and adds every new line.',
}

/**
 * Parse Pierre's split visual row index (the second field of
 * `data-line-index="<unified>,<split>"`), or return undefined when it is
 * absent or malformed.
 */
function parseSplitLineIndex(el: HTMLElement): number | undefined {
  const raw = el.getAttribute('data-line-index')
  if (raw === null)
    return undefined
  const comma = raw.indexOf(',')
  if (comma === -1)
    return undefined
  const splitPart = raw.slice(comma + 1).trim()
  if (splitPart === '')
    return undefined
  const parsed = Number(splitPart)
  return Number.isInteger(parsed) && parsed >= 0
    ? parsed
    : undefined
}

/**
 * Merge Pierre's deletion-column and addition-column change lines in O(n) by
 * split visual row index so callers receive changes in top-to-bottom visual
 * order instead of column-major DOM order. Returns undefined when any line
 * omits a valid `data-line-index`, so the caller falls back to DOM order.
 */
function mergeSplitChangeElements(
  deletions: HTMLElement[],
  additions: HTMLElement[],
): HTMLElement[] | undefined {
  if (deletions.length === 0)
    return additions
  if (additions.length === 0)
    return deletions

  const deletionIndices: number[] = []
  for (const el of deletions) {
    const idx = parseSplitLineIndex(el)
    if (idx === undefined)
      return undefined
    deletionIndices.push(idx)
  }

  const additionIndices: number[] = []
  for (const el of additions) {
    const idx = parseSplitLineIndex(el)
    if (idx === undefined)
      return undefined
    additionIndices.push(idx)
  }

  const merged: HTMLElement[] = []
  let di = 0
  let ai = 0
  while (di < deletions.length && ai < additions.length) {
    if (deletionIndices[di]! <= additionIndices[ai]!) {
      merged.push(deletions[di]!)
      di += 1
    }
    else {
      merged.push(additions[ai]!)
      ai += 1
    }
  }
  while (di < deletions.length) {
    merged.push(deletions[di]!)
    di += 1
  }
  while (ai < additions.length) {
    merged.push(additions[ai]!)
    ai += 1
  }
  return merged
}

/**
 * Collect changed diff line elements inside `container` in top-to-bottom visual
 * order, inspecting open `<diffs-container>` Shadow DOMs and falling back to
 * plain light-DOM `[data-plain-diff-change]` rows when WASM is unavailable or
 * loading.
 */
export function queryDiffChangeElements(container: HTMLElement): HTMLElement[] {
  const results: HTMLElement[] = []
  const collectFromHost = (host: Element): void => {
    const shadow = host.shadowRoot
    if (shadow === null)
      return
    const splitPre = shadow.querySelector('pre[data-diff-type="split"]')
    if (splitPre !== null) {
      const deletionsCode = splitPre.querySelector('code[data-deletions]')
      const additionsCode = splitPre.querySelector('code[data-additions]')
      if (deletionsCode !== null || additionsCode !== null) {
        const deletions = deletionsCode !== null
          ? Array.from(deletionsCode.querySelectorAll<HTMLElement>(PIERRE_CHANGE_LINE_SELECTOR))
          : []
        const additions = additionsCode !== null
          ? Array.from(additionsCode.querySelectorAll<HTMLElement>(PIERRE_CHANGE_LINE_SELECTOR))
          : []
        const merged = mergeSplitChangeElements(deletions, additions)
        if (merged !== undefined) {
          for (const el of merged)
            results.push(el)
          return
        }
      }
    }
    for (const el of Array.from(shadow.querySelectorAll<HTMLElement>(PIERRE_CHANGE_LINE_SELECTOR)))
      results.push(el)
  }

  if (container.tagName.toLowerCase() === DIFFS_TAG_NAME)
    collectFromHost(container)
  for (const host of Array.from(container.querySelectorAll(DIFFS_TAG_NAME)))
    collectFromHost(host)

  if (results.length > 0)
    return results
  return Array.from(container.querySelectorAll<HTMLElement>('[data-plain-diff-change]'))
}

function PierreDiffBody(props: {
  fileDiff: FileDiffMetadata
  view: DiffViewPreference
  showLineNumbers: boolean | undefined
  context: MarkdownRenderContext | undefined
  onPainted: () => void
}): JSX.Element {
  const host = document.createElement(DIFFS_TAG_NAME)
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
      preferredHighlighter: 'highlights',
    }),
    paused: () => shouldPauseSyntaxHighlighting(props.context),
    selecting: () => props.context?.textSelectionActive?.() === true,
    onPostRender: () => props.onPainted(),
  })
  return host
}

interface PlainDiffRow {
  lineNumber: string
  changeKind: 'addition' | 'deletion' | undefined
  text: string
}

/**
 * Lightweight plain light-DOM diff rows used during hidden chat premeasurement
 * and when `@pierre/highlights` WASM is loading, transiently failed, or
 * permanently unavailable.
 */
function PlainDiffBody(props: {
  hunks: readonly StructuredPatchHunk[]
  showLineNumbers: boolean | undefined
}): JSX.Element {
  const showLineNumbers = () => props.showLineNumbers !== false
  const layout = createMemo(() => {
    const rows: PlainDiffRow[] = []
    let maxNum = 0
    for (const hunk of props.hunks) {
      let oldLine = hunk.oldStart
      let newLine = hunk.newStart
      for (const rawLine of hunk.lines) {
        const prefix = rawLine[0]
        let num: number
        let changeKind: 'addition' | 'deletion' | undefined
        if (prefix === '+') {
          num = newLine
          newLine += 1
          changeKind = 'addition'
        }
        else if (prefix === '-') {
          num = oldLine
          oldLine += 1
          changeKind = 'deletion'
        }
        else {
          num = newLine
          oldLine += 1
          newLine += 1
          changeKind = undefined
        }
        if (num > maxNum)
          maxNum = num
        rows.push({
          lineNumber: String(num),
          changeKind,
          text: rawLine,
        })
      }
    }
    return {
      rows,
      lineNumWidth: `${Math.max(String(maxNum).length, 1)}ch`,
    }
  })

  return (
    <For each={layout().rows}>
      {(row) => {
        const cls = row.changeKind === 'addition'
          ? `${diffPlainLine} ${diffPlainAdded}`
          : row.changeKind === 'deletion'
            ? `${diffPlainLine} ${diffPlainRemoved}`
            : diffPlainLine
        return (
          <div class={cls} data-plain-diff-change={row.changeKind}>
            <Show when={showLineNumbers()}>
              <span
                class={diffPlainLineNumber}
                data-gutter=""
                style={{ 'min-width': layout().lineNumWidth }}
              >
                {row.lineNumber}
              </span>
            </Show>
            <span class={diffPlainContent}>{row.text}</span>
          </div>
        )
      }}
    </For>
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
  const usePierre = createMemo(() => !isPremeasure() && hasLines() && highlightsStatus() === 'ready')

  // Trigger async WASM load once when a visible non-empty diff needs it;
  // `highlightsStatus` stays untracked so a `'loading' -> 'failed'` transition
  // never causes a reactive retry loop.
  createEffect(on(
    () => !isPremeasure() && hasLines(),
    (needed) => {
      if (!needed)
        return
      const status = untrack(highlightsStatus)
      if (status === 'loading' || status === 'failed')
        void ensureHighlightsWasm({ respectCooldown: true })
    },
  ))

  const fileDiff = createMemo(() => structuredHunksToFileDiffMetadata({
    hunks: drawnHunks(),
    wholeReplacement: props.diff.wholeReplacement,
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

  const [painted, setPainted] = createSignal(false)
  createEffect(() => {
    if (!usePierre())
      setPainted(false)
  })

  useRenderReadiness(() => props.context, () => usePierre() && !painted())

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
            when={usePierre()}
            fallback={<PlainDiffBody hunks={drawnHunks()} showLineNumbers={props.showLineNumbers} />}
          >
            <PierreDiffBody
              fileDiff={fileDiff()}
              view={props.view}
              showLineNumbers={props.showLineNumbers}
              context={props.context}
              onPainted={() => setPainted(true)}
            />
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
