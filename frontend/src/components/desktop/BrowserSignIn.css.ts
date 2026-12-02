import { style } from '@vanilla-extract/css'
import { unstyledLink } from './ceremonyPage.css'

export const primaryButton = style({
  width: '100%',
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
  gap: 'var(--space-2)',
  padding: 'var(--space-3) var(--space-4)',
  fontSize: 'var(--text-7)',
  fontWeight: 'var(--font-medium)',
})

export const switchMode = style([
  unstyledLink,
  {},
])
