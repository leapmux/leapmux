import { style } from '@vanilla-extract/css'
import { controlReset } from '~/styles/shared.css'

export const previewRegion = style({
  contain: 'layout paint style',
  isolation: 'isolate',
  position: 'relative',
  display: 'block',
  minHeight: '4rem',
  overflowX: 'auto',
  padding: 'var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  background: 'var(--card)',
  color: 'var(--foreground)',
})

export const diagnosticPanel = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const diagnosticSummary = style({
  overflowWrap: 'anywhere',
})

export const diagnosticToggle = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'padding': '0 var(--space-1)',
    'borderRadius': 'var(--radius-small)',
    'fontSize': 'var(--text-8)',
    'fontWeight': 500,
    'fontVariantNumeric': 'tabular-nums',
    'color': 'var(--primary)',
    'whiteSpace': 'nowrap',
    'cursor': 'pointer',
    ':hover': {
      backgroundColor: 'var(--muted)',
      textDecoration: 'underline',
    },
    ':focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '2px',
    },
  },
])

export const diagnosticList = style({
  margin: 0,
  padding: 'var(--space-2) var(--space-3)',
  paddingInlineStart: 'var(--space-5)',
  maxHeight: '12rem',
  overflowY: 'auto',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--faint)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})

export const diagnosticListItem = style({
  overflowWrap: 'anywhere',
})

export const diagnosticOverflow = style({
  listStyle: 'none',
  color: 'var(--muted-foreground)',
})
