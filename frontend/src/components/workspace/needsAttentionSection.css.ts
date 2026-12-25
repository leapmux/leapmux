import { globalStyle, style } from '@vanilla-extract/css'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { clippedText } from '~/styles/shared.css'
import { SLIDE_PANEL_DURATION_MS, SLIDE_PANEL_EASING, slidePanelTransition } from '~/styles/slidePanel'
import { sidebarActionRight, sidebarRowInsetRight } from '~/styles/tokens'

const titleLineHeight = '18px'

export const panel = style({
  'position': 'relative',
  'flexShrink': 0,
  'overflow': 'clip',
  'transition': `height ${SLIDE_PANEL_DURATION_MS}ms ${SLIDE_PANEL_EASING}`,
  '::after': {
    content: '""',
    position: 'absolute',
    insetInline: 0,
    bottom: 0,
    height: '1px',
    backgroundColor: 'var(--border)',
    pointerEvents: 'none',
  },
  '@media': {
    '(prefers-reduced-motion: reduce)': { transition: 'none' },
  },
})

export const viewport = style({
  'height': '100%',
  'overflowY': 'auto',
  'overscrollBehavior': 'contain',
  'transform': 'translateY(calc(-1 * var(--space-4)))',
  'transition': slidePanelTransition(),
  'selectors': {
    '&[data-open="true"]': { transform: 'none' },
  },
  '@media': {
    '(prefers-reduced-motion: reduce)': { transition: 'none' },
  },
})

const rowGap = '1px'
export const list = style({
  position: 'relative',
  isolation: 'isolate',
  display: 'flex',
  flexDirection: 'column',
  gap: rowGap,
  padding: `var(--space-1) ${sidebarRowInsetRight} var(--space-1) var(--overlay-inset)`,
})

export const row = style({
  'position': 'relative',
  'display': 'flex',
  // The answers of a request stand in a line of their own.
  'flexWrap': 'wrap',
  'alignItems': 'flex-start',
  'backgroundColor': 'var(--card)',
  'borderRadius': 'var(--radius-pill)',
  'selectors': {
    // A divider between two entries, in the gap of the list.
    '& + &::before': {
      content: '""',
      position: 'absolute',
      insetInline: 0,
      top: '-1px',
      height: rowGap,
      backgroundColor: 'var(--border)',
      pointerEvents: 'none',
    },
  },
  '@media': {
    '(hover: hover)': {
      selectors: {
        '&:hover': { backgroundColor: 'var(--sidebar-hover)' },
      },
    },
  },
})

export const request = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  flexBasis: '100%',
  minWidth: 0,
  // The left edge of the icon, and the right edge of the age.
  padding: '0 var(--space-1) var(--space-2)',
})

export const subject = style({
  display: '-webkit-box',
  WebkitBoxOrient: 'vertical',
  WebkitLineClamp: 2,
  overflow: 'hidden',
  overflowWrap: 'anywhere',
  whiteSpace: 'pre-wrap',
  padding: '2px var(--space-1)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--muted)',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.45,
})

globalStyle(`${row}:hover ${subject}`, {
  '@media': {
    // The colour of the box would be the one of the hovered row.
    '(hover: hover)': { backgroundColor: 'var(--sidebar-selected)' },
  },
})

export const actions = style([actionsFooter, {
  alignItems: 'center',
  gap: 'var(--space-1)',
}])

export const action = style({
  'padding': '1px var(--space-2)',
  'minHeight': '24px',
  'fontSize': 'var(--text-8)',
  'whiteSpace': 'nowrap',
  '@media': {
    '(pointer: coarse)': { minHeight: '36px' },
  },
})

/** A button and the menu of its other forms read as one button. */
export const split = style({ display: 'inline-flex', flexShrink: 0 })
/** The snooze is no answer, so it stands at the other end of the row. */
export const splitStart = style([split, { marginInlineEnd: 'auto' }])
/** A button that shows an icon and no words. */
export const iconAction = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  paddingInline: 'var(--space-1)',
  minWidth: '28px',
})
export const splitLabel = style({
  borderStartEndRadius: 0,
  borderEndEndRadius: 0,
})
export const splitChevron = style({
  borderStartStartRadius: 0,
  borderEndStartRadius: 0,
  paddingInline: 'var(--space-1)',
  selectors: {
    // The border of an outlined label already divides the two parts. A filled button has none.
    '&.outline': { borderInlineStart: 'none' },
    '&:not(.outline)': { borderInlineStart: '1px solid color-mix(in srgb, var(--primary-foreground) 35%, transparent)' },
  },
})

export const open = style({
  'display': 'grid',
  'flex': 1,
  'width': '100%',
  'gridTemplateColumns': 'auto minmax(0, 1fr)',
  // The dismiss button extends into the padding without separating the two lines.
  'gridTemplateRows': `${titleLineHeight} auto`,
  'gap': '0 var(--space-1)',
  'fontWeight': 'var(--font-normal)',
  'padding': `var(--space-1) ${sidebarActionRight} var(--space-1) var(--space-1)`,
  'margin': 0,
  'borderRadius': 'var(--radius-pill)',
  'cursor': 'pointer',
  'minWidth': 0,
  'textAlign': 'left',
  'background': 'transparent',
  'border': 'none',
  'color': 'var(--sidebar-text)',
  'selectors': {
    '&:focus-visible': {
      outline: '2px solid var(--sidebar-focus)',
      outlineOffset: '-2px',
    },
  },
  '@media': {
    '(pointer: coarse)': { paddingTop: 'var(--space-2)' },
  },
})

export const symbol = style({
  gridColumn: 1,
  gridRow: 1,
  alignSelf: 'center',
  display: 'flex',
})

export const title = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  gridColumn: 2,
  gridRow: 1,
  fontSize: 'var(--text-chrome)',
  letterSpacing: 'var(--tracking-chrome)',
  lineHeight: titleLineHeight,
  fontWeight: 'var(--font-medium)',
})

export const age = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
  marginLeft: 'auto',
  fontSize: 'var(--text-section-header)',
  color: 'var(--sidebar-meta)',
  fontWeight: 'var(--font-normal)',
})

export const label = clippedText
export const reason = style([
  clippedText,
  { flexShrink: 0, maxWidth: '60%' },
])
export const subtitle = style({
  display: 'flex',
  gap: 'var(--space-1)',
  // Only the title stands beside the icon. Everything below it starts at the edge of the icon.
  gridColumn: '1 / -1',
  gridRow: 2,
  fontSize: 'var(--text-8)',
  lineHeight: '16px',
  color: 'var(--sidebar-meta)',
})

for (const [tier, color] of Object.entries({ action: 'var(--warning-text)', error: 'var(--danger-text)', ready: 'var(--success-text)' })) {
  globalStyle(`${row}[data-tier="${tier}"] ${symbol}, ${row}[data-tier="${tier}"] ${reason}`, { color })
}

export const dismissAction = style({
  'display': 'flex',
  'marginRight': sidebarActionRight,
  'marginTop': `calc(var(--space-1) + (${titleLineHeight} - 24px) / 2)`,
  '@media': {
    '(pointer: coarse)': { marginTop: `calc(var(--space-2) + (${titleLineHeight} - 32px) / 2)` },
  },
})

globalStyle(`${dismissAction} button`, {
  '@media': {
    '(pointer: coarse)': { width: '32px', height: '32px' },
  },
})

export const footer = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
})
// Exits remain visible without contributing to the new panel height.
globalStyle(`${list} > [inert]`, {
  position: 'absolute',
  left: 'var(--overlay-inset)',
  right: sidebarRowInsetRight,
  top: 0,
  pointerEvents: 'none',
})
globalStyle(`${footer}[inert]`, {
  top: `calc(100% - var(--space-1) + ${rowGap})`,
})

export const showMoreButton = style([
  clippedText,
  {
    'borderRadius': 'var(--radius-pill)',
    'border': 'none',
    'background': 'transparent',
    'color': 'var(--sidebar-meta)',
    'fontSize': 'var(--text-8)',
    'padding': 'var(--space-1)',
    'minHeight': '26px',
    'cursor': 'pointer',
    ':hover': { backgroundColor: 'var(--sidebar-hover)' },
    '@media': {
      '(pointer: coarse)': { minHeight: '36px' },
    },
  },
])

export const bell = style({
  'paddingInline': 'var(--space-1)',
  'minWidth': '24px',
  'height': '24px',
  'gap': 'var(--space-1)',
  'fontSize': 'var(--text-8)',
  '@media': {
    '(pointer: coarse)': { minWidth: '32px', height: '32px' },
  },
})
globalStyle(`${bell} svg`, { color: 'var(--warning-text)' })
