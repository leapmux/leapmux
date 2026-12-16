import type { JSX } from 'solid-js'
import type { InlinePreviewNode } from '~/lib/inlineMarkdownPreview'
import { createMemo } from 'solid-js'
import { Tooltip } from '~/components/common/Tooltip'
import { extractFirstLineInlineMarkdown } from '~/lib/inlineMarkdownPreview'
import { truncatePreview } from '~/lib/textTruncate'
import { clippedText } from '~/styles/shared.css'
import * as styles from './ClippedMarkdownPreview.css'
import { MarkdownLocalLinkProvider } from './markdownLocalLinks'
import { MarkdownText } from './MarkdownText'

export interface ClippedMarkdownPreviewProps {
  /**
   * Message Markdown to preview. Pass `truncate` when supplying raw
   * un-truncated text; omit it when the caller already ran `truncatePreview`
   * (such as `landmarkLabels`).
   */
  text: string | undefined
  /** Run `truncatePreview` on `text` before displaying and rendering. */
  truncate?: boolean
  /** Single-line fallback displayed when `text` has no non-empty content. */
  fallback: string
  /** Extra classes for the clipped single-line span. */
  class?: string | undefined
  /** Optional `data-testid` for the single-line span. */
  testId?: string | undefined
}

function renderInlineNode(node: InlinePreviewNode): JSX.Element {
  switch (node.kind) {
    case 'text':
      return node.value
    case 'code':
      return <code>{node.value}</code>
    case 'strong':
      return <strong>{renderInlineNodes(node.children)}</strong>
    case 'em':
      return <em>{renderInlineNodes(node.children)}</em>
    case 'del':
      return <del>{renderInlineNodes(node.children)}</del>
  }
}

function renderInlineNodes(nodes: readonly InlinePreviewNode[]): JSX.Element {
  return nodes.map(renderInlineNode)
}

/**
 * Single-line ellipsized inline Markdown label backed by a lazy multi-line
 * Markdown tooltip.
 *
 * Renders the first non-empty line synchronously as safe phrasing JSX
 * (`<strong>`, `<em>`, `<del>`, `<code>`, and text — never block elements or
 * interactive links) so it stays valid inside `<button>` controls and draggable
 * rows with zero worker flicker. When the preview holds content beyond that
 * first line, the tooltip always appears on hover; otherwise it appears only
 * when the single-line label is visually clipped.
 *
 * Sole owner of `clippedText` on its label span, matching `ClippedText`.
 */
export function ClippedMarkdownPreview(props: ClippedMarkdownPreviewProps): JSX.Element {
  const preview = createMemo((): string | undefined => {
    const raw = props.text
    if (!raw)
      return undefined
    if (props.truncate)
      return truncatePreview(raw) ?? undefined
    const trimmed = raw.trim()
    return trimmed || undefined
  })

  const firstLine = createMemo(() => extractFirstLineInlineMarkdown(preview()))

  const hasHiddenContent = createMemo(() => firstLine()?.hasMore === true)

  const spanClass = () => (props.class
    ? `${clippedText} ${styles.inlineLabel} ${props.class}`
    : `${clippedText} ${styles.inlineLabel}`)

  const renderMarkdownTooltip = (): JSX.Element => {
    const markdown = preview()
    if (!markdown)
      return null
    return (
      <div class={styles.tooltipBody}>
        <MarkdownLocalLinkProvider value={undefined}>
          <MarkdownText text={markdown} disableLinkTooltips nonInteractive />
        </MarkdownLocalLinkProvider>
      </div>
    )
  }

  return (
    <Tooltip
      text={firstLine() === null
        ? props.fallback
        : undefined}
      contentFactory={firstLine() !== null
        ? renderMarkdownTooltip
        : undefined}
      showWhen={hasHiddenContent()
        ? 'always'
        : 'clipped'}
    >
      <span class={spanClass()} data-testid={props.testId}>
        {firstLine() !== null
          ? renderInlineNodes(firstLine()!.nodes)
          : props.fallback}
      </span>
    </Tooltip>
  )
}
