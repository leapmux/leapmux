import { globalStyle, style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'
import { sidebarActionRight, sidebarRowInsetRight } from '~/styles/tokens'

export const list = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '1px',
  padding: `var(--space-1) ${sidebarRowInsetRight} var(--space-1) var(--overlay-inset)`,
})

export const row = style({
  'position': 'relative',
  'display': 'grid',
  'gridTemplateColumns': 'auto minmax(0, 1fr) auto',
  'gridTemplateRows': 'auto auto',
  'columnGap': 'var(--space-2)',
  'padding': `var(--space-1) ${sidebarActionRight} var(--space-1) var(--space-2)`,
  'margin': 0,
  'borderRadius': 'var(--radius-pill)',
  'cursor': 'pointer',
  'minWidth': 0,
  'textAlign': 'left',
  'background': 'transparent',
  'border': 'none',
  'color': 'var(--foreground)',
  'selectors': {
    '&:focus-visible': {
      outline: '2px solid var(--primary)',
      outlineOffset: '-2px',
    },
  },
  '@media': {
    '(hover: hover)': {
      selectors: {
        '&:hover': {
          backgroundColor: 'var(--card)',
        },
      },
    },
  },
})

export const dot = style({
  gridColumn: 1,
  gridRow: 1,
  alignSelf: 'center',
  width: '7px',
  height: '7px',
  borderRadius: 'var(--radius-full)',
})

export const dotAction = style({
  backgroundColor: 'var(--warning)',
})

export const dotError = style({
  backgroundColor: 'var(--danger)',
})

export const dotReady = style({
  backgroundColor: 'var(--success)',
})

export const title = style([
  clippedText,
  {
    gridColumn: 2,
    gridRow: 1,
    fontSize: 'var(--text-chrome)',
    letterSpacing: 'var(--tracking-chrome)',
    lineHeight: 'var(--leading-normal)',
    fontWeight: 'var(--font-medium)',
  },
])

export const subtitle = style([
  clippedText,
  {
    gridColumn: 2,
    gridRow: 2,
    fontSize: 'var(--text-8)',
    lineHeight: 'var(--leading-normal)',
    color: 'var(--muted-foreground)',
  },
])

export const dismissAction = style({
  'gridColumn': 3,
  'gridRow': '1 / -1',
  'alignSelf': 'center',
  'opacity': 0,
  'selectors': {
    [`${row}:focus-within &`]: {
      opacity: 1,
    },
  },
  '@media': {
    '(hover: hover)': {
      selectors: {
        [`${row}:hover &`]: {
          opacity: 1,
        },
      },
    },
    // Always show the dismiss button on coarse pointers so it is discoverable
    // and never acts as an invisible tap target on the row's trailing edge.
    '(pointer: coarse)': {
      opacity: 1,
    },
  },
})

globalStyle(`${dismissAction} button`, {
  '@media': {
    '(pointer: coarse)': {
      width: '32px',
      height: '32px',
    },
  },
})

export const showMoreButton = style({
  'display': 'flex',
  'alignItems': 'center',
  'justifyContent': 'center',
  'margin': 'var(--space-1) var(--space-2) 0',
  'padding': 'var(--space-1) var(--space-2)',
  'borderRadius': 'var(--radius-pill)',
  'border': 'none',
  'background': 'transparent',
  'color': 'var(--muted-foreground)',
  'fontSize': 'var(--text-8)',
  'cursor': 'pointer',
  '@media': {
    '(hover: hover)': {
      selectors: {
        '&:hover': {
          backgroundColor: 'var(--card)',
          color: 'var(--foreground)',
        },
      },
    },
  },
})
