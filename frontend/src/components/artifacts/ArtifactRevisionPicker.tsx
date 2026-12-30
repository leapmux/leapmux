import type { ArtifactRevisionCandidate } from './artifactDiscovery'
import type {
  ArtifactAddress,
  ArtifactKind,
  ArtifactRevision,
  ArtifactRevisionView,
  ArtifactSummary,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { Code } from '@connectrpc/connect'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { createEffect, createMemo, createSignal, onCleanup, Show } from 'solid-js'
import { workerArtifact } from '~/api/workerRpc'
import { actionsFooter } from '~/components/common/actionsFooter.css'
import { ClippedText } from '~/components/common/ClippedText'
import { Dialog } from '~/components/common/Dialog'
import { Icon } from '~/components/common/Icon'
import { SelectMenu } from '~/components/common/SelectMenu'
import { ArtifactListScope } from '~/generated/proto/leapmux/v1/artifact_pb'
import { ChannelError } from '~/lib/channelError'
import { fieldTriggerChevron, fullWidthFieldTrigger } from '~/styles/shared.css'
import { artifactSummariesFromEntries, libraryArtifactAddress, mergeArtifactSummaries } from './artifactCatalog'
import { invalidateArtifactHistory } from './artifactHistory'
import {
  artifactActionOutline,
  artifactActionPrimary,
  artifactStack,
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
    | {
      kind: 'select-base'
      artifactKind: ArtifactKind
      preferredSourcePath?: string | undefined
      title?: string | undefined
      sourceKindLabel?: string | undefined
      saveErrorMessage?: string | undefined
      onSelect: (base: ArtifactAddress, baseTitle?: string) => Promise<ArtifactRevisionView>
    }

interface PickerChoice {
  artifactId: string
  revisionId: string
  title: string
  ordinal: bigint
  messageId: string
  messageSeq: bigint
  sourcePath: string
  sameFile: boolean
}

function describeChoice(choice: PickerChoice): string {
  const base = choice.messageSeq > 0n
    ? `${choice.title} v${choice.ordinal} · message ${choice.messageSeq}`
    : `${choice.title} v${choice.ordinal}`
  return choice.sameFile
    ? `${base} (same file)`
    : base
}

function describeRevisionCandidate(candidate: ArtifactRevisionCandidate): string {
  const message = `${candidate.title} v${candidate.ordinal} · message ${candidate.seq}`
  return candidate.position === undefined
    ? message
    : `${message}, block ${candidate.position}`
}

function summaryToChoice(summary: ArtifactSummary, preferredSourcePath: string | undefined): PickerChoice | undefined {
  const rev = summary.latest?.revision
  const ref = rev?.ref
  if (!rev || !ref?.artifactId || !ref.revisionId)
    return undefined
  const origin = summary.latest?.origin
  const sameFile = Boolean(preferredSourcePath && summary.sourcePath && summary.sourcePath === preferredSourcePath)
  return {
    artifactId: ref.artifactId,
    revisionId: ref.revisionId,
    title: rev.title || 'Artifact',
    ordinal: rev.ordinal,
    messageId: origin?.messageId ?? '',
    messageSeq: origin?.messageSeq ?? 0n,
    sourcePath: summary.sourcePath,
    sameFile,
  }
}

export function ArtifactRevisionPicker(props: {
  target: ArtifactRevisionPickerTarget
  workerId: string
  workspaceId: string
  close: () => void
  saved: (view: ArtifactRevisionView) => void
}) {
  const [search, setSearch] = createSignal('')
  const [debouncedQuery, setDebouncedQuery] = createSignal('')
  const [selectedId, setSelectedId] = createSignal<string>()
  const [saving, setSaving] = createSignal(false)
  const [loadingChoices, setLoadingChoices] = createSignal(false)
  const [loadingMore, setLoadingMore] = createSignal(false)
  const [loadedItems, setLoadedItems] = createSignal<ArtifactSummary[]>([])
  const [searchedItems, setSearchedItems] = createSignal<ArtifactSummary[]>([])
  const items = createMemo(() => searchedItems().length > 0
    ? mergeArtifactSummaries(searchedItems(), loadedItems())
    : loadedItems())
  const [nextCursor, setNextCursor] = createSignal('')
  const [error, setError] = createSignal('')
  const [head, setHead] = createSignal<ArtifactRevisionView>()
  const [loadingBase, setLoadingBase] = createSignal(false)

  // A transcript update can replace the promotion object without changing
  // the catalog. Keep the open menu and its selection through that update.
  const catalogWorkerId = createMemo(() => props.workerId)
  const targetKind = createMemo((): ArtifactKind => {
    const target = props.target
    if (target.kind === 'base')
      return target.revision.kind
    if (target.kind === 'select-base')
      return target.artifactKind
    return target.candidate.kind
  })

  const excludedArtifactId = createMemo((): string => {
    const target = props.target
    if (target.kind === 'base')
      return target.address.ref?.artifactId ?? ''
    if (target.kind === 'candidate')
      return target.candidate.ref.artifactId
    return ''
  })

  const requireMessageOrigin = createMemo(() => props.target.kind === 'base')
  const preferredSourcePath = createMemo(() => props.target.kind === 'select-base'
    ? props.target.preferredSourcePath
    : undefined)

  const controller = new AbortController()
  let baseRequest: AbortController | undefined
  let listRequest: AbortController | undefined
  onCleanup(() => {
    controller.abort()
    baseRequest?.abort()
    listRequest?.abort()
  })

  createEffect(() => {
    const trimmed = search().trim()
    if (!trimmed) {
      setDebouncedQuery('')
      return
    }
    const timer = globalThis.setTimeout(setDebouncedQuery, 100, trimmed)
    onCleanup(() => globalThis.clearTimeout(timer))
  })

  async function loadPage(cursor: string, append: boolean, query = debouncedQuery()) {
    listRequest?.abort()
    const req = new AbortController()
    listRequest = req
    if (append)
      setLoadingMore(true)
    else
      setLoadingChoices(true)
    setError('')
    try {
      const response = await workerArtifact.listArtifacts(catalogWorkerId(), {
        kinds: [
          targetKind(),
        ],
        query,
        scope: ArtifactListScope.ALL,
        limit: 50,
        cursor,
      }, { signal: req.signal })
      if (req.signal.aborted)
        return
      const artifacts = artifactSummariesFromEntries(response.entries)
      if (query) {
        if (append) {
          setSearchedItems(prev => mergeArtifactSummaries(prev, artifacts))
        }
        else {
          setSearchedItems(artifacts)
        }
      }
      else {
        setSearchedItems([])
        if (append) {
          setLoadedItems(prev => mergeArtifactSummaries(prev, artifacts))
        }
        else {
          setLoadedItems(artifacts)
        }
      }
      setNextCursor(response.nextCursor)
    }
    catch {
      if (!req.signal.aborted)
        setError('Could not load artifacts from the library.')
    }
    finally {
      if (!req.signal.aborted) {
        setLoadingChoices(false)
        setLoadingMore(false)
      }
    }
  }

  createEffect(() => {
    void catalogWorkerId()
    void targetKind()
    setLoadedItems([])
    setSearchedItems([])
    setSelectedId(undefined)
    setHead(undefined)
  })

  createEffect(() => {
    void catalogWorkerId()
    void targetKind()
    const q = debouncedQuery()
    void loadPage('', false, q)
  })

  const choices = createMemo<PickerChoice[]>(() => {
    const exclude = excludedArtifactId()
    const preferred = preferredSourcePath()
    const list: PickerChoice[] = []
    for (const summary of items()) {
      const parsed = summaryToChoice(summary, preferred)
      if (!parsed)
        continue
      if (exclude && parsed.artifactId === exclude)
        continue
      if (requireMessageOrigin() && !parsed.messageId)
        continue
      list.push(parsed)
    }
    if (preferred) {
      list.sort((a, b) => Number(b.sameFile) - Number(a.sameFile))
    }
    return list
  })

  const labelCounts = createMemo(() => {
    const counts = new Map<string, number>()
    for (const choice of choices()) {
      const text = describeChoice(choice)
      counts.set(text, (counts.get(text) ?? 0) + 1)
    }
    return counts
  })

  const label = (choice: PickerChoice): string => {
    const description = describeChoice(choice)
    return (labelCounts().get(description) ?? 0) > 1
      ? `${description} · version ${choice.revisionId}`
      : description
  }

  const menuOptions = createMemo(() =>
    choices().map(choice => ({
      value: choice.revisionId,
      label: label(choice),
    })),
  )

  const selection = () => choices().find(choice => choice.revisionId === selectedId())

  const baseAddress = createMemo<ArtifactAddress | undefined>(() => {
    if (props.target.kind === 'base')
      return props.target.address
    const choice = selection()
    const ref = head()?.revision?.ref
    if (choice && ref?.revisionId && ref.artifactId === choice.artifactId)
      return libraryArtifactAddress(ref.artifactId, ref.revisionId)
    return undefined
  })

  const selectedLabel = () => {
    const choice = selection()
    if (!choice) {
      return props.target.kind === 'base'
        ? 'Choose a candidate'
        : 'Choose a base version'
    }
    const latest = head()?.revision
    if (!latest || latest.ref?.revisionId === choice.revisionId)
      return label(choice)
    return describeChoice({
      ...choice,
      title: latest.title || choice.title,
      ordinal: latest.ordinal,
      messageSeq: head()?.origin?.messageSeq ?? 0n,
    })
  }

  async function choose(choice: PickerChoice) {
    setSelectedId(choice.revisionId)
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
        address: libraryArtifactAddress(choice.artifactId, choice.revisionId),
        limit: 1,
      }, { signal: request.signal })
      if (request.signal.aborted)
        return
      const latest = response.revisions[0]
      const ref = latest?.revision?.ref
      if (!ref?.revisionId || ref.artifactId !== choice.artifactId)
        throw new Error('The current base version is unavailable.')
      setHead(latest)
    }
    catch {
      if (!request.signal.aborted)
        setError('Could not read the current base version. Choose the base again to retry.')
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
      if (target.kind === 'select-base') {
        const baseTitle = head()?.revision?.title || selected.title
        const result = await target.onSelect(base, baseTitle)
        controller.signal.throwIfAborted()
        invalidateArtifactHistory(workerId, base.ref?.artifactId)
        props.saved(result)
        return
      }
      let candidateRef: { artifactId: string, revisionId: string } | undefined
      let candidateMessageId = ''
      if (target.kind === 'candidate') {
        candidateRef = target.candidate.ref
        candidateMessageId = target.candidate.messageId
      }
      else if (target.kind === 'base') {
        candidateRef = { artifactId: selected.artifactId, revisionId: selected.revisionId }
        candidateMessageId = selected.messageId
      }
      else {
        const resolved = await target.candidate.resolve()
        if (resolved) {
          candidateRef = resolved.ref
          candidateMessageId = resolved.messageId
        }
      }
      if (candidateRef === undefined || !candidateMessageId) {
        if (!controller.signal.aborted)
          setError('Could not save the artifact candidate. Try again.')
        return
      }
      const result = await workerArtifact.linkArtifactRevision(workerId, {
        base,
        candidate: candidateRef,
        candidateMessageId,
      }, { signal: controller.signal })
      controller.signal.throwIfAborted()
      invalidateArtifactHistory(workerId, base.ref?.artifactId)
      props.saved(result)
    }
    catch (failure) {
      if (!controller.signal.aborted) {
        if (failure instanceof ChannelError && failure.code === Code.Aborted) {
          setError('A newer version exists already. Open the latest version and try again.')
        }
        else if (target.kind === 'select-base') {
          setError(target.saveErrorMessage ?? 'Could not save the file as a version.')
        }
        else {
          setError('Could not save the version. The source message may be unavailable or archived.')
        }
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
      return `Candidate: ${describeRevisionCandidate(target.candidate)}`
    if (target.kind === 'select-base') {
      return target.title
        ? `${target.sourceKindLabel ?? 'File'}: ${target.title}`
        : 'Choose a base version in the Artifacts Library.'
    }
    return `Candidate: ${target.candidate.title} · message ${target.candidate.seq}`
  }

  return (
    <Dialog title="Save as Version" busy={saving()} onClose={props.close}>
      <section class={artifactStack}>
        <p>{targetDescription()}</p>
        <Show
          when={!loadingChoices() || choices().length > 0 || Boolean(search().trim())}
          fallback={<p role="status">Loading artifacts…</p>}
        >
          <Show
            when={choices().length > 0 || Boolean(search().trim())}
            fallback={(
              <>
                <Show when={!error()}>
                  <p>
                    {props.target.kind === 'base'
                      ? 'No other artifact of this kind that an agent made in a chat is available.'
                      : 'No existing artifacts of this kind were found in the library. Save as a new artifact first.'}
                  </p>
                </Show>
                <Show when={nextCursor()}>
                  <button
                    type="button"
                    class={artifactActionOutline}
                    disabled={loadingMore()}
                    onClick={() => void loadPage(nextCursor(), true)}
                  >
                    {loadingMore()
                      ? 'Loading…'
                      : 'Load More'}
                  </button>
                </Show>
              </>
            )}
          >
            <SelectMenu
              variant="field"
              data-testid="artifact-revision-picker-menu"
              ariaLabel="Versions"
              value={selectedId() ?? ''}
              options={menuOptions()}
              filter
              filterAriaLabel="Filter versions"
              filterPlaceholder="Filter versions…"
              query={search}
              setQuery={setSearch}
              emptyLabel="No versions match."
              noMatchesLabel="No versions match."
              disabled={saving()}
              onChange={(revId) => {
                const choice = choices().find(item => item.revisionId === revId)
                if (choice)
                  void choose(choice)
              }}
              trigger={triggerProps => (
                <button type="button" class={fullWidthFieldTrigger} disabled={saving()} {...triggerProps}>
                  <ClippedText text={selectedLabel()} />
                  <Icon icon={ChevronDown} size="xs" class={fieldTriggerChevron} aria-hidden="true" />
                </button>
              )}
              footer={nextCursor()
                ? (
                    <button
                      type="button"
                      class={artifactActionOutline}
                      disabled={loadingMore()}
                      onClick={() => void loadPage(nextCursor(), true)}
                    >
                      {loadingMore()
                        ? 'Loading…'
                        : 'Load More'}
                    </button>
                  )
                : undefined}
            />
          </Show>
        </Show>
        <Show when={loadingBase()}><p role="status">Loading the current base version…</p></Show>
        <Show when={error()}><p role="alert">{error()}</p></Show>
      </section>
      <footer class={actionsFooter}>
        <button type="button" class={artifactActionOutline} disabled={saving()} onClick={() => props.close()}>Cancel</button>
        <button type="button" class={artifactActionPrimary} disabled={selection() === undefined || baseAddress() === undefined || saving()} onClick={() => void save()}>Save Version</button>
      </footer>
    </Dialog>
  )
}
