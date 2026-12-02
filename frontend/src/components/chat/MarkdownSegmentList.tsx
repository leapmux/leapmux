import type { JSX } from 'solid-js'
import type { MarkdownImageHydrationMode } from './markdownHtmlSegment'
import type { MarkdownRenderContext } from './renderContext'
import type {
  MarkdownCarouselSegment,
  MarkdownHtmlSegment,
  MarkdownMermaidSegment,
  MarkdownSegment,
} from '~/lib/markdownSegments'
import { Index, Match, Switch } from 'solid-js'
import { MarkdownHtmlSegmentView } from './markdownHtmlSegment'
import { MermaidBlock } from './MermaidBlock'

export interface MarkdownSegmentListProps {
  segments: readonly MarkdownSegment[]
  blockKeyPrefix: string
  htmlSegmentClass?: string | undefined
  context?: MarkdownRenderContext | undefined
  disableLinkTooltips?: boolean | undefined
  nonInteractive?: boolean | undefined
  imageHydrationMode?: (() => MarkdownImageHydrationMode) | undefined
  mermaidDefer?: (() => boolean) | undefined
  renderCarousel?: ((segment: () => MarkdownCarouselSegment, blockKey: string) => JSX.Element) | undefined
}

/**
 * Shared typed `MarkdownSegment[]` renderer used by both top-level
 * `MarkdownText` rich documents and individual `CarouselBlock` slides.
 *
 * Accepts `renderCarousel` as a callback so `CarouselBlock` and
 * `MarkdownSegmentList` stay acyclic while sharing one Mermaid and nested-slot
 * rendering path.
 */
export function MarkdownSegmentList(props: MarkdownSegmentListProps): JSX.Element {
  const renderMermaid = (seg: () => MarkdownMermaidSegment, blockKey: string) => (
    <MermaidBlock
      source={seg().source}
      sourceHtml={seg().sourceHtml}
      open={seg().open}
      blockKey={blockKey}
      context={props.context}
      disableLinkTooltips={props.disableLinkTooltips}
      nonInteractive={props.nonInteractive}
      defer={props.mermaidDefer}
    />
  )

  return (
    <Index each={props.segments}>
      {(segment, index) => (
        <Switch>
          <Match when={segment().kind === 'html'
            ? (segment() as MarkdownHtmlSegment)
            : undefined}
          >
            {htmlSeg => (
              <MarkdownHtmlSegmentView
                segment={htmlSeg()}
                class={props.htmlSegmentClass}
                context={props.context}
                disableLinkTooltips={props.disableLinkTooltips}
                nonInteractive={props.nonInteractive}
                imageHydrationMode={props.imageHydrationMode}
                blockKeyPrefix={`${props.blockKeyPrefix}h:${index}:`}
                renderNestedSlot={(slot, nestedKey) => (
                  <Switch>
                    <Match when={slot().kind === 'mermaid'
                      ? (slot() as MarkdownMermaidSegment)
                      : undefined}
                    >
                      {mermaidSeg => renderMermaid(mermaidSeg, nestedKey)}
                    </Match>
                    <Match when={props.renderCarousel !== undefined && slot().kind === 'carousel'
                      ? (slot() as MarkdownCarouselSegment)
                      : undefined}
                    >
                      {carouselSeg => props.renderCarousel!(carouselSeg, nestedKey)}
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
            {mermaidSeg => renderMermaid(mermaidSeg, `${props.blockKeyPrefix}m:${index}`)}
          </Match>
          <Match when={props.renderCarousel !== undefined && segment().kind === 'carousel'
            ? (segment() as MarkdownCarouselSegment)
            : undefined}
          >
            {carouselSeg => props.renderCarousel!(carouselSeg, `${props.blockKeyPrefix}c:${index}`)}
          </Match>
        </Switch>
      )}
    </Index>
  )
}
