import type { JSX } from 'solid-js'
import type { ArtifactInlineContext } from './artifactInlineContext'
import type { MarkdownArtifactCandidate } from '~/lib/markdownSegments'
import { createMemo, Show } from 'solid-js'
import { ArtifactActions } from './ArtifactActions'
import { artifactViewAddress } from './artifactData'
import { ArtifactDelimited } from './ArtifactDelimited'
import { markdownArtifactLocator } from './artifactDiscovery'

export function ArtifactOccurrence(props: {
  context?: ArtifactInlineContext | undefined
  candidate?: MarkdownArtifactCandidate | undefined
  part?: number | undefined
  locator?: string | undefined
  measure?: boolean | undefined
  displayHeld?: boolean | undefined
  children: JSX.Element
}): JSX.Element {
  const locator = () => {
    const candidate = props.candidate
    return props.locator ?? (candidate === undefined
      ? undefined
      : markdownArtifactLocator(props.part ?? 0, candidate))
  }
  const result = () => {
    const key = locator()
    return key === undefined
      ? undefined
      : props.context?.lookup(key)
  }
  const view = () => {
    const selected = result()?.result
    return selected?.case === 'view'
      ? selected.value
      : undefined
  }
  const revision = () => view()?.revision
  const address = createMemo(() => artifactViewAddress(view()))
  const diagnostic = () => {
    const selected = result()?.result
    return selected?.case === 'diagnostic'
      ? selected.value
      : undefined
  }
  const table = () => props.candidate?.kind === 'csv' || props.candidate?.kind === 'tsv'
  const promotion = () => {
    const context = props.context
    const observed = revision()
    const ref = observed?.ref
    if (!context || context.workspaceArchived || !observed || !ref || view()?.origin?.messageId !== context.messageId)
      return undefined
    return {
      workerId: context.workerId,
      workspaceId: context.workspaceId,
      candidate: {
        ref,
        messageId: context.messageId,
        seq: context.messageSeq,
        title: observed.title,
        kind: observed.kind,
        ordinal: observed.ordinal,
      },
    }
  }
  return (
    <div
      style={{ display: 'contents' }}
      data-artifact-revision={revision()?.ref?.revisionId}
      data-artifact-title={revision()?.title}
      data-artifact-ordinal={revision()?.ordinal.toString()}
    >
      <Show when={!props.measure && table()} fallback={props.children}>
        <ArtifactDelimited
          address={address()}
          workerId={props.context?.workerId ?? ''}
          visible={props.context?.visible() === true}
          displayHeld={props.displayHeld}
          fallback={props.children}
        />
      </Show>
      <Show when={!props.measure && diagnostic()}>{reason => <p role="status">{reason()}</p>}</Show>
      <Show when={!props.measure && locator() !== undefined && (address() !== undefined || props.context?.failed())}>
        <ArtifactActions
          address={address()}
          open={props.context?.open}
          promotion={promotion()}
          onRetry={props.context?.failed()
            ? props.context.retry
            : undefined}
        />
      </Show>
    </div>
  )
}
