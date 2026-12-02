import { globalStyle, style } from '@vanilla-extract/css'
import { overlineProperties } from '~/styles/shared.css'

export const card = style({
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  marginBlock: 'var(--space-3)',
  overflow: 'hidden',
})

export const header = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  minHeight: '36px',
  padding: 'var(--space-1) var(--space-2)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  boxSizing: 'border-box',
})

export const headerLeft = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const headerRight = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})

export const counter = style({
  ...overlineProperties,
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
  userSelect: 'none',
})

export const dots = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const dot = style({
  all: 'unset',
  boxSizing: 'border-box',
  width: '8px',
  height: '8px',
  borderRadius: '9999px',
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
})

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
  selectors: {
    '&::-webkit-scrollbar': {
      display: 'none',
    },
  },
})

export const slide = style({
  flex: '0 0 100%',
  width: '100%',
  minWidth: 0,
  maxHeight: '480px',
  overflowY: 'auto',
  scrollSnapAlign: 'start',
  scrollSnapStop: 'always',
  boxSizing: 'border-box',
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
  width: '100%',
  paddingBlock: 'var(--space-1)',
  paddingInlineStart: 'calc(var(--space-2) * 2 + 14px)',
  paddingInlineEnd: 'var(--space-2)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--background)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-7)',
  lineHeight: 1.4,
  boxSizing: 'border-box',
  selectors: {
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
  },
})

export const searchCount = style({
  ...overlineProperties,
  color: 'var(--muted-foreground)',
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
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
})

export const goToSlideButton = style({
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-small)',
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

export const expandedSlideBody = style({
  padding: 'var(--space-3)',
  boxSizing: 'border-box',
})

globalStyle(`${expandedSlideBody} > :first-child`, {
  marginTop: 0,
})

globalStyle(`${expandedSlideBody} > :first-child > :first-child`, {
  marginTop: 0,
})

globalStyle(`${expandedSlideBody} > :last-child`, {
  marginBottom: 0,
})

globalStyle(`${expandedSlideBody} > :last-child > :last-child`, {
  marginBottom: 0,
})

export const emptySearchState = style({
  padding: 'var(--space-6)',
  textAlign: 'center',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-7)',
})
