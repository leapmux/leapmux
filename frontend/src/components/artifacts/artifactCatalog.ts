import type { Accessor } from 'solid-js'
import type { ArtifactAddress, ArtifactSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactTab, Tab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { workerArtifact } from '~/api/workerRpc'
import { showInfoToast, showNotificationToast, showWarnToast } from '~/components/common/Toast'
import {
  ArtifactAddressSchema,
  ArtifactKind,
  ArtifactListScope,
  ArtifactRepresentation,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { saveBytesFile } from '~/lib/fileDownload'
import { tabKey } from '~/stores/tab.helpers'
import { readArtifactBody } from './artifactData'
import { artifactDownloadName } from './artifactExport'
import { invalidateArtifactHistory, onArtifactHistoryChange } from './artifactHistory'

export interface ArtifactCatalogQuery {
  kinds?: readonly ArtifactKind[] | undefined
  query?: string | undefined
  scope?: ArtifactListScope | undefined
  agentIds?: readonly string[] | undefined
  workingDirs?: readonly string[] | undefined
  artifactIds?: readonly string[] | undefined
  sourcePath?: string | undefined
  includeHidden?: boolean | undefined
  limit?: number | undefined
}

export interface ArtifactCatalogPage {
  items: ArtifactSummary[]
  nextCursor: string
}

export type ArtifactCatalogScope = 'workspace' | 'worker'

export interface ArtifactCatalogWorkerTarget {
  workerId: string
  workerName?: string | undefined
  agentIds?: readonly string[] | undefined
  workingDirs?: readonly string[] | undefined
  openArtifactIds?: readonly string[] | undefined
}

export interface ArtifactCatalogEntry {
  workerId: string
  workerName?: string | undefined
  summary: ArtifactSummary
}

const SEARCH_DEBOUNCE_MS = 150

export function sameStringList(prev: readonly string[], next: readonly string[]): boolean {
  return prev.length === next.length && prev.every((v, i) => v === next[i])
}

export function artifactEntryKey(workerId: string, artifactId: string): string {
  return `${workerId}\0${artifactId}`
}

function sameWorkerTargets(
  prev: readonly ArtifactCatalogWorkerTarget[],
  next: readonly ArtifactCatalogWorkerTarget[],
): boolean {
  if (prev.length !== next.length)
    return false
  for (let i = 0; i < prev.length; i++) {
    const a = prev[i]!
    const b = next[i]!
    if (a.workerId !== b.workerId || a.workerName !== b.workerName)
      return false
    if (!sameStringList(a.agentIds ?? [], b.agentIds ?? []))
      return false
    if (!sameStringList(a.workingDirs ?? [], b.workingDirs ?? []))
      return false
    if (!sameStringList(a.openArtifactIds ?? [], b.openArtifactIds ?? []))
      return false
  }
  return true
}

export interface WorkspaceArtifactScopeTab {
  id: string
  type: TabType
  workerId?: string | undefined
  workingDir?: string | undefined
  artifactAddress?: ArtifactAddress | undefined
}

/**
 * Memoized workspace-wide Worker targets for artifact catalog fan-out.
 *
 * Collects every online Worker represented by tabs in the active workspace
 * (falling back to `fallbackWorkerId` when the workspace has no tabs yet),
 * along with per-Worker agent IDs, working directories, and open artifact IDs
 * so `SCOPED` queries preserve open viewers even after their authoring agent or
 * worktree closes.
 */
export function createWorkspaceArtifactWorkers(options: {
  tabs: Accessor<readonly WorkspaceArtifactScopeTab[]>
  fallbackWorkerId?: Accessor<string | undefined> | undefined
  fallbackWorkingDir?: Accessor<string | undefined> | undefined
  isWorkerOnline?: ((workerId: string) => boolean) | undefined
  workerNameFn?: ((workerId: string) => string | undefined) | undefined
}): Accessor<readonly ArtifactCatalogWorkerTarget[]> {
  return createMemo<readonly ArtifactCatalogWorkerTarget[]>(() => {
    const byWorker = new Map<string, {
      agentIds: string[]
      workingDirs: Set<string>
      openArtifactIds: Set<string>
    }>()
    const ensure = (workerId: string) => {
      let bucket = byWorker.get(workerId)
      if (!bucket) {
        bucket = {
          agentIds: [],
          workingDirs: new Set<string>(),
          openArtifactIds: new Set<string>(),
        }
        byWorker.set(workerId, bucket)
      }
      return bucket
    }
    const isOnline = (workerId: string) => !options.isWorkerOnline || options.isWorkerOnline(workerId)

    for (const tab of options.tabs()) {
      const wId = tab.workerId
      if (!wId || !isOnline(wId))
        continue
      const bucket = ensure(wId)
      if (tab.type === TabType.AGENT)
        bucket.agentIds.push(tab.id)
      if (tab.workingDir)
        bucket.workingDirs.add(tab.workingDir)
      if (tab.type === TabType.ARTIFACT) {
        const artifactId = tab.artifactAddress?.ref?.artifactId
        if (artifactId)
          bucket.openArtifactIds.add(artifactId)
      }
    }

    const fallbackId = options.fallbackWorkerId?.()
    if (fallbackId && isOnline(fallbackId)) {
      const bucket = ensure(fallbackId)
      const fallbackDir = options.fallbackWorkingDir?.()
      if (fallbackDir)
        bucket.workingDirs.add(fallbackDir)
    }

    const targets: ArtifactCatalogWorkerTarget[] = []
    for (const [workerId, bucket] of byWorker) {
      const workerName = options.workerNameFn?.(workerId) || undefined
      targets.push({
        workerId,
        workerName,
        agentIds: bucket.agentIds.toSorted(),
        workingDirs: [...bucket.workingDirs].toSorted(),
        openArtifactIds: [...bucket.openArtifactIds].toSorted(),
      })
    }
    targets.sort((a, b) =>
      (a.workerName ?? a.workerId).localeCompare(b.workerName ?? b.workerId)
      || a.workerId.localeCompare(b.workerId))
    return targets
  }, [], { equals: sameWorkerTargets })
}

export interface OpenArtifactTabInfo {
  tabs: readonly ArtifactTab[]
  activeTab?: ArtifactTab | undefined
  revisionIds: ReadonlySet<string>
  tabForRevision: (revisionId: string) => ArtifactTab | undefined
}

/**
 * Reactive workspace-wide index of open `TAB_TYPE_ARTIFACT` viewer tabs keyed
 * by `artifactEntryKey(workerId, artifactId)`.
 */
export function createOpenArtifactTabsIndex(
  tabs: Accessor<readonly Tab[]>,
  activeTabKey: Accessor<string | null>,
): Accessor<ReadonlyMap<string, OpenArtifactTabInfo>> {
  return createMemo(() => {
    const active = activeTabKey()
    const grouped = new Map<string, ArtifactTab[]>()
    for (const tab of tabs()) {
      if (tab.type !== TabType.ARTIFACT)
        continue
      const artifactId = tab.artifactAddress?.ref?.artifactId
      const workerId = tab.workerId
      if (!artifactId || !workerId)
        continue
      const key = artifactEntryKey(workerId, artifactId)
      const list = grouped.get(key)
      if (list)
        list.push(tab)
      else
        grouped.set(key, [tab])
    }
    const index = new Map<string, OpenArtifactTabInfo>()
    for (const [key, list] of grouped) {
      const revisionIds = new Set<string>()
      let activeTab: ArtifactTab | undefined
      for (const tab of list) {
        const revId = tab.artifactAddress?.ref?.revisionId
        if (revId)
          revisionIds.add(revId)
        if (active && tabKey(tab) === active)
          activeTab = tab
      }
      index.set(key, {
        tabs: list,
        activeTab,
        revisionIds,
        tabForRevision: revisionId => list.find(t => t.artifactAddress?.ref?.revisionId === revisionId),
      })
    }
    return index
  })
}

export function openArtifactBadgeLabel(
  info: OpenArtifactTabInfo | undefined,
  latestRevisionId: string | undefined,
): string | undefined {
  if (!info || info.tabs.length === 0)
    return undefined
  if (info.tabs.length > 1)
    return `${info.tabs.length} open`
  const sole = info.tabs[0]!
  if (latestRevisionId && sole.artifactAddress?.ref?.revisionId === latestRevisionId)
    return 'Open'
  if (sole.artifactRevisionOrdinal !== undefined && sole.artifactRevisionOrdinal > 0n)
    return `v${sole.artifactRevisionOrdinal} open`
  return 'Older open'
}

/**
 * Deduplicate and append incoming summaries onto an existing page list,
 * preserving prior item order by artifact ID.
 */
export function mergeArtifactSummaries(
  prior: readonly ArtifactSummary[],
  incoming: readonly ArtifactSummary[],
): ArtifactSummary[] {
  const seen = new Set<string>()
  const merged: ArtifactSummary[] = []
  for (const item of [
    ...prior,
    ...incoming,
  ]) {
    const id = item.latest?.revision?.ref?.artifactId
    if (!id || seen.has(id))
      continue
    seen.add(id)
    merged.push(item)
  }
  return merged
}

export function mergeCatalogEntries(
  prior: readonly ArtifactCatalogEntry[],
  incoming: readonly ArtifactCatalogEntry[],
): ArtifactCatalogEntry[] {
  const byKey = new Map<string, ArtifactCatalogEntry>()
  for (const entry of prior) {
    const id = entry.summary.latest?.revision?.ref?.artifactId
    if (id)
      byKey.set(artifactEntryKey(entry.workerId, id), entry)
  }
  for (const entry of incoming) {
    const id = entry.summary.latest?.revision?.ref?.artifactId
    if (id)
      byKey.set(artifactEntryKey(entry.workerId, id), entry)
  }
  return [
    ...byKey.values(),
  ].toSorted((a, b) => {
    const timeA = a.summary.latest?.revision?.createdAt ?? ''
    const timeB = b.summary.latest?.revision?.createdAt ?? ''
    if (timeA !== timeB)
      return timeB.localeCompare(timeA)
    const idA = a.summary.latest?.revision?.ref?.artifactId ?? ''
    const idB = b.summary.latest?.revision?.ref?.artifactId ?? ''
    if (idA !== idB)
      return idB.localeCompare(idA)
    return a.workerId.localeCompare(b.workerId)
  })
}

export function libraryArtifactAddress(artifactId: string, revisionId: string): ArtifactAddress {
  return create(ArtifactAddressSchema, {
    ref: { artifactId, revisionId },
    source: {
      reference: { case: 'library', value: true },
    },
  })
}

export async function fetchArtifactCatalogPage(
  workerId: string,
  q: ArtifactCatalogQuery,
  opts: {
    cursor?: string | undefined
    priorItems?: readonly ArtifactSummary[] | undefined
    signal?: AbortSignal | undefined
  } = {},
): Promise<ArtifactCatalogPage> {
  const response = await workerArtifact.listArtifacts(workerId, {
    kinds: q.kinds
      ? [...q.kinds]
      : [],
    query: q.query ?? '',
    scope: q.scope ?? ArtifactListScope.UNSPECIFIED,
    agentIds: q.agentIds
      ? [...q.agentIds]
      : [],
    workingDirs: q.workingDirs
      ? [...q.workingDirs]
      : [],
    artifactIds: q.artifactIds
      ? [...q.artifactIds]
      : [],
    sourcePath: q.sourcePath ?? '',
    includeHidden: Boolean(q.includeHidden),
    limit: q.limit ?? 50,
    cursor: opts.cursor ?? '',
  }, opts.signal
    ? { signal: opts.signal }
    : undefined)

  const items = opts.cursor && opts.priorItems
    ? mergeArtifactSummaries(opts.priorItems, response.artifacts)
    : mergeArtifactSummaries([], response.artifacts)
  return {
    items,
    nextCursor: response.nextCursor,
  }
}

export interface ArtifactCatalogControllerOptions {
  workers: Accessor<readonly ArtifactCatalogWorkerTarget[]>
  visible?: Accessor<boolean> | undefined
  loadErrorMessage: string
  onResetPage?: (() => void) | undefined
}

export function createArtifactCatalogController(opts: ArtifactCatalogControllerOptions) {
  const [search, setSearch] = createSignal('')
  const [debouncedSearch, setDebouncedSearch] = createSignal('')
  const [kindFilter, setKindFilter] = createSignal<ArtifactKind>(ArtifactKind.UNSPECIFIED)
  const [scope, setScope] = createSignal<ArtifactCatalogScope>('workspace')
  const [workerFilter, setWorkerFilter] = createSignal('')
  const [showHidden, setShowHidden] = createSignal(false)
  const [entries, setEntries] = createSignal<ArtifactCatalogEntry[]>([])
  const [cursors, setCursors] = createSignal<ReadonlyMap<string, string>>(new Map())
  const [loading, setLoading] = createSignal(false)
  const [loadingMore, setLoadingMore] = createSignal(false)
  const [error, setError] = createSignal('')
  const [refreshTick, setRefreshTick] = createSignal(0)

  const isVisible = () => opts.visible
    ? opts.visible()
    : true

  const triggerRefresh = () => setRefreshTick(n => n + 1)

  createEffect(() => {
    const trimmed = search().trim()
    if (!trimmed) {
      setDebouncedSearch('')
      return
    }
    const timer = globalThis.setTimeout(setDebouncedSearch, SEARCH_DEBOUNCE_MS, trimmed)
    onCleanup(() => globalThis.clearTimeout(timer))
  })

  // Reset worker filter if the filtered Worker is no longer in the workspace.
  createEffect(() => {
    const selected = workerFilter()
    if (!selected)
      return
    const current = opts.workers()
    if (current.length <= 1 || !current.some(w => w.workerId === selected))
      setWorkerFilter('')
  })

  const activeTargets = createMemo<readonly ArtifactCatalogWorkerTarget[]>(() => {
    const all = opts.workers()
    const selected = workerFilter()
    if (!selected)
      return all
    return all.filter(w => w.workerId === selected)
  }, [], { equals: sameWorkerTargets })

  const queryForTarget = (target: ArtifactCatalogWorkerTarget): ArtifactCatalogQuery => {
    const kind = kindFilter()
    const inWorkspace = scope() === 'workspace'
    return {
      kinds: kind === ArtifactKind.UNSPECIFIED
        ? undefined
        : [kind],
      query: debouncedSearch() || undefined,
      scope: inWorkspace
        ? ArtifactListScope.SCOPED
        : ArtifactListScope.ALL,
      agentIds: inWorkspace && target.agentIds && target.agentIds.length > 0
        ? target.agentIds
        : undefined,
      workingDirs: inWorkspace && target.workingDirs && target.workingDirs.length > 0
        ? target.workingDirs
        : undefined,
      artifactIds: inWorkspace && target.openArtifactIds && target.openArtifactIds.length > 0
        ? target.openArtifactIds
        : undefined,
      includeHidden: showHidden(),
      limit: 50,
    }
  }

  let requestController: AbortController | undefined
  let generation = 0
  const abortInFlight = () => {
    requestController?.abort()
    requestController = undefined
  }
  const clearState = () => {
    generation++
    abortInFlight()
    setEntries([])
    setCursors(new Map())
    setError('')
    setLoading(false)
    setLoadingMore(false)
    opts.onResetPage?.()
  }

  onCleanup(abortInFlight)
  // Switching accounts must drop in-memory catalog summaries and cursors immediately.
  onCleanup(onStorageAccountChange(clearState))

  async function loadPage(append: boolean) {
    const targets = activeTargets()
    if (targets.length === 0) {
      clearState()
      return
    }
    const currentCursors = cursors()
    const batchTargets = append
      ? targets.filter(t => Boolean(currentCursors.get(t.workerId)))
      : targets
    if (batchTargets.length === 0)
      return

    abortInFlight()
    const controller = new AbortController()
    requestController = controller
    const token = ++generation
    const prior = append
      ? entries()
      : []

    if (append)
      setLoadingMore(true)
    else
      setLoading(true)
    setError('')

    try {
      const results = await Promise.allSettled(
        batchTargets.map(async (target) => {
          const page = await fetchArtifactCatalogPage(target.workerId, queryForTarget(target), {
            cursor: append
              ? currentCursors.get(target.workerId)
              : '',
            signal: controller.signal,
          })
          return { target, page }
        }),
      )
      if (controller.signal.aborted || generation !== token || !isVisible())
        return

      const incoming: ArtifactCatalogEntry[] = []
      const nextCursors = new Map<string, string>(append
        ? currentCursors
        : [])
      let successes = 0
      for (let i = 0; i < results.length; i++) {
        const target = batchTargets[i]!
        const result = results[i]!
        if (result.status === 'fulfilled') {
          successes++
          const { page } = result.value
          for (const summary of page.items) {
            incoming.push({
              workerId: target.workerId,
              workerName: target.workerName,
              summary,
            })
          }
          if (page.nextCursor)
            nextCursors.set(target.workerId, page.nextCursor)
          else
            nextCursors.delete(target.workerId)
        }
      }

      if (successes === 0) {
        setError(opts.loadErrorMessage)
        return
      }

      setEntries(mergeCatalogEntries(prior, incoming))
      setCursors(nextCursors)
      if (!append)
        opts.onResetPage?.()
    }
    catch {
      if (!controller.signal.aborted && generation === token && isVisible())
        setError(opts.loadErrorMessage)
    }
    finally {
      if (requestController === controller)
        requestController = undefined
      if (!controller.signal.aborted) {
        setLoading(false)
        setLoadingMore(false)
      }
    }
  }

  createEffect(() => {
    const targets = activeTargets()
    const visible = isVisible()
    if (targets.length === 0) {
      clearState()
      return
    }
    if (!visible) {
      abortInFlight()
      setLoading(false)
      setLoadingMore(false)
      return
    }
    void debouncedSearch()
    void kindFilter()
    void scope()
    void showHidden()
    void refreshTick()
    untrack(() => {
      void loadPage(false)
    })
  })

  createEffect(() => {
    const targets = opts.workers()
    if (!isVisible() || targets.length === 0)
      return
    const unsubs = targets.map(t => onArtifactHistoryChange(t.workerId, undefined, triggerRefresh))
    onCleanup(() => {
      for (const unsub of unsubs)
        unsub()
    })
  })

  const hasMore = () => cursors().size > 0

  return {
    search,
    setSearch,
    kindFilter,
    setKindFilter,
    scope,
    setScope,
    workerFilter,
    setWorkerFilter,
    showHidden,
    setShowHidden,
    entries,
    hasMore,
    loading,
    loadingMore,
    error,
    loadMore: () => loadPage(true),
    triggerRefresh,
  }
}

export function artifactSummaryAddress(summary: ArtifactSummary): ArtifactAddress | undefined {
  const ref = summary.latest?.revision?.ref
  if (!ref?.artifactId || !ref.revisionId)
    return undefined
  return libraryArtifactAddress(ref.artifactId, ref.revisionId)
}

export function artifactKindLabel(kind: ArtifactKind): string {
  switch (kind) {
    case ArtifactKind.REPORT:
      return 'Report'
    case ArtifactKind.MARKDOWN:
      return 'Markdown'
    case ArtifactKind.HTML:
      return 'HTML'
    case ArtifactKind.SVG:
      return 'SVG'
    case ArtifactKind.PDF:
      return 'PDF'
    case ArtifactKind.IMAGE:
      return 'Image'
    case ArtifactKind.MERMAID:
      return 'Mermaid'
    case ArtifactKind.CAROUSEL:
      return 'Carousel'
    case ArtifactKind.TABLE:
      return 'Table'
    case ArtifactKind.CHART:
      return 'Chart'
    case ArtifactKind.CSV:
      return 'CSV'
    case ArtifactKind.TSV:
      return 'TSV'
    case ArtifactKind.BINARY:
      return 'Binary'
    default:
      return 'Artifact'
  }
}

export const ARTIFACT_FILTER_KINDS: readonly ArtifactKind[] = [
  ArtifactKind.MARKDOWN,
  ArtifactKind.REPORT,
  ArtifactKind.HTML,
  ArtifactKind.SVG,
  ArtifactKind.PDF,
  ArtifactKind.IMAGE,
  ArtifactKind.MERMAID,
  ArtifactKind.CHART,
  ArtifactKind.TABLE,
  ArtifactKind.CSV,
  ArtifactKind.TSV,
  ArtifactKind.CAROUSEL,
  ArtifactKind.BINARY,
]

export async function downloadCatalogArtifact(
  workerId: string,
  summary: ArtifactSummary,
  signal?: AbortSignal,
): Promise<void> {
  const address = artifactSummaryAddress(summary)
  if (!address)
    return
  const controller = signal
    ? undefined
    : new AbortController()
  const activeSignal = signal ?? controller!.signal
  try {
    const data = await readArtifactBody(workerId, address, ArtifactRepresentation.SOURCE, activeSignal)
    activeSignal.throwIfAborted()
    await saveBytesFile(data.bytes, artifactDownloadName(data.revision), 'application/octet-stream', 'dialog')
  }
  catch (err: unknown) {
    if (activeSignal.aborted)
      return
    showWarnToast('Could not download artifact.', err)
  }
}

export async function hideCatalogArtifacts(
  workerId: string,
  items: readonly { artifactId: string, title: string }[],
  opts: { signal?: AbortSignal | undefined } = {},
): Promise<void> {
  if (items.length === 0)
    return
  const rpcOpts = opts.signal
    ? { signal: opts.signal }
    : undefined
  const results = await Promise.allSettled(
    items.map(item => workerArtifact.hideArtifact(workerId, { artifactId: item.artifactId }, rpcOpts)),
  )
  const succeeded: { artifactId: string, title: string }[] = []
  let firstError: unknown
  let hasError = false
  for (let i = 0; i < results.length; i++) {
    const result = results[i]!
    if (result.status === 'fulfilled') {
      succeeded.push(items[i]!)
    }
    else if (!hasError) {
      hasError = true
      firstError = result.reason
    }
  }
  if (succeeded.length > 0) {
    for (const item of succeeded)
      invalidateArtifactHistory(workerId, item.artifactId)

    const title = succeeded.length === 1
      ? `Hidden "${succeeded[0]!.title || 'Artifact'}"`
      : `Hidden ${succeeded.length} artifacts`
    showNotificationToast({
      title,
      body: 'Hidden from the Artifacts Library. Existing chat links stay readable.',
      sourceTabTitle: undefined,
      destination: {
        label: 'Undo',
        open: () => {
          void unhideCatalogArtifacts(workerId, succeeded.map(i => i.artifactId)).catch((err: unknown) => {
            showWarnToast('Could not restore hidden artifacts.', err)
          })
        },
      },
    })
  }
  if (hasError)
    throw firstError
}

export async function unhideCatalogArtifacts(
  workerId: string,
  artifactIds: readonly string[],
  opts: { signal?: AbortSignal | undefined, announce?: boolean | undefined } = {},
): Promise<void> {
  if (artifactIds.length === 0)
    return
  const rpcOpts = opts.signal
    ? { signal: opts.signal }
    : undefined
  const results = await Promise.allSettled(
    artifactIds.map(artifactId => workerArtifact.unhideArtifact(workerId, { artifactId }, rpcOpts)),
  )
  const succeeded: string[] = []
  let firstError: unknown
  let hasError = false
  for (let i = 0; i < results.length; i++) {
    const result = results[i]!
    if (result.status === 'fulfilled') {
      succeeded.push(artifactIds[i]!)
    }
    else if (!hasError) {
      hasError = true
      firstError = result.reason
    }
  }
  if (succeeded.length > 0) {
    for (const artifactId of succeeded)
      invalidateArtifactHistory(workerId, artifactId)
    if (opts.announce !== false) {
      showInfoToast(succeeded.length === 1
        ? 'Restored artifact to the Artifacts Library.'
        : `Restored ${succeeded.length} artifacts to the Artifacts Library.`)
    }
  }
  if (hasError)
    throw firstError
}
