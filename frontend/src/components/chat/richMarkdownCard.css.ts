import { style } from '@vanilla-extract/css'
import { compactControlHeight } from '~/components/common/CompactControl.css'
import { DESIGN_TOKENS } from '~/generated/contracts/design-tokens'

/** Shared height cap (px) for scrollable Mermaid stages and Carousel slides. */
export const MAX_RICH_BLOCK_HEIGHT_PX = DESIGN_TOKENS.richCard.maxStageHeightPx

export const card = style({
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  backgroundColor: 'var(--card)',
  marginBlock: 'var(--space-3)',
  overflow: 'hidden',
})

export const header = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  justifyContent: 'space-between',
  gap: 'var(--space-2)',
  minHeight: `calc(${compactControlHeight} + var(--space-2) * 2 + 1px)`,
  padding: 'var(--space-2)',
  borderBottom: '1px solid var(--border)',
  backgroundColor: 'var(--card)',
  boxSizing: 'border-box',
})

export const headerLeft = style({
  display: 'flex',
  alignItems: 'center',
  gap: 'var(--space-2)',
  flexShrink: 0,
  maxWidth: '100%',
})

export const headerRight = style({
  display: 'flex',
  flexWrap: 'wrap',
  alignItems: 'center',
  gap: 'var(--space-1)',
  marginInlineStart: 'auto',
  maxWidth: '100%',
})

export const expandedBody = style({
  position: 'relative',
  width: '100%',
  height: 'min(75vh, 720px)',
  overflow: 'hidden',
  backgroundColor: 'var(--pele-bg)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  boxSizing: 'border-box',
})
