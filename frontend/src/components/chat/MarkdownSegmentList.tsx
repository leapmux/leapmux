import type { JSX } from 'solid-js'
import type { MarkdownImageHydrationMode } from './markdownHtmlSegment'
import type { MarkdownRenderContext } from './renderContext'
import type {
  MarkdownCarouselSegment,
  MarkdownHtmlSegment,
  MarkdownMermaidSegment,
  MarkdownRichSlot,
  MarkdownSegment,
} from '~/lib/markdownSegments'
import { Index, Match, Show, Switch } from 'solid-js'
import { ArtifactOccurrence } from '~/components/artifacts/ArtifactOccurrence'
import { MarkdownHtmlBody, MarkdownHtmlSegmentView } from './markdownHtmlSegment'
import { MermaidBlock } from './MermaidBlock'
import { isDisplayHeld } from './renderContext'

export interface MarkdownSegmentListProps {
  segments: readonly MarkdownSegment[]
  blockKeyPrefix: string
  htmlSegmentClass?: string | undefined
  context?: MarkdownRenderContext | undefined
  disableLinkTooltips?: boolean | undefined
  nonInteractive?: boolean | undefined
  imageHydrationMode?: (() => MarkdownImageHydrationMode) | undefined
  mermaidDefer?: (() => boolean) | undefined
  renderCarousel?: ((segment: () => MarkdownCarouselSegment, blockKey: () => string) => JSX.Element) | undefined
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
  const withArtifact = (seg: () => MarkdownRichSlot, children: () => JSX.Element): JSX.Element => (
    <ArtifactOccurrence
      context={props.context?.artifact}
      candidate={seg().artifact}
      measure={props.context?.premeasureMode}
      displayHeld={isDisplayHeld(props.context)}
    >
      {children()}
    </ArtifactOccurrence>
  )
  const renderMermaid = (seg: () => MarkdownMermaidSegment, blockKey: () => string) => (
    <ArtifactOccurrence
      context={props.context?.artifact}
      candidate={seg().artifact}
      measure={props.context?.premeasureMode}
      displayHeld={isDisplayHeld(props.context)}
      renderHost={(artifactActions, openInTab) => (
        <MermaidBlock
          source={seg().source}
          sourceHtml={seg().sourceHtml}
          open={seg().open}
          blockKey={blockKey()}
          context={props.context}
          disableLinkTooltips={props.disableLinkTooltips}
          nonInteractive={props.nonInteractive}
          defer={props.mermaidDefer}
          extraHeaderActions={artifactActions}
          openInTab={openInTab() ?? (props.context?.openMermaidInTab
            ? () => props.context?.openMermaidInTab?.(seg())
            : undefined)}
        />
      )}
    />
  )
  const renderCarousel = (seg: () => MarkdownCarouselSegment, blockKey: () => string) => withArtifact(seg, () => (
    <Switch>
      <Match when={props.renderCarousel}>
        {render => render()(seg, blockKey)}
      </Match>
    </Switch>
  ))
  const renderTable = (seg: () => Extract<MarkdownRichSlot, { kind: 'table' }>) => withArtifact(seg, () => (
    <MarkdownHtmlBody
      html={() => seg().sourceHtml}
      context={props.context}
      class={props.htmlSegmentClass}
      disableLinkTooltips={props.disableLinkTooltips}
      nonInteractive={props.nonInteractive}
      imageHydrationMode={props.imageHydrationMode}
    />
  ))

  const withTopLevelSourceLines = (seg: () => MarkdownRichSlot, renderBody: () => JSX.Element): JSX.Element => (
    <Show
      when={seg().lineStart !== undefined && seg().lineEnd !== undefined}
      fallback={renderBody()}
    >
      <div
        data-md-line-start={String(seg().lineStart)}
        data-md-line-end={String(seg().lineEnd)}
      >
        {renderBody()}
      </div>
    </Show>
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
                detailsKeyPrefix={props.blockKeyPrefix}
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
                      {carouselSeg => renderCarousel(carouselSeg, nestedKey)}
                    </Match>
                    <Match when={slot().kind === 'table'
                      ? (slot() as Extract<MarkdownRichSlot, { kind: 'table' }>)
                      : undefined}
                    >
                      {tableSeg => renderTable(tableSeg)}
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
            {mermaidSeg => withTopLevelSourceLines(mermaidSeg, () => renderMermaid(mermaidSeg, () => `${props.blockKeyPrefix}m:${index}`))}
          </Match>
          <Match when={props.renderCarousel !== undefined && segment().kind === 'carousel'
            ? (segment() as MarkdownCarouselSegment)
            : undefined}
          >
            {carouselSeg => withTopLevelSourceLines(carouselSeg, () => renderCarousel(carouselSeg, () => `${props.blockKeyPrefix}c:${index}`))}
          </Match>
          <Match when={segment().kind === 'table'
            ? (segment() as Extract<MarkdownRichSlot, { kind: 'table' }>)
            : undefined}
          >
            {tableSeg => withTopLevelSourceLines(tableSeg, () => renderTable(tableSeg))}
          </Match>
        </Switch>
      )}
    </Index>
  )
}
