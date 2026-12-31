import type { JSX } from 'solid-js'
import type { CompletionController } from './controller'
import type { CompletionConfig, CompletionItem } from './types'
import type { PopoverAnchorRect } from '~/lib/popoverPosition'
import { createComponent, createEffect, createSignal, createUniqueId, onCleanup } from 'solid-js'
import { CompletionPopover } from '~/components/common/CompletionPopover'
import { usePreferences } from '~/context/PreferencesContext'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'
import { createAutoReplace } from './autoReplace'
import { createCompletionController, handleCompletionKey } from './controller'
import { recordCompletionAccepted, resolveCompletion } from './resolveCompletion'
import { getCachedTriggerPrefixes, peekCachedAgentCommands } from './sources/skillSource'
import { detectCompletionTrigger, isInsideMarkdownLinkOrUrl } from './triggers'
import { loadEmojiDataset, loadEntityDataset } from './unicodeLoader'

export interface UseTextareaCompletionOptions {
  element: () => HTMLTextAreaElement | HTMLInputElement | undefined
  value: () => string
  setValue: (next: string) => void
  config: () => CompletionConfig | undefined
  /** Optional override for auto-replace preference (defaults to PreferencesContext). */
  autoReplace?: (() => boolean) | undefined
}

export interface TextareaCompletionHandle {
  controller: CompletionController
  listboxId: string
  /** Call from `onInput` / `onClick` / `onKeyUp` if needed; native listeners also wire automatically. */
  syncFromElement: (allowAutoReplace?: boolean) => void
  /** Render directly as a DOM descendant of the input/textarea wrapper (never via `<Portal>`). */
  Popover: () => JSX.Element
}

const MIRROR_CSS_PROPERTIES = [
  'border-top-width',
  'border-right-width',
  'border-bottom-width',
  'border-left-width',
  'border-style',
  'padding-top',
  'padding-right',
  'padding-bottom',
  'padding-left',
  'font-style',
  'font-variant',
  'font-weight',
  'font-stretch',
  'font-size',
  'line-height',
  'font-family',
  'text-align',
  'text-transform',
  'text-indent',
  'letter-spacing',
  'word-spacing',
  'tab-size',
  'direction',
] as const

/**
 * Measure the viewport bounding rect of the caret in a `<textarea>` or `<input>`
 * using an off-screen mirror `<div>` with matching typography, padding, borders,
 * width, and wrapping, adjusted for scroll offsets.
 */
export function measureTextareaCaretRect(el: HTMLTextAreaElement | HTMLInputElement): PopoverAnchorRect {
  const rect = el.getBoundingClientRect()
  if (rect.width === 0 && rect.height === 0)
    return { top: rect.top, bottom: rect.bottom, left: rect.left, right: rect.right }

  const doc = el.ownerDocument
  const win = doc.defaultView
  if (!doc.body || !win)
    return { top: rect.top, bottom: rect.bottom, left: rect.left, right: rect.right }

  const computed = win.getComputedStyle(el)
  const mirror = doc.createElement('div')
  mirror.setAttribute('aria-hidden', 'true')
  mirror.style.position = 'fixed'
  mirror.style.visibility = 'hidden'
  mirror.style.pointerEvents = 'none'
  mirror.style.top = '0px'
  mirror.style.left = '-9999px'
  mirror.style.overflow = 'hidden'
  mirror.style.boxSizing = 'border-box'
  mirror.style.width = `${rect.width}px`

  for (const prop of MIRROR_CSS_PROPERTIES)
    mirror.style.setProperty(prop, computed.getPropertyValue(prop))

  const isTextarea = el.tagName === 'TEXTAREA'
  if (isTextarea) {
    mirror.style.whiteSpace = 'pre-wrap'
    mirror.style.overflowWrap = 'break-word'
    const wordBreak = computed.getPropertyValue('word-break')
    if (wordBreak)
      mirror.style.wordBreak = wordBreak
  }
  else {
    mirror.style.whiteSpace = 'pre'
  }

  const caret = el.selectionStart ?? el.value.length
  mirror.textContent = el.value.slice(0, caret)

  const marker = doc.createElement('span')
  marker.textContent = el.value.slice(caret, caret + 1) || '\u200B'
  mirror.appendChild(marker)

  try {
    doc.body.appendChild(mirror)
    const mirrorRect = mirror.getBoundingClientRect()
    const markerRect = marker.getBoundingClientRect()
    const parsedLineHeight = Number.parseFloat(computed.lineHeight)
    const parsedFontSize = Number.parseFloat(computed.fontSize)
    const fallbackHeight = Number.isFinite(parsedLineHeight) && parsedLineHeight > 0
      ? parsedLineHeight
      : Number.isFinite(parsedFontSize) && parsedFontSize > 0
        ? parsedFontSize * 1.2
        : Math.min(rect.height, 20)
    const markerHeight = markerRect.height > 0 ? markerRect.height : fallbackHeight

    const rawLeft = rect.left + (markerRect.left - mirrorRect.left) - el.scrollLeft
    const rawTop = rect.top + (markerRect.top - mirrorRect.top) - el.scrollTop
    const left = Math.max(rect.left, Math.min(rect.right, rawLeft))
    const top = Math.max(rect.top, Math.min(rect.bottom, rawTop))
    const bottom = Math.max(top, Math.min(rect.bottom, top + markerHeight))
    const right = Math.min(rect.right, left + Math.max(1, markerRect.width))
    return { top, bottom, left, right }
  }
  finally {
    mirror.remove()
  }
}

const FENCE_OPEN_RE = /^[ ]{0,3}(`{3,}|~{3,})/

function isInsideFencedCodeBlock(textBeforeCaret: string): { inside: boolean, scanStart: number } {
  const lines = textBeforeCaret.split('\n')
  let activeFence: { char: '`' | '~', length: number } | null = null
  let offset = 0
  let lastClosedFenceEnd = 0

  for (let i = 0; i < lines.length; i++) {
    const raw = lines[i]!
    const line = raw.replace(/^(?: {0,3}>[ \t]?)+/, '')
    const isLastLine = i === lines.length - 1
    if (activeFence) {
      const closeRe = new RegExp(`^[ ]{0,3}${activeFence.char}{${activeFence.length},}[ \\t]*$`)
      if (!isLastLine && closeRe.test(line)) {
        activeFence = null
        lastClosedFenceEnd = offset + raw.length + 1
      }
    }
    else {
      const m = FENCE_OPEN_RE.exec(line)
      if (m) {
        const fence = m[1]!
        const info = line.slice(m[0].length)
        const fenceChar = fence[0] as '`' | '~'
        // Per CommonMark, backtick fence info strings cannot contain backticks.
        if (fenceChar === '~' || !info.includes('`')) {
          if (isLastLine)
            return { inside: true, scanStart: offset }
          activeFence = { char: fenceChar, length: fence.length }
        }
      }
    }
    offset += raw.length + 1
  }

  return { inside: activeFence !== null, scanStart: lastClosedFenceEnd }
}

function isInsideInlineCodeSpan(text: string): boolean {
  let openLen = 0
  let i = 0
  while (i < text.length) {
    if (openLen === 0 && text[i] === '\\' && i + 1 < text.length) {
      i += 2
      continue
    }
    if (text[i] === '`') {
      let run = 1
      while (i + run < text.length && text[i + run] === '`')
        run++
      if (openLen === 0)
        openLen = run
      else if (run === openLen)
        openLen = 0
      i += run
      continue
    }
    i++
  }
  return openLen > 0
}

function isInSuppressedMarkdownContext(fullText: string, caret: number, lineStart: number): boolean {
  const beforeCaretAll = fullText.slice(0, caret)
  const fence = isInsideFencedCodeBlock(beforeCaretAll)
  if (fence.inside)
    return true

  // Scope inline code span scan to the current paragraph after any closed fence.
  const afterFence = beforeCaretAll.slice(fence.scanStart)
  const blankBreak = afterFence.lastIndexOf('\n\n')
  const paragraphBeforeCaret = blankBreak >= 0 ? afterFence.slice(blankBreak + 2) : afterFence
  if (isInsideInlineCodeSpan(paragraphBeforeCaret))
    return true

  return isInsideMarkdownLinkOrUrl(fullText, caret, lineStart)
}

const PASTE_OR_DROP_INPUT_TYPES = new Set([
  'insertFromPaste',
  'insertFromPasteAsQuotation',
  'insertFromDrop',
])

function isInteractiveTextInsertion(event: Event): boolean {
  const inputType = (event as Partial<InputEvent>).inputType
  // Synthetic `new Event('input')` in DOM tests has no `inputType`.
  if (!inputType)
    return true
  return inputType === 'insertText' || inputType === 'insertCompositionText'
}

const CARET_MOVE_KEYS = new Set([
  'ArrowLeft',
  'ArrowRight',
  'Home',
  'End',
  'PageUp',
  'PageDown',
])

/**
 * Native `<textarea>` and `<input type="text">` completion adapter.
 *
 * Registers its `keydown` listener natively via `element.addEventListener('keydown', ...)`
 * (cleaned up in `onCleanup`, never via Solid's delegated `onKeyDown`) and calls
 * both `event.preventDefault()` and `event.stopPropagation()` on handled keys
 * so `<Dialog>`'s native listeners never submit `<input type="text">` or close
 * the dialog while the completion popover is open.
 */
export function useTextareaCompletion(opts: UseTextareaCompletionOptions): TextareaCompletionHandle {
  const listboxId = `leapmux-textarea-completion-${createUniqueId()}`
  const [anchorRect, setAnchorRect] = createSignal<PopoverAnchorRect | null>(null)
  const isAutoReplaceEnabled = opts.autoReplace ?? usePreferences().autoReplaceShortcodes

  let isComposing = false
  let matchedValue = ''
  let matchedCaret = 0

  const controller = createCompletionController({
    resolve: resolveCompletion,
    getTarget: () => opts.config()?.getTarget() ?? {},
    prioritizeDurableMentions: opts.config()?.prioritizeDurableMentions,
  })

  const auto = createAutoReplace(opts.config, isAutoReplaceEnabled, controller.skinTone)
  onCleanup(() => controller.dispose())

  const clearAria = (el: HTMLTextAreaElement | HTMLInputElement) => {
    el.removeAttribute('role')
    el.removeAttribute('aria-autocomplete')
    el.removeAttribute('aria-expanded')
    el.removeAttribute('aria-controls')
    el.removeAttribute('aria-activedescendant')
  }

  // Keep combobox ARIA attributes reactively synchronized across async opens/closes
  // and pointer-driven activeIndex updates.
  createEffect(() => {
    const el = opts.element()
    if (!el)
      return
    const open = controller.open()
    const idx = controller.activeIndex()
    const hasItems = controller.items().length > 0
    if (open) {
      el.setAttribute('role', 'combobox')
      el.setAttribute('aria-autocomplete', 'list')
      el.setAttribute('aria-expanded', 'true')
      el.setAttribute('aria-controls', listboxId)
      if (hasItems)
        el.setAttribute('aria-activedescendant', `${listboxId}-opt-${idx}`)
      else
        el.removeAttribute('aria-activedescendant')
    }
    else {
      clearAria(el)
    }
  })

  const applyValueAndCaret = (el: HTMLTextAreaElement | HTMLInputElement, nextValue: string, caret: number) => {
    opts.setValue(nextValue)
    el.value = nextValue
    try {
      el.setSelectionRange(caret, caret)
    }
    catch {
      // Some input types do not support selectionRange.
    }
    el.focus()
  }

  const acceptItem = (item: CompletionItem) => {
    const el = opts.element()
    const m = controller.match()
    if (!el || !m || item.disabled)
      return
    auto.cancel()

    const current = el.value
    const caret = el.selectionStart ?? current.length
    if (caret !== matchedCaret || el.selectionEnd !== matchedCaret || current !== matchedValue || el.disabled || el.readOnly || !controller.items().includes(item)) {
      controller.close()
      return
    }
    const lineStart = current.slice(0, caret).lastIndexOf('\n') + 1
    const from = lineStart + m.from
    const to = lineStart + m.to
    const nextValue = current.slice(0, from) + item.insertText + current.slice(to)
    const nextCaret = from + item.insertText.length

    recordCompletionAccepted(item)
    controller.close()
    applyValueAndCaret(el, nextValue, nextCaret)
  }

  const syncFromElement = (allowAutoReplace = false) => {
    const el = opts.element()
    const config = opts.config()
    if (!el || !config || config.active?.() === false || isComposing) {
      controller.updateMatch(null)
      setAnchorRect(null)
      return
    }

    const val = el.value
    const start = el.selectionStart ?? val.length
    const end = el.selectionEnd ?? start
    if (start !== end) {
      auto.cancel()
      controller.updateMatch(null)
      setAnchorRect(null)
      return
    }

    auto.updateCaret(start)

    const beforeCaretAll = val.slice(0, start)
    const lineStart = beforeCaretAll.lastIndexOf('\n') + 1
    if (isInSuppressedMarkdownContext(val, start, lineStart)) {
      controller.updateMatch(null)
      setAnchorRect(null)
      return
    }

    const lineBeforeCaret = beforeCaretAll.slice(lineStart)
    const isAtDocStart = lineStart === 0

    // Preload emoji/entity datasets when the user types `:` or `&`.
    if (lineBeforeCaret.endsWith(':') && config.triggers.includes('emoji'))
      void loadEmojiDataset().catch(() => {})
    if (lineBeforeCaret.endsWith('&') && config.triggers.includes('character'))
      void loadEntityDataset().catch(() => {})

    // Closing-delimiter auto-replace for `:shortcode:` and `&entity;` on interactive text insertion only.
    if (allowAutoReplace && (lineBeforeCaret.endsWith(':') || lineBeforeCaret.endsWith(';'))) {
      const applied = auto.replace(lineBeforeCaret, lineStart, (from, raw, replacement) => {
        const end = from + raw.length
        if (opts.element() !== el || isComposing || el.disabled || el.readOnly
          || el.selectionStart !== end || el.selectionEnd !== end || el.value !== val) {
          return false
        }
        controller.close()
        applyValueAndCaret(el, val.slice(0, from) + replacement + val.slice(end), from + replacement.length)
        return true
      })
      if (applied)
        return
    }

    const triggerPrefixes = getCachedTriggerPrefixes(config.getTarget())
    const match = detectCompletionTrigger(lineBeforeCaret, {
      afterCaret: val.slice(start),
      knownInvocations: lineBeforeCaret.includes('@') ? peekCachedAgentCommands(config.getTarget())?.commands.map(cmd => cmd.leadingText.trim()) : undefined,
      enabledTriggers: config.triggers,
      triggerPrefixes,
      isAtDocStart,
    })

    if (match) {
      matchedValue = val
      matchedCaret = start
      if (match.trigger === 'emoji')
        void loadEmojiDataset().catch(() => {})
      else if (match.trigger === 'character')
        void loadEntityDataset().catch(() => {})
      setAnchorRect(measureTextareaCaretRect(el))
    }
    else {
      setAnchorRect(null)
    }

    controller.updateMatch(match)
  }

  createEffect(() => {
    const el = opts.element()
    if (!el)
      return

    const onCompositionStart = () => {
      auto.cancel()
      isComposing = true
      controller.close()
    }
    const onCompositionEnd = () => {
      isComposing = false
      syncFromElement(false)
    }
    const onInput = (rawEvent: Event) => {
      auto.cancel()
      const inputType = (rawEvent as Partial<InputEvent>).inputType
      if (inputType && PASTE_OR_DROP_INPUT_TYPES.has(inputType)) {
        controller.close()
        setAnchorRect(null)
        return
      }
      syncFromElement(isInteractiveTextInsertion(rawEvent))
    }
    const onClick = () => {
      syncFromElement(false)
    }
    const onKeyUp = (rawEvent: Event) => {
      const event = rawEvent as KeyboardEvent
      if (isComposing || isImeKeyEvent(event))
        return
      if (CARET_MOVE_KEYS.has(event.key)) {
        syncFromElement(false)
        return
      }
      if ((event.key === 'ArrowUp' || event.key === 'ArrowDown') && !controller.open())
        syncFromElement(false)
    }
    const onBlur = () => {
      auto.cancel()
      controller.close()
    }
    const onKeyDown = (rawEvent: Event) => {
      const event = rawEvent as KeyboardEvent
      if (isComposing || isImeKeyEvent(event))
        return

      const caret = el.selectionStart === el.selectionEnd ? el.selectionStart : null
      const rev = auto.backspace(event, caret, (from, to) => el.value.slice(from, to))
      if (rev) {
        applyValueAndCaret(el, el.value.slice(0, rev.from) + rev.raw + el.value.slice(rev.to), rev.from + rev.raw.length)
        return
      }

      handleCompletionKey(controller, event, acceptItem)
    }

    el.addEventListener('compositionstart', onCompositionStart)
    el.addEventListener('compositionend', onCompositionEnd)
    el.addEventListener('input', onInput)
    el.addEventListener('click', onClick)
    el.addEventListener('keyup', onKeyUp)
    el.addEventListener('blur', onBlur)
    el.addEventListener('keydown', onKeyDown)

    onCleanup(() => {
      onBlur()
      el.removeEventListener('compositionstart', onCompositionStart)
      el.removeEventListener('compositionend', onCompositionEnd)
      el.removeEventListener('input', onInput)
      el.removeEventListener('click', onClick)
      el.removeEventListener('keyup', onKeyUp)
      el.removeEventListener('blur', onBlur)
      el.removeEventListener('keydown', onKeyDown)
      clearAria(el)
    })
  })

  const Popover = (): JSX.Element => createComponent(CompletionPopover, {
    controller,
    listboxId,
    anchorRect,
    get placement() {
      return opts.config()?.placement ?? 'below'
    },
    onAccept: acceptItem,
  })

  return {
    controller,
    listboxId,
    syncFromElement,
    Popover,
  }
}
