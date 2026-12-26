import { style } from '@vanilla-extract/css'
import { dialogAlertPadding, dialogAlertTextProperties } from '~/styles/shared.css'

export const alert = style({
  padding: dialogAlertPadding,
  ...dialogAlertTextProperties,
})

// Row 1 is one text line tall, so the icon stays beside the first line when the
// text wraps.
export const body = style({
  flex: 1,
  minWidth: 0,
  display: 'grid',
  gridTemplateColumns: 'auto minmax(0, 1fr)',
  gridTemplateRows: '1lh auto',
  columnGap: 'var(--space-2)',
})

export const icon = style({
  gridColumn: 1,
  gridRow: 1,
  alignSelf: 'center',
})

export const text = style({
  gridColumn: 2,
  gridRow: '1 / span 2',
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-1)',
})
