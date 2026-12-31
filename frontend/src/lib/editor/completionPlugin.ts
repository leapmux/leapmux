import type { EditorView } from '@milkdown/prose/view'
import type { CompletionController } from '~/lib/completion/controller'
import type { CompletionConfig, CompletionItem, CompletionMatch } from '~/lib/completion/types'
import type { PopoverAnchorRect } from '~/lib/popoverPosition'
import { Plugin, PluginKey, TextSelection } from '@milkdown/prose/state'
import { Decoration, DecorationSet } from '@milkdown/prose/view'
import { $prose } from '@milkdown/utils'
import { recordCompletionAccepted } from '~/lib/completion/resolveCompletion'
import { resolveExactVisibleEntitySync } from '~/lib/completion/sources/characterSource'
import { resolveExactEmojiShortcodeSync } from '~/lib/completion/sources/emojiSource'
import { getCachedTriggerPrefixes } from '~/lib/completion/sources/skillSource'
import { detectClosingAutoReplace, detectCompletionTrigger } from '~/lib/completion/triggers'
import { loadEmojiDataset, loadEntityDataset, peekEmojiDataset, peekEntityDataset } from '~/lib/completion/unicodeLoader'
import { MENTION_NODE_NAME } from '~/lib/editor/mentionNode'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'

const COMPLETION_PLUGIN_KEY = new PluginKey('leapmux-completion')

interface PendingAutoReplaceRevert {
  from: number
  to: number
  raw: string
  replaced: string
}

interface GhostArgumentHint {
  pos: number
  hint: string
}

export interface CompletionProsePluginOptions {
  controller: CompletionController
  listboxId: string
  getConfig: () => CompletionConfig | undefined
  getAutoReplaceEnabled: () => boolean
  onAnchorRect: (rect: PopoverAnchorRect | null) => void
  onAcceptRef?: (fn: (item: CompletionItem) => void) => void
}

function isMacPlatform(): boolean {
  return typeof navigator !== 'undefined' && /Mac|iPhone|iPad|iPod/i.test(navigator.platform || navigator.userAgent)
}

function isCaretInSuppressedContext(view: EditorView): boolean {
  const { selection, schema } = view.state
  if (!selection.empty)
    return true
  const { $from } = selection
  if ($from.parent.type.spec.code || $from.parent.type.name === 'code_block')
    return true
  const marks = view.state.storedMarks ?? $from.marks()
  const inlineCodeMark = schema.marks.inlineCode
  const linkMark = schema.marks.link
  if (marks.some(m => m.type === inlineCodeMark || m.type === linkMark))
    return true
  return false
}

function extractParagraphTextBeforeCaret(view: EditorView): { text: string, blockStart: number, isAtDocStart: boolean } {
  const { $from } = view.state.selection
  // Use single-char placeholder '\uFFFC' for inline leaf atoms (e.g., mention)
  // so string offsets map 1:1 to ProseMirror positions within the paragraph.
  const text = $from.parent.textBetween(0, $from.parentOffset, '\uFFFC', '\uFFFC')
  const blockStart = $from.start()
  const isAtDocStart = $from.depth >= 1 && $from.index(0) === 0
  return { text, blockStart, isAtDocStart }
}

function caretAnchorRect(view: EditorView, pos: number): PopoverAnchorRect {
  try {
    const coords = view.coordsAtPos(pos)
    return {
      top: coords.top,
      bottom: coords.bottom,
      left: coords.left,
      right: coords.right,
    }
  }
  catch {
    const rect = view.dom.getBoundingClientRect()
    return { top: rect.top, bottom: rect.bottom, left: rect.left, right: rect.right }
  }
}

function syncComboboxAria(view: EditorView, controller: CompletionController, listboxId: string): void {
  const dom = view.dom
  if (controller.open()) {
    dom.setAttribute('role', 'combobox')
    dom.setAttribute('aria-autocomplete', 'list')
    dom.setAttribute('aria-expanded', 'true')
    dom.setAttribute('aria-controls', listboxId)
    dom.setAttribute('aria-activedescendant', `${listboxId}-opt-${controller.activeIndex()}`)
  }
  else {
    dom.setAttribute('role', 'textbox')
    dom.removeAttribute('aria-autocomplete')
    dom.removeAttribute('aria-expanded')
    dom.removeAttribute('aria-controls')
    dom.removeAttribute('aria-activedescendant')
  }
}

export function createCompletionProsePlugin(opts: CompletionProsePluginOptions) {
  return $prose(() => {
    let activeView: EditorView | undefined
    let activeBlockStart = 1
    let pendingRevert: PendingAutoReplaceRevert | null = null
    let ghostHint: GhostArgumentHint | null = null

    const clearGhostHint = () => {
      ghostHint = null
    }

    const acceptItem = (view: EditorView, item: CompletionItem) => {
      const m = opts.controller.match()
      if (!m || item.disabled)
        return
      pendingRevert = null
      clearGhostHint()

      const from = activeBlockStart + m.from
      const to = activeBlockStart + m.to
      const { state } = view
      const tr = state.tr
      const mentionType = state.schema.nodes[MENTION_NODE_NAME]

      if (item.insertMention && mentionType) {
        const mentionNode = mentionType.create(item.insertMention)
        tr.replaceWith(from, to, [mentionNode, state.schema.text(' ')])
        const nextPos = from + mentionNode.nodeSize + 1
        tr.setSelection(TextSelection.create(tr.doc, nextPos))
      }
      else {
        tr.insertText(item.insertText, from, to)
        const nextPos = from + item.insertText.length
        tr.setSelection(TextSelection.create(tr.doc, nextPos))
        if (item.trigger === 'skill' && item.argumentHint) {
          ghostHint = { pos: nextPos, hint: item.argumentHint }
        }
      }

      recordCompletionAccepted(item)
      opts.controller.close()
      view.dispatch(tr.scrollIntoView())
      view.focus()
      syncComboboxAria(view, opts.controller, opts.listboxId)
    }

    opts.onAcceptRef?.((item) => {
      if (activeView)
        acceptItem(activeView, item)
    })

    const refreshFromView = (view: EditorView) => {
      const config = opts.getConfig()
      if (!config || config.active?.() === false || view.composing || isCaretInSuppressedContext(view)) {
        opts.controller.updateMatch(null)
        opts.onAnchorRect(null)
        syncComboboxAria(view, opts.controller, opts.listboxId)
        return
      }

      const target = config.getTarget()
      const { text, blockStart, isAtDocStart } = extractParagraphTextBeforeCaret(view)
      activeBlockStart = blockStart

      const triggerPrefixes = getCachedTriggerPrefixes(target)
      const match: CompletionMatch | null = detectCompletionTrigger(text, {
        enabledTriggers: config.triggers,
        triggerPrefixes,
        isAtDocStart,
      })

      if (match) {
        // Warm up Unicode chunk as soon as `:` or `&` opens so closing-delimiter auto-replace is instant.
        if (match.trigger === 'emoji')
          void loadEmojiDataset().catch(() => {})
        else if (match.trigger === 'character')
          void loadEntityDataset().catch(() => {})
        opts.onAnchorRect(caretAnchorRect(view, blockStart + match.from))
      }
      else {
        opts.onAnchorRect(null)
      }

      opts.controller.updateMatch(match)
      syncComboboxAria(view, opts.controller, opts.listboxId)
    }

    return new Plugin({
      key: COMPLETION_PLUGIN_KEY,
      props: {
        decorations(state) {
          if (!ghostHint)
            return DecorationSet.empty
          if (state.selection.from !== ghostHint.pos || state.selection.to !== ghostHint.pos) {
            ghostHint = null
            return DecorationSet.empty
          }
          const hintText = ghostHint.hint
          const widget = Decoration.widget(
            ghostHint.pos,
            () => {
              const span = document.createElement('span')
              span.className = 'leapmux-argument-hint-ghost'
              span.setAttribute('aria-hidden', 'true')
              span.setAttribute('data-testid', 'completion-argument-hint')
              span.style.opacity = '0.45'
              span.style.pointerEvents = 'none'
              span.style.userSelect = 'none'
              span.textContent = hintText
              return span
            },
            { side: 1 },
          )
          return DecorationSet.create(state.doc, [widget])
        },

        handleTextInput(view, from, to, text) {
          if (view.composing)
            return false
          clearGhostHint()
          pendingRevert = null

          const config = opts.getConfig()
          if (!config || config.active?.() === false || !opts.getAutoReplaceEnabled() || isCaretInSuppressedContext(view))
            return false

          if (text === ':' && config.triggers.includes('emoji'))
            void loadEmojiDataset().catch(() => {})
          if (text === '&' && config.triggers.includes('character'))
            void loadEntityDataset().catch(() => {})

          if (text !== ':' && text !== ';')
            return false

          const { text: beforeText, blockStart } = extractParagraphTextBeforeCaret(view)
          const autoMatch = detectClosingAutoReplace(beforeText + text, {
            enableEmoji: config.triggers.includes('emoji'),
            enableEntity: config.triggers.includes('character'),
          })
          if (!autoMatch)
            return false

          const replacement = autoMatch.kind === 'emoji'
            ? resolveExactEmojiShortcodeSync(autoMatch.token, opts.controller.skinTone())
            : resolveExactVisibleEntitySync(autoMatch.token)
          if (!replacement) {
            // If the lazy Unicode chunk is still loading on the very first `:` or `&`,
            // allow the delimiter to insert normally and complete the replacement once
            // loaded if the caret and token are still untouched.
            const needsLoad = autoMatch.kind === 'emoji'
              ? !peekEmojiDataset()
              : !peekEntityDataset()
            if (needsLoad) {
              const replaceFrom = blockStart + autoMatch.from
              const expectedEnd = replaceFrom + autoMatch.raw.length
              const loadPromise = autoMatch.kind === 'emoji' ? loadEmojiDataset() : loadEntityDataset()
              void loadPromise.then(() => {
                if (activeView !== view || view.isDestroyed || view.composing || !opts.getAutoReplaceEnabled())
                  return
                const sel = view.state.selection
                if (!sel.empty || sel.from !== expectedEnd)
                  return
                if (expectedEnd > view.state.doc.content.size)
                  return
                if (view.state.doc.textBetween(replaceFrom, expectedEnd, '') !== autoMatch.raw)
                  return
                const resolved = autoMatch.kind === 'emoji'
                  ? resolveExactEmojiShortcodeSync(autoMatch.token, opts.controller.skinTone())
                  : resolveExactVisibleEntitySync(autoMatch.token)
                if (!resolved)
                  return
                const tr = view.state.tr.insertText(resolved, replaceFrom, expectedEnd)
                const nextEnd = replaceFrom + resolved.length
                tr.setSelection(TextSelection.create(tr.doc, nextEnd))
                pendingRevert = {
                  from: replaceFrom,
                  to: nextEnd,
                  raw: autoMatch.raw,
                  replaced: resolved,
                }
                opts.controller.close()
                view.dispatch(tr.scrollIntoView())
                syncComboboxAria(view, opts.controller, opts.listboxId)
              }).catch(() => {})
            }
            return false
          }

          const replaceFrom = blockStart + autoMatch.from
          const tr = view.state.tr.insertText(replacement, replaceFrom, to)
          const replaceTo = replaceFrom + replacement.length
          tr.setSelection(TextSelection.create(tr.doc, replaceTo))
          pendingRevert = {
            from: replaceFrom,
            to: replaceTo,
            raw: autoMatch.raw,
            replaced: replacement,
          }
          opts.controller.close()
          view.dispatch(tr.scrollIntoView())
          syncComboboxAria(view, opts.controller, opts.listboxId)
          return true
        },

        handleDOMEvents: {
          keydown(view, event) {
            if (view.composing || isImeKeyEvent(event))
              return false
            if (event.key === 'Escape' && opts.controller.open()) {
              event.preventDefault()
              event.stopPropagation()
              opts.controller.dismiss()
              syncComboboxAria(view, opts.controller, opts.listboxId)
              return true
            }
            return false
          },
          blur(view) {
            // Delay close slightly only if needed? Mouse clicks on popover call
            // preventDefault() on mousedown so blur never fires during click acceptance.
            if (opts.controller.open()) {
              opts.controller.close()
              syncComboboxAria(view, opts.controller, opts.listboxId)
            }
            return false
          },
        },

        handleKeyDown(view, event) {
          if (view.composing || isImeKeyEvent(event))
            return false

          // Single-Backspace atomic revert right after closing-delimiter auto-replace.
          if (
            event.key === 'Backspace'
            && !event.metaKey
            && !event.ctrlKey
            && !event.altKey
            && !event.shiftKey
            && pendingRevert
            && view.state.selection.empty
            && view.state.selection.from === pendingRevert.to
          ) {
            const currentText = view.state.doc.textBetween(pendingRevert.from, pendingRevert.to, '')
            if (currentText === pendingRevert.replaced) {
              event.preventDefault()
              event.stopPropagation()
              const rev = pendingRevert
              pendingRevert = null
              const tr = view.state.tr.insertText(rev.raw, rev.from, rev.to)
              tr.setSelection(TextSelection.create(tr.doc, rev.from + rev.raw.length))
              view.dispatch(tr.scrollIntoView())
              return true
            }
            pendingRevert = null
          }

          if (!opts.controller.open())
            return false

          const mac = isMacPlatform()
          if (event.key === 'ArrowDown' || (mac && event.ctrlKey && !event.metaKey && !event.altKey && event.key.toLowerCase() === 'n')) {
            event.preventDefault()
            event.stopPropagation()
            opts.controller.moveSelection(1)
            syncComboboxAria(view, opts.controller, opts.listboxId)
            return true
          }

          if (event.key === 'ArrowUp' || (mac && event.ctrlKey && !event.metaKey && !event.altKey && event.key.toLowerCase() === 'p')) {
            event.preventDefault()
            event.stopPropagation()
            opts.controller.moveSelection(-1)
            syncComboboxAria(view, opts.controller, opts.listboxId)
            return true
          }

          if (event.key === 'Tab' && !event.shiftKey && !event.metaKey && !event.ctrlKey && !event.altKey) {
            const item = opts.controller.activeItem()
            if (item && !item.disabled) {
              event.preventDefault()
              event.stopPropagation()
              acceptItem(view, item)
              return true
            }
          }

          if (event.key === 'Enter' && !event.shiftKey && !event.metaKey && !event.ctrlKey && !event.altKey) {
            if (opts.controller.shouldEnterAccept()) {
              const item = opts.controller.activeItem()
              if (item && !item.disabled) {
                event.preventDefault()
                event.stopPropagation()
                acceptItem(view, item)
                return true
              }
            }
          }

          return false
        },
      },

      view(editorView) {
        activeView = editorView
        return {
          update(view, prevState) {
            activeView = view
            if (
              pendingRevert
              && (!view.state.selection.empty || view.state.selection.from !== pendingRevert.to)
            ) {
              pendingRevert = null
            }
            if (ghostHint && (!view.state.selection.empty || view.state.selection.from !== ghostHint.pos))
              clearGhostHint()
            if (view.state.doc !== prevState.doc || !view.state.selection.eq(prevState.selection))
              refreshFromView(view)
          },
          destroy() {
            if (activeView === editorView)
              activeView = undefined
            opts.controller.close()
          },
        }
      },
    })
  })
}
