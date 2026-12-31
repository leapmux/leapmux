import { style } from '@vanilla-extract/css'

// The look of a shortcut in a menu item: muted text of the interface, without the box and the code font that `~/styles/global.css.ts` and Oat give a `kbd`.
export const kbd = style({
  padding: 0,
  fontFamily: 'inherit',
  fontSize: 'inherit',
  color: 'var(--muted-foreground)',
  backgroundColor: 'transparent',
  whiteSpace: 'nowrap',
})
