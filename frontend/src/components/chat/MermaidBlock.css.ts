import { globalStyle, style } from '@vanilla-extract/css'
import { compactControlHeight } from '~/components/common/CompactControl.css'
import { LOCAL_LINKS_ACTIVE_ATTRIBUTE } from '~/lib/localLinks'
import { DIAGRAM_LINK_ATTRIBUTE, DIAGRAM_LOCAL_LINK_ATTRIBUTE } from '~/lib/mermaidProtocol'
import { overlineProperties } from '~/styles/shared.css'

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

export const headerLabel = style({
  ...overlineProperties,
  color: 'var(--muted-foreground)',
  userSelect: 'none',
})

export const stage = style({
  display: 'flex',
  justifyContent: 'center',
  alignItems: 'flex-start',
  padding: 'var(--space-3)',
  maxHeight: '480px',
  overflow: 'auto',
  boxSizing: 'border-box',
})

globalStyle(`${stage} svg`, {
  display: 'block',
  maxWidth: '100%',
  height: 'auto',
})

globalStyle(
  `[data-mermaid-block] [${DIAGRAM_LINK_ATTRIBUTE}], [data-mermaid-block][${LOCAL_LINKS_ACTIVE_ATTRIBUTE}] [${DIAGRAM_LOCAL_LINK_ATTRIBUTE}]`,
  {
    cursor: 'pointer',
  },
)

globalStyle(
  `[data-mermaid-block] [${DIAGRAM_LINK_ATTRIBUTE}]:focus-visible, [data-mermaid-block][${LOCAL_LINKS_ACTIVE_ATTRIBUTE}] [${DIAGRAM_LOCAL_LINK_ATTRIBUTE}]:focus-visible`,
  {
    outline: '2px solid var(--ring)',
    outlineOffset: '2px',
  },
)

export const errorBanner = style({
  padding: 'var(--space-2) var(--space-3)',
  borderBottom: '1px solid var(--border)',
  borderInlineStart: '3px solid var(--danger)',
  backgroundColor: 'var(--card)',
  color: 'var(--danger-text)',
  fontSize: 'var(--text-8)',
  lineHeight: 1.4,
})

export const sourceWrap = style({
  overflow: 'auto',
})

globalStyle(`${sourceWrap} pre`, {
  margin: 0,
  border: 'none',
  borderRadius: 0,
})

export const expandedBody = style({
  position: 'relative',
  width: '100%',
  height: 'min(75vh, 720px)',
  overflow: 'hidden',
})

export const expandedSvgStage = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
})
