import type { JSX } from 'solid-js'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactReportTable } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { fromBinary } from '@bufbuild/protobuf'
import { createMemo, createSignal, Match, Show, Switch } from 'solid-js'
import { ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactReportTableSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { copyTextToClipboard } from '~/lib/clipboard'
import { copyGfmTable } from './artifactExport'
import { ArtifactTable } from './ArtifactTable'
import { artifactViewKey, artifactViewState } from './artifactViewState'
import { useArtifactBody } from './useArtifactBody'

export function CopyDelimitedMarkdown(props: { table: ArtifactReportTable }) {
  const [copied, setCopied] = createSignal<boolean>()
  return (
    <>
      <button type="button" class="outline" onClick={() => void copyTextToClipboard(copyGfmTable(props.table)).then(setCopied)}>
        Copy as Markdown
      </button>
      <Show when={copied() !== undefined}>
        <span role="status">
          {copied()
            ? 'Copied'
            : 'Copy failed'}
        </span>
      </Show>
    </>
  )
}

export function ArtifactDelimitedTable(props: {
  table: ArtifactReportTable
  workerId: string
  revisionId: string
}) {
  const view = () => artifactViewState(props.workerId, props.revisionId)
  return (
    <>
      <ArtifactTable
        table={props.table}
        sort={view().state.sorts[artifactViewKey(props.table.id)]}
        onSort={sort => view().setState('sorts', artifactViewKey(props.table.id), sort)}
      />
      <CopyDelimitedMarkdown table={props.table} />
    </>
  )
}

export function ArtifactDelimited(props: {
  workerId: string
  address: ArtifactAddress
  visible: boolean
  fallback: JSX.Element
}): JSX.Element {
  const { body, error, retry } = useArtifactBody(
    () => props.visible ? props.address : undefined,
    () => props.workerId,
    () => ArtifactRepresentation.DELIMITED_TABLE,
  )
  const table = createMemo(() => {
    const loaded = body()
    if (loaded === undefined)
      return undefined
    try {
      return fromBinary(ArtifactReportTableSchema, loaded.bytes)
    }
    catch {
      return undefined
    }
  })
  return (
    <Switch fallback={props.fallback}>
      <Match when={table()} keyed>
        {data => (
          <ArtifactDelimitedTable table={data} workerId={props.workerId} revisionId={props.address.ref?.revisionId ?? ''} />
        )}
      </Match>
      <Match when={error() !== undefined}>
        {props.fallback}
        <p role="status">The table preview is unavailable.</p>
        <button type="button" onClick={retry}>Retry</button>
      </Match>
    </Switch>
  )
}
