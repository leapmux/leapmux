import type { SupportedLanguages } from '@pierre/diffs'
import type { JSX } from 'solid-js'
import type { NumberedFileLine } from '../model/readFileResult'
import type { MarkdownRenderContext } from '../renderContext'
import type { PierreFileContents } from '~/lib/pierreSurface'
import { createEffect, createMemo, For, Show, untrack } from 'solid-js'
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
  plainCodeExpandLine,
  plainCodeGrid,
  plainCodeGutterNumber,
  plainCodeRow,
} from '../pierrePlainStyles.css'
import { shouldPauseSyntaxHighlighting } from '../renderContext'
import { LIMITED_TEXT_DISPLAY_NOTICE, limitTextLinesForDisplay } from '../safeTextDisplay'
import { toolResultPrompt } from '../toolStyles.css'
import { createPierrePrePaintHost, usePierreSurfaceLifecycle } from '../usePierreSurfaceLifecycle'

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
  onPainted: (renderedCacheKey: string | undefined, highlighted: boolean) => void
  onInitialRenderSettled: () => void
}): JSX.Element {
  const host = createPierrePrePaintHost(() => props.prePaint)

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
      props.onPainted(
        !inst.hasError() && inst.hasPre() && meta !== undefined
          ? renderedKey
          : undefined,
        fileContainer.getAttribute('data-pierre-highlighted') === 'true',
      )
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
}): JSX.Element {
  return (
    <div
      class={plainCodeGrid}
      data-plain-read-grid=""
      style={{ '--diffs-min-number-column-width': props.lineNumWidth }}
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
          return (
            <div class={plainCodeRow} data-plain-row="">
              <div
                class={joinClassNames(codeViewLineNumber, isElision ? codeViewElision : undefined)}
                data-gutter=""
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

  return (
    <div class={codeViewContainer} data-code-view="" data-file-path={props.filePath}>
      <Show when={lines().length > 0}>
        <Show when={pierre.showPlain()}>
          <PlainReadBody
            lines={lines()}
            lineNumWidth={lineNumWidth()}
            outputPreview={props.outputPreview === true}
            isAnsi={isAnsiFile()}
            cutLongLines={!pierre.unavailable()}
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
              onPainted={pierre.markPainted}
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
