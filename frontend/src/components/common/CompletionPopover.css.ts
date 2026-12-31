import { style } from '@vanilla-extract/css'
import { popoverMenuClamp, popoverStructuredMenu, touchScrollContain } from '~/styles/popover.css'
import { menuSectionHeader } from '~/styles/shared.css'

export const completionPopover = style([
  popoverMenuClamp,
  popoverStructuredMenu,
  {
    'width': 'min(420px, calc(100vw - 16px))',
    'maxHeight': 'min(320px, calc(100dvh - 48px))',
    'display': 'none',
    'flexDirection': 'column',
    'zIndex': 70,
    'selectors': {
      '&:popover-open': {
        display: 'flex',
      },
    },
    '@media': {
      '(max-width: 640px)': {
        left: '8px',
        right: '8px',
        width: 'calc(100vw - 16px)',
        maxWidth: 'calc(100vw - 16px)',
      },
    },
  },
])

export const categoryBar = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: '6px 8px 4px',
  borderBottom: '1px solid var(--border)',
  overflowX: 'auto',
  flexShrink: 0,
})

export const categoryPill = style({
  appearance: 'none',
  border: '1px solid transparent',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'transparent',
  color: 'var(--muted-foreground)',
  fontSize: 'var(--text-8)',
  fontWeight: 500,
  padding: '2px 7px',
  cursor: 'pointer',
  whiteSpace: 'nowrap',
  transition: 'background-color var(--transition), color var(--transition)',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--hover-veil)',
      color: 'var(--foreground)',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
  },
})

export const categoryPillActive = style({
  backgroundColor: 'var(--primary)',
  color: 'var(--primary-foreground)',
  selectors: {
    '&:hover': {
      backgroundColor: 'var(--primary)',
      color: 'var(--primary-foreground)',
    },
  },
})

export const list = style([
  touchScrollContain,
  {
    display: 'flex',
    flexDirection: 'column',
    gap: '1px',
    padding: '5px',
    overflowY: 'auto',
    flex: '1 1 auto',
    minHeight: 0,
  },
])

export const row = style({
  'appearance': 'none',
  'border': 'none',
  'background': 'transparent',
  'width': '100%',
  'textAlign': 'left',
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'padding': '6px 8px',
  'minHeight': '30px',
  'flexShrink': 0,
  'borderRadius': 'var(--radius-small)',
  'color': 'var(--foreground)',
  'fontSize': 'var(--text-7)',
  'cursor': 'pointer',
  'transition': 'background-color var(--transition), color var(--transition)',
  'selectors': {
    '&:disabled': {
      opacity: 0.55,
      cursor: 'not-allowed',
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-2px',
    },
  },
  '@media': {
    '(pointer: coarse), (max-width: 640px)': {
      minHeight: '40px',
      padding: '8px 10px',
    },
  },
})

export const rowActive = style({
  backgroundColor: 'var(--primary)',
  color: 'var(--primary-foreground)',
})

export const leadingGlyph = style({
  width: '24px',
  height: '24px',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  flexShrink: 0,
  fontSize: '19px',
  lineHeight: 1,
})

export const leadingIcon = style({
  width: '16px',
  height: '16px',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  flexShrink: 0,
  opacity: 0.85,
})

export const rowBody = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '1px',
  minWidth: 0,
  flex: '1 1 auto',
})

export const section = style([menuSectionHeader, {
  flexShrink: 0,
  color: 'var(--muted-foreground)',
}])

export const labelLine = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const matched = style({
  fontWeight: 700,
  color: 'var(--primary)',
  selectors: {
    [`${rowActive} &`]: {
      color: 'var(--primary-foreground)',
      textDecoration: 'underline',
      textUnderlineOffset: '2px',
    },
  },
})

export const argumentHint = style({
  padding: '0 var(--space-1)',
  color: 'var(--muted-foreground)',
  backgroundColor: 'var(--muted)',
  borderRadius: 'var(--radius-small)',
  fontSize: 'var(--text-8)',
  fontFamily: 'var(--font-mono)',
  selectors: {
    [`${rowActive} &`]: {
      color: 'var(--primary-foreground)',
      backgroundColor: 'color-mix(in srgb, var(--primary-foreground) 15%, transparent)',
    },
  },
})

export const rowLabel = style({
  flexShrink: 0,
  maxWidth: '100%',
  selectors: {
    [`${labelLine} &:not(:last-child)`]: { maxWidth: '65%' },
  },
  lineHeight: 1.3,
  fontWeight: 500,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const rowDetail = style({
  lineHeight: 1.3,
  fontSize: 'var(--text-8)',
  opacity: 0.78,
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const rowBadge = style({
  fontSize: 'var(--text-8)',
  padding: '1px 5px',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  opacity: 0.85,
  flexShrink: 0,
  whiteSpace: 'nowrap',
})

export const rowBadgeActive = style({
  borderColor: 'currentColor',
  opacity: 0.95,
})

export const footer = style({
  borderTop: '1px solid var(--border)',
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-1) var(--space-2)',
  padding: 'var(--space-1) var(--space-2)',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  flexShrink: 0,
})

export const desktopOnly = style({
  '@media': {
    '(pointer: coarse), (max-width: 640px)': {
      display: 'none',
    },
  },
})

export const keyboardHints = style([desktopOnly, {
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
}])

export const keyHint = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
})

export const statusText = style({
  flexBasis: '100%',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const emptyState = style({
  padding: '10px 12px',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})
