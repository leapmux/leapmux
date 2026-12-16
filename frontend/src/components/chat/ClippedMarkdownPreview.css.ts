import { globalStyle, style } from '@vanilla-extract/css'
import { markdownContent } from './markdownEditor/markdownContent.css'

/**
 * Inline single-line Markdown label styling so compact `<code>` chips fit
 * cleanly inside a 24px header or queue row without changing line height.
 */
export const inlineLabel = style({})

globalStyle(`${inlineLabel} code`, {
  padding: '0 0.25em',
  fontSize: '0.9em',
  borderRadius: 'var(--radius-small)',
  backgroundColor: 'var(--muted)',
  fontFamily: 'var(--font-mono)',
})

/**
 * Safety cap on tooltip height: `truncatePreview` already limits content to
 * 200 graphemes, so ordinary 3–5 line previews render cleanly with their
 * trailing ellipsis while pathological short-bullet lists stay capped.
 */
const TOOLTIP_LINE_HEIGHT = 1.5

export const tooltipBody = style({
  maxHeight: 'min(35vh, 14rem)',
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
