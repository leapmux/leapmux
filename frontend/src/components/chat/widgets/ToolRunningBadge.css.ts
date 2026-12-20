import { style } from '@vanilla-extract/css'

// root sits in a tool card's header row, right after the title.
//
// Deliberately NO `marginLeft: auto`: the header actions already carry one (see
// the globalStyle on toolHeaderActions in ../toolStyles.css.ts), and the title
// does not grow, so a second auto margin would split the free space between the
// two and leave the badge floating in the middle of the row. Sitting beside the
// title reads as an annotation on the tool, and the actions stay right-aligned.
//
// The compact badge stays on one line. The header can still wrap. While the row is collapsed, the
// title box is one line tall and clips what does not fit (`toolUseTitle` in
// ../toolStyles.css.ts), so the badge only takes space from the title. An EXPANDED row
// wraps its title, and the space that the badge takes can push the title onto one more
// line, which makes the header taller.
//
// That is why the premeasure pass must render this badge, and does: ChatView
// builds one host for both the hidden measuring copy and the real row, so the
// measured height already includes the badge. Do not suppress the badge in
// premeasure mode -- every wrapping-title row would then measure one line short.
export const root = style({
  fontVariantNumeric: 'tabular-nums',
  userSelect: 'none',
})
