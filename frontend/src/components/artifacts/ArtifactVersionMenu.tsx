import type { ArtifactAddress, ArtifactRevision } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createEffect, createSignal, For, onCleanup, Show } from 'solid-js'
import { workerArtifact } from '~/api/workerRpc'
import { onArtifactHistoryChange } from './artifactHistory'
import { artifactToolbar } from './artifacts.css'

export function ArtifactVersionMenu(props: {
  workerId: string
  address: ArtifactAddress
  current: bigint
  visible: boolean
  open: (address: ArtifactAddress) => void
}) {
  const [versions, setVersions] = createSignal<ArtifactRevision[]>([])
  const [earlier, setEarlier] = createSignal(0n)
  const [failed, setFailed] = createSignal(false)
  const [refresh, setRefresh] = createSignal(0)
  const [loading, setLoading] = createSignal(false)
  let current: AbortController | undefined

  function load(before: bigint, append: boolean) {
    if (!props.visible)
      return
    current?.abort()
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
        setLoading(false)
      },
      () => {
        if (!controller.signal.aborted) {
          setFailed(true)
          setLoading(false)
        }
      },
    )
  }

  createEffect(() => {
    const artifactId = props.address.ref?.artifactId
    if (!props.visible || !artifactId)
      return
    onCleanup(onArtifactHistoryChange(props.workerId, artifactId, () => setRefresh(value => value + 1)))
  })
  createEffect(() => {
    refresh()
    if (props.visible) {
      load(0n, false)
      onCleanup(() => current?.abort())
    }
  })

  const newest = () => versions()[0]
  const open = (revision: ArtifactRevision) => {
    if (revision.address !== undefined)
      props.open(revision.address)
  }
  return (
    <div class={artifactToolbar}>
      <details>
        <summary>{`Version ${props.current}`}</summary>
        <div aria-busy={loading()}>
          <For each={versions()}>
            {revision => (
              <button
                type="button"
                disabled={revision.ordinal === props.current}
                onClick={() => open(revision)}
              >
                {`Version ${revision.ordinal} · ${revision.title}`}
              </button>
            )}
          </For>
          <Show when={earlier() > 0n}>
            <button type="button" disabled={loading()} onClick={() => load(earlier(), true)}>Earlier versions</button>
          </Show>
          <Show when={failed()}>
            <span role="status">Revision history is unavailable.</span>
            <button type="button" onClick={() => setRefresh(value => value + 1)}>Retry</button>
          </Show>
        </div>
      </details>
      <Show when={(newest()?.ordinal ?? 0n) > props.current
        ? newest()
        : undefined}
      >
        {revision => (
          <button type="button" onClick={() => open(revision())}>{`View revision ${revision().ordinal}`}</button>
        )}
      </Show>
    </div>
  )
}
