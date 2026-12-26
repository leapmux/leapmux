import { globalStyle, style } from '@vanilla-extract/css'
import { rowActive } from '~/components/common/ListWithDetails.css'
import { menuSectionHeader } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

const narrow = `(max-width: ${breakpoints.sm - 1}px)`

/** The dialog below its title: the card of the switch, and then the list with the entries. */
export const body = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-4)',
  flex: 1,
  minHeight: 0,
  minWidth: 0,
})

// ---- The levels ----

export const levelHeader = style([menuSectionHeader, {
  paddingTop: 'var(--space-2)',
  userSelect: 'none',
}])

export const levelIcon = style({
  flexShrink: 0,
  marginInlineEnd: 'var(--space-2)',
  color: 'var(--muted-foreground)',
})

export const levelName = style({
  flex: 1,
})

export const levelCount = style({
  marginInlineStart: 'var(--space-2)',
  flexShrink: 0,
  fontSize: 'var(--text-8)',
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--muted-foreground)',
  selectors: {
    [`${rowActive} > &`]: {
      fontWeight: 'var(--font-normal)',
    },
  },
})

export const noLevels = style({
  padding: 'var(--space-1) 9px',
  fontSize: 'var(--text-chrome)',
  color: 'var(--muted-foreground)',
})

/** Keeps the row of the deleted entries at the bottom of the list. */
export const levelSpace = style({
  flex: 1,
})

// ---- The details ----

export const details = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  minWidth: 0,
  minHeight: '100%',
})

export const heading = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const headingText = style({
  'flex': 1,
  'minWidth': 0,
  '@media': {
    // The menu of the levels shows the name.
    [narrow]: { display: 'none' },
  },
})

export const headingName = style({
  margin: 0,
  fontSize: 'var(--text-regular)',
  lineHeight: 'var(--leading-normal)',
})

export const muted = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const headingActions = style({
  'display': 'flex',
  'alignItems': 'center',
  'gap': 'var(--space-2)',
  'flexShrink': 0,
  '@media': {
    [narrow]: {
      flex: 1,
      justifyContent: 'space-between',
    },
  },
})

export const search = style({
  position: 'relative',
  display: 'flex',
  alignItems: 'center',
})

export const searchIcon = style({
  position: 'absolute',
  insetInlineStart: 'var(--space-3)',
  color: 'var(--muted-foreground)',
  pointerEvents: 'none',
})

export const searchField = style({
  width: '100%',
  margin: 0,
  paddingInlineStart: 'calc(var(--space-3) + 1.5rem)',
})

export const entries = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  margin: 0,
  padding: 0,
  listStyle: 'none',
})

/** An entry, the instructions, or the choices of a role. */
export const card = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
  minWidth: 0,
  margin: 0,
  padding: 'var(--space-3)',
  backgroundColor: 'var(--background)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-pill)',
  fontSize: 'var(--text-7)',
  selectors: {
    '&:focus-visible': {
      outline: '2px solid var(--ring)',
      outlineOffset: '-1px',
    },
  },
})

export const cardSelected = style({
  backgroundColor: 'var(--accent)',
})

export const cardHead = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
  minHeight: '24px',
})

export const cardTitle = style({
  fontWeight: 'var(--font-semibold)',
})

/** The marks can leave the row of the title when a phone has no room for both. */
export const marks = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-1)',
  minWidth: 0,
})

export const mark = style({
  maxWidth: '100%',
  whiteSpace: 'normal',
})

export const cardActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
  marginInlineStart: 'auto',
})

/** The checkbox shows with the pointer over the card, with the focus in it, on a touch screen, and with a selection. */
export const select = style({
  'margin': 0,
  'flexShrink': 0,
  'display': 'none',
  '@media': {
    '(hover: none)': { display: 'inline-block' },
  },
  'selectors': {
    [`${card}:hover &, ${card}:focus-within &, [data-selecting] &`]: { display: 'inline-block' },
  },
})

export const entryText = style({
  margin: 0,
  overflowWrap: 'anywhere',
  whiteSpace: 'pre-wrap',
  lineHeight: 'var(--leading-normal)',
})

export const entryTextClipped = style({
  display: '-webkit-box',
  WebkitBoxOrient: 'vertical',
  WebkitLineClamp: 6,
  overflow: 'hidden',
})

export const formattedText = style({
  minWidth: 0,
  overflowWrap: 'anywhere',
})

/** `line-clamp` counts the lines of one paragraph only, and a formatted text has several blocks. */
export const formattedTextClipped = style({
  maxHeight: '9rem',
  overflow: 'hidden',
  maskImage: 'linear-gradient(to bottom, black calc(100% - 2rem), transparent)',
})

export const inlineCode = style({
  fontFamily: 'var(--font-mono)',
  fontSize: '0.92em',
})

export const source = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

/** The age of something. The clock stands on the baseline of the text otherwise, and so too high. */
export const age = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  whiteSpace: 'nowrap',
})

export const sourcePart = style({
  display: 'inline-flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  minWidth: 0,
})

// ---- Notices and empty states ----

export const notice = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-3)',
  padding: 'var(--space-2) var(--space-3)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  fontSize: 'var(--text-7)',
  lineHeight: 'var(--leading-normal)',
})

export const noticeWarning = style({
  color: 'var(--warning-text)',
  backgroundColor: 'var(--lm-warning-subtle)',
})

export const noticeText = style({
  flex: '1 1 16rem',
  minWidth: 0,
  overflowWrap: 'anywhere',
})

export const noticeActions = style({
  display: 'flex',
  gap: 'var(--space-2)',
  marginInlineStart: 'auto',
})

/** The card of the switch, with its button below the text. */
export const switchCard = style([notice, {
  flexDirection: 'column',
  alignItems: 'stretch',
  gap: 'var(--space-2)',
}])

export const empty = style({
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  gap: 'var(--space-1)',
  padding: 'var(--space-8) var(--space-4)',
  textAlign: 'center',
  fontSize: 'var(--text-7)',
})

/** A line at the bottom of the details, also below a few entries. */
export const atBottom = style({
  marginTop: 'auto',
})

export const selectionBar = style({
  position: 'sticky',
  bottom: 0,
})

// ---- Forms ----

export const form = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
  // A form that scrolls into the view shows the edge of its card also.
  scrollMarginBlock: 'var(--space-3)',
})

export const label = style({
  display: 'block',
  marginBottom: 'var(--space-1)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--muted-foreground)',
})

export const field = style({
  width: '100%',
  margin: 0,
  backgroundColor: 'var(--background)',
})

/** The Markdown editor as a field. Its text stands below the text of the other fields. */
export const editorField = style({
  fontSize: 'var(--text-7)',
  vars: { '--editor-field-pad': 'var(--space-3)' },
})

export const fieldSize = style({
  marginTop: 'var(--space-1)',
})

/** Grows with its text where the browser can do that, and has a handle everywhere. */
export const textField = style([field, {
  minHeight: '5.5rem',
  maxHeight: '22rem',
  resize: 'vertical',
  lineHeight: 'var(--leading-normal)',
  fieldSizing: 'content',
}])

export const sideBySide = style({
  'display': 'grid',
  'gridTemplateColumns': '1fr 1fr',
  'gap': 'var(--space-3)',
  '@media': {
    [narrow]: { gridTemplateColumns: '1fr' },
  },
})

/** An entry of a menu with a second line. */
export const choiceText = style({
  display: 'flex',
  flexDirection: 'column',
  minWidth: 0,
  textAlign: 'start',
})

/** The highlight of the menu changes the color of the text, so the second line takes the color from it. */
export const choiceHint = style({
  maxWidth: '18rem',
  fontSize: 'var(--text-8)',
  whiteSpace: 'normal',
  overflowWrap: 'anywhere',
  opacity: 0.75,
})

/** The other version of a text, in a box that looks like the field beside it. */
export const otherText = style({
  margin: 0,
  // As the text field that can stand beside it.
  padding: 'var(--space-3)',
  minHeight: '5.5rem',
  maxHeight: '22rem',
  overflowY: 'auto',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
  fontSize: 'var(--text-7)',
  lineHeight: 'var(--leading-normal)',
  backgroundColor: 'var(--background)',
  border: '1px solid var(--input)',
  borderRadius: 'var(--radius-medium)',
})

// ---- The questions ----

export const oldText = style({
  color: 'var(--danger-text)',
  textDecoration: 'line-through',
})

export const newText = style({
  color: 'var(--success-text)',
  textDecoration: 'none',
})

/** A third text below the two that stand side by side. */
export const wholeRow = style({
  gridColumn: '1 / -1',
})

/** Names with their values. */
export const facts = style({
  display: 'grid',
  gridTemplateColumns: 'auto minmax(0, 1fr)',
  gap: 'var(--space-1) var(--space-3)',
  margin: 0,
  fontSize: 'var(--text-7)',
})

globalStyle(`${facts} > dt`, {
  color: 'var(--muted-foreground)',
})

globalStyle(`${facts} > dd`, {
  margin: 0,
  overflowWrap: 'anywhere',
})

// ---- The dialogs ----

/** A dialog that shows two texts or several choices side by side. */
export const dialog = style({ width: 'min(38rem, 90vw)' })

export const dialogBody = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

/** A button at the other end of the footer. It is no answer. */
export const footerStart = style({
  'marginInlineEnd': 'auto',
  '@media': {
    // A row of its own, so that the two answers stay side by side.
    [narrow]: { flexBasis: '100%' },
  },
})
