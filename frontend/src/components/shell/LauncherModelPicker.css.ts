import { globalStyle, style } from '@vanilla-extract/css'
import { chipBase, clippedText } from '~/styles/shared.css'

export const PROVIDER_ICON_PX = 15
const MODEL_INDENT = `calc(var(--space-3) + ${PROVIDER_ICON_PX}px + var(--space-2))`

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
    userSelect: 'none',
    transition: 'background-color var(--transition-fast), color var(--transition-fast)',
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
})

export const triggerProvider = style({
  flexShrink: 0,
  whiteSpace: 'nowrap',
})

export const triggerSep = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const triggerModel = style([
  clippedText,
  {
    color: 'var(--foreground)',
    fontWeight: 'var(--font-normal)',
  },
])

export const triggerChevron = style({
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const menu = style({
  width: '300px',
  maxWidth: 'min(340px, 90vw)',
})

export const list = style({
  maxHeight: '320px',
})

export const recentSection = style({
  display: 'flex',
  flexDirection: 'column',
  paddingBottom: 'var(--space-1)',
  marginBottom: 'var(--space-1)',
  borderBottom: '1px solid var(--border)',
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

globalStyle(
  `[role^="menuitem"]:is(:hover, :focus, [data-highlighted="true"]):not(:disabled, [aria-disabled="true"]) .${recentProvider}`,
  {
    color: 'var(--primary-foreground)',
    opacity: 0.82,
  },
)

export const recentModel = style([
  clippedText,
  {
    color: 'var(--foreground)',
    fontWeight: 'var(--font-medium)',
  },
])

globalStyle(
  `[role^="menuitem"]:is(:hover, :focus, [data-highlighted="true"]):not(:disabled, [aria-disabled="true"]) .${recentModel}`,
  {
    color: 'var(--primary-foreground)',
  },
)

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
  flex: '1 1 auto',
  minWidth: 0,
  padding: 'var(--space-1) var(--space-2) var(--space-1) var(--space-3)',
  fontWeight: 'var(--font-semibold)',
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
  transition: 'opacity var(--transition-fast), background-color var(--transition-fast), color var(--transition-fast)',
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
  padding: '0 var(--space-1)',
  border: 'none',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'transparent',
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-mono)',
  fontSize: '11px',
  fontVariantNumeric: 'tabular-nums',
  cursor: 'pointer',
  transition: 'background-color var(--transition-fast), color var(--transition-fast)',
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

export const modelItem = style({
  paddingLeft: MODEL_INDENT,
})

export const showMoreBtn = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'flex-start',
  width: '100%',
  minHeight: '23px',
  padding: `3px 9px 3px ${MODEL_INDENT}`,
  border: 'none',
  borderRadius: 'var(--radius-pill)',
  backgroundColor: 'transparent',
  color: 'var(--muted-foreground)',
  fontFamily: 'var(--font-sans)',
  fontSize: 'var(--text-chrome)',
  letterSpacing: 'var(--tracking-chrome)',
  fontWeight: 'var(--font-medium)',
  textAlign: 'left',
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--primary)',
      color: 'var(--primary-foreground)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
  },
})
