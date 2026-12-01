import type { FileContents, SupportedLanguages } from '@pierre/diffs'
import type { JSX } from 'solid-js'
import type { NumberedFileLine } from '../model/readFileResult'
import { DIFFS_TAG_NAME } from '@pierre/diffs'
import { createEffect, createMemo, createSignal, For, on, Show, untrack } from 'solid-js'
import { ensureHighlightsWasm, highlightsStatus, resolveHighlightsLang } from '~/lib/highlightsEngine'
import { guessLanguage } from '~/lib/languageMap'
import { createPierreFileSurface } from '~/lib/pierreSurface'
import {
  codeViewContainer,
  codeViewContent,
  codeViewLine,
  codeViewLineNumber,
} from '../markdownEditor/codeViewStyles.css'
import { LIMITED_TEXT_DISPLAY_NOTICE, limitTextLinesForDisplay } from '../safeTextDisplay'
import { toolResultPrompt } from '../toolStyles.css'
import { canHighlightBySize } from './collapse'

/** Dual 32-bit FNV-1a hash for collision-resistant Pierre file cache keys. */
function hashFileContent(text: string): string {
  let h1 = 0x811C_9DC5
  let h2 = 0x0100_0193
  for (let i = 0; i < text.length; i++) {
    const c = text.charCodeAt(i)
    h1 ^= c
    h1 = Math.imul(h1, 0x0100_0193)
    h2 ^= c ^ (i & 0xFF)
    h2 = Math.imul(h2, 0x85EB_CA6B)
  }
  return `${(h1 >>> 0).toString(36)}-${(h2 >>> 0).toString(36)}`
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
  fileContainer.style.setProperty('--diffs-min-number-column-width', lineNumWidth)
  const shadow = fileContainer.shadowRoot
  if (shadow === null)
    return

  const numCols = shadow.querySelectorAll<HTMLElement>('[data-column-number]')
  const codeLines = shadow.querySelectorAll<HTMLElement>('[data-line]')

  for (let i = 0; i < shownLines.length; i++) {
    const line = shownLines[i]!
    const numCol = numCols[i]
    const codeLine = codeLines[i]

    if (line.num !== null) {
      const label = String(line.num)
      if (numCol !== undefined) {
        const contentEl = numCol.querySelector<HTMLElement>('[data-line-number-content]')
        if (contentEl !== null)
          contentEl.textContent = label
        numCol.removeAttribute('data-elision-row')
      }
      if (codeLine !== undefined) {
        codeLine.setAttribute('data-line-num', label)
        codeLine.removeAttribute('data-elision-row')
      }
    }
    else {
      if (numCol !== undefined) {
        const contentEl = numCol.querySelector<HTMLElement>('[data-line-number-content]')
        if (contentEl !== null)
          contentEl.textContent = ''
        numCol.setAttribute('data-elision-row', '')
      }
      if (codeLine !== undefined) {
        codeLine.removeAttribute('data-line-num')
        codeLine.setAttribute('data-elision-row', '')
      }
    }

    if (codeLine !== undefined) {
      if (outputPreview)
        codeLine.setAttribute('data-tool-output-preview', '')
      else
        codeLine.removeAttribute('data-tool-output-preview')
    }
  }
}

function PierreReadBody(props: {
  file: FileContents
  lines: readonly NumberedFileLine[]
  lineNumWidth: string
  outputPreview: boolean
  paused: () => boolean
  selecting: () => boolean
}): JSX.Element {
  const host = document.createElement(DIFFS_TAG_NAME)

  createPierreFileSurface({
    container: () => host,
    file: () => props.file,
    options: () => ({
      overflow: 'wrap',
      disableLineNumbers: false,
      disableFileHeader: true,
      preferredHighlighter: 'highlights',
    }),
    paused: () => props.paused(),
    selecting: () => props.selecting(),
    onPostRender: (fileContainer) => {
      reconcilePierreFileDom(fileContainer, props.lines, props.lineNumWidth, props.outputPreview)
    },
  })

  // Keep gutter numbers, elision flags, and preview markers in sync when metadata
  // props change without changing the file text passed to Pierre. Skip Shadow
  // DOM mutations while paused or selecting so displayed rows and active
  // selections stay intact until both holds clear.
  createEffect(() => {
    if (props.paused() || props.selecting())
      return
    reconcilePierreFileDom(host, props.lines, props.lineNumWidth, props.outputPreview)
  })

  return host
}

function PlainReadBody(props: {
  lines: readonly NumberedFileLine[]
  lineNumWidth: string
  outputPreview: boolean
}): JSX.Element {
  return (
    <For each={props.lines}>
      {line => (
        <div
          class={codeViewLine}
          data-line-num={line.num ?? undefined}
          data-elision-row={line.num === null
            ? ''
            : undefined}
        >
          <span
            class={codeViewLineNumber}
            style={{ width: props.lineNumWidth }}
            data-elision-row={line.num === null
              ? ''
              : undefined}
          >
            {line.num}
          </span>
          <span
            class={codeViewContent}
            data-tool-output-preview={props.outputPreview ? '' : undefined}
          >
            {line.text}
          </span>
        </div>
      )}
    </For>
  )
}

/**
 * Syntax-highlighted code view for single-file source views and Read tool
 * results. Renders through `@pierre/diffs` `File` backed by `@pierre/highlights`
 * in the worker pool, with a plain light-DOM fallback for premeasurement,
 * initial pause/selection holds, and unavailable WASM.
 */
export function ReadResultView(props: {
  lines: NumberedFileLine[]
  filePath?: string
  /** Hidden DOM premeasurement keeps line geometry and posts zero worker jobs. */
  premeasureMode?: boolean
  /** Visible scrolling defers entering Pierre or mutating Shadow DOM until idle. */
  syntaxHighlightingPaused?: boolean
  /** Active browser selection: defer entering Pierre and hold Shadow DOM mutations. */
  textSelectionActive?: () => boolean
  /** Kept for caller compatibility; never delays entering Pierre because callers pass non-reactive accessors. */
  rowOffscreen?: () => boolean
  /** When true, each line's content carries data-tool-output-preview. Set only for returned tool output. */
  outputPreview?: boolean
}): JSX.Element {
  const display = createMemo(() => {
    const limited = limitTextLinesForDisplay<NumberedFileLine>(props.lines)
    // Strip CR and any embedded LF per line before joining with LF so Pierre
    // always splits `contents` into strictly `limited.lines.length` rows.
    const code = limited.lines.map(line => line.text.replace(/[\r\n]/g, '')).join('\n')
    return { lines: limited.lines, code, limited: limited.limited }
  })
  const lines = () => display().lines
  const displayLimited = () => display().limited
  const code = () => display().code

  const effectiveLang = createMemo<SupportedLanguages>(() => {
    if (!canHighlightBySize(code()))
      return 'text'
    const raw = props.filePath
      ? guessLanguage(props.filePath)
      : undefined
    return (raw
      ? resolveHighlightsLang(raw)
      : 'text') as SupportedLanguages
  })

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

  // Trigger async WASM load once when a visible non-empty file needs it; keep
  // `highlightsStatus` untracked so `'loading' -> 'failed'` never retries in a loop.
  createEffect(on(
    () => !props.premeasureMode && lines().length > 0,
    (needed) => {
      if (!needed)
        return
      const status = untrack(highlightsStatus)
      if (status === 'loading' || status === 'failed')
        void ensureHighlightsWasm({ respectCooldown: true })
    },
  ))

  const canEnterPierre = (): boolean =>
    !props.premeasureMode
    && lines().length > 0
    && highlightsStatus() === 'ready'
    && props.syntaxHighlightingPaused !== true
    && props.textSelectionActive?.() !== true

  const [hasEnteredPierre, setHasEnteredPierre] = createSignal(untrack(canEnterPierre))

  createEffect(() => {
    if (!hasEnteredPierre() && canEnterPierre())
      setHasEnteredPierre(true)
  })

  const showPierre = createMemo(() =>
    hasEnteredPierre()
    && !props.premeasureMode
    && lines().length > 0
    && highlightsStatus() === 'ready',
  )

  const fileContents = createMemo<FileContents>(() => {
    const contents = code()
    const lang = effectiveLang()
    return {
      name: props.filePath ?? 'file',
      contents,
      lang,
      cacheKey: `file:${lang}:${contents.length}:${hashFileContent(contents)}`,
    }
  })

  return (
    <div class={codeViewContainer}>
      <Show when={lines().length > 0}>
        <Show
          when={showPierre()}
          fallback={(
            <PlainReadBody
              lines={lines()}
              lineNumWidth={lineNumWidth()}
              outputPreview={props.outputPreview === true}
            />
          )}
        >
          <PierreReadBody
            file={fileContents()}
            lines={lines()}
            lineNumWidth={lineNumWidth()}
            outputPreview={props.outputPreview === true}
            paused={() => props.syntaxHighlightingPaused === true}
            selecting={() => props.textSelectionActive?.() === true}
          />
        </Show>
      </Show>
      <Show when={displayLimited()}>
        <div class={toolResultPrompt}>{LIMITED_TEXT_DISPLAY_NOTICE}</div>
      </Show>
    </div>
  )
}
