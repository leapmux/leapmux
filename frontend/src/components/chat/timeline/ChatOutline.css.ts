import { style } from '@vanilla-extract/css'
import { floatingCardSurface, touchScrollContain } from '~/styles/popover.css'
import { CHAT_RAIL_WIDTH_VAR } from '../chatChromeVars'
import { OUTLINE_PANEL_WIDTH_PX } from './outlineModel'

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
  },
])

export const panel = style([
  base,
  {
    top: 'var(--space-3)',
    bottom: 'var(--space-3)',
    right: `calc(var(${CHAT_RAIL_WIDTH_VAR}) + var(--space-3))`,
    width: `min(${OUTLINE_PANEL_WIDTH_PX}px, calc(100% - var(${CHAT_RAIL_WIDTH_VAR}) - var(--space-3) * 2))`,
    maxHeight: 'calc(100% - var(--space-3) * 2)',
  },
])

export const sheet = style([
  base,
  {
    left: 0,
    right: 0,
    bottom: 0,
    width: '100%',
    height: '50%',
    borderBottomLeftRadius: 0,
    borderBottomRightRadius: 0,
  },
])

export const header = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flexShrink: 0,
})

export const title = style({
  fontSize: 'var(--text-7)',
  fontWeight: 600,
  color: 'var(--foreground)',
})

export const controls = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  flexShrink: 0,
})

export const filterInput = style({
  width: '100%',
  boxSizing: 'border-box',
  paddingBlock: 'var(--space-1)',
  paddingInline: 'var(--space-2)',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
  color: 'var(--foreground)',
  fontSize: 'var(--text-8)',
  margin: 0,
})

export const list = style([
  touchScrollContain,
  {
    flex: '1 1 auto',
    minHeight: 0,
    overflowY: 'auto',
    display: 'flex',
    flexDirection: 'column',
    gap: '2px',
  },
])

export const episodeRow = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-1)',
  borderRadius: 'var(--radius-small)',
  contentVisibility: 'auto',
  containIntrinsicSize: 'auto 44px',
})

export const episodeRowCurrent = style({
  backgroundColor: 'var(--accent)',
})

export const episodeToggle = style({
  flexShrink: 0,
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  width: '22px',
  height: '22px',
  marginTop: 'var(--space-1)',
  padding: 0,
  border: 'none',
  borderRadius: 'var(--radius-small)',
  background: 'transparent',
  color: 'var(--muted-foreground)',
  cursor: 'pointer',
  selectors: {
    '&:hover:not(:disabled)': {
      backgroundColor: 'var(--secondary)',
      color: 'var(--foreground)',
    },
    '&:disabled': {
      opacity: 0.35,
      cursor: 'default',
    },
  },
})

export const episodeButton = style({
  flex: '1 1 auto',
  minWidth: 0,
  overflow: 'hidden',
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'stretch',
  gap: '2px',
  paddingBlock: 'var(--space-1)',
  paddingInline: 'var(--space-1)',
  margin: 0,
  border: 'none',
  borderRadius: 'var(--radius-small)',
  background: 'transparent',
  color: 'var(--foreground)',
  font: 'inherit',
  fontSize: 'var(--text-8)',
  textAlign: 'left',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--secondary)',
    },
  },
})

export const episodeTitleLine = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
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
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  fontWeight: 500,
})

export const episodeMeta = style({
  width: '100%',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const entryItem = style({
  contentVisibility: 'auto',
  containIntrinsicSize: 'auto 28px',
})

export const entryButton = style({
  width: '100%',
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  paddingBlock: 'var(--space-1)',
  paddingInline: 'var(--space-2)',
  paddingLeft: 'var(--space-5)',
  margin: 0,
  border: 'none',
  borderRadius: 'var(--radius-small)',
  background: 'transparent',
  color: 'var(--foreground)',
  font: 'inherit',
  fontSize: 'var(--text-8)',
  textAlign: 'left',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--secondary)',
    },
  },
})

export const entryButtonFlat = style({
  paddingLeft: 'var(--space-2)',
})

export const entryTime = style({
  flexShrink: 0,
  color: 'var(--muted-foreground)',
  fontVariantNumeric: 'tabular-nums',
  whiteSpace: 'nowrap',
})

export const entryLabel = style({
  flex: '1 1 auto',
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const dayHeader = style({
  fontSize: 'var(--text-8)',
  fontWeight: 600,
  color: 'var(--muted-foreground)',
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
  fontWeight: 500,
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
