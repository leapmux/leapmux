import type { JSX } from 'solid-js'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactReportTable } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { fromBinary } from '@bufbuild/protobuf'
import Check from 'lucide-solid/icons/check'
import Copy from 'lucide-solid/icons/copy'
import { createMemo, createSignal, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ArtifactReportTableSchema } from '~/generated/proto/leapmux/v1/artifact_report_pb'
import { copyTextToClipboard } from '~/lib/clipboard'
import { copyGfmTable } from './artifactExport'
import { artifactActionGhost, artifactActionOutline } from './artifacts.css'
import { ArtifactTable } from './ArtifactTable'
import { artifactViewKey, artifactViewState } from './artifactViewState'
import { parseDelimitedTable } from './parseDelimitedTable'
import { useArtifactBody } from './useArtifactBody'

export function CopyDelimitedMarkdown(props: { table: ArtifactReportTable, compact?: boolean }) {
  const [copied, setCopied] = createSignal<boolean>()
  return (
    <>
      <button
        type="button"
        class={props.compact
          ? artifactActionGhost
          : artifactActionOutline}
        onClick={() => void copyTextToClipboard(copyGfmTable(props.table)).then(setCopied)}
      >
        <Icon
          icon={copied() === true
            ? Check
            : Copy}
          size="xs"
        />
        <span>Copy as Markdown</span>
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
  hideCopy?: boolean
}) {
  const view = () => artifactViewState(props.workerId, props.revisionId)
  return (
    <>
      <ArtifactTable
        table={props.table}
        sort={view().state.sorts[artifactViewKey(props.table.id)]}
        onSort={sort => view().setState('sorts', artifactViewKey(props.table.id), sort)}
      />
      <Show when={!props.hideCopy}>
        <CopyDelimitedMarkdown table={props.table} />
      </Show>
    </>
  )
}

export function ArtifactDelimited(props: {
  workerId: string
  address?: ArtifactAddress | undefined
  table?: ArtifactReportTable | undefined
  source?: string | undefined
  kind?: 'csv' | 'tsv' | undefined
  visible: boolean
  displayHeld?: boolean | undefined
  hideCopy?: boolean
  fallback: JSX.Element
}): JSX.Element {
  const localTable = createMemo(() => {
    if (props.table !== undefined)
      return props.table
    return props.source !== undefined && props.kind !== undefined
      ? parseDelimitedTable(props.kind, props.source)
      : undefined
  })
  const { body, error, retry } = useArtifactBody(
    () => localTable() === undefined && props.visible
      ? props.address
      : undefined,
    () => props.workerId,
    () => ArtifactRepresentation.DELIMITED_TABLE,
  )
  const remoteTable = createMemo(() => {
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
  const resolvedTable = createMemo(() => localTable() ?? remoteTable())
  const shownTable = createMemo<ArtifactReportTable | undefined>(previous => props.displayHeld
    ? previous
    : resolvedTable())
  return (
    <>
      <Show when={shownTable()} keyed fallback={props.fallback}>
        {table => (
          <ArtifactDelimitedTable
            table={table}
            workerId={props.workerId}
            revisionId={props.address?.ref?.revisionId ?? ''}
            hideCopy={props.hideCopy === true}
          />
        )}
      </Show>
      <Show when={!shownTable() && error() !== undefined}>
        <p role="status">The table preview is unavailable.</p>
        <button type="button" class={artifactActionGhost} onClick={retry}>Retry</button>
      </Show>
    </>
  )
}
