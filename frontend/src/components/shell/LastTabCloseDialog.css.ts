import { globalStyle, style } from '@vanilla-extract/css'
import { breakpoints } from '~/styles/tokens'

/** Wide enough on desktop for all four footer actions to sit cleanly on one row. */
export const dialog = style({
  '@media': {
    [`(min-width: ${breakpoints.sm}px)`]: {
      width: 'min(600px, calc(100dvw - 32px))',
    },
  },
})

/** Tightens vertical rhythm so the keep/pin card stays visible without scrolling on 900px displays. */
export const dialogBody = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

globalStyle(`${dialogBody} p`, {
  margin: 0,
})

export const keepCard = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  paddingTop: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
})

export const keepNote = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  lineHeight: 1.4,
})

export const pinRow = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  cursor: 'pointer',
})

export const pinCheckbox = style({
  margin: 0,
  flexShrink: 0,
})

export const pinnedStatus = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  margin: 0,
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--success-text)',
})
