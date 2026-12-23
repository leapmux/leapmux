import { globalStyle, style } from '@vanilla-extract/css'

export const body = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
})

globalStyle(`${body} p, ${body} ul`, {
  margin: 0,
})

/** Keeps the question about the data apart from the list of the work that stops. */
export const dataQuestion = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-3)',
  selectors: {
    '&:not(:first-child)': {
      paddingTop: 'var(--space-3)',
      borderTop: '1px solid var(--border)',
    },
  },
})

/** A checkbox beside its label, and a note that starts below the label. */
export const option = style({
  display: 'grid',
  gridTemplateColumns: 'auto minmax(0, 1fr)',
  columnGap: 'var(--space-2)',
  alignItems: 'center',
})

/** Lets the checkbox and the text take the two columns, and keeps both inside one label. */
export const optionLabel = style({
  display: 'contents',
})

export const optionNote = style({
  gridColumn: 2,
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
  color: 'var(--muted-foreground)',
})
