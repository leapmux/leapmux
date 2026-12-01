import { globalStyle, style } from '@vanilla-extract/css'
import { controlReset } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'
import { CHAT_NAV_INSET, CHAT_PAD_LEFT_VAR } from '../chatChromeVars'

/** Fixed height (px) of the episode header bar above the transcript on fine pointers. */
const EPISODE_HEADER_HEIGHT_PX = 32
/** Taller header height (px) on coarse pointers to fit 30px touch navigation buttons. */
const EPISODE_HEADER_COARSE_HEIGHT_PX = 38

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
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      paddingRight: 'var(--space-3)',
    },
    '(pointer: coarse)': {
      height: `${EPISODE_HEADER_COARSE_HEIGHT_PX}px`,
      minHeight: `${EPISODE_HEADER_COARSE_HEIGHT_PX}px`,
      maxHeight: `${EPISODE_HEADER_COARSE_HEIGHT_PX}px`,
      paddingRight: 'var(--space-3)',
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
    'height': '24px',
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
        height: '30px',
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

/** Hide secondary metadata on narrow viewports when the New since pill is also shown. */
export const metaCompactHidden = style({
  '@media': {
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

export const readPillGroup = style({
  'flexShrink': 0,
  'display': 'inline-flex',
  'alignItems': 'stretch',
  'height': '24px',
  'borderRadius': 'var(--radius-medium)',
  'border': '1px solid var(--primary-border)',
  'backgroundColor': 'var(--primary-subtle)',
  'overflow': 'hidden',
  'boxSizing': 'border-box',
  '@media': {
    '(pointer: coarse)': {
      height: '30px',
    },
  },
})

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

export const stepGroup = style({
  'flexShrink': 0,
  'display': 'inline-flex',
  'alignItems': 'stretch',
  'height': '24px',
  'borderRadius': 'var(--radius-medium)',
  'border': '1px solid var(--border)',
  'backgroundColor': 'var(--background)',
  'overflow': 'hidden',
  'boxSizing': 'border-box',
  '@media': {
    '(pointer: coarse)': {
      height: '30px',
    },
  },
})

export const stepButton = style([
  controlReset,
  {
    'display': 'inline-flex',
    'alignItems': 'center',
    'justifyContent': 'center',
    'width': '24px',
    'height': '100%',
    'boxSizing': 'border-box',
    'color': 'var(--muted-foreground)',
    'cursor': 'pointer',
    'touchAction': 'manipulation',
    'transition': 'color var(--transition-fast), background-color var(--transition-fast)',
    '@media': {
      '(pointer: coarse)': {
        width: '30px',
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

export const stepButtonDivider = style({
  borderLeft: '1px solid var(--border)',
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
