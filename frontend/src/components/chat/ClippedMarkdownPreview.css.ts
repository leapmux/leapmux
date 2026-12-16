import { globalStyle, style } from '@vanilla-extract/css'
import { markdownContent } from './markdownEditor/markdownContent.css'

/** Cap tooltip previews to five lines so bullet-heavy messages stay compact. */
const TOOLTIP_MAX_LINES = 5
const TOOLTIP_LINE_HEIGHT = 1.5

export const tooltipBody = style({
  maxHeight: `calc(${TOOLTIP_LINE_HEIGHT}em * ${TOOLTIP_MAX_LINES})`,
  overflow: 'hidden',
  lineHeight: TOOLTIP_LINE_HEIGHT,
})

globalStyle(`${tooltipBody} .${markdownContent} :is(p, ul, ol, blockquote, pre, details)`, {
  marginBlock: 'var(--space-1)',
})

const HEADINGS = ['h1', 'h2', 'h3', 'h4', 'h5', 'h6']
globalStyle(
  HEADINGS.map(h => `${tooltipBody} ${h}`).join(', '),
  { fontSize: 'inherit', marginBlock: 'var(--space-1)' },
)

// Placed after the block-spacing rules above so outer margins stay flush
// against the tooltip surface padding.
globalStyle(`${tooltipBody} .${markdownContent} > :first-child`, { marginTop: 0 })
globalStyle(`${tooltipBody} .${markdownContent} > :last-child`, { marginBottom: 0 })
