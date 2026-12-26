import { style } from '@vanilla-extract/css'

export const editor = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  minWidth: 0,
})

/** A control, and the reason that it is off. */
export const controlRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-3)',
})

export const hint = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const machines = style({
  width: '100%',
  margin: 0,
  padding: 0,
  listStyle: 'none',
})

export const machine = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) 0',
  borderTop: '1px solid var(--border)',
  fontSize: 'var(--text-7)',
})

export const machineName = style({
  fontWeight: 'var(--font-semibold)',
})

export const machineState = style({
  marginInlineStart: 'auto',
  color: 'var(--muted-foreground)',
})
