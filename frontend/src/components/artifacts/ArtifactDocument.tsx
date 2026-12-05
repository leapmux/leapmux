import type { JSX } from 'solid-js'
import type { ArtifactBody } from './artifactData'
import { fromBinary, fromJsonString } from '@bufbuild/protobuf'
import { createMemo, Match, Show, Switch } from 'solid-js'
import { MarkdownText } from '~/components/chat/MarkdownText'
import { readArtifactChart } from '~/components/chat/model/artifactChart'
import { ChartResultBody } from '~/components/chat/results/chartResult'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactChartSnapshotSchema, ArtifactReportSchema, ArtifactReportTableSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { CopyDelimitedMarkdown } from './ArtifactDelimited'
import { ArtifactHtmlPreview } from './ArtifactHtmlPreview'
import { ArtifactRaster } from './ArtifactRaster'
import { ArtifactReportBody } from './ArtifactReportBody'
import { fencedArtifactMarkdown } from './artifactReportModel'
import { ArtifactTable } from './ArtifactTable'
import { artifactViewState } from './artifactViewState'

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
    default:
      throw new Error('Unsupported artifact type')
  }
}

export function ArtifactDocument(props: {
  workerId: string
  body: ArtifactBody
  visible: boolean
  dataOnly?: boolean
}): JSX.Element {
  const value = createMemo(() => {
    try {
      return documentValue(props.body)
    }
    catch {
      return undefined
    }
  })
  const view = () => artifactViewState(props.workerId, props.body.revision.address?.ref?.revisionId ?? '')
  return (
    <Show when={value()} fallback={<p role="status">The saved artifact could not be read.</p>}>
      {document => (
        <Switch>
          <Match when={document().kind === 'report'
            ? (document() as Extract<ReturnType<typeof documentValue>, { kind: 'report' }>).value
            : undefined}
          >
            {report => <ArtifactReportBody report={report()} revisionOrdinal={props.body.revision.ordinal} visible={props.visible} view={view()} dataOnly={props.dataOnly === true} />}
          </Match>
          <Match when={document().kind === 'chart'
            ? (document() as Extract<ReturnType<typeof documentValue>, { kind: 'chart' }>).value
            : undefined}
          >
            {chart => <ChartResultBody source={chart()} />}
          </Match>
          <Match when={document().kind === 'table'
            ? (document() as Extract<ReturnType<typeof documentValue>, { kind: 'table' }>).value
            : undefined}
          >
            {table => (
              <>
                <ArtifactTable table={table()} />
                <CopyDelimitedMarkdown table={table()} />
              </>
            )}
          </Match>
          <Match when={document().kind === 'markdown'}>
            <MarkdownText
              text={(document() as Extract<ReturnType<typeof documentValue>, { kind: 'markdown' }>).value}
              context={{ sourceViewInParent: props.body.revision.kind === ArtifactKind.MERMAID }}
            />
          </Match>
          <Match when={document().kind === 'html'}>
            <ArtifactHtmlPreview bytes={props.body.bytes} visible={props.visible} />
          </Match>
          <Match when={document().kind === 'image'}>
            <ArtifactRaster
              bytes={props.body.bytes}
              mediaType={props.body.revision.mediaType}
              title={props.body.revision.title}
              visible={props.visible}
            />
          </Match>
          <Match when={document().kind === 'binary'}>
            <p>
              {props.body.revision.fileName || props.body.revision.title}
              {' '}
              ·
              {' '}
              {props.body.revision.mediaType}
            </p>
          </Match>
        </Switch>
      )}
    </Show>
  )
}
