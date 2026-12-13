import { style } from '@vanilla-extract/css'
import { overlineProperties } from '~/styles/shared.css'

export const compactCard = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  padding: 'var(--space-3)',
  minWidth: 0,
})

export const compactHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexWrap: 'wrap',
  minWidth: 0,
})

export const compactTitle = style({
  ...overlineProperties,
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const branchMeta = style({
  fontSize: 'var(--text-8)',
  fontFamily: 'var(--font-mono)',
  color: 'var(--muted-foreground)',
  backgroundColor: 'var(--secondary)',
  borderRadius: 'var(--radius-small)',
  padding: '1px var(--space-2)',
  maxWidth: '100%',
  overflowWrap: 'anywhere',
})

export const chipRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const modeChip = style({
  'display': 'inline-flex',
  'alignItems': 'center',
  'gap': 'var(--space-1)',
  'padding': 'var(--space-1) var(--space-2)',
  'margin': 0,
  'fontSize': 'var(--text-8)',
  'fontWeight': 'var(--font-medium)',
  'lineHeight': 1.4,
  'color': 'var(--foreground)',
  'backgroundColor': 'var(--background)',
  'border': '1px solid var(--border)',
  'borderRadius': 'var(--radius-medium)',
  'cursor': 'pointer',
  'transition': 'border-color var(--transition-fast), background-color var(--transition-fast)',
  ':hover': {
    borderColor: 'var(--muted-foreground)',
  },
  'selectors': {
    '&[data-selected="true"]': {
      borderColor: 'var(--primary)',
      backgroundColor: 'color-mix(in oklab, var(--primary) 10%, var(--background))',
    },
  },
})

export const modeChipRadio = style({
  margin: 0,
  flexShrink: 0,
})

export const compactSubContent = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  paddingTop: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
  minWidth: 0,
})
