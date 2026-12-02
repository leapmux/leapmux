import { style } from '@vanilla-extract/css'
import { headerHeightPx } from '~/styles/tokens'

const titlebarCenterOffset = `${headerHeightPx / 2}px`
const opticalCenterOffset = `calc(${titlebarCenterOffset} + 8px)`

/**
 * Shared layout chrome for the desktop browser-ceremony views: a centered
 * Warm Precision card with a neutral Hub metadata pill, body copy, inline
 * danger callout, action rows, and a subtle footer link.
 */
export const container = style({
  boxSizing: 'border-box',
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  justifyContent: 'center',
  minHeight: '100%',
  paddingBlock: `calc(var(--space-6) - ${opticalCenterOffset}) calc(var(--space-6) + ${opticalCenterOffset})`,
  paddingInline: 'var(--space-6)',
  backgroundColor: 'var(--background)',
})

export const card = style([
  'card',
  {
    boxSizing: 'border-box',
    width: '100%',
    maxWidth: '460px',
    display: 'flex',
    flexDirection: 'column',
    gap: 'var(--space-4)',
    textAlign: 'left',
  },
])

export const header = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

export const title = style({
  fontSize: '1.5rem',
  fontWeight: 'var(--font-bold)',
  margin: 0,
  color: 'var(--foreground)',
})

export const hubPill = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  margin: 0,
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--muted)',
  border: '1px solid var(--border)',
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.4,
  overflowWrap: 'anywhere',
})

export const hubIcon = style({
  flexShrink: 0,
  color: 'var(--muted-foreground)',
})

export const description = style({
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-7)',
  lineHeight: 1.5,
  margin: 0,
})

export const error = style({
  margin: 0,
  padding: 'var(--space-2) var(--space-3)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  borderInlineStartWidth: '3px',
  borderInlineStartColor: 'var(--danger)',
  backgroundColor: 'var(--lm-danger-subtle)',
  color: 'var(--danger-text)',
  fontSize: 'var(--text-7)',
  lineHeight: 1.45,
})

export const footer = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  paddingTop: 'var(--space-4)',
  marginTop: 'var(--space-1)',
  borderTop: '1px solid var(--border)',
})

/** A subtle secondary `<button>` that reads as a footer action link. */
export const unstyledLink = style({
  'display': 'inline-flex',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'background': 'none',
  'border': 'none',
  'padding': 0,
  'fontSize': 'var(--text-8)',
  'color': 'var(--muted-foreground)',
  'cursor': 'pointer',
  'transition': 'color var(--transition-fast)',
  ':hover': {
    color: 'var(--foreground)',
  },
})

/** The action row of the waiting state, with its tight gap. */
export const waitingActions = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})

/** The action row of the hand-off page, with its loose gap. */
export const actions = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
})
