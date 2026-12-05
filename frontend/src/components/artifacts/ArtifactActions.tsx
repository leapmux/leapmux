import type { JSX } from 'solid-js'
import type { ArtifactRevisionCandidate } from './artifactDiscovery'
import type { ArtifactAddress, ArtifactRevision } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactViewMode } from '~/stores/tab.types'
import { createSignal, Show } from 'solid-js'
import { ArtifactRevisionPicker } from './ArtifactRevisionPicker'
import { artifactToolbar } from './artifacts.css'

export function ArtifactActions(props: {
  address?: ArtifactAddress | undefined
  open?: ((address: ArtifactAddress, mode?: ArtifactViewMode) => void) | undefined
  html?: boolean
  onDownload?: (() => void) | undefined
  onRetry?: (() => void) | undefined
  promotion?: { workerId: string, workspaceId: string, candidate: ArtifactRevisionCandidate } | undefined
}): JSX.Element {
  const [choosing, setChoosing] = createSignal(false)
  const [promoted, setPromoted] = createSignal<ArtifactRevision>()
  let promotionTrigger: HTMLButtonElement | undefined
  const close = () => {
    setChoosing(false)
    promotionTrigger?.focus()
  }
  return (
    <div class={artifactToolbar}>
      <Show when={props.address !== undefined && props.open !== undefined}>
        <Show
          when={props.html}
          fallback={
            <button type="button" onClick={() => props.address && props.open?.(props.address)}>Open in tab</button>
          }
        >
          <button type="button" onClick={() => props.address && props.open?.(props.address, 'source')}>Source</button>
          <button type="button" onClick={() => props.address && props.open?.(props.address, 'preview')}>Open interactive preview</button>
        </Show>
      </Show>
      <Show when={props.onDownload !== undefined}>
        <button type="button" onClick={() => props.onDownload?.()}>Download</button>
      </Show>
      <Show when={props.onRetry !== undefined}>
        <button type="button" onClick={() => props.onRetry?.()}>Retry</button>
      </Show>
      <Show when={props.promotion}>
        <button ref={promotionTrigger} type="button" onClick={() => setChoosing(true)}>Save as revision</button>
      </Show>
      <Show when={choosing()
        ? props.promotion
        : undefined}
      >
        {promotion => (
          <ArtifactRevisionPicker
            target={{ kind: 'candidate', candidate: promotion().candidate }}
            workerId={promotion().workerId}
            workspaceId={promotion().workspaceId}
            close={close}
            saved={(revision) => {
              setPromoted(revision)
              close()
            }}
          />
        )}
      </Show>
      <Show when={promoted()?.address && props.open
        ? promoted()
        : undefined}
      >
        {revision => (
          <button
            type="button"
            onClick={() => {
              const address = revision().address
              if (address)
                props.open?.(address)
            }}
          >
            {`Open saved revision ${revision().ordinal}`}
          </button>
        )}
      </Show>
    </div>
  )
}
