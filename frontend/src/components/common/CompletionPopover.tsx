import type { Component, JSX } from 'solid-js'
import type { CompletionController } from '~/lib/completion/controller'
import type { CompletionItem, MentionCategoryFilter } from '~/lib/completion/types'
import type { PopoverAnchorRect } from '~/lib/popoverPosition'
import AppWindow from 'lucide-solid/icons/app-window'
import Book from 'lucide-solid/icons/book'
import Bot from 'lucide-solid/icons/bot'
import FileIcon from 'lucide-solid/icons/file'
import FileChartColumn from 'lucide-solid/icons/file-chart-column'
import FolderClosed from 'lucide-solid/icons/folder-closed'
import GitBranch from 'lucide-solid/icons/git-branch'
import GitFork from 'lucide-solid/icons/git-fork'
import Globe from 'lucide-solid/icons/globe'
import Layers from 'lucide-solid/icons/layers'
import Library from 'lucide-solid/icons/library'
import Server from 'lucide-solid/icons/server'
import Sparkle from 'lucide-solid/icons/sparkle'
import Sparkles from 'lucide-solid/icons/sparkles'
import Terminal from 'lucide-solid/icons/terminal'
import Zap from 'lucide-solid/icons/zap'
import { createEffect, For, onCleanup, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { calcPopoverPosition, readViewportRect } from '~/lib/popoverPosition'
import { subscribeVisualViewport } from '~/lib/visualViewport'
import * as styles from './CompletionPopover.css'

const MENTION_CATEGORIES: readonly { key: MentionCategoryFilter, label: string }[] = [
  { key: 'all', label: 'All' },
  { key: 'files', label: 'Files' },
  { key: 'tabs', label: 'Tabs' },
  { key: 'memory', label: 'Memory' },
  { key: 'skills', label: 'Skills' },
  { key: 'branches', label: 'Branches' },
]

const SKIN_TONE_SAMPLES = ['🖐', '🖐🏻', '🖐🏼', '🖐🏽', '🖐🏾', '🖐🏿'] as const
const SKIN_TONE_LABELS = ['Default skin tone', 'Light skin tone', 'Medium-light skin tone', 'Medium skin tone', 'Medium-dark skin tone', 'Dark skin tone'] as const

const POINTER_MOVE_THRESHOLD_PX = 2
const NARROW_VIEWPORT_MAX_PX = 640

function renderItemIcon(item: CompletionItem): JSX.Element {
  if (item.glyph !== undefined)
    return <span class={styles.leadingGlyph} aria-hidden="true">{item.glyph}</span>
  const icon = (() => {
    switch (item.iconKind) {
      case 'agent': return Bot
      case 'terminal': return Terminal
      case 'browser': return Globe
      case 'tab': return AppWindow
      case 'worker': return Server
      case 'workspace': return Layers
      case 'memory': return Book
      case 'role': return Sparkle
      case 'artifact': return FileChartColumn
      case 'artifact-group': return Library
      case 'automation': return Zap
      case 'branch': return GitBranch
      case 'worktree': return GitFork
      case 'file': return FileIcon
      case 'dir': return FolderClosed
      case 'skill':
      default:
        return Sparkles
    }
  })()
  return (
    <span class={styles.leadingIcon} aria-hidden="true">
      <Icon icon={icon} size="sm" />
    </span>
  )
}

export interface CompletionPopoverProps {
  controller: CompletionController
  listboxId: string
  /** Caret / anchor rect in viewport coordinates. */
  anchorRect: () => PopoverAnchorRect | null
  placement?: 'above' | 'below' | undefined
  onAccept: (item: CompletionItem) => void
}

/**
 * Shared Warm Precision completion popover rendered directly as a DOM descendant
 * of its host editor/input container (NEVER via `<Portal>` to `document.body`)
 * so `<Dialog>` `showModal()` inertness and `FloatingCommentOverlay` outside-click
 * guards always treat clicks inside this popover as inside the host surface.
 */
export const CompletionPopover: Component<CompletionPopoverProps> = (props) => {
  let popoverEl: HTMLDivElement | undefined
  let lastPointerX: number | undefined
  let lastPointerY: number | undefined

  const isOpen = () => props.controller.open()
  const activeMatch = () => props.controller.match()

  createEffect(() => {
    const el = popoverEl
    const open = isOpen()
    if (!el)
      return

    if (!open) {
      lastPointerX = undefined
      lastPointerY = undefined
      try {
        if (typeof el.hidePopover === 'function')
          el.hidePopover()
      }
      catch {
        // Ignore when already closed or unsupported in test DOM.
      }
      return
    }

    try {
      if (typeof el.showPopover === 'function')
        el.showPopover()
    }
    catch {
      // Fallback for happy-dom/jsdom environments without Popover API.
    }

    const position = () => {
      const rect = props.anchorRect()
      if (rect) {
        const pos = calcPopoverPosition(rect, el, {
          placement: props.placement === 'above' ? 'above' : 'auto',
          offset: 6,
        })
        const viewport = readViewportRect()
        const viewportWidth = viewport.right - viewport.left
        el.style.left = viewportWidth > 0 && viewportWidth <= NARROW_VIEWPORT_MAX_PX
          ? ''
          : `${Math.round(pos.left)}px`
        el.style.top = `${Math.round(pos.top)}px`
      }
    }
    position()
    onCleanup(subscribeVisualViewport(position))
  })

  // Keep the highlighted option scrolled into view when navigating via keyboard.
  createEffect(() => {
    const idx = props.controller.activeIndex()
    if (!isOpen())
      return
    // Tooltip wrappers use display: contents. Only the option has a box to scroll.
    document.getElementById(`${props.listboxId}-opt-${idx}`)?.scrollIntoView?.({ block: 'nearest' })
  })

  onCleanup(() => {
    try {
      if (popoverEl && typeof popoverEl.hidePopover === 'function')
        popoverEl.hidePopover()
    }
    catch {
      // Ignore on unmount.
    }
  })

  const showCategoryBar = () => {
    const m = activeMatch()
    return m?.trigger === 'mention' && !m.scope
  }

  const showSkinTonePicker = () => activeMatch()?.trigger === 'emoji'

  const footerStatusText = () => {
    if (props.controller.loading()) {
      return activeMatch()?.trigger === 'mention'
        ? 'Indexing files…'
        : 'Loading…'
    }
    return props.controller.statusNote()
  }

  const hasResults = () => props.controller.items().length > 0
  const hasTouchFooter = () => Boolean(footerStatusText()) || showSkinTonePicker()

  return (
    <div
      ref={popoverEl}
      id={props.listboxId}
      popover="manual"
      role="listbox"
      aria-label="Completions"
      data-testid="completion-popover"
      data-open={isOpen() ? 'true' : undefined}
      class={styles.completionPopover}
      onMouseDown={(e) => {
        // Preserve focus in the underlying ProseMirror editor or native input.
        e.preventDefault()
      }}
    >
      <Show when={isOpen()}>
        <Show when={showCategoryBar()}>
          <div class={styles.categoryBar} role="tablist" aria-keyshortcuts="Alt+ArrowLeft Alt+ArrowRight" aria-label="Mention categories">
            <For each={MENTION_CATEGORIES}>
              {cat => (
                <button
                  type="button"
                  role="tab"
                  aria-selected={props.controller.mentionCategory() === cat.key}
                  class={styles.categoryPill}
                  classList={{ [styles.categoryPillActive]: props.controller.mentionCategory() === cat.key }}
                  data-testid={`completion-category-${cat.key}`}
                  onMouseDown={e => e.preventDefault()}
                  onClick={() => props.controller.setMentionCategory(cat.key)}
                >
                  {cat.label}
                </button>
              )}
            </For>
          </div>
        </Show>

        <div class={styles.list}>
          <Show
            when={hasResults()}
            fallback={(
              <div class={styles.emptyState}>
                {props.controller.loading() ? 'Loading…' : 'No matching items'}
              </div>
            )}
          >
            <For each={props.controller.items()}>
              {(item, idx) => {
                const isActive = () => idx() === props.controller.activeIndex()
                return (
                  <Tooltip text={item.command?.sourcePath || undefined}>
                    <button
                      type="button"
                      id={`${props.listboxId}-opt-${idx()}`}
                      role="option"
                      aria-selected={isActive()}
                      aria-disabled={item.disabled ? 'true' : undefined}
                      disabled={item.disabled}
                      data-testid="completion-option"
                      data-completion-id={item.id}
                      class={styles.row}
                      classList={{ [styles.rowActive]: isActive() }}
                      onMouseDown={e => e.preventDefault()}
                      onPointerMove={(e) => {
                        if (lastPointerX === undefined || lastPointerY === undefined) {
                          lastPointerX = e.clientX
                          lastPointerY = e.clientY
                          return
                        }
                        const dx = Math.abs(e.clientX - lastPointerX)
                        const dy = Math.abs(e.clientY - lastPointerY)
                        if (dx < POINTER_MOVE_THRESHOLD_PX && dy < POINTER_MOVE_THRESHOLD_PX)
                          return
                        lastPointerX = e.clientX
                        lastPointerY = e.clientY
                        if (!item.disabled && !isActive())
                          props.controller.setActiveIndex(idx(), false)
                      }}
                      onClick={() => {
                        if (!item.disabled)
                          props.onAccept(item)
                      }}
                    >
                      {renderItemIcon(item)}
                      <span class={styles.rowBody}>
                        <span class={styles.rowLabel}>{item.label}</span>
                        <Show when={item.disabledReason || item.detail}>
                          <span class={styles.rowDetail}>{item.disabledReason || item.detail}</span>
                        </Show>
                      </span>
                      <Show when={item.badge}>
                        <span
                          class={styles.rowBadge}
                          classList={{ [styles.rowBadgeActive]: isActive() }}
                        >
                          {item.badge}
                        </span>
                      </Show>
                    </button>
                  </Tooltip>
                )
              }}
            </For>
          </Show>
        </div>

        <Show when={hasResults() || hasTouchFooter()}>
          <div
            class={styles.footer}
            classList={{ [styles.desktopOnly]: !hasTouchFooter() }}
            data-testid="completion-footer"
          >
            <Show when={footerStatusText()}>
              <span class={styles.statusText}>{footerStatusText()}</span>
            </Show>
            <Show when={hasResults()}>
              <div class={styles.keyboardHints}>
                <span class={styles.keyHint}>
                  <kbd>↑↓</kbd>
                  Navigate
                </span>
                <span class={styles.keyHint}>
                  <kbd>Tab</kbd>
                  Insert
                </span>
                <span class={styles.keyHint}>
                  <kbd>Esc</kbd>
                  Dismiss
                </span>
              </div>
            </Show>
            <Show when={showSkinTonePicker()}>
              <div class={styles.skinToneGroup} role="group" aria-keyshortcuts="Alt+ArrowLeft Alt+ArrowRight" aria-label="Emoji skin tone">
                <For each={SKIN_TONE_SAMPLES}>
                  {(sample, toneIdx) => (
                    <button
                      type="button"
                      aria-label={SKIN_TONE_LABELS[toneIdx()]}
                      aria-pressed={props.controller.skinTone() === toneIdx()}
                      class={styles.skinToneButton}
                      classList={{ [styles.skinToneButtonActive]: props.controller.skinTone() === toneIdx() }}
                      data-testid={`completion-skin-tone-${toneIdx()}`}
                      onMouseDown={e => e.preventDefault()}
                      onClick={() => props.controller.setSkinTone(toneIdx())}
                    >
                      {sample}
                    </button>
                  )}
                </For>
              </div>
            </Show>
          </div>
        </Show>
      </Show>
    </div>
  )
}
