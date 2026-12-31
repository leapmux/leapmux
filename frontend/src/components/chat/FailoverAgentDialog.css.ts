import { globalStyle, style } from '@vanilla-extract/css'

import { labelRow } from '~/components/common/Dialog.css'

export const dialog = style({ width: 'min(520px, 100%)' })

export const fields = style({
  gap: 'var(--space-3)',
})

globalStyle(`${fields} .${labelRow}`, {
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-medium)',
  color: 'var(--foreground)',
})

export const subtitle = style({
  margin: 0,
  fontSize: 'var(--text-7)',
  lineHeight: 'var(--leading-normal)',
  color: 'var(--muted-foreground)',
})

export const details = style({
  display: 'grid',
  gridTemplateColumns: 'max-content minmax(0, 1fr)',
  columnGap: 'var(--space-3)',
  rowGap: 'var(--space-1)',
  margin: 0,
  padding: 'var(--space-3)',
  fontSize: 'var(--text-8)',
  lineHeight: 'var(--leading-normal)',
  background: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  overflowWrap: 'anywhere',
})

export const targetChoices = style({
  marginBlockStart: 'var(--space-1)',
  // Offset the chips' `--space-1` inline padding so chip content starts flush with the label.
  marginInlineStart: 'calc(-1 * var(--space-1))',
})

export const label = style({ color: 'var(--muted-foreground)' })
export const value = style({ margin: 0, textAlign: 'end' })
export const note = style({
  width: '100%',
  minHeight: '5rem',
  resize: 'vertical',
  fontSize: 'var(--text-7)',
  lineHeight: 'var(--leading-normal)',
})
