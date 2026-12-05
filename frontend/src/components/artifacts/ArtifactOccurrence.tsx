import type { JSX } from 'solid-js'
import type { ArtifactInlineContext } from './artifactInlineContext'
import type { MarkdownArtifactCandidate } from '~/lib/markdownSegments'
import { Show } from 'solid-js'
import { ArtifactActions } from './ArtifactActions'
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
  const revision = () => {
    const selected = result()?.result
    return selected?.case === 'revision'
      ? selected.value
      : undefined
  }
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
    const ref = observed?.address?.ref
    if (!context || context.workspaceArchived || !observed || !ref || observed.originMessageId !== context.messageId)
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
      data-artifact-revision={revision()?.address?.ref?.revisionId}
      data-artifact-title={revision()?.title}
      data-artifact-ordinal={revision()?.ordinal.toString()}
    >
      <Show when={!props.measure && table()} fallback={props.children}>
        <ArtifactDelimited
          address={revision()?.address}
          workerId={props.context?.workerId ?? ''}
          visible={props.context?.visible() === true}
          displayHeld={props.displayHeld}
          fallback={props.children}
        />
      </Show>
      <Show when={!props.measure && diagnostic()}>{reason => <p role="status">{reason()}</p>}</Show>
      <Show when={!props.measure && locator() !== undefined && (revision()?.address !== undefined || props.context?.failed())}>
        <ArtifactActions
          address={revision()?.address}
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
