import { style } from '@vanilla-extract/css'
import { chipBase, overlineProperties } from '~/styles/shared.css'

export const PROVIDER_ICON_PX = 15

export const trigger = style([
  chipBase,
  {
    display: 'inline-flex',
    alignItems: 'center',
    gap: 'var(--space-1)',
    maxWidth: '260px',
    minWidth: '96px',
    height: '28px',
    padding: '2px var(--space-1)',
    borderRadius: 'var(--radius-medium)',
    color: 'var(--foreground)',
    fontFamily: 'var(--font-sans)',
    fontSize: 'var(--text-8)',
    fontWeight: 'var(--font-medium)',
    lineHeight: 1,
    whiteSpace: 'nowrap',
    overflow: 'hidden',
    textOverflow: 'ellipsis',
    userSelect: 'none',
    transition: 'background-color 120ms ease, color 120ms ease',
    selectors: {
      '&:hover:not(:disabled)': {
        backgroundColor: 'var(--muted)',
        color: 'var(--foreground)',
      },
      '&:focus-visible': {
        outline: '2px solid var(--ring)',
        outlineOffset: '1px',
      },
      '&:disabled': {
        opacity: 0.65,
        cursor: 'default',
      },
      '&[data-compact="true"]': {
        maxWidth: '150px',
        padding: '2px var(--space-1)',
      },
    },
  },
])

export const triggerLabel = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
})

export const triggerProvider = style({
  flexShrink: 0,
  whiteSpace: 'nowrap',
})

export const triggerSep = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const triggerModel = style({
  color: 'var(--foreground)',
  fontWeight: 'var(--font-normal)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const triggerChevron = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const menu = style({
  width: '300px',
  maxWidth: 'min(340px, 90vw)',
  padding: '0',
  overflow: 'hidden',
})

export const menuHeader = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: 'var(--space-2)',
  borderBottom: '1px solid var(--border)',
})

export const searchInput = style({
  flex: 1,
  minWidth: 0,
  height: '28px',
  padding: '0 var(--space-2)',
  margin: 0,
  fontSize: 'var(--text-8)',
  fontFamily: 'var(--font-sans)',
  borderRadius: 'var(--radius-medium)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--background)',
  color: 'var(--foreground)',
})

export const list = style({
  maxHeight: '320px',
  overflowY: 'auto',
  padding: 'var(--space-1) 0',
})

export const empty = style({
  padding: 'var(--space-3)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  textAlign: 'center',
})

export const recentSection = style({
  display: 'flex',
  flexDirection: 'column',
  paddingBottom: 'var(--space-1)',
  marginBottom: 'var(--space-1)',
  borderBottom: '1px solid var(--border)',
})

export const sectionLabel = style({
  ...overlineProperties,
  padding: 'var(--space-1) var(--space-3) 2px',
})

export const recentItem = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  width: '100%',
  padding: 'var(--space-1) var(--space-3)',
  border: 'none',
  borderRadius: 0,
  backgroundColor: 'transparent',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-normal)',
  textAlign: 'left',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--muted)',
    },
    '&[data-selected="true"]': {
      backgroundColor: 'var(--secondary)',
      fontWeight: 'var(--font-medium)',
    },
  },
})

export const recentItemLeft = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  flex: '1 1 auto',
  overflow: 'hidden',
})

export const recentItemText = style({
  display: 'inline-flex',
  alignItems: 'baseline',
  gap: 'var(--space-1)',
  minWidth: 0,
  overflow: 'hidden',
})

export const recentProvider = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
  whiteSpace: 'nowrap',
})

export const recentModel = style({
  color: 'var(--foreground)',
  fontWeight: 'var(--font-medium)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const providerGroup = style({
  display: 'flex',
  flexDirection: 'column',
})

export const providerHeaderRow = style({
  display: 'flex',
  alignItems: 'center',
  width: '100%',
  minWidth: 0,
})

export const providerHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  flex: '1 1 auto',
  minWidth: 0,
  padding: 'var(--space-1) var(--space-2) var(--space-1) var(--space-3)',
  border: 'none',
  borderRadius: 0,
  backgroundColor: 'transparent',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-semibold)',
  textAlign: 'left',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--muted)',
    },
    '&[data-selected="true"]': {
      backgroundColor: 'var(--secondary)',
    },
  },
})

export const providerHeaderActions = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '2px',
  flexShrink: 0,
  marginRight: 'var(--space-2)',
})

export const providerRefreshBtn = style({
  width: '24px',
  height: '24px',
  padding: 0,
  color: 'var(--muted-foreground)',
  opacity: 0.45,
  transition: 'opacity 120ms ease, background-color 120ms ease, color 120ms ease',
  selectors: {
    [`${providerHeaderRow}:hover &, ${providerHeaderRow}:focus-within &, ${providerHeaderRow}[data-expanded="true"] &`]: {
      opacity: 1,
    },
    '&:hover:not(:disabled)': {
      opacity: 1,
      backgroundColor: 'var(--muted)',
      color: 'var(--foreground)',
    },
    '&[data-refreshing="true"]': {
      opacity: 1,
      color: 'var(--foreground)',
    },
  },
})

export const providerExpandBtn = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'flex-end',
  gap: '2px',
  flexShrink: 0,
  height: '24px',
  padding: '0 4px',
  border: 'none',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'transparent',
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-mono)',
  fontSize: '11px',
  fontVariantNumeric: 'tabular-nums',
  cursor: 'pointer',
  transition: 'background-color 120ms ease, color 120ms ease',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--muted)',
      color: 'var(--foreground)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
  },
})

export const providerHeaderLeft = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const modelItem = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  width: '100%',
  padding: `var(--space-1) var(--space-3) var(--space-1) calc(var(--space-3) + ${PROVIDER_ICON_PX}px + var(--space-2))`,
  border: 'none',
  borderRadius: 0,
  backgroundColor: 'transparent',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-normal)',
  textAlign: 'left',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--muted)',
    },
    '&[data-selected="true"]': {
      backgroundColor: 'var(--secondary)',
      fontWeight: 'var(--font-medium)',
    },
  },
})

export const showMoreBtn = style({
  display: 'flex',
  alignItems: 'center',
  width: '100%',
  padding: `var(--space-1) var(--space-3) var(--space-1) calc(var(--space-3) + ${PROVIDER_ICON_PX}px + var(--space-2))`,
  border: 'none',
  borderRadius: 0,
  backgroundColor: 'transparent',
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-medium)',
  textAlign: 'left',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--muted)',
      color: 'var(--foreground)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
  },
})

export const modelItemName = style({
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
  minWidth: 0,
})

export const modelDefaultTag = style({
  marginLeft: 'var(--space-1)',
  fontFamily: 'var(--font-mono)',
  fontSize: '10px',
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const checkIcon = style({
  color: 'var(--primary)',
  flexShrink: 0,
})
