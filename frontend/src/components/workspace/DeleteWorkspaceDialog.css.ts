import { style } from '@vanilla-extract/css'

export const option = style({
  display: 'grid',
  gridTemplateColumns: 'auto 1fr',
  columnGap: 'var(--space-2)',
  alignItems: 'baseline',
  marginBlockStart: 'var(--space-3)',
})

export const advice = style({
  gridColumn: 2,
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const path = style({ gridColumn: 2, minWidth: 0 })

export const checking = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  marginBlockStart: 'var(--space-3)',
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

/** The memory of the workspace, in the same box as each other notice of the memory. */
export const memory = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  marginBlockStart: 'var(--space-3)',
  padding: 'var(--space-3)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
})

export const choice = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-1) var(--space-2)',
  minWidth: 0,
  maxWidth: '100%',
})

export const target = style({ minWidth: 0, overflowWrap: 'anywhere' })

export const memoryAdvice = style({
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const problem = style({ marginBlockStart: 'var(--space-3)' })
