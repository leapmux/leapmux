import { style } from '@vanilla-extract/css'
import { fullWidthFieldTrigger } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

const narrow = `(max-width: ${breakpoints.sm - 1}px)`

/** Keeps the scroll bar of the details beside their content. */
const detailsGutter = 'var(--space-2)'

export const layout = style({
  'display': 'grid',
  'gridTemplateColumns': '260px 1fr',
  'gap': 'var(--space-6)',
  'flex': 1,
  'minHeight': 0,
  // Grid items default to min-width: auto (min-content). Phone-band
  // controls and number inputs are wider than the dialog; without this the
  // layout grows past the dialog's right edge instead of shrinking.
  'minWidth': 0,
  '@media': {
    [narrow]: {
      gridTemplateColumns: '1fr',
      // The list sizes to its content; the details fill what is left and scroll.
      // Default align-content:stretch grew BOTH auto rows and left a gap
      // between the menu and short details (the details looked vertically
      // centered in the dialog).
      gridTemplateRows: 'auto 1fr',
      gap: 'var(--space-3)',
    },
  },
})

/**
 * The list column: its own scroll container on desktop.
 *
 * A flex column so the list can claim the height that is left below a search
 * box, however few rows it holds. As a block container the list ended at its
 * last row and the rest of the column was dead space.
 */
export const listColumn = style({
  'display': 'flex',
  'flexDirection': 'column',
  'minHeight': 0,
  'minWidth': 0,
  'overflowY': 'auto',
  '@media': {
    [narrow]: {
      overflowY: 'visible',
      // The menu stands above the details then, and ends where they end.
      paddingRight: detailsGutter,
    },
  },
})

/** The details column: its own scroll container. */
export const detailsColumn = style({
  minHeight: 0,
  minWidth: 0,
  overflowY: 'auto',
  overflowX: 'hidden',
  paddingRight: detailsGutter,
})

/** The muted panel that holds the rows of the list. */
export const list = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'stretch',
  gap: 'var(--space-1)',
  // Clear space around the inset pill rows.
  padding: 'var(--space-2) var(--overlay-inset)',
  backgroundColor: 'var(--muted)',
  borderRadius: 'var(--radius-medium)',
  // Fill the column's remaining height rather than ending at the last row.
  // A list longer than the column still overflows and scrolls, because the
  // default `min-height: auto` refuses to shrink a flex item below its
  // content.
  flex: 1,
})

export const row = style({
  'display': 'flex',
  'alignItems': 'center',
  'justifyContent': 'flex-start',
  'width': '100%',
  'textAlign': 'start',
  'padding': 'var(--space-2) 9px',
  'backgroundColor': 'transparent',
  'color': 'var(--muted-foreground)',
  'border': 'none',
  'borderRadius': 'var(--radius-pill)',
  'fontSize': 'var(--text-chrome)',
  'letterSpacing': 'var(--tracking-chrome)',
  'cursor': 'pointer',
  ':hover': {
    backgroundColor: 'var(--card)',
  },
})

export const rowActive = style({
  backgroundColor: 'var(--card)',
  color: 'var(--foreground)',
  fontWeight: 'var(--font-medium)',
})

/** The menu that stands in the place of the list on a phone, drawn as a form field. */
export const compactTrigger = style([
  fullWidthFieldTrigger,
  {
    marginBottom: 'var(--space-1)',
    gap: 'var(--space-3)',
  },
])

/** Width limits of that menu; surface chrome comes from `popoverMenuClamp`. */
export const compactMenu = style({
  minWidth: '16rem',
  maxWidth: 'min(24rem, calc(100vw - 2rem))',
})
