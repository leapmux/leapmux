import { style } from '@vanilla-extract/css'

/** A button and the menu of its other forms read as one button. */
export const split = style({
  display: 'inline-flex',
  flexShrink: 0,
  // The menu is inside this element, so a centered panel would center its heading.
  textAlign: 'start',
})
export const splitLabel = style({
  borderStartEndRadius: 0,
  borderEndEndRadius: 0,
})
export const splitChevron = style({
  borderStartStartRadius: 0,
  borderEndStartRadius: 0,
  paddingInline: 'var(--space-1)',
  selectors: {
    // The border of an outlined label already divides the two parts. A filled button has none.
    '&.outline': { borderInlineStart: 'none' },
    '&:not(.outline)': { borderInlineStart: '1px solid color-mix(in srgb, var(--primary-foreground) 35%, transparent)' },
  },
})
