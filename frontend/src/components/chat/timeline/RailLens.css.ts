import { style } from '@vanilla-extract/css'
import { floatingCardSurface } from '~/styles/popover.css'

/** Custom property carrying the measured rail height to cap the lens inside the rail limits. */
export const LENS_RAIL_HEIGHT_VAR = '--chat-rail-lens-height'

const LENS_MAX_HEIGHT_PX = 280
const LENS_MAX_WIDTH_PX = 300
const LENS_MIN_WIDTH_PX = 220

export const lensLane = style({
  position: 'absolute',
  right: '100%',
  marginRight: 'var(--space-2)',
  width: 'max-content',
  display: 'flex',
  flexDirection: 'column',
  zIndex: 20,
  pointerEvents: 'none',
})

export const lensLaneAtBottom = style({
  flexDirection: 'column-reverse',
})

export const lensCard = style([
  floatingCardSurface,
  {
    marginBlock: 'auto',
    flexShrink: 0,
    minWidth: `${LENS_MIN_WIDTH_PX}px`,
    maxWidth: `${LENS_MAX_WIDTH_PX}px`,
    maxHeight: `min(${LENS_MAX_HEIGHT_PX}px, var(${LENS_RAIL_HEIGHT_VAR}, ${LENS_MAX_HEIGHT_PX}px))`,
    overflow: 'hidden',
    display: 'flex',
    flexDirection: 'column',
    gap: 'var(--space-1)',
    fontSize: 'var(--text-8)',
    pointerEvents: 'none',
    userSelect: 'none',
  },
])

export const lensCardInteractive = style({
  pointerEvents: 'auto',
  cursor: 'default',
})

export const dayHeader = style({
  fontSize: 'var(--text-8)',
  fontWeight: 600,
  color: 'var(--muted-foreground)',
  paddingTop: 'var(--space-1)',
  paddingInline: 'var(--space-1)',
  borderTop: '1px solid var(--border)',
  selectors: {
    '&:first-child': {
      borderTop: 'none',
      paddingTop: 0,
    },
  },
})

export const row = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  paddingBlock: '2px',
  paddingInline: 'var(--space-1)',
  borderRadius: 'var(--radius-small)',
  color: 'var(--muted-foreground)',
})

export const rowInteractive = style({
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--secondary)',
      color: 'var(--foreground)',
    },
  },
})

export const rowCurrent = style({
  backgroundColor: 'var(--accent)',
  color: 'var(--foreground)',
  fontWeight: 500,
})

export const rowIcon = style({
  flexShrink: 0,
  display: 'inline-flex',
  alignItems: 'center',
  marginTop: '2px',
})

export const rowTime = style({
  flexShrink: 0,
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--muted-foreground)',
  whiteSpace: 'nowrap',
})

export const rowLabel = style({
  flex: '1 1 auto',
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  display: '-webkit-box',
  WebkitBoxOrient: 'vertical',
  WebkitLineClamp: 1,
  overflowWrap: 'anywhere',
})

export const rowLabelCurrent = style({
  WebkitLineClamp: 2,
})

export const hint = style({
  marginTop: 'var(--space-1)',
  paddingTop: 'var(--space-1)',
  paddingInline: 'var(--space-1)',
  borderTop: '1px solid var(--border)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})
