import type { ArtifactAddress, ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createEffect, createSignal, For, onCleanup, Show } from 'solid-js'
import { workerArtifact } from '~/api/workerRpc'
import { artifactViewAddress } from './artifactData'
import { onArtifactHistoryChange } from './artifactHistory'
import {
  artifactVersionDetails,
  artifactVersionGroup,
  artifactVersionMenu,
  artifactVersionOption,
  artifactVersionSummary,
  artifactVersionUpdateButton,
} from './artifacts.css'

export function ArtifactVersionMenu(props: {
  workerId: string
  address: ArtifactAddress
  current: bigint
  visible: boolean
  open: (address: ArtifactAddress) => void
}) {
  const [versions, setVersions] = createSignal<ArtifactRevisionView[]>([])
  const [earlier, setEarlier] = createSignal(0n)
  const [failed, setFailed] = createSignal(false)
  const [loading, setLoading] = createSignal(false)
  let current: AbortController | undefined
  let refreshPending = false

  function load(before: bigint, append: boolean) {
    if (current || !props.visible)
      return
    const controller = new AbortController()
    current = controller
    setLoading(true)
    setFailed(false)
    void workerArtifact.listArtifactRevisions(props.workerId, { address: props.address, beforeOrdinal: before }, { signal: controller.signal }).then(
      (result) => {
        if (controller.signal.aborted)
          return
        setVersions(versions => append
          ? [
              ...versions,
              ...result.revisions,
            ]
          : result.revisions)
        setEarlier(result.nextBeforeOrdinal)
      },
      () => {
        if (!controller.signal.aborted)
          setFailed(true)
      },
    ).finally(() => {
      if (current !== controller)
        return
      current = undefined
      setLoading(false)
      if (refreshPending) {
        refreshPending = false
        load(0n, false)
      }
    })
  }

  function refresh() {
    if (current)
      refreshPending = true
    else
      load(0n, false)
  }

  createEffect(() => {
    const artifactId = props.address.ref?.artifactId
    if (!props.visible || !artifactId)
      return
    const unsubscribe = onArtifactHistoryChange(props.workerId, artifactId, refresh)
    load(0n, false)
    onCleanup(() => {
      unsubscribe()
      current?.abort()
      current = undefined
      refreshPending = false
    })
  })

  let detailsRef: HTMLDetailsElement | undefined
  const newest = () => versions()[0]
  const open = (view: ArtifactRevisionView) => {
    const address = artifactViewAddress(view)
    if (detailsRef)
      detailsRef.open = false
    if (address)
      props.open(address)
  }
  return (
    <div class={artifactVersionGroup}>
      <details ref={detailsRef} class={artifactVersionDetails}>
        <summary class={artifactVersionSummary}>{`Version ${props.current}`}</summary>
        <div class={artifactVersionMenu} aria-busy={loading()}>
          <For each={versions()}>
            {view => (
              <Show when={view.revision}>
                {revision => (
                  <button
                    type="button"
                    class={artifactVersionOption}
                    disabled={revision().ordinal === props.current}
                    onClick={() => open(view)}
                  >
                    {`Version ${revision().ordinal} · ${revision().title}`}
                  </button>
                )}
              </Show>
            )}
          </For>
          <Show when={earlier() > 0n}>
            <button type="button" class={artifactVersionOption} disabled={loading()} onClick={() => load(earlier(), true)}>Earlier versions</button>
          </Show>
          <Show when={failed()}>
            <span role="status">Revision history is unavailable.</span>
            <button type="button" class={artifactVersionOption} onClick={refresh}>Retry</button>
          </Show>
        </div>
      </details>
      <Show when={(newest()?.revision?.ordinal ?? 0n) > props.current
        ? newest()
        : undefined}
      >
        {view => (
          <button type="button" class={artifactVersionUpdateButton} onClick={() => open(view())}>{`View revision ${view().revision?.ordinal}`}</button>
        )}
      </Show>
    </div>
  )
}
