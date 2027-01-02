import { globalStyle, style } from '@vanilla-extract/css'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { detailsColumn, layout, listColumn, rowActive } from '~/components/common/ListWithDetails.css'
import { notice } from '~/components/common/NoticeBox.css'
import { age } from '~/components/common/sourceLine.css'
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

export const tab = style([body, {
  height: '100%',
  width: '100%',
  padding: 'var(--space-3)',
  overflow: 'auto',
}])

// The tab can be narrower than the viewport in a split workspace.
const compact = `${body}[data-compact]`
globalStyle(`${compact} ${layout}`, {
  gridTemplateColumns: 'minmax(0, 1fr)',
  gridTemplateRows: 'auto minmax(0, 1fr)',
  gap: 'var(--space-3)',
})
globalStyle(`${compact} ${listColumn}`, {
  overflowY: 'visible',
  paddingRight: 'var(--space-2)',
})

export const panel = style([body, {
  containerType: 'inline-size',
  gap: 'var(--space-3)',
  overflowWrap: 'anywhere',
}])

// Keep the actions in view when the fields or the list of changes scroll.
globalStyle(`${detailsColumn} > ${panel}`, { height: '100%' })
globalStyle(`${detailsColumn} > ${panel} > section`, {
  flex: 1,
  minHeight: 0,
  overflow: 'auto',
  padding: 'var(--space-1)',
})
globalStyle(`${detailsColumn} > ${panel} > section > *`, { flexShrink: 0 })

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
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const headingText = style({
  // Let the actions move to the next row before they squeeze the name and description.
  flex: '1 1 16rem',
  minWidth: 0,
  selectors: {
    // The menu of the levels shows the name.
    [`${compact} &`]: { display: 'none' },
  },
})

export const headingName = style({
  overflowWrap: 'anywhere',
  margin: 0,
  fontSize: 'var(--text-regular)',
  lineHeight: 'var(--leading-normal)',
})

export const muted = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
})

export const headingActions = style([actionsFooter, {
  alignItems: 'center',
  marginInlineStart: 'auto',
  minWidth: 0,
}])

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

/**
 * Everything stands on the first line of the text, also beside a source of two lines. On a phone, the source has no
 * room beside the name, the age, and **Restore**.
 */
export const versionHead = style([cardHead, {
  'alignItems': 'baseline',
  'selectors': { [`${compact} &`]: { flexWrap: 'wrap' } },
  '@media': {
    [narrow]: { flexWrap: 'wrap' },
  },
}])

/** "Version 3" stays in one line beside a long source. */
export const versionName = style({
  flexShrink: 0,
  whiteSpace: 'nowrap',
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

export const versionActions = style([cardActions, { alignItems: 'baseline' }])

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

/** An age on the line of the text beside it. The clock has no line of text, so it stays in the middle. */
export const versionAge = style([age, { alignItems: 'baseline' }])
globalStyle(`${versionAge} svg`, { alignSelf: 'center' })

/** The name of a branch has no place where a line can break. */
export const branch = style({
  minWidth: 0,
  overflowWrap: 'anywhere',
})

/** Where a version comes from. On a phone, it has the line below the name of the version. */
export const versionSource = style([branch, {
  'selectors': { [`${compact} &`]: { order: 1, flexBasis: '100%' } },
  '@media': {
    [narrow]: { order: 1, flexBasis: '100%' },
  },
}])

// ---- Notices and empty states ----

/** The card of the switch, with its button below the text. */
export const switchCard = style([notice, {
  flexWrap: 'nowrap',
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
  'gridTemplateColumns': 'repeat(2, minmax(0, 1fr))',
  '@container': { [narrow]: { gridTemplateColumns: 'minmax(0, 1fr)' } },
  'gap': 'var(--space-3)',
  '@media': {
    [narrow]: { gridTemplateColumns: '1fr' },
  },
})

// ---- The questions ----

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

export const warnEmph = style({
  color: 'var(--warning-text)',
  fontWeight: 'var(--font-semibold)',
})

// ---- The dialogs ----

/** A dialog that shows two texts or several choices side by side. */
export const dialog = style({ width: 'min(38rem, 90vw)' })

export const dialogBody = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

// ---- Roles (View C2) ----

/** Repository role heading stays visible on a phone so its origin line and **Open File** sit beside it. */
export const repoHeadingText = style({
  flex: 1,
  minWidth: 0,
})

/** Keep **Open File** compact beside the repository role title on narrow viewports. */
export const repoHeadingActions = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexShrink: 0,
})

export const roleAgentList = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  margin: 0,
  padding: 0,
  listStyle: 'none',
})

export const roleAgentItem = style({
  display: 'flex',
  flexDirection: 'column',
  gap: '2px',
  minWidth: 0,
})

export const roleAgentLine = style({
  display: 'flex',
  alignItems: 'baseline',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const roleAgentIndex = style({
  flexShrink: 0,
  minWidth: '1rem',
  fontSize: 'var(--text-8)',
  fontVariantNumeric: 'tabular-nums',
  color: 'var(--muted-foreground)',
})

export const roleAgentReason = style({
  marginInlineStart: 'auto',
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  whiteSpace: 'nowrap',
})

export const roleAgentSub = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
})

export const roleAgentSubIndented = style([roleAgentSub, {
  paddingInlineStart: 'calc(1rem + var(--space-2))',
}])

export const repoFaultRow = style({
  display: 'flex',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  padding: 'var(--space-1) 9px',
  fontSize: 'var(--text-8)',
  color: 'var(--danger-text)',
  overflowWrap: 'anywhere',
})

// ---- Post-change MemoryNotice review table ----

export const defaultsTableWrap = style({
  overflowX: 'auto',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--muted)',
})

export const defaultsTable = style({
  width: '100%',
  borderCollapse: 'collapse',
  margin: 0,
  fontSize: 'var(--text-8)',
})

globalStyle(`${defaultsTable} th`, {
  padding: 'var(--space-2) var(--space-3)',
  textAlign: 'left',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--muted-foreground)',
  borderBottom: '1px solid var(--border)',
  whiteSpace: 'nowrap',
})

globalStyle(`${defaultsTable} td`, {
  padding: 'var(--space-2) var(--space-3)',
  color: 'var(--foreground)',
  verticalAlign: 'top',
  overflowWrap: 'anywhere',
})

globalStyle(`${defaultsTable} tbody tr:not(:last-child) td`, {
  borderBottom: '1px solid var(--border)',
})
