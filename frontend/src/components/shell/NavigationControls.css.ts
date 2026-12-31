import { globalStyle, style } from '@vanilla-extract/css'

export const navGroup = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: '2px',
  flexShrink: 0,
})

/**
 * Styling for a boundary navigation arrow when history exists in the opposite
 * direction. Uses `aria-disabled="true"` instead of native `disabled` so real
 * browsers still deliver `pointerdown` and `contextmenu` events to open the
 * history popover while keeping visual disabled opacity.
 */
export const ariaDisabledArrow = style({
  opacity: 0.5,
  cursor: 'not-allowed',
  selectors: {
    '&:hover': {
      color: 'var(--muted-foreground)',
      backgroundColor: 'transparent',
    },
  },
})

export const popover = style({
  minWidth: '280px',
  maxWidth: '380px',
})

export const rowIcon = style({
  display: 'inline-flex',
  alignItems: 'center',
  flexShrink: 0,
  color: 'var(--muted-foreground)',
})

globalStyle(
  `[role^="menuitem"]:is(:hover, :focus, [data-highlighted="true"]):not(:disabled, [aria-disabled="true"]) ${rowIcon}`,
  { color: 'var(--primary-foreground)' },
)
