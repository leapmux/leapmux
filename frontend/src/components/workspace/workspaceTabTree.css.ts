import { globalStyle, style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'
import { closingTabSelectors, closingTabTransition } from '~/styles/tokens'
import { primaryAction, sidebarActionsSlot } from '../tree/sidebarActions.css'

export const treeWrapper = style({
  paddingBottom: 'var(--space-2)',
})

export const leafNode = style({
  'containerType': 'inline-size',
  'transition': closingTabTransition,
  ':focus-visible': {
    outline: '2px solid var(--sidebar-focus)',
    outlineOffset: '-2px',
  },
  'selectors': {
    ...closingTabSelectors,
  },
})

// Keep the badge readable when hover reveals the close and menu buttons.
// The badge already pushes the buttons to the end of the row.
export const actionsBesideBadge = style([sidebarActionsSlot, { marginLeft: 0 }])

export const checkoutLabel = style({
  display: 'flex',
  whiteSpace: 'pre',
  minWidth: 0,
})

// Give the repository up to four characters first, then let it grow into
// the space left by the branch and qualifier. A short name uses only its
// own width, even when the label sizes itself to its content.
export const repository = style([
  clippedText,
  { flex: '1 0 min(4ch, 25%)', maxWidth: 'max-content' },
])
export const branch = style([
  clippedText,
  { whiteSpace: 'pre', flexShrink: 1 },
])
export const qualifier = style([
  clippedText,
  { whiteSpace: 'pre', flexShrink: 1 },
])

export const leafDragging = style({
  opacity: 0.4,
})

export const nativeSubagentRow = style({
  fontStyle: 'italic',
})

export const groupIcon = style({
  flexShrink: 0,
  color: 'var(--sidebar-icon)',
})

export const groupIconMuted = style({
  flexShrink: 0,
  color: 'var(--sidebar-meta)',
})

export const groupIconWarning = style({
  flexShrink: 0,
  color: 'var(--warning-text)',
})

export const pendingInlineAction = style({
  flexShrink: 0,
  marginLeft: 'auto',
  padding: '0 var(--space-2)',
  height: '18px',
  fontSize: 'var(--text-8)',
  lineHeight: 1,
})

export const tabIcon = style({
  flexShrink: 0,
})

export const tabLabel = style([
  clippedText,
  {
    // Natural content width (capped by row via flex-shrink) — not flex: 1 —
    // so getBoundingClientRect on this span reflects where the text actually
    // is. The tooltip centers over the rect; flex: 1 would stretch this into
    // the trailing empty space and place the tooltip far to the right.
    flex: '0 1 auto',
  },
])

export const childContextPill = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  maxWidth: '120px',
  padding: '0 var(--space-1)',
  height: '18px',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--secondary)',
  color: 'var(--sidebar-meta)',
  fontSize: 'var(--text-8)',
  lineHeight: 1,
  cursor: 'pointer',
  flex: '0 1 auto',
  minWidth: 0,
  overflow: 'hidden',
  selectors: {
    '&:hover': {
      color: 'var(--foreground)',
      borderColor: 'var(--ring)',
    },
  },
})

export const childContextPillText = style([
  clippedText,
  {
    flex: '0 1 auto',
  },
])

globalStyle(`${leafNode}[data-active="true"] ${tabLabel}`, {
  fontWeight: 'var(--font-medium)',
})

export const placeRow = style({
  paddingLeft: 'var(--space-1)',
  selectors: {
    '&[data-detach-drop="true"]': {
      outline: '1px dashed var(--primary)',
      outlineOffset: '-1px',
      backgroundColor: 'var(--accent)',
    },
  },
})

// Hide only Close on touch screens. The same tray contains the long-press
// menu, and the shared menuTrigger rule already hides its three-dot button.
globalStyle(`${leafNode} ${primaryAction}`, {
  '@media': {
    '(pointer: coarse)': {
      display: 'none',
    },
  },
})

export const tabRenameInput = style({
  'flex': 1,
  'fontSize': 'var(--text-7)',
  'fontWeight': 'var(--font-normal)',
  'color': 'var(--foreground)',
  'backgroundColor': 'var(--background)',
  'border': '1px solid var(--ring)',
  'borderRadius': 'var(--radius-small)',
  'padding': '0 var(--space-1)',
  'outline': 'none',
  'minWidth': 0,
  ':focus-visible': {
    boxShadow: '0 0 0 2px var(--ring)',
  },
})

// Keep the visual column at 16px. Extend the button into the gap on each side.
export const disclosureSlot = style({
  'width': '24px',
  'marginInline': 'calc(-1 * var(--space-1))',
  'flexShrink': 0,
  '@media': {
    '(pointer: coarse)': { width: '32px' },
  },
})

export const childDisclosure = style([
  disclosureSlot,
  {
    'padding': 0,
    'height': '24px',
    'minHeight': 0,
    'border': 0,
    'background': 'transparent',
    'color': 'var(--sidebar-meta)',
    'display': 'inline-flex',
    'alignItems': 'center',
    'justifyContent': 'center',
    ':focus-visible': {
      outline: '2px solid var(--sidebar-focus)',
      outlineOffset: '-2px',
    },
    '@media': {
      '(pointer: coarse)': { height: '32px' },
    },
  },
])

globalStyle(`[data-contains-current="true"] > ${childDisclosure}`, {
  backgroundColor: 'var(--sidebar-selected)',
  borderRadius: 'var(--radius-medium)',
})

globalStyle(`[data-contains-current="true"] > ${childDisclosure} svg`, {
  color: 'var(--sidebar-icon)',
  strokeWidth: 3,
})

export const parentDropHint = style({
  color: 'var(--primary)',
  fontSize: 'var(--text-8)',
})

export const pin = style({ display: 'inline-flex', flexShrink: 0, color: 'var(--sidebar-meta)' })
