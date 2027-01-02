import { style } from '@vanilla-extract/css'
import { controlReset } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

const narrow = `(max-width: ${breakpoints.sm - 1}px)`

/** A row has a title, a mark, and a menu side by side. */
export const dialog = style({ width: 'min(46rem, 90vw)' })

export const body = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

export const sources = style({
  'display': 'grid',
  'gridTemplateColumns': 'repeat(2, minmax(0, 14rem))',
  'gap': 'var(--space-3)',
  '@media': {
    [narrow]: { gridTemplateColumns: 'repeat(2, minmax(0, 1fr))' },
  },
})

export const group = style({
  display: 'flex',
  flexDirection: 'column',
  minWidth: 0,
  margin: 0,
  padding: 0,
  listStyle: 'none',
})

export const row = style({
  'display': 'grid',
  'gridTemplateColumns': 'auto minmax(0, 1fr) auto minmax(0, 11rem)',
  'alignItems': 'center',
  'columnGap': 'var(--space-3)',
  'rowGap': 'var(--space-1)',
  'padding': 'var(--space-2) 0',
  'borderTop': '1px solid var(--border)',
  'fontSize': 'var(--text-7)',
  '@container': { [narrow]: { gridTemplateColumns: 'auto minmax(0, 1fr) auto' } },
  '@media': {
    [narrow]: { gridTemplateColumns: 'auto minmax(0, 1fr) auto' },
  },
})

export const groupRow = style({
  borderTop: 'none',
})

export const unusable = style({
  opacity: 0.6,
})

export const selection = style({
  display: 'grid',
  gridColumn: '1 / 3',
  gridTemplateColumns: 'subgrid',
  minWidth: 0,
})

export const firstLine = style({
  display: 'flex',
  alignItems: 'center',
  height: '1lh',
})

export const main = style({
  minWidth: 0,
})

export const name = style({
  fontWeight: 'var(--font-bold)',
})

/** The title of an item. A click shows its text. */
export const title = style([controlReset, {
  maxWidth: '100%',
  cursor: 'pointer',
  fontWeight: 'var(--font-semibold)',
  overflowWrap: 'anywhere',
  borderRadius: 'var(--radius-small)',
  selectors: {
    '&:hover': { textDecoration: 'underline' },
    '&:focus-visible': { outline: '2px solid var(--ring)' },
  },
}])

export const plainTitle = style({
  fontWeight: 'var(--font-semibold)',
  overflowWrap: 'anywhere',
})

export const level = style({
  '@container': { [narrow]: { gridColumn: '2 / -1' } },
  '@media': {
    // The level stands below the title on a phone.
    [narrow]: { gridColumn: '2 / -1' },
  },
})

/** What an open row shows, over its whole width. */
export const details = style({
  gridColumn: '1 / -1',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})
