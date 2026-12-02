import type { JSX } from 'solid-js'
import type { MarkdownRenderContext } from './renderContext'
import type {
  MarkdownCarouselSegment,
  MarkdownHtmlSegment,
  MarkdownMermaidSegment,
  MarkdownSegment,
  RenderedMarkdown,
} from '~/lib/markdownSegments'
import { createEffect, createMemo, createSignal, Index, Match, onCleanup, Show, Switch } from 'solid-js'
import { cachedInnerHtml } from '~/lib/htmlFragmentCache'
import { prefetchMarkdownDocument } from '~/lib/renderMarkdown'
import { syntaxThemeGeneration } from '~/lib/syntaxThemeStore'
import { CarouselBlock } from './CarouselBlock'
import { markdownContent, markdownHtmlSegment } from './markdownEditor/markdownContent.css'
import { MarkdownHtmlSegmentView, useMarkdownHtmlBehaviors } from './markdownHtmlSegment'
import { useMarkdownLocalLinks } from './markdownLocalLinks'
import { markdownDocumentForContext, rowCachedMarkdownDocument } from './markdownRendering'
import { MermaidBlock } from './MermaidBlock'
import { useRenderReadiness } from './renderReadiness'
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

function FlatMarkdownBody(props: {
  html: () => string
  context?: MarkdownRenderContext | undefined
  class?: string | undefined
  outputPreview?: boolean | undefined
  disableLinkTooltips?: boolean | undefined
  nonInteractive?: boolean | undefined
}): JSX.Element {
  const [bodyEl, setBodyEl] = createSignal<HTMLDivElement | undefined>(undefined)
  const behaviors = useMarkdownHtmlBehaviors({
    bodyEl,
    html: () => props.html(),
    context: () => props.context,
    disableLinkTooltips: () => props.disableLinkTooltips === true,
    nonInteractive: () => props.nonInteractive === true,
  })

  return (
    <>
      <div
        class={props.class ?? markdownContent}
        data-tool-output-preview={props.outputPreview === true
          ? ''
          : undefined}
        data-local-links-active={behaviors.localLinksActive()
          ? ''
          : undefined}
        ref={(el) => {
          cachedInnerHtml(() => props.html())(el)
          setBodyEl(el)
          onCleanup(() => setBodyEl(prev => (prev === el
            ? undefined
            : prev)))
        }}
        onClick={behaviors.handleClick}
        on:keydown={behaviors.handleKeyDown}
        onPointerOver={behaviors.onPointerOver}
        onPointerOut={behaviors.onPointerOut}
        onFocusIn={behaviors.onFocusIn}
        onFocusOut={behaviors.onFocusOut}
      />
      <behaviors.Popover />
    </>
  )
}

function RichMarkdownBody(props: {
  segments: () => readonly MarkdownSegment[]
  context?: MarkdownRenderContext | undefined
  class?: string | undefined
  outputPreview?: boolean | undefined
  disableLinkTooltips?: boolean | undefined
  nonInteractive?: boolean | undefined
  blockKeyPrefix?: string | undefined
}): JSX.Element {
  const localLinks = useMarkdownLocalLinks()
  const localLinksActive = () => Boolean(localLinks?.workerId)
  const prefix = () => props.blockKeyPrefix ?? ''

  return (
    <div
      class={props.class ?? markdownContent}
      data-tool-output-preview={props.outputPreview === true
        ? ''
        : undefined}
      data-local-links-active={localLinksActive()
        ? ''
        : undefined}
    >
      <Index each={props.segments()}>
        {(segment, index) => (
          <Switch>
            <Match when={segment().kind === 'html'
              ? (segment() as MarkdownHtmlSegment)
              : undefined}
            >
              {htmlSeg => (
                <MarkdownHtmlSegmentView
                  segment={htmlSeg()}
                  class={markdownHtmlSegment}
                  context={props.context}
                  disableLinkTooltips={props.disableLinkTooltips}
                  nonInteractive={props.nonInteractive}
                  blockKeyPrefix={`${prefix()}h:${index}:`}
                  renderNestedSlot={(slot, key) => (
                    <Switch>
                      <Match when={slot().kind === 'mermaid'
                        ? (slot() as MarkdownMermaidSegment)
                        : undefined}
                      >
                        {mermaidSeg => (
                          <MermaidBlock
                            source={mermaidSeg().source}
                            sourceHtml={mermaidSeg().sourceHtml}
                            open={mermaidSeg().open}
                            blockKey={key}
                            context={props.context}
                            disableLinkTooltips={props.disableLinkTooltips}
                            nonInteractive={props.nonInteractive}
                          />
                        )}
                      </Match>
                      <Match when={slot().kind === 'carousel'
                        ? (slot() as MarkdownCarouselSegment)
                        : undefined}
                      >
                        {carouselSeg => (
                          <CarouselBlock
                            slides={carouselSeg().slides}
                            open={carouselSeg().open}
                            blockKey={key}
                            context={props.context}
                            disableLinkTooltips={props.disableLinkTooltips}
                            nonInteractive={props.nonInteractive}
                          />
                        )}
                      </Match>
                    </Switch>
                  )}
                />
              )}
            </Match>
            <Match when={segment().kind === 'mermaid'
              ? (segment() as MarkdownMermaidSegment)
              : undefined}
            >
              {mermaidSeg => (
                <MermaidBlock
                  source={mermaidSeg().source}
                  sourceHtml={mermaidSeg().sourceHtml}
                  open={mermaidSeg().open}
                  blockKey={`${prefix()}m:${index}`}
                  context={props.context}
                  disableLinkTooltips={props.disableLinkTooltips}
                  nonInteractive={props.nonInteractive}
                />
              )}
            </Match>
            <Match when={segment().kind === 'carousel'
              ? (segment() as MarkdownCarouselSegment)
              : undefined}
            >
              {carouselSeg => (
                <CarouselBlock
                  slides={carouselSeg().slides}
                  open={carouselSeg().open}
                  blockKey={`${prefix()}c:${index}`}
                  context={props.context}
                  disableLinkTooltips={props.disableLinkTooltips}
                  nonInteractive={props.nonInteractive}
                />
              )}
            </Match>
          </Switch>
        )}
      </Index>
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
  /** The class of the body element. Defaults to `markdownContent`. */
  class?: string
  /** Mark the body as returned tool output; see CollapsibleContentProps.outputPreview. */
  outputPreview?: boolean
  /** Suppress delegated hover/focus link tooltips (used when an outer `<Tooltip>` owns hover, or inside a tooltip popover). */
  disableLinkTooltips?: boolean
  /** Suppress interactive toolbars and link/image activation (used inside hover tooltip peeks). */
  nonInteractive?: boolean
  /** Prefix disambiguating per-block UI state keys across sibling MarkdownText bodies in one row. */
  blockKeyPrefix?: string
}): JSX.Element {
  let shown: { text: string, doc: RenderedMarkdown } | undefined
  const rowCached = createMemo(() => rowCachedMarkdownDocument(props.text, props.context))
  const doc = createMemo(() => {
    const text = props.text
    const displayed = shown !== undefined && (
      shown.text === text || (shown.text !== '' && text.startsWith(shown.text))
    )
      ? shown.doc
      : undefined
    const next = markdownDocumentForContext(text, props.context, {
      displayed,
      rowCached: rowCached(),
    })
    if (next !== undefined && next !== displayed)
      shown = { text, doc: next }
    return next
  })

  const docPending = () => doc() === undefined
  const drawsOwnSkeleton = useRenderReadiness(() => props.context, docPending)

  return (
    <Show
      when={!docPending()}
      fallback={drawsOwnSkeleton
        ? <MarkdownPendingSkeleton text={props.text} />
        : null}
    >
      <Switch>
        <Match when={doc()?.kind === 'html'}>
          <FlatMarkdownBody
            html={() => {
              const current = doc()
              return current?.kind === 'html'
                ? current.html
                : ''
            }}
            context={props.context}
            class={props.class}
            outputPreview={props.outputPreview}
            disableLinkTooltips={props.disableLinkTooltips}
            nonInteractive={props.nonInteractive}
          />
        </Match>
        <Match when={doc()?.kind === 'rich'}>
          <RichMarkdownBody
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
            blockKeyPrefix={props.blockKeyPrefix}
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
      prefetchMarkdownDocument(props.text)
  })
  return null
}
