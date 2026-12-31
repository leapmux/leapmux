import type { Node as ProseMirrorNode } from '@milkdown/prose/model'
import type { EditorView, NodeView } from '@milkdown/prose/view'
import type { MarkdownNode } from '@milkdown/transformer'
import type { MentionKind } from '~/lib/mentions/mentionUri'
import { Plugin, PluginKey } from '@milkdown/prose/state'
import { $node, $prose } from '@milkdown/utils'
import { formatLeapMuxMentionHref, parseLeapMuxMentionHref, sanitizeMentionLabel } from '~/lib/mentions/mentionUri'
import {
  editorMentionActionButton,
  editorMentionActionsPopover,
  editorMentionChip,
  editorMentionIcon,
  editorMentionLabel,
} from './mentionNode.css'

export const MENTION_NODE_NAME = 'mention'
export const MENTION_CHIP_ATTR = 'data-leapmux-mention'
export const MENTION_HREF_ATTR = 'data-mention-href'
export const MENTION_ID_ATTR = 'data-mention-id'

function extractMdastText(node: MarkdownNode): string {
  if (typeof node.value === 'string')
    return node.value
  if (Array.isArray(node.children))
    return node.children.map(child => extractMdastText(child as MarkdownNode)).join('')
  return ''
}

function kindGlyph(kind: string): string {
  switch (kind) {
    case 'file':
      return 'F'
    case 'dir':
      return 'D'
    case 'agent':
      return 'A'
    case 'terminal':
      return 'T'
    case 'browser':
      return 'B'
    case 'worker':
      return 'W'
    case 'workspace':
      return 'S'
    case 'memory':
      return 'M'
    case 'role':
      return 'R'
    case 'artifact':
    case 'artifact-group':
      return 'G'
    case 'automation':
      return 'Z'
    case 'branch':
    case 'worktree':
      return 'Y'
    case 'skill':
      return '/'
    default:
      return '@'
  }
}

function parseMentionAttrsFromDom(el: HTMLElement): { href: string, kind: MentionKind, id: string, label: string } | false {
  const rawHref = el.getAttribute(MENTION_HREF_ATTR) ?? el.getAttribute('href') ?? ''
  const parsed = parseLeapMuxMentionHref(rawHref)
  if (!parsed)
    return false
  const canonicalHref = formatLeapMuxMentionHref(parsed.kind, parsed.id, parsed.params)
  const rawLabel = el.textContent?.trim() || parsed.id
  const label = sanitizeMentionLabel(rawLabel).replace(/\\([[\]])/g, '$1') || parsed.id
  return {
    href: canonicalHref,
    kind: parsed.kind,
    id: parsed.id,
    label,
  }
}

/**
 * Atomic inline ProseMirror node representing a validated `leapmux:` entity mention.
 *
 * Parses validated `leapmux:` MDAST links and `<a href="leapmux:...">` DOM paste
 * targets into single-unit chips, serializes back to standard CommonMark `[label](leapmux:...)`,
 * deletes in one Backspace, and returns `node.attrs.label` from `leafText` so
 * `computeDocStats` measures collapsed/expanded width accurately.
 */
export const mentionNode = $node(MENTION_NODE_NAME, () => ({
  inline: true,
  group: 'inline',
  atom: true,
  selectable: true,
  marks: '',
  attrs: {
    href: { default: '' },
    kind: { default: 'file' },
    id: { default: '' },
    label: { default: '' },
  },
  leafText: (node: ProseMirrorNode) => String(node.attrs.label ?? ''),
  parseDOM: [
    {
      tag: `span[${MENTION_CHIP_ATTR}]`,
      getAttrs: (dom) => {
        if (!(dom instanceof HTMLElement))
          return false
        return parseMentionAttrsFromDom(dom)
      },
    },
    {
      tag: 'a[href^="leapmux:"]',
      priority: 60,
      getAttrs: (dom) => {
        if (!(dom instanceof HTMLElement))
          return false
        return parseMentionAttrsFromDom(dom)
      },
    },
  ],
  toDOM: (node: ProseMirrorNode) => [
    'span',
    {
      class: `${editorMentionChip} leapmux-editor-mention`,
      [MENTION_CHIP_ATTR]: String(node.attrs.kind ?? 'file'),
      [MENTION_HREF_ATTR]: String(node.attrs.href ?? ''),
      [MENTION_ID_ATTR]: String(node.attrs.id ?? ''),
      contenteditable: 'false',
    },
    ['span', { class: editorMentionLabel }, String(node.attrs.label ?? '')],
  ],
  parseMarkdown: {
    match: (node) => {
      if (node.type !== 'link' || typeof node.url !== 'string')
        return false
      return parseLeapMuxMentionHref(node.url) !== null
    },
    runner: (state, node, type) => {
      const url = typeof node.url === 'string' ? node.url : ''
      const parsed = parseLeapMuxMentionHref(url)
      if (!parsed)
        return
      const canonicalHref = formatLeapMuxMentionHref(parsed.kind, parsed.id, parsed.params)
      const rawLabel = extractMdastText(node).trim() || parsed.id
      const label = sanitizeMentionLabel(rawLabel).replace(/\\([[\]])/g, '$1') || parsed.id
      state.addNode(type, {
        href: canonicalHref,
        kind: parsed.kind,
        id: parsed.id,
        label,
      })
    },
  },
  toMarkdown: {
    match: node => node.type.name === MENTION_NODE_NAME,
    runner: (state, node) => {
      const href = String(node.attrs.href ?? '')
      const label = String(node.attrs.label ?? node.attrs.id ?? '')
      state.openNode('link', undefined, { url: href })
      state.addNode('text', undefined, label)
      state.closeNode()
    },
  },
}))

export interface MentionChipPluginOptions {
  /** Called when the user clicks "Open" in the chip action popover. */
  getOnActivate?: () => ((href: string) => void) | undefined
}

const mentionChipPluginKey = new PluginKey('leapmux-mention-chip-view')

/**
 * Provides the interactive NodeView for `mention` atoms, including the small
 * `popover="manual"` action strip (**Open** / **Remove**) shown on click.
 */
export function createMentionChipPlugin(options?: MentionChipPluginOptions) {
  return $prose(() => {
    let activePopover: HTMLElement | null = null
    let cleanupOutside: (() => void) | null = null

    const closeActivePopover = () => {
      if (cleanupOutside) {
        cleanupOutside()
        cleanupOutside = null
      }
      if (activePopover) {
        try {
          if (typeof activePopover.hidePopover === 'function')
            activePopover.hidePopover()
        }
        catch {
          // Ignore when already closed or unsupported in happy-dom.
        }
        activePopover.remove()
        activePopover = null
      }
    }

    const openActionStrip = (
      chipEl: HTMLElement,
      view: EditorView,
      getPos: () => number | undefined,
      node: ProseMirrorNode,
    ) => {
      const wasSame = activePopover?.dataset.mentionAnchorHref === String(node.attrs.href ?? '')
      closeActivePopover()
      if (wasSame)
        return

      const popover = document.createElement('div')
      popover.setAttribute('popover', 'manual')
      popover.setAttribute('role', 'toolbar')
      popover.setAttribute('aria-label', 'Mention actions')
      popover.className = editorMentionActionsPopover
      popover.dataset.mentionAnchorHref = String(node.attrs.href ?? '')

      const href = String(node.attrs.href ?? '')
      const onActivate = options?.getOnActivate?.()
      if (onActivate) {
        const openBtn = document.createElement('button')
        openBtn.type = 'button'
        openBtn.className = editorMentionActionButton
        openBtn.textContent = 'Open'
        openBtn.addEventListener('click', (e) => {
          e.preventDefault()
          e.stopPropagation()
          closeActivePopover()
          onActivate(href)
        })
        popover.appendChild(openBtn)
      }

      const removeBtn = document.createElement('button')
      removeBtn.type = 'button'
      removeBtn.className = editorMentionActionButton
      removeBtn.textContent = 'Remove'
      removeBtn.addEventListener('click', (e) => {
        e.preventDefault()
        e.stopPropagation()
        const pos = getPos()
        closeActivePopover()
        if (typeof pos === 'number') {
          const current = view.state.doc.nodeAt(pos)
          if (current && current.type.name === MENTION_NODE_NAME) {
            view.dispatch(view.state.tr.delete(pos, pos + current.nodeSize))
            view.focus()
          }
        }
      })
      popover.appendChild(removeBtn)

      const host = view.dom.parentElement ?? document.body
      host.appendChild(popover)
      const rect = chipEl.getBoundingClientRect()
      popover.style.left = `${Math.max(8, Math.round(rect.left))}px`
      popover.style.top = `${Math.max(8, Math.round(rect.bottom + 4))}px`
      try {
        if (typeof popover.showPopover === 'function')
          popover.showPopover()
      }
      catch {
        // happy-dom/jsdom fallback: element stays visible in DOM
      }
      activePopover = popover

      const onPointerDown = (ev: MouseEvent) => {
        if (ev.target instanceof Node && (popover.contains(ev.target) || chipEl.contains(ev.target)))
          return
        closeActivePopover()
      }
      const onKeyDown = (ev: KeyboardEvent) => {
        if (ev.key === 'Escape') {
          ev.preventDefault()
          ev.stopPropagation()
          closeActivePopover()
          view.focus()
        }
      }
      document.addEventListener('mousedown', onPointerDown, true)
      document.addEventListener('keydown', onKeyDown, true)
      cleanupOutside = () => {
        document.removeEventListener('mousedown', onPointerDown, true)
        document.removeEventListener('keydown', onKeyDown, true)
      }
    }

    return new Plugin({
      key: mentionChipPluginKey,
      props: {
        nodeViews: {
          [MENTION_NODE_NAME]: (node, view, getPos): NodeView => {
            const dom = document.createElement('span')
            dom.className = `${editorMentionChip} leapmux-editor-mention`
            dom.setAttribute(MENTION_CHIP_ATTR, String(node.attrs.kind ?? 'file'))
            dom.setAttribute(MENTION_HREF_ATTR, String(node.attrs.href ?? ''))
            dom.setAttribute(MENTION_ID_ATTR, String(node.attrs.id ?? ''))
            dom.setAttribute('contenteditable', 'false')

            const iconSpan = document.createElement('span')
            iconSpan.className = editorMentionIcon
            iconSpan.setAttribute('aria-hidden', 'true')
            iconSpan.textContent = kindGlyph(String(node.attrs.kind ?? 'file'))

            const labelSpan = document.createElement('span')
            labelSpan.className = editorMentionLabel
            labelSpan.textContent = String(node.attrs.label ?? '')

            dom.appendChild(iconSpan)
            dom.appendChild(labelSpan)

            const onClick = (e: MouseEvent) => {
              e.preventDefault()
              e.stopPropagation()
              openActionStrip(dom, view, getPos, node)
            }
            dom.addEventListener('click', onClick)

            return {
              dom,
              stopEvent: (event) => {
                return event.type === 'click' || event.type === 'mousedown'
              },
              ignoreMutation: () => true,
              destroy: () => {
                dom.removeEventListener('click', onClick)
                if (activePopover?.dataset.mentionAnchorHref === String(node.attrs.href ?? ''))
                  closeActivePopover()
              },
            }
          },
        },
      },
      view: () => ({
        destroy: () => {
          closeActivePopover()
        },
      }),
    })
  })
}
