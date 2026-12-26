import { globalStyle, style, styleVariants } from '@vanilla-extract/css'

export const chartBody = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  marginTop: 'var(--space-2)',
})

export const chartHeading = style({
  fontWeight: 600,
})

export const chartDescription = style({
  color: 'var(--muted-foreground)',
  fontSize: '0.85em',
})

/**
 * Deterministic 16:9 stage capped at 320px so virtualized chat premeasurement
 * and live renders compute the exact same height before and after the lazy
 * charting chunk resolves.
 */
export const chartStage = style({
  width: '100%',
  aspectRatio: '16 / 9',
  maxHeight: '320px',
})

export const chartLegend = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-1) var(--space-3)',
  fontSize: '0.85em',
  color: 'var(--muted-foreground)',
})

export const chartLegendEntry = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const chartLegendSwatch = style({
  width: '10px',
  height: '10px',
  borderRadius: '2px',
  flexShrink: 0,
})

export const chartTable = style({
  fontSize: '0.85em',
  borderCollapse: 'collapse',
})

// The cells are DESCENDANTS of the table, so they cannot ride a `selectors` key: a
// key there must target the `&` itself, and vanilla-extract rejects `& td` by failing
// the whole module rather than the one rule.
globalStyle(`${chartTable} th, ${chartTable} td`, {
  padding: '2px var(--space-2)',
  textAlign: 'right',
  borderBottom: '1px solid var(--border)',
})

globalStyle(`${chartTable} th`, {
  color: 'var(--muted-foreground)',
  fontWeight: 500,
})

// The first column holds the category, so it reads from the left while every number
// beside it lines up on the right.
globalStyle(`${chartTable} th:first-child, ${chartTable} td:first-child`, {
  textAlign: 'left',
})

export const chartNotice = styleVariants({
  plain: [
    { color: 'var(--muted-foreground)', fontSize: '0.85em' },
  ],
  error: [
    { color: 'var(--danger)', fontSize: '0.85em' },
  ],
})
