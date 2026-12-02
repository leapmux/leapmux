import { style } from '@vanilla-extract/css'
import { compactControlHeight } from '~/components/common/CompactControl.css'

/** Shared height cap (px) for scrollable Mermaid stages and Carousel slides. */
export const MAX_RICH_BLOCK_HEIGHT_PX = 480

export const card = style({
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  marginBlock: 'var(--space-3)',
  overflow: 'hidden',
})

export const header = style({
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  minHeight: `calc(${compactControlHeight} + var(--space-1) * 2 + 1px)`,
  padding: 'var(--space-1) var(--space-2)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  boxSizing: 'border-box',
})

export const headerLeft = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  minWidth: 0,
})

export const headerRight = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-1)',
  flexShrink: 0,
})
