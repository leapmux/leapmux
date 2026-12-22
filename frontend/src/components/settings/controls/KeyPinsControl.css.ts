import { style } from '@vanilla-extract/css'
import { breakpoints } from '~/styles/tokens'

/** The card of one pin: its row, and the digest of the key below it. */
export const pinCard = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  padding: 'var(--space-2) var(--space-3)',
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  backgroundColor: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  minWidth: 0,
})

/** The digest is 64 characters, so it wraps between its groups on a phone. */
export const pinDigest = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  minWidth: 0,
})

export const pinRow = style({
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-3)',
  'minWidth': 0,
  '@media': {
    // Phone: id on its own row so it keeps the full card width; date +
    // Remove share the second row instead of squeezing the id into a sliver.
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      flexDirection: 'column',
      alignItems: 'stretch',
      gap: 'var(--space-2)',
    },
  },
})

export const pinWorker = style({
  flex: 1,
  minWidth: 0,
})

/** Date + Remove — stays one line beside the id on desktop, under it on phone. */
export const pinMeta = style({
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-3)',
  'flexShrink': 0,
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      justifyContent: 'space-between',
    },
  },
})

export const pinDate = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const empty = style({
  fontSize: 'var(--text-7)',
  color: 'var(--faint-foreground)',
  fontStyle: 'italic',
})
