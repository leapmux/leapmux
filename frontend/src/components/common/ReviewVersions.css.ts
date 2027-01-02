import { style } from '@vanilla-extract/css'
import { readOnlyText } from '~/components/common/textParts.css'
import { controlReset } from '~/styles/shared.css'
import { breakpoints } from '~/styles/tokens'

const phone = `(max-width: ${breakpoints.sm - 1}px)`

/** Muted supporting note inside version review headers, gaps, and footers. */
export const reviewNote = style({
  margin: 0,
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
  color: 'var(--muted-foreground)',
  overflowWrap: 'anywhere',
})

/** Warning emphasis inside a read-only value box. */
export const attention = style({ color: 'var(--warning-text)' })

/** The name of a value, above its box or above both of its versions. */
export const partLabel = style({
  marginBlockEnd: 'var(--space-1)',
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
  color: 'var(--foreground)',
  overflowWrap: 'anywhere',
  selectors: { '&[hidden]': { display: 'none' } },
})

export const value = style([readOnlyText, { minHeight: 0, padding: 'var(--space-2) var(--space-3)' }])

export const valueHeader = style({
  display: 'flex',
  alignItems: 'baseline',
  justifyContent: 'space-between',
  gap: 'var(--space-1)',
  flexWrap: 'wrap',
})

export const sourceButton = style([controlReset, {
  cursor: 'pointer',
  marginBlockEnd: 'var(--space-1)',
  color: 'var(--primary)',
  fontSize: 'var(--text-8)',
  selectors: {
    '&:hover': { textDecoration: 'underline' },
    '&:focus-visible': { outline: '2px solid var(--ring)' },
  },
}])

export const preview = style({ whiteSpace: 'normal' })

export const codeText = style({
  fontFamily: 'var(--font-mono)',
  fontSize: 'var(--text-8)',
  overflowWrap: 'anywhere',
})

export const codeValue = style([codeText, { tabSize: 2 }])

export const absentValue = style({ fontStyle: 'italic', color: 'var(--muted-foreground)' })

/** The old and the new value, and one below the other on a phone. */
export const sideBySide = style({
  'display': 'grid',
  'gridTemplateColumns': 'minmax(0, 1fr) minmax(0, 1fr)',
  'gap': 'var(--space-2) var(--space-3)',
  '@media': {
    [phone]: { gridTemplateColumns: 'minmax(0, 1fr)' },
  },
})

export const divider = style({ width: '100%', margin: 0 })

export const partTitle = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-semibold)',
})

export const earlierVersion = style({
  display: 'flex',
  flexDirection: 'column',
  gap: 'var(--space-2)',
})

/** The title can take several lines beside **Restore**. */
export const versionHead = style({
  display: 'flex',
  alignItems: 'baseline',
  gap: 'var(--space-2)',
})

export const versionTitle = style([reviewNote, { flex: 1, minWidth: 0, overflowWrap: 'anywhere' }])

/** The gap between loaded version windows, with the button to fetch intermediate versions. */
export const versionGap = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  border: '1px dashed var(--border)',
  borderRadius: 'var(--radius-medium)',
})

/** It stands at the start of the footer. On a phone, the buttons need the whole line below it. */
export const dismissNote = style([reviewNote, {
  'alignSelf': 'center',
  'marginInlineEnd': 'auto',
  '@media': {
    [phone]: { flexBasis: '100%' },
  },
}])

export const reading = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  margin: 0,
  fontSize: 'var(--text-7)',
  color: 'var(--muted-foreground)',
})
