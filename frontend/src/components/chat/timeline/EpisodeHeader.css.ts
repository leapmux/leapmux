import { globalStyle, style } from '@vanilla-extract/css'
import { controlReset } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'
import { CHAT_NAV_INSET, CHAT_PAD_LEFT_VAR } from '../chatChromeVars'
import { OUTLINE_PANEL_MIN_WIDTH_PX } from './outlineModel'

/** Fixed height (px) of the episode header bar above the transcript on fine pointers. */
const EPISODE_HEADER_HEIGHT_PX = 32
/** Taller header height (px) on coarse pointers to fit 28px touch controls while staying slimmer than the TabBar. */
const EPISODE_HEADER_COARSE_HEIGHT_PX = 38
/** Interactive control height (px) inside the header on fine pointers. */
const HEADER_CONTROL_PX = 24
/** Interactive control height (px) inside the header on coarse pointers, matching the mobile TabBar chip. */
const HEADER_CONTROL_COARSE_PX = 28
/** Segment width (px) of each button in the coarse-pointer navigation pill. */
const HEADER_STEP_COARSE_WIDTH_PX = 30

export const header = style({
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'height': `${EPISODE_HEADER_HEIGHT_PX}px`,
  'minHeight': `${EPISODE_HEADER_HEIGHT_PX}px`,
  'maxHeight': `${EPISODE_HEADER_HEIGHT_PX}px`,
  'flexShrink': 0,
  'paddingLeft': `var(${CHAT_PAD_LEFT_VAR}, var(--space-4))`,
  'paddingRight': CHAT_NAV_INSET,
  'borderBottom': '1px solid var(--border)',
  'backgroundColor': 'var(--faint)',
  'fontSize': 'var(--text-8)',
  'color': 'var(--muted-foreground)',
  'boxSizing': 'border-box',
  'userSelect': 'none',
  'containerType': 'inline-size',
  '@container': {
    // Match `outlineIsSheet` (`< OUTLINE_PANEL_MIN_WIDTH_PX`): drop the rail-clearing
    // inset to 12px when the Outline opens as a full-width drop-down sheet instead of a docked panel.
    [`(max-width: ${OUTLINE_PANEL_MIN_WIDTH_PX - 1}px)`]: {
      paddingRight: 'var(--space-3)',
    },
  },
  '@media': {
    '(pointer: coarse)': {
      height: `${EPISODE_HEADER_COARSE_HEIGHT_PX}px`,
      minHeight: `${EPISODE_HEADER_COARSE_HEIGHT_PX}px`,
      maxHeight: `${EPISODE_HEADER_COARSE_HEIGHT_PX}px`,
    },
  },
})

export const toggle = style([
  controlReset,
  {
    'display': 'flex',
    'alignItems': 'center',
    'gap': 'var(--space-2)',
    'flex': '1 1 auto',
    'minWidth': 0,
    'height': `${HEADER_CONTROL_PX}px`,
    'marginLeft': 'calc(-1 * var(--space-2))',
    'paddingInline': 'var(--space-2)',
    'borderRadius': 'var(--radius-medium)',
    'color': 'inherit',
    'fontFamily': 'inherit',
    'fontSize': 'var(--text-7)',
    'lineHeight': 'var(--leading-normal)',
    'textAlign': 'left',
    'cursor': 'pointer',
    'touchAction': 'manipulation',
    'transition': 'color var(--transition-fast)',
    '@media': {
      '(pointer: coarse)': {
        height: `${HEADER_CONTROL_COARSE_PX}px`,
      },
    },
    'selectors': {
      '&:last-child': {
        marginRight: 'calc(-1 * var(--space-2))',
      },
      '&:hover': {
        backgroundImage: 'linear-gradient(var(--hover-veil), var(--hover-veil))',
        color: 'var(--foreground)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
    },
  },
])

export const stateIcon = style({
  flexShrink: 0,
  display: 'inline-flex',
  alignItems: 'center',
})

export const label = style({
  flex: '1 1 auto',
  minWidth: 0,
  color: 'var(--foreground)',
})

export const meta = style({
  flexShrink: 0,
  whiteSpace: 'nowrap',
  fontSize: 'var(--text-8)',
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--muted-foreground)',
})

/** Hide secondary timestamp metadata in narrow panes when both pills are shown. */
export const metaCompactHidden = style({
  '@container': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      display: 'none',
    },
  },
})

export const chevron = style({
  flexShrink: 0,
  display: 'inline-flex',
  alignItems: 'center',
  color: 'var(--muted-foreground)',
  transition: 'color var(--transition-fast)',
})

globalStyle(`${toggle}:hover .${chevron}`, {
  color: 'var(--foreground)',
})

globalStyle(`${toggle}:hover .${meta}`, {
  color: 'var(--foreground)',
  opacity: 0.85,
})

const pillGroupBase = style({
  'flexShrink': 0,
  'display': 'inline-flex',
  'alignItems': 'stretch',
  'height': `${HEADER_CONTROL_PX}px`,
  'borderRadius': 'var(--radius-medium)',
  'overflow': 'hidden',
  'boxSizing': 'border-box',
  '@media': {
    '(pointer: coarse)': {
      height: `${HEADER_CONTROL_COARSE_PX}px`,
    },
  },
})

export const readPillGroup = style([
  pillGroupBase,
  {
    border: '1px solid var(--primary-border)',
    backgroundColor: 'var(--primary-subtle)',
  },
])

export const readPill = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    gap: 'var(--space-1)',
    paddingInline: 'var(--space-2)',
    color: 'var(--primary)',
    fontFamily: 'inherit',
    fontSize: 'var(--text-8)',
    fontWeight: 'var(--font-bold)',
    lineHeight: 'var(--leading-normal)',
    whiteSpace: 'nowrap',
    cursor: 'pointer',
    transition: 'color var(--transition-fast)',
    selectors: {
      '&:hover': {
        color: 'var(--primary-hover)',
        backgroundImage: 'linear-gradient(var(--hover-veil), var(--hover-veil))',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
    },
  },
])

export const readDismiss = style([
  controlReset,
  {
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    paddingInline: 'var(--space-2)',
    borderLeft: '1px solid var(--primary-border)',
    color: 'var(--muted-foreground)',
    cursor: 'pointer',
    transition: 'color var(--transition-fast)',
    selectors: {
      '&:hover': {
        backgroundImage: 'linear-gradient(var(--hover-veil), var(--hover-veil))',
        color: 'var(--foreground)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
    },
  },
])

export const stepGroup = style([
  pillGroupBase,
  {
    border: '1px solid var(--border)',
    backgroundColor: 'var(--background)',
  },
])

export const stepButton = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'justifyContent': 'center',
    'width': `${HEADER_CONTROL_PX}px`,
    'height': '100%',
    'boxSizing': 'border-box',
    'color': 'var(--muted-foreground)',
    'cursor': 'pointer',
    'touchAction': 'manipulation',
    'transition': 'color var(--transition-fast), background-color var(--transition-fast)',
    '@media': {
      '(pointer: coarse)': {
        width: `${HEADER_STEP_COARSE_WIDTH_PX}px`,
      },
    },
    'selectors': {
      '&:hover:not(:disabled)': {
        backgroundImage: 'linear-gradient(var(--hover-veil), var(--hover-veil))',
        color: 'var(--foreground)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
      '&:disabled': {
        opacity: 0.35,
        cursor: 'default',
      },
    },
  },
])

/** Full-opacity 1px separator between pill segments so disabled buttons never dim dividers. */
export const stepDivider = style({
  width: '1px',
  flexShrink: 0,
  backgroundColor: 'var(--border)',
})

export const stepButtonBackActive = style({
  color: 'var(--primary)',
  backgroundColor: 'var(--primary-subtle)',
  selectors: {
    '&:hover:not(:disabled)': {
      color: 'var(--primary-hover)',
    },
  },
})
