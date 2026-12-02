import type { SupportedLanguages } from '@pierre/diffs'
import type { JSX } from 'solid-js'
import type { NumberedFileLine } from '../model/readFileResult'
import type { MarkdownRenderContext } from '../renderContext'
import type { PierreFileContents } from '~/lib/pierreSurface'
import { createEffect, createMemo, createRenderEffect, createSignal, For, Show, untrack } from 'solid-js'
import { highlightsStatus } from '~/lib/highlightsEngine'
import { guessLanguage } from '~/lib/languageMap'
import {
  canUsePierreWorkerPool,
  cutPierrePlainLine,
  PIERRE_DIFFS_TAG_NAME,
  sanitizePierreLine,
} from '~/lib/pierreConstants'
import { pierreSurfaceModule, usePierreRuntime } from '~/lib/pierreSurfaceLoader'
import { stripAnsi } from '~/lib/renderAnsi'
import { dualFnv1a32 } from '~/lib/stringDigest'
import {
  codeViewContainer,
  codeViewContent,
  codeViewElision,
  codeViewExpandLine,
  codeViewLine,
  codeViewLineNumber,
  codeViewLineNumberContent,
  codeViewPlainGrid,
  codeViewPrePaintHost,
} from '../markdownEditor/codeViewStyles.css'
import { shouldPauseSyntaxHighlighting } from '../renderContext'
import { LIMITED_TEXT_DISPLAY_NOTICE, limitTextLinesForDisplay } from '../safeTextDisplay'
import { toolResultPrompt } from '../toolStyles.css'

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

function PierreReadBody(props: {
  file: PierreFileContents
  lines: readonly NumberedFileLine[]
  lineNumWidth: string
  outputPreview: boolean
  paused: () => boolean
  selecting: () => boolean
  prePaint: boolean
  onPainted: () => void
}): JSX.Element {
  const host = document.createElement(PIERRE_DIFFS_TAG_NAME)
  createRenderEffect(() => {
    if (props.prePaint) {
      host.className = codeViewPrePaintHost
      host.setAttribute('aria-hidden', 'true')
    }
    else {
      host.className = ''
      host.removeAttribute('aria-hidden')
    }
  })

  const metadataByCacheKey = new Map<string, ReadDomMetadata>()
  let lastReconciled: ({ key: string } & ReadDomMetadata) | null = null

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

  const { createPierreFileSurface } = untrack(pierreSurfaceModule)!
  const surface = createPierreFileSurface({
    container: () => host,
    file: () => props.file,
    options: () => ({
      overflow: 'wrap',
      disableLineNumbers: false,
      disableFileHeader: true,
    }),
    paused: () => props.paused(),
    selecting: () => props.selecting(),
    onPostRender: (fileContainer, inst) => {
      const renderedKey = inst.renderedTarget()?.cacheKey ?? props.file.cacheKey
      const meta = renderedKey === props.file.cacheKey
        ? { lines: props.lines, lineNumWidth: props.lineNumWidth, outputPreview: props.outputPreview }
        : metadataByCacheKey.get(renderedKey)
      if (meta !== undefined) {
        reconcilePierreFileDom(fileContainer, meta.lines, meta.lineNumWidth, meta.outputPreview)
        lastReconciled = { key: renderedKey, ...meta }
        rememberMetadata(renderedKey, meta)
      }
      props.onPainted()
    },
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

  return host
}

function PlainReadBody(props: {
  lines: readonly NumberedFileLine[]
  lineNumWidth: string
  outputPreview: boolean
  isAnsi: boolean
}): JSX.Element {
  return (
    <div
      class={codeViewPlainGrid}
      style={{ '--diffs-min-number-column-width': props.lineNumWidth }}
    >
      <For each={props.lines}>
        {(line) => {
          const sanitized = sanitizePierreLine(line.text)
          const clean = props.isAnsi
            ? stripAnsi(sanitized)
            : sanitized
          const { text, cut } = cutPierrePlainLine(clean)
          const isElision = line.num === null
          return (
            <div class={codeViewLine}>
              <div
                class={isElision
                  ? `${codeViewLineNumber} ${codeViewElision}`
                  : codeViewLineNumber}
                data-gutter=""
                data-elision-row={isElision
                  ? ''
                  : undefined}
              >
                <span class={codeViewLineNumberContent}>
                  {isElision
                    ? ''
                    : String(line.num)}
                </span>
              </div>
              <div
                class={isElision
                  ? `${codeViewContent} ${codeViewElision}`
                  : codeViewContent}
                data-line-num={line.num ?? undefined}
                data-elision-row={isElision
                  ? ''
                  : undefined}
                data-tool-output-preview={props.outputPreview ? '' : undefined}
              >
                {text === '' && !cut
                  ? '\n'
                  : text}
                <Show when={cut}>
                  <span class={codeViewExpandLine} aria-hidden="true" />
                </Show>
              </div>
            </div>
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
  lines: NumberedFileLine[]
  filePath?: string
  context?: MarkdownRenderContext
  /** When true, each line's content carries data-tool-output-preview. Set only for returned tool output. */
  outputPreview?: boolean
}): JSX.Element {
  const display = createMemo(() => limitTextLinesForDisplay<NumberedFileLine>(props.lines))
  const lines = () => display().lines
  const displayLimited = () => display().limited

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

  const isPremeasure = () => props.context?.premeasureMode === true
  usePierreRuntime(() => !isPremeasure() && lines().length > 0)

  const canEnterPierre = (): boolean =>
    !isPremeasure()
    && lines().length > 0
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

  const showPierre = createMemo(() =>
    hasEnteredPierre()
    && !isPremeasure()
    && lines().length > 0
    && highlightsStatus() === 'ready'
    && canUsePierreWorkerPool()
    && pierreSurfaceModule() !== undefined,
  )

  const fileContents = createMemo<PierreFileContents | undefined>(() => {
    if (!showPierre())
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

  const [pierrePainted, setPierrePainted] = createSignal(false)
  createEffect(() => {
    if (!showPierre())
      setPierrePainted(false)
  })

  return (
    <div class={codeViewContainer}>
      <Show when={lines().length > 0}>
        <Show when={!showPierre() || !pierrePainted()}>
          <PlainReadBody
            lines={lines()}
            lineNumWidth={lineNumWidth()}
            outputPreview={props.outputPreview === true}
            isAnsi={isAnsiFile()}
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
              prePaint={!pierrePainted()}
              onPainted={() => setPierrePainted(true)}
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
