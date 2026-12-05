import type { ArtifactRevisionCandidate } from './artifactDiscovery'
import type { ArtifactAddress, ArtifactRevision } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { workerArtifact } from '~/api/workerRpc'
import { Dialog } from '~/components/common/Dialog'
import { DropdownMenu, DropdownMenuCheckableItem } from '~/components/common/DropdownMenu'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ChannelError } from '~/lib/channelError'
import { workspaceArtifactDiscovery } from './artifactDiscovery'
import { invalidateArtifactHistory } from './artifactHistory'
import { artifactScroll, artifactStack, artifactToolbar } from './artifacts.css'

function describeRevisionCandidate(candidate: ArtifactRevisionCandidate): string {
  const message = `${candidate.title} v${candidate.ordinal} · message ${candidate.seq}`
  return candidate.position === undefined
    ? message
    : `${message}, block ${candidate.position}`
}

export function ArtifactRevisionPicker(props: {
  target: { kind: 'base', revision: ArtifactRevision, address: ArtifactAddress } | { kind: 'candidate', candidate: ArtifactRevisionCandidate }
  workerId: string
  workspaceId: string
  close: () => void
  saved: (revision: ArtifactRevision) => void
}) {
  const [search, setSearch] = createSignal('')
  const [selectedId, setSelectedId] = createSignal<string>()
  const [saving, setSaving] = createSignal(false)
  const [error, setError] = createSignal('')
  const queue = () => workspaceArtifactDiscovery(props.workspaceId)
  const choices = createMemo(() => {
    const target = props.target
    return target.kind === 'base'
      ? queue().candidates(props.workerId, target.revision.kind, target.address.ref?.artifactId ?? '')
      : queue().candidates(props.workerId, target.candidate.kind, target.candidate.ref.artifactId)
  })
  const labels = createMemo(() => {
    const counts = new Map<string, number>()
    const target = props.target
    const comparable = target.kind === 'candidate'
      ? [
          ...choices(),
          target.candidate,
        ]
      : choices()
    for (const choice of comparable) {
      const label = describeRevisionCandidate(choice)
      counts.set(label, (counts.get(label) ?? 0) + 1)
    }
    return counts
  })
  const label = (candidate: ArtifactRevisionCandidate) => {
    const description = describeRevisionCandidate(candidate)
    return (labels().get(description) ?? 0) > 1
      ? `${description} · revision ${candidate.ref.revisionId}`
      : description
  }
  const matches = createMemo(() => {
    const query = search().trim().toLocaleLowerCase()
    return choices().filter(candidate => label(candidate).toLocaleLowerCase().includes(query)).slice(0, 50)
  })
  const selection = () => choices().find(candidate => candidate.ref.revisionId === selectedId())
  const controller = new AbortController()
  let menu: HTMLElement | undefined
  onCleanup(() => controller.abort())

  async function save() {
    const selected = selection()
    if (selected === undefined || saving())
      return
    const workerId = props.workerId
    const target = props.target
    const candidate = target.kind === 'candidate'
      ? target.candidate
      : selected
    const base = target.kind === 'base'
      ? target.address
      : create(ArtifactAddressSchema, {
          ref: selected.ref,
          source: {
            reference: { case: 'messageId', value: selected.messageId },
          },
        })
    setSaving(true)
    setError('')
    try {
      const result = await workerArtifact.linkArtifactRevision(workerId, {
        base,
        candidate: candidate.ref,
        candidateMessageId: candidate.messageId,
      }, { signal: controller.signal })
      controller.signal.throwIfAborted()
      invalidateArtifactHistory(workerId, base.ref?.artifactId)
      props.saved(result)
    }
    catch (failure) {
      if (!controller.signal.aborted) {
        setError(failure instanceof ChannelError && failure.code === Code.Aborted
          ? 'This version already has a successor. Open the latest version and try again.'
          : 'Could not save the revision. The source message may be unavailable or archived.')
      }
    }
    finally {
      if (!controller.signal.aborted)
        setSaving(false)
    }
  }

  return (
    <Dialog title="Save as revision" busy={saving()} onClose={props.close}>
      <div class={artifactStack}>
        <p>
          {props.target.kind === 'base'
            ? `Base: ${props.target.revision.title} v${props.target.revision.ordinal}`
            : `Candidate: ${label(props.target.candidate)}`}
        </p>
        <Show when={choices().length > 0} fallback={<p>Saving requires a source message. Open a chat with another artifact of this kind to select it here.</p>}>
          <DropdownMenu
            as="div"
            popoverRef={(element) => { menu = element }}
            trigger={trigger => (
              <button type="button" class="outline" disabled={saving()} {...trigger}>
                {selection()
                  ? label(selection()!)
                  : props.target.kind === 'base'
                    ? 'Choose a candidate'
                    : 'Choose a base revision'}
              </button>
            )}
          >
            <input type="search" aria-label="Filter artifact revisions" value={search()} onInput={event => setSearch(event.currentTarget.value)} />
            <div class={artifactScroll}>
              <For each={matches()} fallback={<p>No revisions match.</p>}>
                {candidate => (
                  <DropdownMenuCheckableItem
                    kind="radio"
                    label={label(candidate)}
                    revealClippedLabel
                    checked={selectedId() === candidate.ref.revisionId}
                    onSelect={() => {
                      setSelectedId(candidate.ref.revisionId)
                      menu?.hidePopover()
                    }}
                  />
                )}
              </For>
            </div>
          </DropdownMenu>
        </Show>
        <Show when={error()}><p role="alert">{error()}</p></Show>
        <div class={artifactToolbar}>
          <button type="button" disabled={saving()} onClick={() => props.close()}>Cancel</button>
          <button type="button" disabled={selection() === undefined || saving()} onClick={() => void save()}>Save revision</button>
        </div>
      </div>
    </Dialog>
  )
}
