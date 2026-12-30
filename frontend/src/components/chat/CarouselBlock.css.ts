import { globalStyle, style } from '@vanilla-extract/css'
import { MAX_RICH_BLOCK_HEIGHT_PX } from '~/components/chat/richMarkdownCard.css'
import { hideNativeScrollbar } from '~/styles/scrollbar'
import { controlReset, overlineProperties } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

export const counter = style({
  ...overlineProperties,
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
  userSelect: 'none',
})

export const dots = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const dot = style([
  controlReset,
  {
    boxSizing: 'border-box',
    width: '8px',
    height: '8px',
    borderRadius: 'var(--radius-full)',
    backgroundColor: 'var(--border)',
    cursor: 'pointer',
    transition: 'background-color var(--transition), transform var(--transition)',
    selectors: {
      '&:hover': {
        backgroundColor: 'var(--muted-foreground)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '2px',
      },
    },
  },
])

export const dotActive = style({
  backgroundColor: 'var(--primary)',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--primary)',
    },
  },
})

export const track = style({
  display: 'flex',
  overflowX: 'auto',
  overflowY: 'hidden',
  scrollSnapType: 'x mandatory',
  // The carousel owns horizontal swipes, including at the ends of the deck.
  // Leave vertical scrolling and pinch zoom to the browser.
  touchAction: 'pan-y pinch-zoom',
  overscrollBehaviorX: 'contain',
  scrollbarWidth: 'none',
})

hideNativeScrollbar(track)

export const slide = style({
  flex: '0 0 100%',
  width: '100%',
  minWidth: 0,
  maxHeight: `${MAX_RICH_BLOCK_HEIGHT_PX}px`,
  overflowY: 'auto',
  scrollSnapAlign: 'start',
  scrollSnapStop: 'always',
  boxSizing: 'border-box',
  selectors: {
    '&[inert]': {
      userSelect: 'none',
    },
  },
})

export const slideCollapsed = style({
  height: 0,
  maxHeight: 0,
  overflow: 'hidden',
  padding: 0,
})

export const slideInner = style({
  width: '100%',
  padding: 0,
  margin: 0,
  border: 0,
  boxSizing: 'border-box',
})

export const slideBody = style({
  padding: 'var(--space-3)',
  boxSizing: 'border-box',
})

globalStyle(`${slideBody} > :first-child`, {
  marginTop: 0,
})

globalStyle(`${slideBody} > :first-child > :first-child`, {
  marginTop: 0,
})

globalStyle(`${slideBody} > :last-child`, {
  marginBottom: 0,
})

globalStyle(`${slideBody} > :last-child > :last-child`, {
  marginBottom: 0,
})

export const expandedContainer = style({
  display: 'flex',
  flexDirection: 'column',
  flex: 1,
  minHeight: 0,
  minWidth: 0,
})

globalStyle(`${expandedContainer} > ${track}`, {
  flex: 1,
  minHeight: 0,
})

globalStyle(`${expandedContainer} > ${track} > ${slide}`, {
  maxHeight: 'none',
  overscrollBehaviorY: 'contain',
})

globalStyle(`${expandedContainer} ${slideBody}`, {
  padding: 'var(--space-4)',
})

export const dialogNavigation = style({
  display: 'flex',
  flexWrap: 'wrap',
  maxWidth: '100%',
  alignItems: 'center',
  gap: 'var(--space-2)',
  outline: 'none',
})

globalStyle(`${dialogNavigation} ${dots}`, {
  '@media': {
    '(max-width: 380px)': { gap: 'calc(var(--space-1) / 2)' },
  },
})

export const searchBar = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
  padding: 'var(--space-2) var(--space-3)',
  backgroundColor: 'var(--card)',
  borderBottom: '1px solid var(--border)',
})

export const searchInput = style({
  'flex': 1,
  'minWidth': 0,
  'padding': 'var(--space-1) var(--space-2)',
  'border': '1px solid var(--border)',
  'borderRadius': 'var(--radius-medium)',
  'backgroundColor': 'var(--background)',
  'color': 'var(--foreground)',
  'fontSize': 'var(--text-7)',
  'lineHeight': 1.4,
  'boxSizing': 'border-box',
  '@media': {
    [`(max-width: ${breakpoints.sm - 1}px)`]: {
      // Match the mobile 16px floor in `~/styles/global.css.ts` so class specificity
      // does not drop `<input>` below 16px and trigger iOS Safari auto-zoom.
      fontSize: '16px',
    },
  },
  'selectors': {
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
  },
})

export const searchCount = style({
  ...overlineProperties,
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
  flexShrink: 0,
})
