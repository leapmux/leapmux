import { globalStyle, style } from '@vanilla-extract/css'
import {
  MENTION_CHIP_ATTRIBUTE,
  MENTION_CHIP_CLASS,
  MENTION_UNAVAILABLE_ATTRIBUTE,
} from '~/lib/mentions/mentionUri'
import { popoverBase } from '~/styles/popover.css'

export const mentionChipIconClass = 'leapmux-mention-chip-icon'

globalStyle(`.${MENTION_CHIP_CLASS}[${MENTION_CHIP_ATTRIBUTE}]`, {
  display: 'inline-flex',
  alignItems: 'center',
  gap: '3px',
  padding: '0 5px',
  height: '1.35em',
  lineHeight: '1.35em',
  borderRadius: 'var(--radius-small)',
  border: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  color: 'var(--foreground)',
  fontSize: '0.9em',
  verticalAlign: '-0.18em',
  whiteSpace: 'nowrap',
  maxWidth: '100%',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  transition: 'background-color var(--transition), border-color var(--transition)',
})

globalStyle(`.${MENTION_CHIP_CLASS}[${MENTION_CHIP_ATTRIBUTE}][role="button"]`, {
  cursor: 'pointer',
})

globalStyle(`.${MENTION_CHIP_CLASS}[${MENTION_CHIP_ATTRIBUTE}][role="button"]:hover`, {
  backgroundColor: 'var(--hover-veil)',
  borderColor: 'var(--primary)',
})

globalStyle(`.${MENTION_CHIP_CLASS}[${MENTION_CHIP_ATTRIBUTE}]:focus-visible`, {
  outline: '2px solid var(--ring)',
  outlineOffset: '1px',
})

// Identical fixed height, border width, and padding so virtualized chat row
// heights never shift when an entity closes, disconnects, or is deleted.
globalStyle(`.${MENTION_CHIP_CLASS}[${MENTION_UNAVAILABLE_ATTRIBUTE}]`, {
  borderStyle: 'dashed',
  color: 'var(--muted-foreground)',
  opacity: 0.8,
})

globalStyle(`.${mentionChipIconClass}`, {
  width: '12px',
  height: '12px',
  flexShrink: 0,
  color: 'var(--muted-foreground)',
  pointerEvents: 'none',
})

export const skillInfoPopover = style([
  popoverBase,
  {
    position: 'fixed',
    margin: 0,
    width: 'min(320px, calc(100vw - 16px))',
    padding: 'var(--space-2)',
    display: 'flex',
    flexDirection: 'column',
    gap: 'var(--space-2)',
    boxShadow: 'var(--shadow-medium)',
    zIndex: 60,
  },
])

export const skillInfoHeader = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
})

export const skillInfoTitle = style({
  fontWeight: 600,
  fontSize: 'var(--text-7)',
  color: 'var(--foreground)',
  fontFamily: 'var(--font-mono)',
  overflow: 'hidden',
  textOverflow: 'ellipsis',
  whiteSpace: 'nowrap',
})

export const skillInfoBadge = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-small)',
  padding: '1px 5px',
  flexShrink: 0,
})

export const skillInfoDesc = style({
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  margin: 0,
  lineHeight: 1.4,
})

export const skillInfoFooter = style({
  display: 'flex',
  justifyContent: 'flex-end',
  gap: 'var(--space-1)',
})

export const skillInsertButton = style({
  appearance: 'none',
  border: '1px solid var(--primary)',
  backgroundColor: 'var(--primary)',
  color: 'var(--primary-foreground)',
  borderRadius: 'var(--radius-small)',
  padding: '3px 8px',
  fontSize: 'var(--text-8)',
  fontWeight: 500,
  cursor: 'pointer',
  selectors: {
    '&:hover': {
      opacity: 0.92,
    },
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '1px',
    },
  },
})
