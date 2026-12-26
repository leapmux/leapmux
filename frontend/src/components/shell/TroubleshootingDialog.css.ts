import { globalStyle, style } from '@vanilla-extract/css'

export const card = style({
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
  padding: 'var(--space-4)',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

globalStyle(`${card} p, ${card} ul`, {
  margin: 0,
})

export const cardTitle = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
})

export const option = style({
  display: 'grid',
  gridTemplateColumns: 'auto minmax(0, 1fr)',
  columnGap: 'var(--space-2)',
  rowGap: 'var(--space-1)',
  alignItems: 'center',
  paddingTop: 'var(--space-3)',
  borderTop: '1px solid var(--border)',
})

export const optionLabel = style({
  display: 'contents',
})

export const optionNote = style({
  gridColumn: 2,
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
  color: 'var(--muted-foreground)',
})

export const cardActions = style({
  display: 'flex',
  justifyContent: 'flex-end',
  paddingTop: 'var(--space-1)',
})
