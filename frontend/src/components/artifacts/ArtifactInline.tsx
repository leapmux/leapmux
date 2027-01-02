import type { JSX } from 'solid-js'
import type { ArtifactBody } from './artifactData'
import type { ArtifactInlineContext } from './artifactInlineContext'
import type { ArtifactPublicationRow } from '~/components/chat/model/artifactPublication'
import type { RenderReadiness } from '~/components/chat/renderReadiness'
import { create } from '@bufbuild/protobuf'
import Globe from 'lucide-solid/icons/globe'
import Monitor from 'lucide-solid/icons/monitor'
import { createEffect, createMemo, createSignal, onCleanup, Show, useContext } from 'solid-js'
import { MarkdownTocHost } from '~/components/chat/markdownToc/MarkdownTocHost'
import { useRequestReadiness } from '~/components/chat/renderReadiness'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { FloatingCommentOverlay } from '~/components/review/FloatingCommentOverlay'
import { ArtifactAddressSchema, ArtifactKind, ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { formatBytes } from '~/lib/formatBytes'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { extractUrlHost } from '~/lib/url'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { clippedText } from '~/styles/shared.css'
import { ArtifactActions } from './ArtifactActions'
import { peekCachedArtifactBody } from './artifactData'
import { ArtifactDocument, readArtifactDocument } from './ArtifactDocument'
import { createArtifactOverlayReadiness } from './artifactDraftComments'
import { artifactKindIcon } from './artifactKind'
import {
  artifactCard,
  artifactCardBody,
  artifactCardHeader,
  artifactCardHeaderBordered,
  artifactCardMeta,
  artifactCardStatus,
  artifactCardSummary,
  artifactCardText,
  artifactCardTitle,
  artifactKindBadge,
  artifactPanZoomInline,
} from './artifacts.css'
import { peekInlinePreviewHeight, rememberInlinePreviewHeight } from './artifactViewState'
import { computerCaptureSource } from './computerCaptureSource'
import { createArtifactDownload } from './createArtifactDownload'
import { useArtifactBody } from './useArtifactBody'

export function ArtifactInline(props: {
  publication: ArtifactPublicationRow
  context?: ArtifactInlineContext | undefined
  measure?: boolean | undefined
  readiness?: RenderReadiness | undefined
}): JSX.Element {
  const address = createMemo(() => create(ArtifactAddressSchema, {
    ref: { artifactId: props.publication.artifactId, revisionId: props.publication.revisionId },
    ...(props.context === undefined
      ? {}
      : {
          source: {
            reference: { case: 'messageId', value: props.context.messageId },
          },
        }),
  }))
  const representation = () => props.publication.artifactKind === ArtifactKind.CSV || props.publication.artifactKind === ArtifactKind.TSV
    ? ArtifactRepresentation.DELIMITED_TABLE
    : ArtifactRepresentation.SOURCE
  const visible = () => !props.measure && props.context?.visible() === true
  const shouldLoadBody = () => !props.measure && (props.context?.mounted
    ? props.context.mounted()
    : props.context?.visible() === true)
  const { body, error, loading, retry } = useArtifactBody(
    () => shouldLoadBody() && props.publication.inline
      ? address()
      : undefined,
    () => props.context?.workerId ?? '',
    representation,
    undefined,
    { cache: true },
  )
  // During premeasure, reuse an already-cached body synchronously (zero RPCs)
  // so pane resizes measure the actual ArtifactDocument at the new width.
  const cachedMeasureBody = createMemo(() => {
    if (!props.measure || !props.publication.inline)
      return undefined
    const workerId = props.context?.workerId ?? ''
    return workerId
      ? peekCachedArtifactBody(workerId, address(), representation())
      : undefined
  })
  const effectiveBody = () => body() ?? cachedMeasureBody()
  const document = createMemo(() => {
    const loaded = effectiveBody()
    return loaded !== undefined
      ? readArtifactDocument(loaded)
      : undefined
  })
  const bodyReadiness = useRequestReadiness(() => ({ readiness: props.readiness }))
  createEffect(() => {
    if (!loading())
      return
    const end = bodyReadiness.begin()
    onCleanup(end)
  })
  const containerWidthKey = () => {
    const raw = props.context?.contentWidthPx?.()
    return raw !== undefined && raw > 0 && Number.isFinite(raw)
      ? Math.round(raw)
      : 0
  }
  const [previewHeight, setPreviewHeight] = createSignal<{ workerId: string, revisionId: string, widthKey: number, height: number }>()
  const reservedHeight = () => {
    const workerId = props.context?.workerId ?? ''
    const revisionId = props.publication.revisionId
    if (!props.publication.inline || error() || !workerId || !revisionId)
      return undefined
    const widthKey = containerWidthKey()
    const measured = previewHeight()
    if (measured && measured.workerId === workerId && measured.revisionId === revisionId && measured.widthKey === widthKey)
      return measured.height
    return peekInlinePreviewHeight(workerId, revisionId, widthKey)
  }
  const hasDeterministicInlineStage = () => props.publication.inline
    && !error()
    && (props.publication.artifactKind === ArtifactKind.IMAGE || props.publication.artifactKind === ArtifactKind.SVG)

  function measurePreview(element: HTMLDivElement, loaded: ArtifactBody) {
    if (props.measure)
      return
    const workerId = props.context?.workerId
    const revisionId = loaded.revision.ref?.revisionId
    if (!workerId || !revisionId)
      return
    let lastKey = ''
    const recordHeight = (height: number | undefined) => {
      if (height && height > 0 && Number.isFinite(height)) {
        const widthKey = containerWidthKey()
        const key = `${widthKey}:${height}`
        if (key === lastKey)
          return
        lastKey = key
        setPreviewHeight({
          workerId,
          revisionId,
          widthKey,
          height,
        })
        rememberInlinePreviewHeight(workerId, revisionId, height, widthKey)
      }
    }
    const observer = createRafResizeObserver(([entry]) => {
      // Measure border-box height (including artifactCardBody's padding) so the
      // bare reserved placeholder matches the rendered body with zero delta.
      const borderHeight = entry?.borderBoxSize?.[0]?.blockSize
      if (borderHeight && borderHeight > 0) {
        recordHeight(borderHeight)
        return
      }
      const rectHeight = element.getBoundingClientRect().height
      recordHeight(rectHeight > 0
        ? rectHeight
        : entry?.contentRect.height)
    })
    observer?.observe(element)
    onCleanup(() => observer?.disconnect())
  }

  const { download, downloadFailed } = createArtifactDownload(() => props.context?.workerId, address, body)

  const subtitle = () => {
    const fileLabel = props.publication.fileName || props.publication.title
    const meta = `${fileLabel} · ${props.publication.mediaType} · ${formatBytes(props.publication.sourceSize)}`
    if (props.publication.artifactKind === ArtifactKind.BINARY) {
      return props.publication.summary
        ? `${props.publication.summary} · ${meta}`
        : meta
    }
    if (props.publication.artifactKind === ArtifactKind.PDF && !props.publication.summary)
      return meta
    return props.publication.summary || undefined
  }
  const browserProvenance = () => props.publication.provenance?.kind === 'browser'
    ? props.publication.provenance
    : undefined
  const computerProvenance = () => props.publication.provenance?.kind === 'computer'
    ? props.publication.provenance
    : undefined
  const browserHost = () => extractUrlHost(browserProvenance()?.sanitizedUrl) || 'Browser'
  const draftComments = useContext(DraftCommentsContext)
  const [cardEl, setCardEl] = createSignal<HTMLElement | undefined>(undefined)
  const overlayReadiness = createArtifactOverlayReadiness({
    loaded: effectiveBody,
    documentKind: () => document()?.kind,
  })
  const inlineArtifactDrafts = createMemo(() => {
    const workerId = props.context?.workerId
    if (props.measure || !draftComments || !workerId)
      return []
    return draftComments.draftsForArtifact(workerId, props.publication.artifactId, props.publication.revisionId)
      .map(entry => entry.comment)
  })
  const hasBody = () => effectiveBody() !== undefined || reservedHeight() !== undefined || hasDeterministicInlineStage()

  return (
    <section
      ref={setCardEl}
      class={artifactCard}
      aria-label={props.publication.title}
      data-artifact-id={props.publication.artifactId}
      data-artifact-revision={props.publication.revisionId}
      data-artifact-title={props.publication.title}
      data-artifact-ordinal={props.publication.ordinal}
      data-artifact-origin-kind={props.publication.provenance?.kind}
      data-artifact-origin-url={browserProvenance()?.sanitizedUrl || undefined}
    >
      <div class={hasBody()
        ? `${artifactCardHeader} ${artifactCardHeaderBordered}`
        : artifactCardHeader}
      >
        <div class={artifactCardMeta}>
          <span
            class={`badge compact ${artifactKindBadge}`}
            data-variant="secondary"
            aria-hidden="true"
          >
            <Icon icon={artifactKindIcon(props.publication.artifactKind)} size="sm" />
          </span>
          <div class={artifactCardText}>
            <h3 class={artifactCardTitle}>
              <Show
                when={!props.measure}
                fallback={<span class={clippedText}>{props.publication.title}</span>}
              >
                <ClippedText text={props.publication.title} focusWhenClipped />
              </Show>
              {' '}
              <span class="badge compact" data-variant="secondary">
                v
                {props.publication.ordinal}
              </span>
              <Show when={browserProvenance()}>
                <span class="badge compact" data-variant="secondary" data-testid="artifact-inline-browser-provenance">
                  <Icon icon={Globe} size="xs" />
                  {' '}
                  {browserHost()}
                </span>
              </Show>
              <Show when={computerProvenance()}>
                {provenance => (
                  <span class="badge compact" data-variant="secondary" data-testid="artifact-inline-computer-provenance">
                    <Icon icon={Monitor} size="xs" />
                    {' '}
                    {computerCaptureSource(provenance()) || 'Computer'}
                  </span>
                )}
              </Show>
            </h3>
            <Show when={subtitle()}>
              {text => (
                <p class={artifactCardSummary}>
                  <Show
                    when={!props.measure}
                    fallback={<span class={clippedText}>{text()}</span>}
                  >
                    <ClippedText text={text()} focusWhenClipped />
                  </Show>
                </p>
              )}
            </Show>
          </div>
        </div>
        <Show when={!props.measure && props.context !== undefined}>
          <ArtifactActions
            variant="card"
            address={address()}
            title={props.publication.title}
            open={props.context?.open}
            openAsChild={props.context && !props.context.workspaceArchived
              ? props.context.openAsChild
              : undefined}
            html={props.publication.artifactKind === ArtifactKind.HTML}
            promotion={props.context && !props.context.workspaceArchived
              ? {
                  workerId: props.context.workerId,
                  workspaceId: props.context.workspaceId,
                  candidate: {
                    ref: { artifactId: props.publication.artifactId, revisionId: props.publication.revisionId },
                    messageId: props.context.messageId,
                    seq: props.context.messageSeq,
                    title: props.publication.title,
                    kind: props.publication.artifactKind,
                    ordinal: BigInt(props.publication.ordinal),
                  },
                }
              : undefined}
            onDownload={props.publication.artifactKind === ArtifactKind.BINARY || props.publication.artifactKind === ArtifactKind.PDF
              ? () => { void download() }
              : undefined}
            onRetry={error() !== undefined
              ? retry
              : undefined}
          />
        </Show>
      </div>
      <Show when={error() !== undefined || downloadFailed()}>
        <div class={artifactCardStatus}>
          <Show when={error() !== undefined}><p role="status">The artifact preview is unavailable.</p></Show>
          <Show when={downloadFailed()}><p role="status">The artifact download failed. Try again.</p></Show>
        </div>
      </Show>
      <Show
        when={effectiveBody()}
        keyed
        fallback={(
          <Show
            when={reservedHeight()}
            fallback={(
              <Show when={hasDeterministicInlineStage()}>
                <div class={artifactCardBody} aria-hidden="true">
                  <div class={artifactPanZoomInline} />
                </div>
              </Show>
            )}
          >
            {height => <div aria-hidden="true" style={{ height: `${height()}px` }} />}
          </Show>
        )}
      >
        {loaded => (
          <div class={artifactCardBody} ref={element => measurePreview(element, loaded)}>
            <Show
              when={loaded.revision.kind === ArtifactKind.MARKDOWN}
              fallback={(
                <ArtifactDocument
                  workerId={props.context?.workerId ?? ''}
                  body={loaded}
                  document={document()}
                  visible={visible()}
                  openMermaidInTab={loaded.revision.kind === ArtifactKind.MERMAID && !props.measure && props.context?.open
                    ? () => props.context?.open?.(address())
                    : undefined}
                  premeasureMode={props.measure}
                  readiness={props.readiness}
                  onStaticMount={overlayReadiness.onStaticMount}
                  onContentApplied={overlayReadiness.onContentApplied}
                  inline
                />
              )}
            >
              <MarkdownTocHost disabled={props.measure === true}>
                <ArtifactDocument
                  workerId={props.context?.workerId ?? ''}
                  body={loaded}
                  document={document()}
                  visible={visible()}
                  premeasureMode={props.measure}
                  readiness={props.readiness}
                  onStaticMount={overlayReadiness.onStaticMount}
                  onContentApplied={overlayReadiness.onContentApplied}
                  inline
                />
              </MarkdownTocHost>
            </Show>
          </div>
        )}
      </Show>
      <Show when={!props.measure && inlineArtifactDrafts().length > 0}>
        <FloatingCommentOverlay
          container={cardEl}
          workerId={() => props.context?.workerId ?? ''}
          comments={inlineArtifactDrafts}
          contentVersion={overlayReadiness.overlayVersion}
          contentReady={overlayReadiness.contentReady}
          disabled={props.context?.workspaceArchived}
        />
      </Show>
    </section>
  )
}
