import { globalStyle, keyframes, style } from '@vanilla-extract/css'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'
import { floatingCardSurface, touchScrollContain } from '~/styles/popover.css'
import { clippedText, controlReset, overlineProperties } from '~/styles/shared.css'
import {
  SLIDE_PANEL_MEDIUM_SHADOW_REACH_PX,
  slideClosedTransform,
  slidePanelTransition,
  slideScrimTransition,
} from '~/styles/slidePanel'
import { breakpoints, iconSize } from '~/styles/tokens'
import { CHAT_NAV_INSET } from '../chatChromeVars'
import { OUTLINE_PANEL_WIDTH_PX } from './outlineModel'

const TOGGLE_PX = 20
const SHEET_TOGGLE_PX = 36
const BOTTOM_OVERLAY_CLEARANCE_PX = 56
const NESTED_INDENT = `calc(var(--space-1) + ${TOGGLE_PX}px + var(--space-1) + var(--space-1))`
const TREE_GUIDE_LEFT = `calc(var(--space-1) + ${TOGGLE_PX / 2}px)`

const panelEnter = keyframes({
  from: {
    opacity: 0,
    transform: 'translateY(-4px)',
  },
  to: {
    opacity: 1,
    transform: 'translateY(0)',
  },
})

const base = style([
  floatingCardSurface,
  {
    position: 'absolute',
    zIndex: 15,
    display: 'flex',
    flexDirection: 'column',
    gap: 'var(--space-2)',
    touchAction: 'pan-y',
    boxSizing: 'border-box',
    overflow: 'hidden',
    selectors: {
      '&:focus': {
        outline: 'none',
      },
    },
  },
])

export const sheetScrim = style({
  'position': 'absolute',
  'inset': 0,
  'zIndex': 14,
  'backgroundColor': 'var(--scrim)',
  'opacity': 1,
  'pointerEvents': 'auto',
  'transition': slideScrimTransition(),
  'selectors': {
    '&[data-outline-open="false"]': {
      opacity: 0,
      pointerEvents: 'none',
    },
  },
  '@media': {
    '(prefers-reduced-motion: reduce)': {
      transition: 'none',
    },
  },
})

export const panel = style([
  base,
  {
    'top': 'var(--space-2)',
    'right': CHAT_NAV_INSET,
    'width': `min(${OUTLINE_PANEL_WIDTH_PX}px, calc(100% - ${CHAT_NAV_INSET} - var(--space-3)))`,
    'maxHeight': `calc(100% - var(--space-2) - ${BOTTOM_OVERLAY_CLEARANCE_PX}px)`,
    '@media': {
      '(prefers-reduced-motion: no-preference)': {
        animation: `${panelEnter} ${DESIGN_TOKENS.motion.overlayMs}ms ${DESIGN_TOKENS.motion.easingFast}`,
      },
    },
  },
])

export const sheet = style([
  base,
  {
    'top': 0,
    'left': 0,
    'right': 0,
    'width': '100%',
    'maxHeight': 'min(65dvh, 75%)',
    'paddingBottom': 0,
    'borderInline': 'none',
    'borderTop': 'none',
    'borderTopLeftRadius': 0,
    'borderTopRightRadius': 0,
    'transform': 'none',
    'transition': slidePanelTransition(),
    'selectors': {
      '&[data-outline-open="false"]': {
        transform: slideClosedTransform('top', SLIDE_PANEL_MEDIUM_SHADOW_REACH_PX),
      },
    },
    '@media': {
      '(prefers-reduced-motion: reduce)': {
        transition: 'none',
      },
    },
  },
])

export const header = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexShrink: 0,
})

export const headerHeading = style({
  display: 'flex',
  alignItems: 'baseline',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const title = style({
  ...overlineProperties,
})

export const filterCount = style({
  flexShrink: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
})

export const controls = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  flexShrink: 0,
})

export const filterInput = style({
  'width': '100%',
  'boxSizing': 'border-box',
  'paddingBlock': 'var(--space-1)',
  'paddingInline': 'var(--space-2)',
  'borderRadius': 'var(--radius-medium)',
  'border': '1px solid var(--input)',
  'backgroundColor': 'var(--background)',
  'color': 'var(--foreground)',
  'fontSize': 'var(--text-7)',
  'margin': 0,
  'transition': 'border-color var(--transition-fast), box-shadow var(--transition-fast)',
  'selectors': {
    '&:focus-visible': {
      borderColor: 'var(--ring)',
      outline: 'none',
    },
  },
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      // Prevents iOS Safari auto-zoom on focus; matches ~/styles/global.css.ts.
      fontSize: '16px',
    },
  },
})

export const list = style([
  touchScrollContain,
  {
    flex: '1 1 auto',
    minHeight: 0,
    overflowY: 'auto',
    display: 'flex',
    flexDirection: 'column',
    gap: 'var(--space-1)',
    paddingBottom: 'var(--space-1)',
  },
])

export const episodeRow = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-1)',
  paddingInline: 'var(--space-1)',
  borderRadius: 'var(--radius-pill)',
  contentVisibility: 'auto',
  containIntrinsicSize: 'auto 44px',
})

export const episodeRowCurrent = style({
  backgroundColor: 'var(--accent)',
})

export const episodeToggle = style([
  controlReset,
  {
    flexShrink: 0,
    display: 'inline-flex',
    alignItems: 'center',
    justifyContent: 'center',
    width: `${TOGGLE_PX}px`,
    height: `${TOGGLE_PX}px`,
    marginTop: 'var(--space-1)',
    borderRadius: 'var(--radius-small)',
    color: 'var(--muted-foreground)',
    cursor: 'pointer',
    transition: 'color var(--transition-fast)',
    selectors: {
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

export const episodeButton = style([
  controlReset,
  {
    flex: '1 1 auto',
    minWidth: 0,
    overflow: 'hidden',
    display: 'flex',
    flexDirection: 'column',
    alignItems: 'stretch',
    gap: '0',
    paddingBlock: 'var(--space-1)',
    paddingInline: 'var(--space-1)',
    borderRadius: 'var(--radius-pill)',
    color: 'var(--foreground)',
    fontFamily: 'inherit',
    fontSize: 'var(--text-chrome)',
    letterSpacing: 'var(--tracking-chrome)',
    fontWeight: 'var(--font-normal)',
    lineHeight: 'var(--leading-normal)',
    textAlign: 'left',
    cursor: 'pointer',
    selectors: {
      '&:hover': {
        backgroundImage: 'linear-gradient(var(--hover-veil), var(--hover-veil))',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
    },
  },
])

export const episodeTitleLine = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  width: '100%',
  minWidth: 0,
})

export const rowIcon = style({
  flexShrink: 0,
  display: 'inline-flex',
  alignItems: 'center',
})

export const episodeLabel = style({
  flex: '1 1 auto',
  minWidth: 0,
  fontWeight: 'var(--font-normal)',
})

export const episodeMeta = style([
  clippedText,
  {
    width: '100%',
    boxSizing: 'border-box',
    paddingLeft: `calc(${iconSize.xs}px + var(--space-2))`,
    fontSize: 'var(--text-8)',
    color: 'var(--muted-foreground)',
    fontVariantNumeric: 'tabular-nums',
  },
])

globalStyle(`${episodeRowCurrent} .${episodeMeta}`, {
  color: 'var(--accent-foreground)',
  opacity: 0.78,
})

globalStyle(`${episodeButton}:hover .${episodeMeta}`, {
  color: 'var(--foreground)',
  opacity: 0.85,
})

export const entryItem = style({
  contentVisibility: 'auto',
  containIntrinsicSize: 'auto 28px',
})

export const entryItemNested = style({
  position: 'relative',
  selectors: {
    '&::before': {
      content: '""',
      position: 'absolute',
      left: TREE_GUIDE_LEFT,
      top: 0,
      bottom: 0,
      width: '1px',
      backgroundColor: 'var(--border)',
      pointerEvents: 'none',
    },
  },
})

export const entryButton = style([
  controlReset,
  {
    width: '100%',
    boxSizing: 'border-box',
    display: 'flex',
    alignItems: 'center',
    gap: 'var(--space-2)',
    paddingBlock: 'var(--space-1)',
    paddingInline: 'var(--space-2)',
    paddingLeft: NESTED_INDENT,
    borderRadius: 'var(--radius-pill)',
    color: 'var(--foreground)',
    fontFamily: 'inherit',
    fontSize: 'var(--text-chrome)',
    letterSpacing: 'var(--tracking-chrome)',
    fontWeight: 'var(--font-normal)',
    lineHeight: 'var(--leading-normal)',
    textAlign: 'left',
    cursor: 'pointer',
    selectors: {
      '&:hover': {
        backgroundImage: 'linear-gradient(var(--hover-veil), var(--hover-veil))',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '-2px',
      },
    },
  },
])

export const entryButtonFlat = style({
  paddingLeft: 'var(--space-2)',
})

export const entryTime = style({
  marginLeft: 'auto',
  flexShrink: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
})

globalStyle(`${entryButton}:hover .${entryTime}`, {
  color: 'var(--foreground)',
  opacity: 0.85,
})

export const entryLabel = style({
  flex: '1 1 auto',
  minWidth: 0,
})

export const dayHeader = style({
  ...overlineProperties,
  marginTop: 'var(--space-1)',
  paddingTop: 'var(--space-1)',
  paddingInline: 'var(--space-2)',
  borderTop: '1px solid var(--border)',
  contentVisibility: 'auto',
  containIntrinsicSize: 'auto 24px',
  selectors: {
    '&:first-child': {
      borderTop: 'none',
      marginTop: 0,
      paddingTop: 0,
    },
  },
})

export const sinceRow = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  paddingBlock: 'var(--space-1)',
  paddingInline: 'var(--space-2)',
  fontSize: 'var(--text-8)',
  color: 'var(--primary)',
  fontWeight: 'var(--font-bold)',
})

export const sinceLine = style({
  flex: '1 1 auto',
  height: '1px',
  backgroundColor: 'var(--primary)',
  opacity: 0.4,
})

export const emptyState = style({
  padding: 'var(--space-4)',
  textAlign: 'center',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
})

// Touch-friendly targets and bottom breathing room in mobile drop-down sheet layout.
globalStyle(`${sheet} .${list}`, {
  paddingBottom: 'var(--space-2)',
})

globalStyle(`${sheet} .${episodeToggle}`, {
  width: `${SHEET_TOGGLE_PX}px`,
  height: `${SHEET_TOGGLE_PX}px`,
  marginTop: 0,
  // Keep the 36px touch target anchored to the top of the row while aligning
  // the chevron vertically with the first line of `episodeButton`
  // (`paddingTop: var(--space-1)` + half of `var(--text-7) * var(--leading-normal)`).
  alignItems: 'flex-start',
  paddingTop: `calc(var(--space-1) + (var(--text-7) * var(--leading-normal) - ${iconSize.xs}px) / 2)`,
  boxSizing: 'border-box',
})

globalStyle(`${sheet} .${entryItemNested}::before`, {
  left: `calc(var(--space-1) + ${SHEET_TOGGLE_PX / 2}px)`,
})

globalStyle(`${sheet} .${entryButton}:not(.${entryButtonFlat})`, {
  paddingLeft: `calc(var(--space-1) + ${SHEET_TOGGLE_PX}px + var(--space-1) + var(--space-1))`,
})

globalStyle(`${sheet} .${episodeButton}`, {
  minHeight: '44px',
})

globalStyle(`${sheet} .${entryButton}`, {
  minHeight: '44px',
})
