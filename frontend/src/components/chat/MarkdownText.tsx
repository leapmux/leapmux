import type { JSX } from 'solid-js'
import type { MermaidViewportOptions } from './MermaidBlock'
import type { ImageRenderActions, MarkdownRenderContext } from './renderContext'
import type {
  MarkdownSegment,
  RenderedMarkdown,
} from '~/lib/markdownSegments'
import { createEffect, createMemo, Match, Show, Switch } from 'solid-js'
import { mermaidDiagrams } from '~/lib/markdownSegments'
import { prefetchMarkdownDocument } from '~/lib/renderMarkdown'
import { syntaxThemeGeneration } from '~/lib/syntaxThemeStore'
import { CarouselBlock } from './CarouselBlock'
import { markdownContent, markdownHtmlSegment } from './markdownEditor/markdownContent.css'
import { MarkdownHtmlBody } from './markdownHtmlSegment'
import { useMarkdownLocalLinks } from './markdownLocalLinks'
import { markdownDocumentForContext, rowCachedMarkdownDocument } from './markdownRendering'
import { MarkdownSegmentList } from './MarkdownSegmentList'
import { MermaidBlock } from './MermaidBlock'
import { overlayRenderContext } from './renderContext'
import { useRenderReadiness, useReplacingReadiness } from './renderReadiness'
import { SKELETON_LINE_PITCH_PX, SkeletonLines } from './widgets/ChatRowSkeleton'

/** The most skeleton lines that a pending Markdown body shows. */
const MARKDOWN_PENDING_MAX_LINES = 6

/** The number of lines in `text`, counted up to `max`. Reads no further than the last counted newline. */
function lineCountUpTo(text: string, max: number): number {
  let lines = 1
  let index = text.indexOf('\n')
  while (index !== -1 && lines < max) {
    lines++
    index = text.indexOf('\n', index + 1)
  }
  return lines
}

/**
 * The placeholder of a Markdown body outside the chat while the worker renders it:
 * one shimmer line for each source line, up to {@link MARKDOWN_PENDING_MAX_LINES}.
 */
function MarkdownPendingSkeleton(props: { text: string }): JSX.Element {
  const height = () => lineCountUpTo(props.text, MARKDOWN_PENDING_MAX_LINES) * SKELETON_LINE_PITCH_PX
  return <SkeletonLines height={height()} seed="markdown-pending" testId="markdown-pending" />
}

function RichMarkdownBody(props: {
  segments: () => readonly MarkdownSegment[]
  context?: MarkdownRenderContext | undefined
  onOpenDiagram?: ImageRenderActions['openImage']
  class?: string | undefined
  outputPreview?: boolean | undefined
  disableLinkTooltips?: boolean | undefined
  nonInteractive?: boolean | undefined
}): JSX.Element {
  const localLinks = useMarkdownLocalLinks()
  const localLinksActive = () => Boolean(localLinks?.workerId) && props.nonInteractive !== true
  const blockKeyPrefix = createMemo(() => props.context?.blockKeyPrefix ?? '')

  const context = createMemo(() => {
    const open = props.onOpenDiagram
    if (!open)
      return props.context
    return overlayRenderContext<MarkdownRenderContext>(props.context, {
      openMermaidInTab: (diagram) => {
        const index = mermaidDiagrams(props.segments()).indexOf(diagram)
        if (index >= 0)
          open({ index, title: 'Mermaid diagram' })
      },
    })
  })

  return (
    <div
      class={props.class ?? markdownContent}
      data-markdown-document=""
      data-tool-output-preview={props.outputPreview === true
        ? ''
        : undefined}
      data-local-links-active={localLinksActive()
        ? ''
        : undefined}
    >
      <MarkdownSegmentList
        segments={props.segments()}
        blockKeyPrefix={blockKeyPrefix()}
        htmlSegmentClass={markdownHtmlSegment}
        context={context()}
        disableLinkTooltips={props.disableLinkTooltips}
        nonInteractive={props.nonInteractive}
        renderCarousel={(carouselSeg, key) => (
          <CarouselBlock
            slides={carouselSeg().slides}
            open={carouselSeg().open}
            blockKey={key()}
            context={context()}
            disableLinkTooltips={props.disableLinkTooltips}
            nonInteractive={props.nonInteractive}
          />
        )}
      />
    </div>
  )
}

/**
 * Render a Markdown body through the shared remark pipeline. The HTML is produced
 * via remark + sanitizer, never arbitrary user input. Plain Markdown takes the
 * single-`<div>` fast path applied through the parsed-fragment cache
 * (`~/lib/htmlFragmentCache`). Documents containing `mermaid` or `carousel`
 * fences take the typed `MarkdownSegment[]` rich path so rich blocks stay
 * mounted across streaming updates.
 *
 * The rendered document comes from a worker, so the body can mount before it exists. Until then:
 * - Inside a chat row, it reports itself pending to the row's readiness scope
 *   (`context.readiness`) and draws nothing. The row stays hidden behind its own
 *   skeleton, with its height uncommitted, until every body is ready.
 * - Elsewhere, it shows a skeleton of its own.
 */
export function MarkdownText(props: {
  text: string
  context?: MarkdownRenderContext | undefined
  /** A standalone diagram can use the whole viewer. Mixed Markdown keeps its individual cards. */
  diagramViewport?: MermaidViewportOptions | undefined
  /** Only a complete assistant message can address diagrams by their position in the document. */
  onOpenDiagram?: ImageRenderActions['openImage']
  /** The class of the body element. Defaults to `markdownContent`. */
  class?: string
  /** Mark the body as returned tool output; see CollapsibleContentProps.outputPreview. */
  outputPreview?: boolean
  /** Suppress delegated hover/focus link tooltips (used when an outer `<Tooltip>` owns hover, or inside a tooltip popover). */
  disableLinkTooltips?: boolean
  /** Suppress interactive toolbars and link/image activation (used inside hover tooltip peeks). */
  nonInteractive?: boolean
}): JSX.Element {
  // The document this body shows, and the text it renders. markdownDocumentForContext
  // keeps it while the reader selects or scrolls, and while a theme change renders the
  // SAME text again, so the body keeps its old colours instead of turning into a skeleton.
  // When streaming extends `shown.text` (or the host opts into `keepPreviousWhileRendering`
  // for in-place revision switches), it also serves as a temporary `replacingFallback`
  // paired with `useReplacingReadiness` so mounted blocks stay visible without committing
  // a stale height or resetting scroll early.
  let shown: { text: string, artifactBlocks: boolean, sourceLines: boolean, doc: RenderedMarkdown } | undefined
  // A memo of its own, so that the lookup, which hashes the whole text, does not run
  // again at each worker completion that re-runs the memo below. The memo does not see
  // a later write into the row cache, and it does not need to: every write stores a
  // document that the shared cache held first, and the memo below reads that cache next.
  const rowCached = createMemo(() => rowCachedMarkdownDocument(props.text, props.context))
  const docState = createMemo(() => {
    const text = props.text
    const artifactBlocks = props.context?.artifactBlocks === true
    const sourceLines = props.context?.sourceLines === true
    const keepPrevious = props.context?.keepPreviousWhileRendering === true
    const sameMode = shown !== undefined
      && shown.artifactBlocks === artifactBlocks
      && shown.sourceLines === sourceLines
    const sameText = sameMode && shown?.text === text
    const displayed = sameText
      ? shown?.doc
      : undefined
    const replacingFallback = sameMode && !sameText && shown !== undefined && shown.text !== ''
      && (keepPrevious || text.startsWith(shown.text))
      ? shown.doc
      : undefined
    const next = markdownDocumentForContext(text, props.context, {
      displayed,
      replacingFallback,
      rowCached: rowCached(),
    })
    const replacing = replacingFallback !== undefined && next === replacingFallback
    if (next !== undefined && !replacing) {
      shown = {
        text,
        artifactBlocks,
        sourceLines,
        doc: next,
      }
    }
    return { doc: next, replacing }
  })

  const doc = createMemo(() => docState().doc)
  const soleDiagram = createMemo(() => {
    if (!props.diagramViewport || props.nonInteractive)
      return undefined
    const current = doc()
    if (current?.kind !== 'rich' || current.segments.length !== 1)
      return undefined
    const segment = current.segments[0]
    return segment?.kind === 'mermaid' ? segment : undefined
  })
  const docPending = () => doc() === undefined
  const docReplacing = () => docState().replacing
  const drawsOwnSkeleton = useRenderReadiness(() => props.context, docPending)
  useReplacingReadiness(() => props.context, docReplacing)

  // Fires after `MarkdownHtmlBody`'s synchronous `createRenderEffect` (`applyCachedHtml`)
  // and `RichMarkdownBody`'s synchronous mount for every document shape (including
  // Mermaid-only / Carousel-only documents with zero `MarkdownHtmlBody` segments).
  createEffect(() => {
    if (doc() !== undefined)
      props.context?.onContentApplied?.()
  })

  return (
    <Show
      when={!docPending()}
      fallback={drawsOwnSkeleton
        ? <MarkdownPendingSkeleton text={props.text} />
        : null}
    >
      <Switch>
        <Match when={doc()?.kind === 'html'}>
          <MarkdownHtmlBody
            html={() => {
              const current = doc()
              return current?.kind === 'html'
                ? current.html
                : ''
            }}
            context={props.context}
            class={props.class ?? markdownContent}
            outputPreview={props.outputPreview}
            disableLinkTooltips={props.disableLinkTooltips}
            nonInteractive={props.nonInteractive}
            isDocumentRoot={true}
          />
        </Match>
        <Match when={soleDiagram()}>
          {diagram => (
            <MermaidBlock
              source={diagram().source}
              sourceHtml={diagram().sourceHtml}
              open={diagram().open}
              context={props.context}
              blockKey={`${props.context?.blockKeyPrefix ?? ''}m:0`}
              disableLinkTooltips={props.disableLinkTooltips}
              viewport={props.diagramViewport}
            />
          )}
        </Match>
        <Match when={doc()?.kind === 'rich'}>
          <RichMarkdownBody
            onOpenDiagram={props.onOpenDiagram}
            segments={() => {
              const current = doc()
              return current?.kind === 'rich'
                ? current.segments
                : []
            }}
            context={props.context}
            class={props.class}
            outputPreview={props.outputPreview}
            disableLinkTooltips={props.disableLinkTooltips}
            nonInteractive={props.nonInteractive}
          />
        </Match>
      </Switch>
    </Show>
  )
}

/**
 * Render nothing, but start rendering `text` at low priority. Place it where a
 * collapsed section hides a Markdown body, so that expanding the section finds the
 * document already in the cache.
 *
 * Inside the hidden premeasure copy of a row (`premeasureMode: true`) this is a
 * no-op: the reader cannot expand a premeasure copy, and queuing a render for
 * every collapsed tool output on the scroll path would stall visible rows.
 */
export function MarkdownPrefetch(props: {
  text: string
  context?: MarkdownRenderContext | undefined
}): JSX.Element {
  createEffect(() => {
    if (props.context?.premeasureMode === true)
      return
    // Re-queue when the syntax theme changes, matching MarkdownText.
    syntaxThemeGeneration()
    if (props.text)
      prefetchMarkdownDocument(props.text, props.context)
  })
  return null
}
