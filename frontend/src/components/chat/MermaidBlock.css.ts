import { globalStyle, style } from '@vanilla-extract/css'
import { MAX_RICH_BLOCK_HEIGHT_PX } from '~/components/chat/richMarkdownCard.css'
import { LOCAL_LINKS_ACTIVE_ATTRIBUTE } from '~/lib/localLinks'
import { DIAGRAM_LINK_ATTRIBUTE, DIAGRAM_LOCAL_LINK_ATTRIBUTE } from '~/lib/mermaidProtocol'
import { overlineProperties } from '~/styles/shared.css'

export const headerLabel = style({
  ...overlineProperties,
  userSelect: 'none',
})

export const stage = style({
  display: 'flex',
  justifyContent: 'center',
  alignItems: 'center',
  padding: 'var(--space-3)',
  maxHeight: `${MAX_RICH_BLOCK_HEIGHT_PX}px`,
  overflow: 'hidden',
  backgroundColor: 'var(--pele-bg)',
  boxSizing: 'border-box',
})

globalStyle(`${stage} svg`, {
  display: 'block',
  maxWidth: '100%',
  maxHeight: `calc(${MAX_RICH_BLOCK_HEIGHT_PX}px - 2 * var(--space-3))`,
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
  backgroundColor: 'var(--lm-danger-subtle)',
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
  backgroundColor: 'var(--pele-bg)',
  border: '1px solid var(--border)',
  borderRadius: 'var(--radius-medium)',
  boxSizing: 'border-box',
})

export const expandedSvgStage = style({
  display: 'inline-flex',
  alignItems: 'center',
  justifyContent: 'center',
})
