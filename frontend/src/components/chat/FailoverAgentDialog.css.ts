import { globalStyle, style } from '@vanilla-extract/css'

import { body, header } from '~/components/common/Dialog.css'

export const dialog = style({ width: 'min(520px, 100%)' })

globalStyle(`${dialog} > .${header} > h2`, {
  fontSize: 'var(--text-6)',
})

globalStyle(`${dialog} > .${body}`, {
  fontSize: 'var(--text-8)',
})

export const fields = style({
  gap: 'var(--space-3)',
})

export const details = style({
  display: 'grid',
  gridTemplateColumns: 'max-content minmax(0, 1fr)',
  columnGap: 'var(--space-3)',
  rowGap: 'var(--space-1)',
  margin: 0,
  padding: 'var(--space-3)',
  background: 'var(--card)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  overflowWrap: 'anywhere',
})

export const label = style({ color: 'var(--muted-foreground)' })
export const value = style({ margin: 0, textAlign: 'end' })
export const note = style({ width: '100%', minHeight: '5rem', resize: 'vertical' })
