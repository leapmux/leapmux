import { globalStyle, style } from '@vanilla-extract/css'
import { labelRow } from '~/components/common/Dialog.css'
import { errorText } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

const phone = `(max-width: ${breakpoints.sm - 1}px)`

/** The form is one column of fields, so it needs the height of a huge dialog and not its width. */
export const dialog = style({})
globalStyle(`dialog.${dialog}`, { width: 'min(46rem, 92vw)' })

/** The question about two versions has some sentences and buttons, and it needs no room for a form. */
export const smallDialog = style({ width: 'min(30rem, 92vw)' })

/** The fields keep their values behind the question about two versions. */
export const form = style({})
globalStyle(`dialog section.${form}[hidden]`, { display: 'none' })

export const optionsDialog = style({ width: 'min(600px, 92vw)' })

/** A `fieldset`, so that one attribute turns every field off. */
export const fields = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-4)',
  minWidth: 0,
  margin: 0,
  padding: 0,
  border: 0,
  // Each control has a look of its own while it is off. Oat makes the whole group paler also, and nobody can read it then.
  selectors: { '&:disabled': { opacity: 1 } },
})

/** A field, or some of them, below one label. */
export const group = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
})

/** The notice above the fields. */
export const topNotice = style({ marginBlockEnd: 'var(--space-4)' })

/** Notices that stay in view while the fields scroll. */
export const notices = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  marginBlockStart: 'var(--space-4)',
})

// Every label of the form has one look, also the ones of the launcher and of the shared fields.
globalStyle(`${fields} .${labelRow}`, {
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--muted-foreground)',
})

// Oat draws a box around each alert. A fault below a control is one line of text.
globalStyle(`${fields} .${errorText}[role="alert"]`, {
  marginBlockStart: 'var(--space-1)',
  padding: 0,
  border: 0,
  backgroundColor: 'transparent',
  fontSize: 'var(--text-8)',
})

export const note = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
})

/** It has its height before the first answer of the machine, so the fields below it do not move. */
export const nextRun = style([note, { minHeight: '1lh' }])

/** What stands below the instruction. Without a sentence, it takes no room in its group. */
export const instructionNotes = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  selectors: { '&:empty': { display: 'none' } },
})

/** The name of a branch inside a sentence. */
export const branch = style({ fontFamily: 'var(--font-mono)' })

/** A text field below a label that has a margin of its own. */
export const textField = style({ margin: 0 })

/** Two or three fields side by side, and one below the other on a phone. */
export const row = style({
  display: 'grid',
  gridTemplateColumns: 'repeat(auto-fit, minmax(min(100%, 9rem), 1fr))',
  gap: 'var(--space-2) var(--space-3)',
  alignItems: 'start',
  minWidth: 0,
})

/** The first field has more room, because the path of a shell is longer than an interval. */
export const shellRow = style({
  'display': 'grid',
  'gridTemplateColumns': 'minmax(0, 4fr) minmax(0, 3fr)',
  'gap': 'var(--space-2) var(--space-3)',
  'alignItems': 'start',
  '@media': {
    [phone]: { gridTemplateColumns: 'minmax(0, 1fr)' },
  },
})

// The label of the shell has a button beside it, so both labels take its height, and the fields stand on one line.
globalStyle(`${shellRow} .${labelRow}`, { minHeight: '20px' })

/** A field that has the width of one of three. */
export const third = style({
  'width': 'calc((100% - 2 * var(--space-3)) / 3)',
  '@media': {
    [phone]: { width: '100%' },
  },
})

export const event = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  minWidth: 0,
  padding: 'var(--space-3)',
  backgroundColor: 'var(--background)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-large)',
})

export const eventHeader = style({
  display: 'grid',
  gridTemplateColumns: 'auto minmax(0, 1fr) auto',
  alignItems: 'center',
  gap: 'var(--space-2)',
  color: 'var(--muted-foreground)',
})

export const eventActions = style({
  display: 'flex',
  gap: 'var(--space-1)',
})

const titleText = {
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  lineHeight: 'var(--leading-normal)',
  color: 'var(--foreground)',
} as const

export const eventTitle = style(titleText)

/** The title looks like a title, and like a field as soon as somebody points at it or it needs a text. */
export const eventTitleField = style({
  ...titleText,
  'width': '100%',
  'margin': 0,
  // The text starts close to where the one of a closed event starts.
  'marginInlineStart': 'calc(-1 * var(--space-1))',
  'padding': '2px var(--space-1)',
  'backgroundColor': 'transparent',
  'borderColor': 'transparent',
  ':hover': { borderColor: 'var(--border)' },
  'selectors': {
    '&:focus-visible': { borderColor: 'var(--ring)' },
    '&[aria-invalid="true"]': { borderColor: 'var(--danger)' },
    '&[data-needs-text="true"]:placeholder-shown:not(:focus-visible)': { borderColor: 'var(--input)' },
  },
  // As each other text field. Safari on iOS zooms the page at a smaller one.
  '@media': {
    [phone]: { fontSize: '16px' },
  },
})

// The schedule is the title of a time without a title of its own, so it looks like one.
globalStyle(`${eventTitleField}[data-needs-text="false"]::placeholder`, {
  color: 'var(--foreground)',
  opacity: 1,
})

export const addEventMenu = style({ minWidth: '300px' })

export const dayButtons = style({
  display: 'flex',
  flexWrap: 'wrap',
  gap: 'var(--space-1)',
})

export const checkbox = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  margin: 0,
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-normal)',
})

/** The button of a test, and what the last one found. */
export const test = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const outcome = style({
  display: 'flex',
  gap: 'var(--space-2)',
  minWidth: 0,
  fontSize: 'var(--text-8)',
  color: 'var(--muted-foreground)',
  // The element stays without a test, so that a screen reader hears the first result.
  selectors: { '&:not(:empty)': { flex: '1 1 14rem' } },
})

/** The icon stays beside the first line of its text. */
export const outcomeIcon = style({
  display: 'inline-flex',
  alignItems: 'center',
  flexShrink: 0,
  height: '1lh',
})

export const outcomeText = style({
  minWidth: 0,
  overflowWrap: 'anywhere',
})

export const outcomeAnswer = style({
  marginInlineEnd: 'var(--space-2)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
})

/** It moves to the next line as a whole when it does not fit beside the answer. */
export const outcomeDetail = style({ display: 'inline-block' })

/** The looks of the icon before an outcome. */
export const neutral = style({ color: 'var(--muted-foreground)' })
export const good = style({ color: 'var(--success-text)' })
export const attention = style({ color: 'var(--warning-text)' })
export const failed = style({ color: 'var(--danger-text)' })

/** The output of a command, as plain text. */
export const output = style({
  margin: 'var(--space-1) 0 0',
  padding: 'var(--space-2) var(--space-3)',
  maxHeight: '14rem',
  overflow: 'auto',
  whiteSpace: 'pre-wrap',
  overflowWrap: 'anywhere',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
  color: 'var(--foreground)',
  backgroundColor: 'var(--faint)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
})

/** What stands below a line: the options of the runs. */
export const runOptions = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
  paddingBlockStart: 'var(--space-4)',
  borderBlockStart: '1px solid var(--border)',
})

export const runOptionsLine = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-3)',
})

export const conditionLine = style({
  display: 'grid',
  gridTemplateColumns: 'auto minmax(0, 1fr)',
  alignItems: 'baseline',
  gap: 'var(--space-2)',
})

export const conditionLabel = style({
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--muted-foreground)',
})

export const conditionCommand = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
})

// ---- A text for a run by hand, and the dialogs of a family ----

export const runText = style({
  margin: 0,
  minHeight: '5.5rem',
  maxHeight: '40vh',
  resize: 'vertical',
  lineHeight: 'var(--leading-normal)',
  fieldSizing: 'content',
})

export const runTextHint = style([note, { marginBlockStart: 'var(--space-2)' }])

/** It is one line of text, and not the box that Oat draws around an alert. */
export const runTextFault = style({})
globalStyle(`.${runTextFault}[role="alert"]`, {
  marginBlockStart: 'var(--space-2)',
  padding: 0,
  border: 0,
  backgroundColor: 'transparent',
  fontSize: 'var(--text-8)',
})

/** The checkbox stays beside the first line of its text. */
export const familyChoice = style({
  display: 'grid',
  gridTemplateColumns: 'auto 1fr',
  columnGap: 'var(--space-2)',
  alignItems: 'baseline',
  marginBlockStart: 'var(--space-3)',
})

export const familyNote = style({ marginBlockStart: 'var(--space-3)' })

// ---- The dialog of Review… ----

/** The short values below the boxes, each one beside its name. */
export const restValues = style({
  display: 'grid',
  gridTemplateColumns: 'auto minmax(0, 1fr)',
  gap: 'var(--space-1) var(--space-3)',
  margin: 0,
  fontSize: 'var(--text-8)',
})
globalStyle(`${restValues} dt`, { color: 'var(--muted-foreground)', fontWeight: 'var(--font-normal)' })
globalStyle(`${restValues} dd`, { margin: 0, overflowWrap: 'anywhere' })

export const webhookEndpointRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'flex-start',
  gap: 'var(--space-2)',
  marginBlockStart: 'var(--space-1)',
  minWidth: 0,
})

export const webhookRow = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const webhookSecretStatus = style({
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
  color: 'var(--muted-foreground)',
})

export const webhookSecretActions = style({
  display: 'inline-flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-2)',
})

export const webhookField = style({
  display: 'grid',
  gap: 'var(--space-1)',
  flex: 1,
  minWidth: '128px',
})

export const webhookEndpoint = style({
  flex: 1,
  minWidth: '12rem',
  minHeight: 'auto',
  margin: 0,
  padding: 'var(--space-2) var(--space-3)',
  resize: 'none',
  fieldSizing: 'content',
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
  overflowWrap: 'anywhere',
})
