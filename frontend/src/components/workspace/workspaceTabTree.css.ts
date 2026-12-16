import { globalStyle, style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'
import { node } from '../tree/sharedTree.css'

export const treeWrapper = style({
  paddingBottom: 'var(--space-1)',
})

export const leafNode = style({
  '@media': {
    '(hover: hover)': {
      selectors: {
        [`${node}&:hover`]: {
          backgroundColor: 'var(--card)',
        },
      },
    },
  },
})

export const leafActive = style({
  'backgroundColor': 'var(--secondary)',
  '@media': {
    '(hover: hover)': {
      selectors: {
        [`${node}&:hover`]: {
          backgroundColor: 'var(--muted)',
        },
      },
    },
  },
})

export const leafDragging = style({
  opacity: 0.4,
})

export const nativeSubagentRow = style({
  opacity: 0.85,
  fontStyle: 'italic',
})

export const groupIcon = style({
  flexShrink: 0,
  color: 'var(--primary)',
})

export const groupIconMuted = style({
  flexShrink: 0,
  color: 'var(--muted-foreground)',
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

export const provenanceLabel = style([
  clippedText,
  {
    flex: '0 1 auto',
    color: 'var(--muted-foreground)',
    fontSize: 'var(--text-8)',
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
  color: 'var(--muted-foreground)',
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

export const collapsedCountBadge = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  padding: '0 var(--space-1)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--secondary)',
  flexShrink: 0,
})

export const placeRow = style({
  selectors: {
    '&[data-detach-drop="true"]': {
      outline: '1px dashed var(--primary)',
      outlineOffset: '-1px',
      backgroundColor: 'var(--accent)',
    },
  },
})

export const leafActions = style({
  minWidth: 0,
})

// Hide the hover close button on coarse pointers so tapping a tab leaf in the
// workspace list cannot accidentally close it. Touch users close tabs from the
// long-press context menu or the mobile tab sheet.
//
// Scoped under `leafNode` (`(0, 2, 0)`) so `display: none` beats
// `sidebarActions`'s `display: flex` (`(0, 1, 0)`) regardless of stylesheet
// emission order.
globalStyle(`${leafNode} > ${leafActions}`, {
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

export const childDisclosure = style({
  padding: 0,
  width: 16,
  height: 16,
  border: 0,
  background: 'transparent',
  color: 'var(--muted-foreground)',
  flexShrink: 0,
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
})

export const parentDropHint = style({
  color: 'var(--primary)',
  fontSize: 'var(--text-8)',
})

export const pin = style({ flexShrink: 0, color: 'var(--muted-foreground)' })
