import type { ArtifactRevisionCandidate } from './artifactDiscovery'
import type { ArtifactAddress, ArtifactKind, ArtifactRevision, ArtifactRevisionView } from '~/generated/proto/leapmux/v1/artifact_pb'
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
import {
  artifactActionOutline,
  artifactActionPrimary,
  artifactScroll,
  artifactStack,
  artifactToolbar,
} from './artifacts.css'

export interface PendingArtifactCandidate {
  kind: ArtifactKind
  title: string
  messageId: string
  seq: bigint
  resolve: () => Promise<ArtifactRevisionCandidate | undefined>
}

export type ArtifactRevisionPickerTarget
  = | { kind: 'base', revision: ArtifactRevision, address: ArtifactAddress }
    | { kind: 'candidate', candidate: ArtifactRevisionCandidate }
    | { kind: 'pending', candidate: PendingArtifactCandidate }

function describeRevisionCandidate(candidate: ArtifactRevisionCandidate): string {
  const message = `${candidate.title} v${candidate.ordinal} · message ${candidate.seq}`
  return candidate.position === undefined
    ? message
    : `${message}, block ${candidate.position}`
}

function addressForCandidate(candidate: ArtifactRevisionCandidate, ref = candidate.ref): ArtifactAddress {
  return create(ArtifactAddressSchema, {
    ref,
    source: {
      reference: { case: 'messageId', value: candidate.messageId },
    },
  })
}

export function ArtifactRevisionPicker(props: {
  target: ArtifactRevisionPickerTarget
  workerId: string
  workspaceId: string
  close: () => void
  saved: (view: ArtifactRevisionView) => void
}) {
  const [search, setSearch] = createSignal('')
  const [selectedId, setSelectedId] = createSignal<string>()
  const [saving, setSaving] = createSignal(false)
  const [error, setError] = createSignal('')
  const [head, setHead] = createSignal<ArtifactRevisionView>()
  const [loadingBase, setLoadingBase] = createSignal(false)
  const queue = () => workspaceArtifactDiscovery(props.workspaceId)
  const choices = createMemo(() => {
    const target = props.target
    if (target.kind === 'base')
      return queue().candidates(props.workerId, target.revision.kind, target.address.ref?.artifactId ?? '')
    if (target.kind === 'candidate')
      return queue().candidates(props.workerId, target.candidate.kind, target.candidate.ref.artifactId)
    return queue().candidates(props.workerId, target.candidate.kind, '')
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
  const baseAddress = createMemo(() => {
    if (props.target.kind === 'base')
      return props.target.address
    const choice = selection()
    const ref = head()?.revision?.ref
    if (choice && ref?.revisionId && ref.artifactId === choice.ref.artifactId)
      return addressForCandidate(choice, ref)
    return undefined
  })
  const selectedLabel = () => {
    const choice = selection()
    if (!choice) {
      return props.target.kind === 'base'
        ? 'Choose a candidate'
        : 'Choose a base revision'
    }
    const latest = head()?.revision
    if (!latest || latest.ref?.revisionId === choice.ref.revisionId)
      return label(choice)
    const title = `${latest.title} v${latest.ordinal}`
    const seq = head()?.origin?.messageSeq ?? 0n
    return seq > 0n
      ? `${title} · message ${seq}`
      : title
  }
  const controller = new AbortController()
  let menu: HTMLElement | undefined
  let baseRequest: AbortController | undefined
  onCleanup(() => {
    controller.abort()
    baseRequest?.abort()
  })

  async function choose(candidate: ArtifactRevisionCandidate) {
    setSelectedId(candidate.ref.revisionId)
    menu?.hidePopover()
    setError('')
    if (props.target.kind === 'base')
      return
    baseRequest?.abort()
    const request = new AbortController()
    baseRequest = request
    setHead(undefined)
    setLoadingBase(true)
    try {
      const response = await workerArtifact.listArtifactRevisions(props.workerId, {
        address: addressForCandidate(candidate),
        limit: 1,
      }, { signal: request.signal })
      if (request.signal.aborted)
        return
      const latest = response.revisions[0]
      const ref = latest?.revision?.ref
      if (!ref?.revisionId || ref.artifactId !== candidate.ref.artifactId)
        throw new Error('The current base revision is unavailable.')
      setHead(latest)
    }
    catch {
      if (!request.signal.aborted)
        setError('Could not read the current base revision. Choose the base again to retry.')
    }
    finally {
      if (!request.signal.aborted)
        setLoadingBase(false)
    }
  }

  async function save() {
    const selected = selection()
    const base = baseAddress()
    if (selected === undefined || base === undefined || saving())
      return
    const workerId = props.workerId
    const target = props.target
    setSaving(true)
    setError('')
    try {
      let candidate: ArtifactRevisionCandidate | undefined
      if (target.kind === 'candidate')
        candidate = target.candidate
      else if (target.kind === 'base')
        candidate = selected
      else
        candidate = await target.candidate.resolve()
      if (candidate === undefined) {
        if (!controller.signal.aborted)
          setError('Could not save the artifact candidate. Try again.')
        return
      }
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

  const targetDescription = () => {
    const target = props.target
    if (target.kind === 'base')
      return `Base: ${target.revision.title} v${target.revision.ordinal}`
    if (target.kind === 'candidate')
      return `Candidate: ${label(target.candidate)}`
    return `Candidate: ${target.candidate.title} · message ${target.candidate.seq}`
  }

  return (
    <Dialog title="Save as revision" busy={saving()} onClose={props.close}>
      <div class={artifactStack}>
        <p>{targetDescription()}</p>
        <Show when={choices().length > 0} fallback={<p>Saving requires a source message. Turn another visual of this kind into an artifact first to select it here.</p>}>
          <DropdownMenu
            as="div"
            popoverRef={(element) => { menu = element }}
            trigger={trigger => (
              <button type="button" class="outline" disabled={saving()} {...trigger}>
                {selectedLabel()}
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
                    onSelect={() => void choose(candidate)}
                  />
                )}
              </For>
            </div>
          </DropdownMenu>
        </Show>
        <Show when={loadingBase()}><p role="status">Loading the current base revision…</p></Show>
        <Show when={error()}><p role="alert">{error()}</p></Show>
        <div class={artifactToolbar}>
          <button type="button" class={artifactActionOutline} disabled={saving()} onClick={() => props.close()}>Cancel</button>
          <button type="button" class={artifactActionPrimary} disabled={selection() === undefined || baseAddress() === undefined || saving()} onClick={() => void save()}>Save revision</button>
        </div>
      </div>
    </Dialog>
  )
}
