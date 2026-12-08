import type { JSX } from 'solid-js'
import type { ArtifactBody } from './artifactData'
import type { RenderReadiness } from '~/components/chat/renderReadiness'
import { fromBinary, fromJsonString } from '@bufbuild/protobuf'
import { createMemo, Match, Show, Switch } from 'solid-js'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { readArtifactChart } from '~/components/chat/model/artifactChart'
import { chartHasData } from '~/components/chat/model/chartResult'
import { ChartResultBody } from '~/components/chat/results/chartResult'
import { PanZoomImage } from '~/components/common/PanZoomImage'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactChartSnapshotSchema, ArtifactReportSchema, ArtifactReportTableSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { formatBytes } from '~/lib/formatBytes'
import { ArtifactDelimitedTable } from './ArtifactDelimited'
import { ArtifactHtmlPreview } from './ArtifactHtmlPreview'
import { ArtifactPdf } from './ArtifactPdf'
import { ArtifactRaster } from './ArtifactRaster'
import { inspectArtifactRaster } from './artifactRasterSource'
import { ArtifactReportBody } from './ArtifactReportBody'
import { artifactReportHasData, fencedArtifactMarkdown } from './artifactReportModel'
import { artifactPanZoomInline, artifactPanZoomTab } from './artifacts.css'
import { artifactMarkdownViewContext, artifactViewState } from './artifactViewState'

const decoder = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true })

export function artifactSourceText(bytes: Uint8Array): string {
  return decoder.decode(bytes)
}

function documentValue(body: ArtifactBody) {
  switch (body.revision.kind) {
    case ArtifactKind.REPORT:
      return {
        kind: 'report',
        value: fromJsonString(ArtifactReportSchema, artifactSourceText(body.bytes)),
      } as const
    case ArtifactKind.CHART:
      return {
        kind: 'chart',
        value: readArtifactChart(fromJsonString(ArtifactChartSnapshotSchema, artifactSourceText(body.bytes))),
      } as const
    case ArtifactKind.CSV:
    case ArtifactKind.TSV:
      return {
        kind: 'table',
        value: fromBinary(ArtifactReportTableSchema, body.bytes),
      } as const
    case ArtifactKind.MERMAID:
    case ArtifactKind.CAROUSEL: {
      const source = artifactSourceText(body.bytes)
      const lang = body.revision.kind === ArtifactKind.MERMAID
        ? 'mermaid'
        : 'carousel'
      return {
        kind: 'markdown',
        value: /^\s*(?:`{3,}|~{3,})/.test(source)
          ? source
          : fencedArtifactMarkdown(lang, source),
      } as const
    }
    case ArtifactKind.TABLE:
    case ArtifactKind.MARKDOWN:
      return {
        kind: 'markdown',
        value: artifactSourceText(body.bytes),
      } as const
    case ArtifactKind.HTML:
      return { kind: 'html' } as const
    case ArtifactKind.BINARY:
      return { kind: 'binary' } as const
    case ArtifactKind.IMAGE:
      return { kind: 'image' } as const
    case ArtifactKind.SVG:
      return { kind: 'svg' } as const
    case ArtifactKind.PDF:
      return { kind: 'pdf' } as const
    default:
      throw new Error('Unsupported artifact type')
  }
}

type ArtifactDocumentValue = ReturnType<typeof documentValue>

export function readArtifactDocument(body: ArtifactBody): ArtifactDocumentValue | undefined {
  try {
    return documentValue(body)
  }
  catch {
    return undefined
  }
}

export function artifactDocumentHasData(document: ArtifactDocumentValue | undefined): boolean {
  switch (document?.kind) {
    case 'table':
      return true
    case 'chart':
      return chartHasData(document.value)
    case 'report':
      return artifactReportHasData(document.value)
    default:
      return false
  }
}

export function ArtifactDocument(props: {
  workerId: string
  body: ArtifactBody
  document: ArtifactDocumentValue | undefined
  visible: boolean
  dataOnly?: boolean
  inline?: boolean | undefined
  readiness?: RenderReadiness | undefined
  onOpenInOfflineBrowserTab?: (() => void) | undefined
}): JSX.Element {
  const revisionId = () => props.body.revision.ref?.revisionId ?? ''
  const view = () => artifactViewState(props.workerId, revisionId())
  const raster = createMemo(() => props.visible && props.body.revision.kind === ArtifactKind.IMAGE
    ? inspectArtifactRaster(props.body.bytes, props.body.revision.mediaType)
    : undefined)
  return (
    <Show when={props.document} keyed fallback={<p role="status">The saved artifact could not be read.</p>}>
      {document => (
        <Switch>
          <Match when={document.kind === 'report' && document.value}>
            {report => (
              <ArtifactReportBody
                report={report()}
                revisionOrdinal={props.body.revision.ordinal}
                visible={props.visible}
                view={view()}
                dataOnly={props.dataOnly === true}
                inline={props.inline}
                readiness={props.readiness}
              />
            )}
          </Match>
          <Match when={document.kind === 'chart' && document.value}>
            {chart => <ChartResultBody source={chart()} sectionTitle={props.body.revision.title} dataOnly={props.dataOnly} />}
          </Match>
          <Match when={document.kind === 'table' && document.value}>
            {table => (
              <ArtifactDelimitedTable table={table()} workerId={props.workerId} revisionId={revisionId()} inline={props.inline} />
            )}
          </Match>
          <Match when={document.kind === 'markdown'
            ? document
            : undefined}
          >
            {markdown => (
              <MarkdownText
                text={markdown().value}
                context={{
                  ...artifactMarkdownViewContext(view(), 'document', props.readiness),
                  sourceViewInParent: props.body.revision.kind === ArtifactKind.MERMAID,
                }}
              />
            )}
          </Match>
          <Match when={document.kind === 'html'}>
            <ArtifactHtmlPreview
              bytes={props.body.bytes}
              visible={props.visible}
              onOpenInOfflineBrowserTab={props.onOpenInOfflineBrowserTab}
            />
          </Match>
          <Match when={document.kind === 'image'}>
            <ArtifactRaster
              source={raster()}
              title={props.body.revision.title}
              visible={props.visible}
              inline={props.inline}
              view={view()}
              readiness={props.readiness}
            />
          </Match>
          <Match when={document.kind === 'svg'}>
            <PanZoomImage
              content={props.body.bytes}
              mimeType="image/svg+xml"
              name={props.body.revision.title}
              zoom={view().state.rasterZoom}
              onZoomChange={mode => view().setState('rasterZoom', mode)}
              inline={props.inline}
              class={props.inline
                ? artifactPanZoomInline
                : artifactPanZoomTab}
            />
          </Match>
          <Match when={document.kind === 'pdf'}>
            <ArtifactPdf
              bytes={props.body.bytes}
              title={props.body.revision.title}
              visible={props.visible}
            />
          </Match>
          <Match when={document.kind === 'binary'}>
            <p>
              {props.body.revision.fileName || props.body.revision.title}
              {' '}
              ·
              {' '}
              {props.body.revision.mediaType}
              {' '}
              ·
              {' '}
              {formatBytes(props.body.bytes.byteLength)}
            </p>
          </Match>
        </Switch>
      )}
    </Show>
  )
}
