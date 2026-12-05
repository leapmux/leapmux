import { style } from '@vanilla-extract/css'

export const artifactSurface = style({
  minWidth: 0,
  minHeight: 0,
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  background: 'var(--card)',
  padding: 'var(--space-3)',
})

export const artifactStack = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  minWidth: 0,
})

export const artifactReader = style({
  padding: 'var(--space-3)',
  minWidth: 0,
  minHeight: 0,
})

export const artifactToolbarAction = style({
  'padding': 'var(--space-1) var(--space-2)',
  'minHeight': '2rem',
  'fontSize': 'var(--text-7)',
  '@media': {
    '(pointer: coarse)': { minHeight: '2.5rem' },
  },
})

export const artifactTitle = style({
  fontSize: 'var(--text-6)',
  fontWeight: 600,
  color: 'var(--foreground)',
  margin: 0,
  overflowWrap: 'anywhere',
})

export const artifactSummary = style({
  color: 'var(--muted-foreground)',
  margin: 0,
  overflowWrap: 'anywhere',
})

export const artifactToolbar = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  alignItems: 'center',
  minWidth: 0,
})

export const artifactScroll = style({
  overflow: 'auto',
  maxHeight: 'min(65vh, 36rem)',
  minWidth: 0,
  minHeight: 0,
})

export const artifactTableCell = style({
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
})

export const artifactSelectedRow = style({
  background: 'var(--accent)',
})

export const artifactImage = style({
  maxWidth: '100%',
  maxHeight: '65vh',
  height: 'auto',
  objectFit: 'contain',
  display: 'block',
  marginInline: 'auto',
})

export const artifactGraphCanvas = style({
  display: 'block',
  width: '100%',
  minWidth: '20rem',
  color: 'var(--foreground)',
  fontFamily: 'inherit',
})
