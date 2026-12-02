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
  gap: 'var(--space-3)',
  minHeight: 0,
})

export const searchBar = style({
  position: 'sticky',
  top: 0,
  zIndex: 1,
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
  paddingBlock: 'var(--space-2)',
  backgroundColor: 'var(--card)',
  borderBottom: '1px solid var(--border)',
})

export const searchField = style({
  position: 'relative',
  display: 'flex',
  alignItems: 'center',
  flex: 1,
  minWidth: 0,
})

export const searchIcon = style({
  position: 'absolute',
  insetInlineStart: 'var(--space-2)',
  color: 'var(--muted-foreground)',
  pointerEvents: 'none',
  display: 'inline-flex',
  alignItems: 'center',
})

export const searchInput = style({
  'width': '100%',
  'paddingBlock': 'var(--space-1)',
  'paddingInlineStart': 'calc(var(--space-2) * 2 + 14px)',
  'paddingInlineEnd': 'var(--space-2)',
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

export const expandedList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

export const expandedSlideCard = style({
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  overflow: 'hidden',
})

export const expandedSlideHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--muted)',
})

export const expandedSlideTitle = style({
  ...overlineProperties,
  fontVariantNumeric: 'tabular-nums',
})

export const goToSlideButton = style({
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  color: 'var(--foreground)',
  padding: 'var(--space-1) var(--space-2)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.2,
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--accent)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
  },
})

export const emptySearchState = style({
  padding: 'var(--space-6)',
  textAlign: 'center',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-7)',
})
