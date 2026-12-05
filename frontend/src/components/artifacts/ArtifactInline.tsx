import type { JSX } from 'solid-js'
import type { ArtifactBody } from './artifactData'
import type { ArtifactInlineContext } from './artifactInlineContext'
import type { ArtifactPublicationRow } from '~/components/chat/model/artifactPublication'
import { create } from '@bufbuild/protobuf'
import { createMemo, createSignal, onCleanup, Show } from 'solid-js'
import { ArtifactAddressSchema, ArtifactKind, ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { saveBytesFile } from '~/lib/fileDownload'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { ArtifactActions } from './ArtifactActions'
import { readArtifactBody } from './artifactData'
import { ArtifactDocument, readArtifactDocument } from './ArtifactDocument'
import { artifactDownloadName } from './artifactExport'
import { artifactStack, artifactSummary, artifactSurface, artifactTitle } from './artifacts.css'
import { useArtifactBody } from './useArtifactBody'

export function ArtifactInline(props: {
  publication: ArtifactPublicationRow
  context?: ArtifactInlineContext | undefined
  measure?: boolean | undefined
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
  const visible = () => !props.measure && props.context?.visible() === true
  const { body, error, retry } = useArtifactBody(
    () => visible() && props.publication.inline
      ? address()
      : undefined,
    () => props.context?.workerId ?? '',
    () => props.publication.artifactKind === ArtifactKind.CSV || props.publication.artifactKind === ArtifactKind.TSV
      ? ArtifactRepresentation.DELIMITED_TABLE
      : ArtifactRepresentation.SOURCE,
  )
  const [previewHeight, setPreviewHeight] = createSignal<{ workerId: string, revisionId: string, height: number }>()
  const reservedHeight = () => {
    const measured = previewHeight()
    if (props.measure || error() || !measured || measured.workerId !== props.context?.workerId
      || measured.revisionId !== props.publication.revisionId) {
      return undefined
    }
    return measured.height
  }

  function measurePreview(element: HTMLDivElement, loaded: ArtifactBody) {
    const workerId = props.context?.workerId
    const revisionId = loaded.revision.address?.ref?.revisionId
    if (!workerId || !revisionId)
      return
    const observer = createRafResizeObserver(([entry]) => {
      const height = entry?.contentRect.height
      if (height && height > 0)
        setPreviewHeight({ workerId, revisionId, height })
    })
    observer?.observe(element)
    onCleanup(() => observer?.disconnect())
  }

  const [downloadFailed, setDownloadFailed] = createSignal(false)
  let downloadController: AbortController | undefined
  onCleanup(() => downloadController?.abort())
  const download = async () => {
    const workerId = props.context?.workerId
    if (workerId === undefined)
      return
    downloadController?.abort()
    const controller = new AbortController()
    downloadController = controller
    setDownloadFailed(false)
    try {
      const result = await readArtifactBody(workerId, address(), ArtifactRepresentation.SOURCE, controller.signal)
      controller.signal.throwIfAborted()
      await saveBytesFile(result.bytes, artifactDownloadName(result.revision), 'application/octet-stream', 'dialog')
    }
    catch {
      if (!controller.signal.aborted)
        setDownloadFailed(true)
    }
    finally {
      if (downloadController === controller)
        downloadController = undefined
    }
  }

  return (
    <section
      class={`${artifactSurface} ${artifactStack}`}
      aria-label={props.publication.title}
      data-artifact-revision={props.publication.revisionId}
      data-artifact-title={props.publication.title}
      data-artifact-ordinal={props.publication.ordinal}
    >
      <h3 class={artifactTitle}>
        {props.publication.title}
        {' '}
        <small>
          v
          {props.publication.ordinal}
        </small>
      </h3>
      <Show when={props.publication.summary}><p class={artifactSummary}>{props.publication.summary}</p></Show>
      <Show when={props.publication.artifactKind === ArtifactKind.BINARY}>
        <p class={artifactSummary}>
          {props.publication.fileName || props.publication.title}
          {' '}
          ·
          {props.publication.mediaType}
          {' '}
          ·
          {props.publication.sourceSize.toLocaleString()}
          {' '}
          bytes
        </p>
      </Show>
      <Show when={error() !== undefined}><p role="status">The artifact preview is unavailable.</p></Show>
      <Show when={downloadFailed()}><p role="status">The artifact download failed. Try again.</p></Show>
      <Show
        when={body()}
        keyed
        fallback={(
          <Show when={reservedHeight()}>{height => <div aria-hidden="true" style={{ height: `${height()}px` }} />}</Show>
        )}
      >
        {loaded => (
          <div class={artifactStack} ref={element => measurePreview(element, loaded)}>
            <ArtifactDocument workerId={props.context?.workerId ?? ''} body={loaded} document={readArtifactDocument(loaded)} visible={visible()} />
          </div>
        )}
      </Show>
      <Show when={!props.measure && props.context !== undefined}>
        <ArtifactActions
          address={address()}
          open={props.context?.open}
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
          onDownload={props.publication.artifactKind === ArtifactKind.BINARY
            ? () => { void download() }
            : undefined}
          onRetry={error() !== undefined
            ? retry
            : undefined}
        />
      </Show>
    </section>
  )
}
