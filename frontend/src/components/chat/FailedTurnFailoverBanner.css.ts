import { style } from '@vanilla-extract/css'
import { compactActionLabelled, compactTextSize } from '~/styles/tokens'

export const banner = style({
  display: 'flex',
  alignItems: 'center',
  flexWrap: 'wrap',
  gap: 'var(--space-2)',
  padding: 'var(--space-2) var(--space-3)',
  background: 'color-mix(in srgb, var(--danger) 9%, var(--background))',
  border: '1px solid color-mix(in srgb, var(--danger) 40%, var(--border))',
  borderRadius: 'var(--radius-medium)',
  fontSize: compactTextSize,
})

export const text = style({ flex: '1 1 16rem', minWidth: 0, overflowWrap: 'anywhere' })
export const icon = style({ color: 'var(--danger-text)' })
export const actions = style({ display: 'flex', flexWrap: 'wrap', gap: 'var(--space-2)', marginInlineStart: 'auto' })
export const button = style({ ...compactActionLabelled })

export const failover = style([button, { borderColor: 'var(--primary)', color: 'var(--primary)' }])
