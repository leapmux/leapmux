import type { EditorState } from '@milkdown/prose/state'
import type { EditorView } from '@milkdown/prose/view'
import type { CompletionController } from '~/lib/completion/controller'
import type { CompletionConfig, CompletionItem, CompletionMatch } from '~/lib/completion/types'
import type { PopoverAnchorRect } from '~/lib/popoverPosition'
import type { PickerMode } from '~/lib/shortcuts/commands'
import { Plugin, PluginKey, TextSelection } from '@milkdown/prose/state'
import { Decoration, DecorationSet } from '@milkdown/prose/view'
import { $prose } from '@milkdown/utils'
import { createRenderEffect, createRoot } from 'solid-js'
import { getSettingCommandNames } from '~/lib/completion/agentSettings'
import { createAutoReplace } from '~/lib/completion/autoReplace'
import { handleCompletionKey } from '~/lib/completion/controller'
import { recordCompletionAccepted } from '~/lib/completion/resolveCompletion'
import { buildLeapMuxBtwCommand, getCachedTriggerPrefixes, peekCachedAgentCommands } from '~/lib/completion/sources/skillSource'
import { detectCompletionTrigger, isInsideMarkdownLinkOrUrl } from '~/lib/completion/triggers'
import { loadEmojiDataset, loadEntityDataset } from '~/lib/completion/unicodeLoader'
import { MENTION_NODE_NAME } from '~/lib/editor/mentionNode'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'

const COMPLETION_PLUGIN_KEY = new PluginKey('leapmux-completion')

interface GhostArgumentHint {
  pos: number
  hint: string
}

export interface CompletionProsePluginOptions {
  controller: CompletionController
  listboxId: string
  getConfig: () => CompletionConfig | undefined
  getAutoReplaceEnabled: () => boolean
  openCharacterPicker?: (mode: PickerMode) => void
  onAnchorRef: (measure: () => PopoverAnchorRect | null) => void
  onAcceptRef?: (fn: (item: CompletionItem) => void) => void
}

function completionLeaf(node: { type: { name: string } }): string {
  return node.type.name === 'hardbreak' ? '\n' : '\uFFFC'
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
  const beforeCaret = $from.parent.textBetween(0, $from.parentOffset, '\uFFFC', completionLeaf)
  const fullParagraph = $from.parent.textBetween(0, $from.parent.content.size, '\uFFFC', completionLeaf)
  const lineStart = beforeCaret.lastIndexOf('\n') + 1
  return isInsideMarkdownLinkOrUrl(fullParagraph, beforeCaret.length, lineStart)
}

function extractParagraphTextBeforeCaret(view: EditorView): { text: string, blockStart: number, isAtDocStart: boolean } {
  const { $from } = view.state.selection
  // Use single-char placeholder '\uFFFC' for inline leaf atoms (e.g., mention)
  // so string offsets map 1:1 to ProseMirror positions within the paragraph.
  const text = $from.parent.textBetween(0, $from.parentOffset, '\uFFFC', completionLeaf)
  const blockStart = $from.start()
  const isAtDocStart = $from.depth === 1 && $from.index(0) === 0 && $from.parent.type.name === 'paragraph'
  return { text, blockStart, isAtDocStart }
}

export function caretAnchorRect(view: EditorView, pos: number): PopoverAnchorRect {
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
    if (controller.activeItem())
      dom.setAttribute('aria-activedescendant', `${listboxId}-opt-${controller.activeIndex()}`)
    else
      dom.removeAttribute('aria-activedescendant')
  }
  else {
    dom.setAttribute('role', 'textbox')
    dom.removeAttribute('aria-autocomplete')
    dom.removeAttribute('aria-expanded')
    dom.removeAttribute('aria-controls')
    dom.removeAttribute('aria-activedescendant')
  }
}

function lookupLeadingSkillArgumentHint(state: EditorState, config: CompletionConfig | undefined): string | undefined {
  if (!config || config.active?.() === false || !config.triggers.includes('skill'))
    return undefined
  const { selection, doc } = state
  if (!selection.empty || doc.childCount !== 1)
    return undefined
  const { $from } = selection
  if ($from.depth < 1 || $from.index(0) !== 0)
    return undefined
  const firstBlock = doc.firstChild
  if (!firstBlock || firstBlock.type.spec.code || firstBlock.type.name === 'code_block')
    return undefined
  if ($from.parent !== firstBlock || $from.parentOffset !== firstBlock.content.size)
    return undefined

  // Map inline atoms to '\uFFFC' so trailing mentions count as argument content.
  const text = firstBlock.textBetween(0, firstBlock.content.size, '\uFFFC', completionLeaf)
  if (!text.endsWith(' ') || text.length < 2)
    return undefined
  const token = text.slice(0, -1)
  if (!token || /\s/.test(token))
    return undefined

  const target = config.getTarget()
  const cached = peekCachedAgentCommands(target)
  const commands = cached?.commands ?? (
    target.agentId && !target.isDraft && target.supportsSideQuestion === true && target.allowClientBuiltins === true
      ? [buildLeapMuxBtwCommand()]
      : []
  )
  for (const cmd of commands) {
    if (!cmd.userInvocable || !cmd.argumentHint)
      continue
    const leading = cmd.leadingText.trim() || `/${cmd.name}`
    if (leading === token)
      return cmd.argumentHint
    if (cmd.inlineText && cmd.inlineText.trim() === token)
      return cmd.argumentHint
  }
  return undefined
}

export function createCompletionProsePlugin(opts: CompletionProsePluginOptions) {
  return $prose(() => {
    let activeView: EditorView | undefined
    let activeBlockStart = 1
    const auto = createAutoReplace(opts.getConfig, opts.getAutoReplaceEnabled, opts.controller.skinTone)
    let ghostHint: GhostArgumentHint | null = null

    const clearGhostHint = () => {
      ghostHint = null
    }

    const acceptItem = (view: EditorView, item: CompletionItem) => {
      const m = opts.controller.match()
      if (!m || item.disabled || !opts.controller.items().includes(item))
        return
      auto.cancel()
      clearGhostHint()

      const from = activeBlockStart + m.from
      const to = activeBlockStart + m.to
      const { state } = view
      const tr = state.tr
      const mentionType = state.schema.nodes[MENTION_NODE_NAME]

      if (item.pickerMode) {
        if (!opts.openCharacterPicker || !opts.getConfig()?.getTarget().supportsCharacterPicker)
          return
        opts.controller.close()
        view.dispatch(tr.delete(from, to).scrollIntoView())
        opts.openCharacterPicker(item.pickerMode)
        return
      }

      if (item.settingAction) {
        // The space between the command and a prompt after it goes with the command.
        const atStart = from === activeBlockStart
        const following = state.doc.textBetween(to, state.selection.$from.end(), '\uFFFC', completionLeaf)
        const end = atStart && /^ \S/.test(following) ? to + 1 : to
        opts.controller.close()
        view.dispatch(tr.delete(from, end).scrollIntoView())
        view.focus()
        syncComboboxAria(view, opts.controller, opts.listboxId)
        item.settingAction.apply()
        return
      }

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
        // The list of the options opens after a setting command, so it needs no hint.
        if (item.trigger === 'skill' && item.argumentHint && item.iconKind !== 'setting') {
          ghostHint = { pos: nextPos, hint: item.argumentHint }
        }
      }

      recordCompletionAccepted(item)
      opts.controller.close()
      view.dispatch(tr.scrollIntoView())
      view.focus()
      syncComboboxAria(view, opts.controller, opts.listboxId)
    }

    // The composer can wrap its actions after the transaction that moved
    // the caret. Measure the current line each time the popover positions itself.
    opts.onAnchorRef(() => {
      const match = opts.controller.match()
      return activeView && match ? caretAnchorRect(activeView, activeBlockStart + match.from) : null
    })

    opts.onAcceptRef?.((item) => {
      if (activeView)
        acceptItem(activeView, item)
    })

    const refreshFromView = (view: EditorView) => {
      const config = opts.getConfig()
      if (!config || config.active?.() === false || view.composing || isCaretInSuppressedContext(view)) {
        opts.controller.updateMatch(null)
        syncComboboxAria(view, opts.controller, opts.listboxId)
        return
      }

      const target = config.getTarget()
      const { text, blockStart, isAtDocStart } = extractParagraphTextBeforeCaret(view)
      activeBlockStart = blockStart

      const triggerPrefixes = getCachedTriggerPrefixes(target)
      const { $from } = view.state.selection
      const match: CompletionMatch | null = detectCompletionTrigger(text, {
        afterCaret: $from.parent.textBetween($from.parentOffset, $from.parent.content.size, '', completionLeaf),
        knownInvocations: text.includes('@') ? peekCachedAgentCommands(target)?.commands.map(cmd => cmd.leadingText.trim()) : undefined,
        enabledTriggers: config.triggers,
        settingCommands: /^[ \t]*\//.test(text) ? getSettingCommandNames(target.getAgentSettings?.()) : undefined,
        triggerPrefixes,
        isAtDocStart,
      })

      if (match) {
        // Warm up Unicode chunk as soon as `:` or `&` opens so closing-delimiter auto-replace is instant.
        if (match.trigger === 'emoji')
          void loadEmojiDataset().catch(() => {})
        else if (match.trigger === 'character')
          void loadEntityDataset().catch(() => {})
      }

      opts.controller.updateMatch(match)
      syncComboboxAria(view, opts.controller, opts.listboxId)
    }

    return new Plugin({
      key: COMPLETION_PLUGIN_KEY,
      props: {
        decorations(state) {
          let hintText: string | undefined
          let hintPos = state.selection.from
          if (ghostHint) {
            if (state.selection.from === ghostHint.pos && state.selection.to === ghostHint.pos) {
              hintText = ghostHint.hint
              hintPos = ghostHint.pos
            }
            else {
              ghostHint = null
            }
          }
          if (!hintText && !opts.controller.open()) {
            hintText = lookupLeadingSkillArgumentHint(state, opts.getConfig())
            hintPos = state.selection.from
          }
          if (!hintText)
            return DecorationSet.empty
          const resolvedHint = hintText
          const widget = Decoration.widget(
            hintPos,
            () => {
              const span = document.createElement('span')
              span.className = 'leapmux-argument-hint-ghost'
              span.setAttribute('aria-hidden', 'true')
              span.setAttribute('data-testid', 'completion-argument-hint')
              span.style.opacity = '0.45'
              span.style.pointerEvents = 'none'
              span.style.userSelect = 'none'
              span.textContent = resolvedHint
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
          auto.cancel()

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
          return auto.replace(beforeText + text, blockStart, (start, raw, replacement, deferred) => {
            const end = deferred ? start + raw.length : to
            if (deferred) {
              if (activeView !== view || view.isDestroyed || view.composing || isCaretInSuppressedContext(view))
                return false
              const sel = view.state.selection
              if (!sel.empty || sel.from !== end || view.state.doc.textBetween(start, end, '') !== raw)
                return false
            }
            const tr = view.state.tr.insertText(replacement, start, end)
            const nextEnd = start + replacement.length
            tr.setSelection(TextSelection.create(tr.doc, nextEnd))
            view.dispatch(tr.scrollIntoView())
            opts.controller.close()
            syncComboboxAria(view, opts.controller, opts.listboxId)
            return view.state.selection.empty && view.state.selection.from === nextEnd
          })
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
            auto.cancel()
            opts.controller.close()
            syncComboboxAria(view, opts.controller, opts.listboxId)
            return false
          },
        },

        handleKeyDown(view, event) {
          if (view.composing || isImeKeyEvent(event))
            return false

          const { selection, doc } = view.state
          const rev = auto.backspace(event, selection.empty ? selection.from : null, (from, to) => doc.textBetween(from, to, ''))
          if (rev) {
            const tr = view.state.tr.insertText(rev.raw, rev.from, rev.to)
            tr.setSelection(TextSelection.create(tr.doc, rev.from + rev.raw.length))
            view.dispatch(tr.scrollIntoView())
            return true
          }

          return handleCompletionKey(opts.controller, event, item => acceptItem(view, item))
        },
      },

      view(editorView) {
        activeView = editorView
        let disposeAriaSync: (() => void) | undefined
        createRoot((dispose) => {
          disposeAriaSync = dispose
          let wasOpen = false
          createRenderEffect(() => {
            const isOpen = opts.controller.open()
            // Subscribe to activeItem/activeIndex so async resolutions and pointer hover re-sync aria-activedescendant.
            opts.controller.activeItem()
            opts.controller.activeIndex()
            if (isOpen) {
              wasOpen = true
              syncComboboxAria(editorView, opts.controller, opts.listboxId)
            }
            else if (wasOpen) {
              wasOpen = false
              syncComboboxAria(editorView, opts.controller, opts.listboxId)
            }
          })
        })
        return {
          update(view, prevState) {
            activeView = view
            auto.updateCaret(view.state.selection.empty ? view.state.selection.from : null)
            if (ghostHint && (!view.state.selection.empty || view.state.selection.from !== ghostHint.pos))
              clearGhostHint()
            if (view.state.doc !== prevState.doc || !view.state.selection.eq(prevState.selection))
              refreshFromView(view)
          },
          destroy() {
            auto.cancel()
            disposeAriaSync?.()
            disposeAriaSync = undefined
            if (activeView === editorView)
              activeView = undefined
            opts.controller.close()
          },
        }
      },
    })
  })
}
