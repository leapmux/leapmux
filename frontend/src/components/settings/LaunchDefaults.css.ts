import { style } from '@vanilla-extract/css'

export const editor = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  minWidth: 0,
})

export const introRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'flex-start',
  justifyContent: 'space-between',
  gap: 'var(--space-2) var(--space-4)',
  minWidth: 0,
})

export const intro = style({
  margin: 0,
  flex: '1 1 260px',
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
  lineHeight: 1.5,
})

export const catalogSwitcher = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexShrink: 0,
  marginInlineStart: 'auto',
})

export const catalogLabel = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  whiteSpace: 'nowrap',
})

export const rows = style({
  display: 'flex',
  flexDirection: 'column',
  minWidth: 0,
})

export const row = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  padding: 'var(--space-3) 0',
  borderTop: '1px solid var(--border)',
  minWidth: 0,
})

export const rowText = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
})

export const rowTitle = style({
  fontSize: 'var(--text-6)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
})

export const rowHelp = style({
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const controlsRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2) var(--space-4)',
  minWidth: 0,
})

export const chips = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const mono = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
})

export const footer = style({
  margin: 0,
  paddingTop: 'var(--space-3)',
  borderTop: '1px solid var(--border)',
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
  lineHeight: 1.5,
})

export const statusHint = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})
