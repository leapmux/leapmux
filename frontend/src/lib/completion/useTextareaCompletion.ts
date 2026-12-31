import type { JSX } from 'solid-js'
import type { CompletionController } from './controller'
import type { CompletionConfig, CompletionItem } from './types'
import type { PopoverAnchorRect } from '~/lib/popoverPosition'
import { createComponent, createEffect, createSignal, createUniqueId, onCleanup } from 'solid-js'
import { CompletionPopover } from '~/components/common/CompletionPopover'
import { usePreferences } from '~/context/PreferencesContext'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'
import { createCompletionController } from './controller'
import { recordCompletionAccepted, resolveCompletion } from './resolveCompletion'
import { resolveExactVisibleEntitySync } from './sources/characterSource'
import { resolveExactEmojiShortcodeSync } from './sources/emojiSource'
import { getCachedTriggerPrefixes } from './sources/skillSource'
import { detectClosingAutoReplace, detectCompletionTrigger } from './triggers'
import { loadEmojiDataset, loadEntityDataset, peekEmojiDataset, peekEntityDataset } from './unicodeLoader'

interface PendingTextareaRevert {
  from: number
  to: number
  raw: string
  replaced: string
}

export interface UseTextareaCompletionOptions {
  element: () => HTMLTextAreaElement | HTMLInputElement | undefined
  value: () => string
  setValue: (next: string) => void
  config: () => CompletionConfig | undefined
  /** Optional override for auto-replace preference (defaults to PreferencesContext or `true`). */
  autoReplace?: (() => boolean) | undefined
}

export interface TextareaCompletionHandle {
  controller: CompletionController
  listboxId: string
  /** Call from `onInput` / `onClick` / `onKeyUp` if needed; native listeners also wire automatically. */
  syncFromElement: () => void
  /** Render directly as a DOM descendant of the input/textarea wrapper (never via `<Portal>`). */
  Popover: () => JSX.Element
}

function isMacPlatform(): boolean {
  return typeof navigator !== 'undefined' && /Mac|iPhone|iPad|iPod/i.test(navigator.platform || navigator.userAgent)
}

function measureTextareaCaretRect(el: HTMLTextAreaElement | HTMLInputElement): PopoverAnchorRect {
  const rect = el.getBoundingClientRect()
  if (rect.width === 0 && rect.height === 0)
    return { top: rect.top, bottom: rect.bottom, left: rect.left, right: rect.right }
  return {
    top: rect.top,
    bottom: rect.bottom,
    left: rect.left,
    right: rect.right,
  }
}

function isInsideBackticks(textBeforeCaret: string): boolean {
  let count = 0
  for (let i = 0; i < textBeforeCaret.length; i++) {
    if (textBeforeCaret[i] === '`')
      count++
  }
  return count % 2 === 1
}

function safePreferencesAutoReplace(): () => boolean {
  try {
    const prefs = usePreferences()
    return () => (typeof prefs?.autoReplaceShortcodes === 'function' ? prefs.autoReplaceShortcodes() : true)
  }
  catch {
    return () => true
  }
}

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
  const defaultAutoReplace = safePreferencesAutoReplace()
  const isAutoReplaceEnabled = () => opts.autoReplace ? opts.autoReplace() : defaultAutoReplace()

  let pendingRevert: PendingTextareaRevert | null = null
  let isComposing = false

  const controller = createCompletionController({
    resolve: resolveCompletion,
    getTarget: () => opts.config()?.getTarget() ?? {},
    prioritizeDurableMentions: opts.config()?.prioritizeDurableMentions,
  })

  onCleanup(() => controller.dispose())

  const syncAria = (el: HTMLTextAreaElement | HTMLInputElement) => {
    if (controller.open()) {
      el.setAttribute('role', 'combobox')
      el.setAttribute('aria-autocomplete', 'list')
      el.setAttribute('aria-expanded', 'true')
      el.setAttribute('aria-controls', listboxId)
      el.setAttribute('aria-activedescendant', `${listboxId}-opt-${controller.activeIndex()}`)
    }
    else {
      el.removeAttribute('role')
      el.removeAttribute('aria-autocomplete')
      el.removeAttribute('aria-expanded')
      el.removeAttribute('aria-controls')
      el.removeAttribute('aria-activedescendant')
    }
  }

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
    pendingRevert = null

    const current = el.value
    const caret = el.selectionStart ?? current.length
    const lineStart = current.lastIndexOf('\n', Math.max(0, caret - 1)) + 1
    const from = lineStart + m.from
    const to = lineStart + m.to
    const nextValue = current.slice(0, from) + item.insertText + current.slice(to)
    const nextCaret = from + item.insertText.length

    recordCompletionAccepted(item)
    controller.close()
    applyValueAndCaret(el, nextValue, nextCaret)
    syncAria(el)
  }

  const syncFromElement = () => {
    const el = opts.element()
    const config = opts.config()
    if (!el || !config || config.active?.() === false || isComposing) {
      controller.updateMatch(null)
      setAnchorRect(null)
      if (el)
        syncAria(el)
      return
    }

    const val = el.value
    const start = el.selectionStart ?? val.length
    const end = el.selectionEnd ?? start
    if (start !== end) {
      pendingRevert = null
      controller.updateMatch(null)
      setAnchorRect(null)
      syncAria(el)
      return
    }

    if (pendingRevert && start !== pendingRevert.to)
      pendingRevert = null

    const beforeCaretAll = val.slice(0, start)
    if (isInsideBackticks(beforeCaretAll)) {
      controller.updateMatch(null)
      setAnchorRect(null)
      syncAria(el)
      return
    }

    const lineStart = beforeCaretAll.lastIndexOf('\n') + 1
    const lineBeforeCaret = beforeCaretAll.slice(lineStart)
    const isAtDocStart = lineStart === 0

    // Preload emoji/entity datasets when the user types `:` or `&`.
    if (lineBeforeCaret.endsWith(':') && config.triggers.includes('emoji'))
      void loadEmojiDataset().catch(() => {})
    if (lineBeforeCaret.endsWith('&') && config.triggers.includes('character'))
      void loadEntityDataset().catch(() => {})

    // Closing-delimiter auto-replace for `:shortcode:` and `&entity;`.
    if (isAutoReplaceEnabled() && (lineBeforeCaret.endsWith(':') || lineBeforeCaret.endsWith(';'))) {
      const autoMatch = detectClosingAutoReplace(lineBeforeCaret, {
        enableEmoji: config.triggers.includes('emoji'),
        enableEntity: config.triggers.includes('character'),
      })
      if (autoMatch) {
        const replacement = autoMatch.kind === 'emoji'
          ? resolveExactEmojiShortcodeSync(autoMatch.token, controller.skinTone())
          : resolveExactVisibleEntitySync(autoMatch.token)
        if (replacement) {
          const replaceFrom = lineStart + autoMatch.from
          const replaceTo = lineStart + autoMatch.to
          const nextValue = val.slice(0, replaceFrom) + replacement + val.slice(replaceTo)
          const nextCaret = replaceFrom + replacement.length
          pendingRevert = {
            from: replaceFrom,
            to: nextCaret,
            raw: autoMatch.raw,
            replaced: replacement,
          }
          controller.close()
          applyValueAndCaret(el, nextValue, nextCaret)
          syncAria(el)
          return
        }
        const needsLoad = autoMatch.kind === 'emoji'
          ? !peekEmojiDataset()
          : !peekEntityDataset()
        if (needsLoad) {
          const replaceFrom = lineStart + autoMatch.from
          const expectedEnd = lineStart + autoMatch.to
          const loadPromise = autoMatch.kind === 'emoji' ? loadEmojiDataset() : loadEntityDataset()
          void loadPromise.then(() => {
            if (opts.element() !== el || isComposing || !isAutoReplaceEnabled())
              return
            if (el.selectionStart !== expectedEnd || el.selectionEnd !== expectedEnd)
              return
            if (el.value.slice(replaceFrom, expectedEnd) !== autoMatch.raw)
              return
            const resolved = autoMatch.kind === 'emoji'
              ? resolveExactEmojiShortcodeSync(autoMatch.token, controller.skinTone())
              : resolveExactVisibleEntitySync(autoMatch.token)
            if (!resolved)
              return
            const nextValue = el.value.slice(0, replaceFrom) + resolved + el.value.slice(expectedEnd)
            const nextCaret = replaceFrom + resolved.length
            pendingRevert = {
              from: replaceFrom,
              to: nextCaret,
              raw: autoMatch.raw,
              replaced: resolved,
            }
            controller.close()
            applyValueAndCaret(el, nextValue, nextCaret)
            syncAria(el)
          }).catch(() => {})
        }
      }
    }

    const triggerPrefixes = getCachedTriggerPrefixes(config.getTarget())
    const match = detectCompletionTrigger(lineBeforeCaret, {
      enabledTriggers: config.triggers,
      triggerPrefixes,
      isAtDocStart,
    })

    if (match) {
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
    syncAria(el)
  }

  createEffect(() => {
    const el = opts.element()
    if (!el)
      return

    const onCompositionStart = () => {
      isComposing = true
      controller.close()
      syncAria(el)
    }
    const onCompositionEnd = () => {
      isComposing = false
      syncFromElement()
    }
    const onInput = () => {
      syncFromElement()
    }
    const onBlur = () => {
      if (controller.open()) {
        controller.close()
        syncAria(el)
      }
    }
    const onKeyDown = (rawEvent: Event) => {
      const event = rawEvent as KeyboardEvent
      if (isComposing || isImeKeyEvent(event))
        return

      // 1-Backspace atomic revert after auto-replace.
      if (
        event.key === 'Backspace'
        && !event.metaKey
        && !event.ctrlKey
        && !event.altKey
        && !event.shiftKey
        && pendingRevert
        && el.selectionStart === pendingRevert.to
        && el.selectionEnd === pendingRevert.to
      ) {
        const cur = el.value
        if (cur.slice(pendingRevert.from, pendingRevert.to) === pendingRevert.replaced) {
          event.preventDefault()
          event.stopPropagation()
          const rev = pendingRevert
          pendingRevert = null
          const nextValue = cur.slice(0, rev.from) + rev.raw + cur.slice(rev.to)
          applyValueAndCaret(el, nextValue, rev.from + rev.raw.length)
          return
        }
        pendingRevert = null
      }

      if (!controller.open())
        return

      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopPropagation()
        controller.dismiss()
        syncAria(el)
        return
      }

      const mac = isMacPlatform()
      if (event.key === 'ArrowDown' || (mac && event.ctrlKey && !event.metaKey && !event.altKey && event.key.toLowerCase() === 'n')) {
        event.preventDefault()
        event.stopPropagation()
        controller.moveSelection(1)
        syncAria(el)
        return
      }

      if (event.key === 'ArrowUp' || (mac && event.ctrlKey && !event.metaKey && !event.altKey && event.key.toLowerCase() === 'p')) {
        event.preventDefault()
        event.stopPropagation()
        controller.moveSelection(-1)
        syncAria(el)
        return
      }

      if (event.key === 'Tab' && !event.shiftKey && !event.metaKey && !event.ctrlKey && !event.altKey) {
        const item = controller.activeItem()
        if (item && !item.disabled) {
          event.preventDefault()
          event.stopPropagation()
          acceptItem(item)
        }
        return
      }

      if (event.key === 'Enter' && !event.shiftKey && !event.metaKey && !event.ctrlKey && !event.altKey) {
        if (controller.shouldEnterAccept()) {
          const item = controller.activeItem()
          if (item && !item.disabled) {
            event.preventDefault()
            event.stopPropagation()
            acceptItem(item)
          }
        }
      }
    }

    el.addEventListener('compositionstart', onCompositionStart)
    el.addEventListener('compositionend', onCompositionEnd)
    el.addEventListener('input', onInput)
    el.addEventListener('blur', onBlur)
    el.addEventListener('keydown', onKeyDown)

    onCleanup(() => {
      el.removeEventListener('compositionstart', onCompositionStart)
      el.removeEventListener('compositionend', onCompositionEnd)
      el.removeEventListener('input', onInput)
      el.removeEventListener('blur', onBlur)
      el.removeEventListener('keydown', onKeyDown)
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
