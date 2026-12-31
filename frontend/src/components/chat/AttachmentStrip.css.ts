import { style } from '@vanilla-extract/css'
import { hideNativeScrollbar } from '~/styles/scrollbar'
import { iconButtonHover } from '~/styles/tokens'

export const strip = style({
  display: 'flex',
  gap: 'var(--space-2)',
  overflowX: 'auto',
  scrollbarWidth: 'none',
  // The host owns the gap to the neighbours (`composerAttachments` inside the
  // composer box). The pills' focus ring survives the loss: the project draws
  // it INSIDE the element (`outline-offset: -2px` in `~/styles/global.css.ts`),
  // so this scroll container never clips it.
  padding: 0,
  flexShrink: 0,
})

/**
 * Spaces the attachment strip inside a `MarkdownEditor` composer box.
 *
 * The distance matches the offset that the editor's bottom controls keep from
 * the box border (`plusSlot` and `footerSlot` in
 * `./markdownEditor/MarkdownEditor.css.ts`). The bottom stays at zero because
 * the editor row below keeps the same distance itself.
 */
export const composerAttachments = style({
  padding: 'var(--space-1) var(--space-1) 0',
  flexShrink: 0,
})

hideNativeScrollbar(strip)

export const pill = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: '2px var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  fontSize: 'var(--text-8)',
  color: 'var(--foreground)',
  whiteSpace: 'nowrap',
  maxWidth: '200px',
  flexShrink: 0,
})

export const pillIcon = style({
  flexShrink: 0,
  color: 'var(--muted-foreground)',
})

export const removeButton = style({
  'all': 'unset',
  'boxSizing': 'border-box',
  'display': 'inline-flex',
  'alignItems': 'center',
  'justifyContent': 'center',
  'cursor': 'pointer',
  'color': 'var(--muted-foreground)',
  'flexShrink': 0,
  'borderRadius': 'var(--radius-small)',
  ':hover': iconButtonHover,
})
