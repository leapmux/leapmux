import type { JSX } from 'solid-js'
import { createMemo } from 'solid-js'
import { Tooltip } from '~/components/common/Tooltip'
import { truncatePreview } from '~/lib/textTruncate'
import { clippedText } from '~/styles/shared.css'
import * as styles from './ClippedMarkdownPreview.css'
import { MarkdownLocalLinkProvider } from './markdownLocalLinks'
import { MarkdownText } from './MarkdownText'
import { firstNonEmptyLine } from './rendererUtils'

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

/**
 * Single-line ellipsized label backed by a lazy multi-line Markdown tooltip.
 *
 * Shows the first non-empty line in the row. When the preview holds additional
 * lines beyond that first line, the tooltip always appears on hover so hidden
 * lines remain reachable even when line 1 fits horizontally; otherwise it
 * appears only when the single-line label is visually clipped.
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

  const displayText = createMemo(() => firstNonEmptyLine(preview()) ?? props.fallback)

  const hasHiddenLines = createMemo(() => {
    const p = preview()
    return p !== undefined && p !== displayText()
  })

  const spanClass = () => (props.class
    ? `${clippedText} ${props.class}`
    : clippedText)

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
      text={preview() === undefined
        ? displayText()
        : undefined}
      contentFactory={preview() !== undefined
        ? renderMarkdownTooltip
        : undefined}
      showWhen={hasHiddenLines()
        ? 'always'
        : 'clipped'}
    >
      <span class={spanClass()} data-testid={props.testId}>
        {displayText()}
      </span>
    </Tooltip>
  )
}
