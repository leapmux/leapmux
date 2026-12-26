import { style } from '@vanilla-extract/css'
import { clippedText } from '~/styles/shared.css'

export const list = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '1px',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--border)',
  overflow: 'hidden',
  maxHeight: '280px',
  overflowY: 'auto',
})

export const listItem = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  backgroundColor: 'var(--card)',
})

export const itemPattern = style([
  clippedText,
  {
    flex: 1,
    fontFamily: 'var(--font-mono)',
    fontSize: 'var(--text-7)',
    color: 'var(--foreground)',
  },
])

export const itemActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: '2px',
  flexShrink: 0,
})

export const actionButton = style({
  'width': '22px',
  'height': '22px',
  'minWidth': '22px',
  'borderRadius': 'var(--radius-small)',
  'color': 'var(--faint-foreground)',
  '@media': {
    '(pointer: coarse)': {
      width: '32px',
      height: '32px',
      minWidth: '32px',
      borderRadius: 'var(--radius-medium)',
    },
  },
})

export const removeButton = style([
  actionButton,
  {
    '@media': {
      '(hover: hover)': {
        ':hover': {
          color: 'var(--danger-text)',
          backgroundColor: 'var(--hover-veil)',
        },
      },
    },
  },
])

export const editWrapper = style({
  flex: 1,
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
})

export const editInput = style({
  'width': '100%',
  'padding': '2px var(--space-1)',
  'fontSize': 'var(--text-7)',
  'fontFamily': 'var(--font-mono)',
  'color': 'var(--foreground)',
  'backgroundColor': 'var(--background)',
  'border': '1px solid var(--ring)',
  'borderRadius': 'var(--radius-small)',
  'outline': 'none',
  'boxSizing': 'border-box',
  ':focus-visible': {
    boxShadow: '0 0 0 2px var(--ring)',
  },
})

export const listEmpty = style({
  fontSize: 'var(--text-7)',
  color: 'var(--faint-foreground)',
  padding: 'var(--space-2) 0',
  fontStyle: 'italic',
})

export const addRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const addInput = style({
  flex: 1,
  minWidth: 0,
  marginBlockStart: 0,
  fontFamily: 'var(--font-mono)',
})

export const examplesNote = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  lineHeight: 1.5,
})

export const exampleCode = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  backgroundColor: 'var(--secondary)',
  borderRadius: 'var(--radius-small)',
  padding: '1px var(--space-1)',
})
