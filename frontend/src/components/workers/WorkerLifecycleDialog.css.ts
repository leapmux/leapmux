import { style } from '@vanilla-extract/css'
import { overlineProperties } from '~/styles/shared.css'

export const workerId = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.25,
  color: 'var(--muted-foreground)',
  wordBreak: 'break-all',
  textWrap: 'balance',
})

export const impact = style({
  display: 'grid',
  gridTemplateColumns: 'minmax(0, 1fr)',
  gap: 'var(--space-2)',
  padding: 'var(--space-3)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  background: 'var(--card)',
})

export const heading = style(overlineProperties)
export const summary = style({
  cursor: 'pointer',
  color: 'var(--primary)',
  fontWeight: 'var(--font-medium)',
})
export const rows = style({
  display: 'grid',
  gridTemplateColumns: 'minmax(0, 1fr)',
  gap: 'var(--space-2)',
  overflowY: 'auto',
  maxHeight: 'min(35dvh, 18rem)',
  marginBlockStart: 'var(--space-2)',
})
export const row = style({
  display: 'grid',
  gridTemplateColumns: 'minmax(0, 1fr) minmax(0, 1fr)',
  gap: 'var(--space-2)',
  alignItems: 'start',
})
export const activity = style({
  color: 'var(--muted-foreground)',
  textAlign: 'end',
})
export const check = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  cursor: 'pointer',
})
