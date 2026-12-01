import { globalStyle, keyframes, style } from '@vanilla-extract/css'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { floatingCardSurface } from '~/styles/popover.css'
import { overlineProperties } from '~/styles/shared.css'
import { CHAT_NAV_RAIL_GAP } from '../chatChromeVars'

/** Custom property carrying the measured rail height to cap the lens inside the rail limits. */
export const LENS_RAIL_HEIGHT_VAR = '--chat-rail-lens-height'

const LENS_MAX_HEIGHT_PX = 280
const LENS_MAX_WIDTH_PX = 300
const LENS_MIN_WIDTH_PX = 220

const lensEnter = keyframes({
  from: {
    opacity: 0,
    transform: 'translateX(4px)',
  },
  to: {
    opacity: 1,
    transform: 'translateX(0)',
  },
})

export const lensLane = style({
  position: 'absolute',
  right: '100%',
  marginRight: CHAT_NAV_RAIL_GAP,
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
    'marginBlock': 'auto',
    'flexShrink': 0,
    'minWidth': `${LENS_MIN_WIDTH_PX}px`,
    'maxWidth': `${LENS_MAX_WIDTH_PX}px`,
    'maxHeight': `min(${LENS_MAX_HEIGHT_PX}px, var(${LENS_RAIL_HEIGHT_VAR}, ${LENS_MAX_HEIGHT_PX}px))`,
    'padding': 'var(--space-1)',
    'overflow': 'hidden',
    'display': 'flex',
    'flexDirection': 'column',
    'gap': 0,
    'fontSize': 'var(--text-7)',
    'pointerEvents': 'none',
    'userSelect': 'none',
    '@media': {
      '(prefers-reduced-motion: no-preference)': {
        animation: `${lensEnter} ${DESIGN_TOKENS.motion.overlayMs}ms ${DESIGN_TOKENS.motion.easingFast}`,
      },
    },
  },
])

export const lensCardInteractive = style({
  pointerEvents: 'auto',
  cursor: 'default',
})

export const dayHeader = style({
  ...overlineProperties,
  paddingTop: 'var(--space-1)',
  paddingInline: 'var(--space-2)',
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
  paddingBlock: 'var(--space-1)',
  paddingInline: 'var(--space-2)',
  borderRadius: 'var(--radius-medium)',
  color: 'var(--foreground)',
  fontWeight: 'var(--font-normal)',
  transition: 'background-color var(--transition-fast), color var(--transition-fast)',
})

export const rowMuted = style({
  color: 'var(--muted-foreground)',
})

export const rowCurrent = style({
  backgroundColor: 'var(--accent)',
  color: 'var(--accent-foreground)',
  boxShadow: 'inset 2px 0 0 var(--primary)',
})

export const rowInteractive = style({
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundImage: 'linear-gradient(var(--hover-veil), var(--hover-veil))',
    },
  },
})

export const rowIcon = style({
  flexShrink: 0,
  display: 'inline-flex',
  alignItems: 'center',
  marginTop: '3px',
})

export const rowTime = style({
  marginLeft: 'auto',
  flexShrink: 0,
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-normal)',
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--muted-foreground)',
  whiteSpace: 'nowrap',
  paddingTop: '1px',
})

globalStyle(`${rowInteractive}:hover .${rowTime}`, {
  color: 'var(--foreground)',
  opacity: 0.85,
})

globalStyle(`${rowCurrent} .${rowTime}`, {
  color: 'var(--accent-foreground)',
  opacity: 0.82,
})

export const rowLabel = style({
  flex: '1 1 auto',
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const rowLabelCurrent = style({
  whiteSpace: 'normal',
  display: '-webkit-box',
  WebkitBoxOrient: 'vertical',
  WebkitLineClamp: 2,
  overflowWrap: 'anywhere',
})

export const hint = style({
  marginTop: 'var(--space-1)',
  marginInline: 'calc(-1 * var(--space-1))',
  marginBottom: 'calc(-1 * var(--space-1))',
  paddingBlock: 'var(--space-1)',
  paddingInline: 'var(--space-3)',
  borderTop: '1px solid var(--border)',
  backgroundColor: 'var(--faint)',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})
