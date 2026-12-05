import { style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'
import { node } from '../tree/sharedTree.css'

export const treeWrapper = style({
  paddingBottom: 'var(--space-1)',
})

export const leafNode = style({
  paddingRight: 'var(--space-1)',
  selectors: {
    [`${node}&:hover`]: {
      backgroundColor: 'var(--card)',
    },
  },
})

export const leafActive = style({
  backgroundColor: 'var(--secondary)',
  selectors: {
    [`${node}&:hover`]: {
      backgroundColor: 'var(--muted)',
    },
  },
})

export const leafDragging = style({
  opacity: 0.4,
})

export const groupIcon = style({
  flexShrink: 0,
  color: 'var(--primary)',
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
  // the trailing empty space and place the tooltip far to the right. The
  // close button in sidebarActions still sits flush-right via margin-left:
  // auto, so no layout shift.
    flex: '0 1 auto',
  },
])

export const nestedCheckout = style([
  clippedText,
  {
    flex: '0 1 auto',
    color: 'var(--muted-foreground)',
    fontSize: 'var(--text-8)',
  },
])

export const leafActions = style({
  minWidth: 0,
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

export const topLevelDrop = style({
  marginInline: 'var(--space-2)',
  padding: 'var(--space-1)',
  border: '1px dashed var(--border)',
  borderRadius: 'var(--radius-medium)',
  selectors: {
    '&[data-active="true"]': {
      borderColor: 'var(--primary)',
      color: 'var(--primary)',
    },
  },
})
