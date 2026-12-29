import type { Component } from 'solid-js'
import type { SyntaxThemePair } from '~/lib/syntaxThemes'
import type { CachedToken } from '~/lib/tokenCache'
import { createEffect, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { usePreferences } from '~/context/PreferencesContext'
import { clamp } from '~/lib/clamp'
import { tokenizeUncached } from '~/lib/highlightWorkerClient'
import { shellHighlightLanguage, shellPromptGlyph } from '~/lib/shellCommand'
import { resolveTerminalThemeMode, terminalThemeFor } from '~/lib/terminal'
import { themeStore } from '~/lib/themeStore'
import { resolveThemeSelection, resolveVariant } from '~/styles/themes'
import * as css from './TerminalCommandInput.css'

export interface TerminalCommandInputProps {
  value: string
  shell: string
  disabled?: boolean | undefined
  onInput: (value: string) => void
  inputRef?: ((el: HTMLTextAreaElement) => void) | undefined
  /** What stands in the empty field. */
  placeholder?: string | undefined
  /** The accessible name of the field. */
  label?: string | undefined
  /** The test ID of the field. */
  testId?: string | undefined
  /** The height in pixels at which the field starts to scroll. */
  maxHeight?: number | undefined
  /** The ID of the element that describes the field, such as an error below it. */
  ariaDescribedBy?: string | undefined
  ariaInvalid?: boolean | undefined
}

interface HighlightSnapshot {
  code: string
  lang: string
  themeKey: string
  lines: CachedToken[][]
}

interface PendingHighlightJob {
  code: string
  lang: string
  pair: SyntaxThemePair
  themeKey: string
}

interface CursorSplit {
  before: CachedToken[]
  cursorChar: CachedToken | null
  after: CachedToken[]
}

const PLACEHOLDER_TEXT = 'Run a command on start (optional)'
const MAX_HEIGHT_PX = 160

const GRAPHEME_SEGMENTER = typeof Intl !== 'undefined' && typeof Intl.Segmenter === 'function'
  ? new Intl.Segmenter(undefined, { granularity: 'grapheme' })
  : null

function firstGraphemeLength(text: string): number {
  if (!text)
    return 0
  if (GRAPHEME_SEGMENTER) {
    const first = GRAPHEME_SEGMENTER.segment(text).containing(0)
    if (first)
      return first.segment.length
  }
  const cp = text.codePointAt(0)!
  return cp > 0xFFFF
    ? 2
    : 1
}

function flattenTokenLines(lines: ReadonlyArray<ReadonlyArray<CachedToken>>): CachedToken[] {
  const segments: CachedToken[] = []
  for (let i = 0; i < lines.length; i++) {
    if (i > 0)
      segments.push({ content: '\n' })
    for (const token of lines[i]!) {
      if (token.content.length > 0)
        segments.push(token)
    }
  }
  return segments
}

function splitSegmentsAtCaret(segments: readonly CachedToken[], caretPos: number): CursorSplit {
  const before: CachedToken[] = []
  const after: CachedToken[] = []
  let cursorChar: CachedToken | null = null
  let offset = 0
  let splitDone = false

  const tokenSlice = (content: string, className: string | undefined): CachedToken =>
    className !== undefined
      ? { content, className }
      : { content }

  for (const seg of segments) {
    const len = seg.content.length
    if (splitDone) {
      after.push(seg)
      offset += len
      continue
    }
    if (offset + len <= caretPos) {
      before.push(seg)
      offset += len
      continue
    }
    const localIdx = caretPos - offset
    if (localIdx > 0)
      before.push(tokenSlice(seg.content.slice(0, localIdx), seg.className))
    const ch = seg.content[localIdx]!
    if (ch === '\n') {
      after.push(tokenSlice(seg.content.slice(localIdx), seg.className))
    }
    else {
      const charLen = firstGraphemeLength(seg.content.slice(localIdx))
      const endIdx = Math.min(localIdx + charLen, len)
      cursorChar = tokenSlice(seg.content.slice(localIdx, endIdx), seg.className)
      if (endIdx < len)
        after.push(tokenSlice(seg.content.slice(endIdx), seg.className))
    }
    splitDone = true
    offset += len
  }

  return { before, cursorChar, after }
}

/**
 * Terminal-themed, syntax-highlighted initial-command input for the Terminal
 * draft tab. Colors track the resolved terminal palette and polarity,
 * highlighting adapts to the selected shell grammar, and the caret renders as
 * an xterm.js-style blinking block cursor (hollow outline when unfocused).
 */
export const TerminalCommandInput: Component<TerminalCommandInputProps> = (props) => {
  const preferences = usePreferences()
  const terminalSurface = createMemo(() => {
    const pref = preferences.terminalTheme()
    const ui = preferences.theme()
    const prefersDark = themeStore.systemMode() === 'dark'
    const mode = resolveTerminalThemeMode(pref.mode, ui.mode, prefersDark)
    const { theme, chosen } = resolveThemeSelection(pref, ui)
    const variant = resolveVariant(theme, chosen?.[mode], mode)
    const xtermTheme = terminalThemeFor(theme.id, mode, chosen?.[mode])
    return {
      mode,
      theme: xtermTheme,
      syntaxPair: { light: variant.syntax, dark: variant.syntax } satisfies SyntaxThemePair,
      themeKey: variant.syntax,
    }
  })

  const placeholder = () => props.placeholder ?? PLACEHOLDER_TEXT
  const promptGlyph = createMemo(() => shellPromptGlyph(props.shell))
  const highlightLang = createMemo(() => shellHighlightLanguage(props.shell))

  const [snapshot, setSnapshot] = createSignal<HighlightSnapshot | null>(null)
  const [focused, setFocused] = createSignal(false)
  const [composing, setComposing] = createSignal(false)
  const [caretPos, setCaretPos] = createSignal(0)
  const [hasSelection, setHasSelection] = createSignal(false)
  const [blinkPhase, setBlinkPhase] = createSignal(0)

  let textareaRef: HTMLTextAreaElement | undefined
  let highlightRef: HTMLPreElement | undefined
  let inFlight = false
  let pending: PendingHighlightJob | null = null
  let disposed = false

  onCleanup(() => {
    disposed = true
    pending = null
  })

  const syncCaret = (resetBlink: boolean) => {
    if (!textareaRef)
      return
    const start = textareaRef.selectionStart ?? textareaRef.value.length
    const end = textareaRef.selectionEnd ?? start
    const nextHasSelection = start !== end
    const moved = start !== caretPos() || nextHasSelection !== hasSelection()
    setCaretPos(start)
    setHasSelection(nextHasSelection)
    if (resetBlink || moved)
      setBlinkPhase(n => n + 1)
  }

  // Listen to `selectionchange` while focused so held arrow keys, Home/End,
  // word jumps, and mouse drags keep the block cursor synchronized on every move.
  createEffect(() => {
    if (!focused())
      return
    const handleSelectionChange = () => {
      if (document.activeElement === textareaRef)
        syncCaret(false)
    }
    document.addEventListener('selectionchange', handleSelectionChange)
    onCleanup(() => document.removeEventListener('selectionchange', handleSelectionChange))
  })

  const drain = () => {
    if (disposed || inFlight || !pending)
      return
    const job = pending
    pending = null
    inFlight = true
    void tokenizeUncached(job.lang, job.code, job.pair)
      .then((lines) => {
        if (disposed || !props.value)
          return
        if (lines) {
          setSnapshot({
            code: job.code,
            lang: job.lang,
            themeKey: job.themeKey,
            lines,
          })
        }
        else {
          setSnapshot(null)
        }
      })
      .catch(() => {
        if (!disposed)
          setSnapshot(null)
      })
      .finally(() => {
        inFlight = false
        drain()
      })
  }

  createEffect(() => {
    const code = props.value
    const lang = highlightLang()
    const { syntaxPair, themeKey } = terminalSurface()
    queueMicrotask(() => syncCaret(false))
    if (!code) {
      pending = null
      setSnapshot(null)
      return
    }
    pending = {
      code,
      lang,
      pair: syntaxPair,
      themeKey,
    }
    drain()
  })

  // Disabling the textarea cancels an active IME composition without firing
  // `compositionend` in Chromium/WebKit, so clear composing when disabled.
  createEffect(() => {
    if (props.disabled)
      setComposing(false)
  })

  // Memoize flattened snapshot tokens so existing segment references stay stable
  // across tail edits until the worker delivers refreshed tokens.
  const baseSnapshotSegments = createMemo<readonly CachedToken[]>(() => {
    const snap = snapshot()
    return snap
      ? flattenTokenLines(snap.lines)
      : []
  })

  // Keep the underlay's visible characters identical to `props.value` on every
  // frame so the transparent textarea's caret never drifts while the worker is
  // in flight or unavailable.
  const segments = createMemo<readonly CachedToken[]>(() => {
    const code = props.value
    if (!code)
      return []
    const snap = snapshot()
    const lang = highlightLang()
    const themeKey = terminalSurface().themeKey
    if (snap && snap.lang === lang && snap.themeKey === themeKey) {
      if (snap.code === code)
        return baseSnapshotSegments()
      if (snap.code.length > 0 && code.startsWith(snap.code)) {
        return [
          ...baseSnapshotSegments(),
          {
            content: code.slice(snap.code.length),
          },
        ]
      }
    }
    return [
      { content: code },
    ]
  })

  const showBlockCursor = () => !props.disabled && !composing() && !hasSelection()
  const clampedCaretPos = () => clamp(caretPos(), 0, props.value.length)
  const cursorSplit = createMemo(() => splitSegmentsAtCaret(segments(), clampedCaretPos()))

  const cursorClass = (base: string, inactive: string, phaseA: string, phaseB: string) => {
    if (!focused())
      return `${base} ${inactive}`
    return blinkPhase() % 2 === 0
      ? `${base} ${phaseA}`
      : `${base} ${phaseB}`
  }

  const cursorCharClass = () =>
    cursorClass(css.cursorChar, css.cursorCharInactive, css.cursorCharBlinkPhaseA, css.cursorCharBlinkPhaseB)

  const cursorEolClass = () =>
    cursorClass(css.cursorEol, css.cursorEolInactive, css.cursorEolBlinkPhaseA, css.cursorEolBlinkPhaseB)

  // A trailing newline at EOF collapses inside `<pre>` unless followed by a
  // zero-width sentinel, whereas `<textarea>` renders the empty final line.
  const needsTrailingLineSentinel = () => props.value === '' || props.value.endsWith('\n')

  const syncScroll = () => {
    if (!textareaRef || !highlightRef)
      return
    highlightRef.scrollTop = textareaRef.scrollTop
    highlightRef.scrollLeft = textareaRef.scrollLeft
  }

  const handleInput = (event: InputEvent & { currentTarget: HTMLTextAreaElement }) => {
    props.onInput(event.currentTarget.value)
    syncCaret(true)
    syncScroll()
  }

  const handleBoxMouseDown = (event: MouseEvent) => {
    if (props.disabled || !textareaRef)
      return
    if (event.target === textareaRef)
      return
    event.preventDefault()
    textareaRef.focus()
  }

  const renderSegment = (seg: CachedToken) => (
    seg.className
      ? <span class={seg.className} data-syntax-token="">{seg.content}</span>
      : seg.content
  )

  return (
    <div
      class={css.box}
      data-testid="terminal-command-box"
      data-theme={terminalSurface().mode}
      data-disabled={props.disabled
        ? 'true'
        : undefined}
      style={{
        '--term-cmd-bg': terminalSurface().theme.background,
        '--term-cmd-fg': terminalSurface().theme.foreground,
        '--term-cmd-cursor': terminalSurface().theme.cursor,
        '--term-cmd-selection': terminalSurface().theme.selectionBackground,
        '--term-cmd-selection-fg': terminalSurface().theme.selectionForeground,
        '--term-cmd-max-height': `${props.maxHeight ?? MAX_HEIGHT_PX}px`,
      }}
      onMouseDown={handleBoxMouseDown}
    >
      <span
        class={css.prompt}
        aria-hidden="true"
        data-testid="terminal-command-prompt"
      >
        {promptGlyph()}
      </span>
      <div class={css.editorStack}>
        <pre
          ref={(el) => { highlightRef = el }}
          class={css.highlightLayer}
          aria-hidden="true"
          data-testid="terminal-command-highlight"
          data-lang={highlightLang()}
        >
          <Show
            when={showBlockCursor()}
            fallback={(
              <>
                <Show
                  when={props.value.length > 0}
                  fallback={<span class={css.placeholderNoCursor}>{placeholder()}</span>}
                >
                  <For each={segments()}>{renderSegment}</For>
                  {needsTrailingLineSentinel()
                    ? '\u200B'
                    : ''}
                </Show>
              </>
            )}
          >
            <For each={cursorSplit().before}>{renderSegment}</For>
            <Show
              when={cursorSplit().cursorChar}
              fallback={(
                <span
                  class={cursorEolClass()}
                  data-testid="terminal-command-cursor"
                  data-cursor-state={focused()
                    ? 'blinking'
                    : 'outline'}
                  data-cursor-kind="eol"
                >
                  {'\u200B'}
                </span>
              )}
            >
              {charSeg => (
                <span
                  class={charSeg().className
                    ? `${charSeg().className} ${cursorCharClass()}`
                    : cursorCharClass()}
                  data-syntax-token={charSeg().className
                    ? ''
                    : undefined}
                  data-testid="terminal-command-cursor"
                  data-cursor-state={focused()
                    ? 'blinking'
                    : 'outline'}
                  data-cursor-kind="char"
                >
                  {charSeg().content}
                </span>
              )}
            </Show>
            <For each={cursorSplit().after}>{renderSegment}</For>
            <Show when={props.value.length === 0}>
              <span class={css.placeholder}>{placeholder()}</span>
            </Show>
            <Show when={props.value.endsWith('\n') && cursorSplit().after.length > 0}>
              {'\u200B'}
            </Show>
          </Show>
        </pre>
        <textarea
          ref={(el) => {
            textareaRef = el
            if (document.activeElement === el) {
              setFocused(true)
              syncCaret(false)
            }
            props.inputRef?.(el)
          }}
          rows={3}
          class={css.textarea}
          data-testid={props.testId ?? 'terminal-initial-command'}
          data-native-caret={composing()
            ? 'true'
            : undefined}
          aria-label={props.label ?? 'Initial command'}
          aria-invalid={props.ariaInvalid ? 'true' : undefined}
          aria-describedby={props.ariaDescribedBy}
          placeholder={placeholder()}
          spellcheck={false}
          autocomplete="off"
          autocapitalize="off"
          value={props.value}
          disabled={props.disabled}
          onInput={handleInput}
          onScroll={syncScroll}
          onFocus={() => {
            setFocused(true)
            syncCaret(true)
          }}
          onBlur={() => {
            setFocused(false)
            setComposing(false)
            syncCaret(false)
          }}
          onSelect={() => syncCaret(false)}
          onKeyUp={() => syncCaret(false)}
          onMouseUp={() => syncCaret(false)}
          onCompositionStart={() => setComposing(true)}
          onCompositionEnd={() => {
            setComposing(false)
            syncCaret(true)
          }}
        />
      </div>
    </div>
  )
}
