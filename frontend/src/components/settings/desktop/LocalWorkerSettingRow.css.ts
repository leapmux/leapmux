import { style } from '@vanilla-extract/css'

export const container = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

export const controlRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-3)',
  flexWrap: 'wrap',
})

export const statusLine = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})

export const statusConnected = style({
  background: 'var(--success)',
})

export const statusWarning = style({
  background: 'var(--warning)',
})

export const statusDisconnected = style({
  background: 'var(--danger)',
})

export const workerIdCode = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
})

export const fdaNoticeRow = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
  flexWrap: 'wrap',
})

export const fdaNoticeText = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
})
