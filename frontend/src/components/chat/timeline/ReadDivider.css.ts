import { style } from '@vanilla-extract/css'
import { CHAT_PAD_LEFT_VAR, CHAT_PAD_RIGHT_VAR } from '../chatChromeVars'

export const divider = style({
  position: 'absolute',
  top: 0,
  left: `calc(-1 * var(${CHAT_PAD_LEFT_VAR}, 0px))`,
  right: `calc(-1 * var(${CHAT_PAD_RIGHT_VAR}, 0px))`,
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  boxSizing: 'border-box',
  pointerEvents: 'none',
  userSelect: 'none',
  color: 'var(--primary)',
  fontSize: 'var(--text-8)',
  fontWeight: 'var(--font-bold)',
})

export const line = style({
  flex: '1 1 auto',
  height: '1px',
  backgroundColor: 'var(--primary-border)',
})

export const label = style({
  flexShrink: 0,
  whiteSpace: 'nowrap',
  fontVariantNumeric: 'tabular-nums',
  paddingBlock: '1px',
  paddingInline: 'var(--space-2)',
  borderRadius: 'var(--radius-full)',
  border: '1px solid var(--primary-border)',
  backgroundColor: 'var(--primary-subtle)',
})
