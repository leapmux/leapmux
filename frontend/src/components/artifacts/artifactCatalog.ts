import type { Accessor } from 'solid-js'
import type { ArtifactAddress, ArtifactSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactTab, Tab } from '~/stores/tab.types'
import { create, equals } from '@bufbuild/protobuf'
import { batch, createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { workerArtifact } from '~/api/workerRpc'
import { showInfoToast, showNotificationToast, showWarnToast } from '~/components/common/Toast'
import {
  ArtifactAddressSchema,
  ArtifactKind,
  ArtifactListScope,
  ArtifactRepresentation,
  ArtifactSummarySchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { formatCompactAge } from '~/lib/dateFormat'
import { saveBytesFile } from '~/lib/fileDownload'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { tabKey } from '~/stores/tab.helpers'
import { readArtifactBody } from './artifactData'
import { artifactDownloadName } from './artifactExport'
import { invalidateArtifactHistory, onArtifactHistoryChange } from './artifactHistory'
import { copyArtifactRevisionLink } from './artifactLinks'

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

export function artifactEntryKey(workerId: string, artifactId: string): string {
  return `${workerId}\0${artifactId}`
}

export function compareIsoTimestamps(a: string, b: string): number {
  if (a === b)
    return 0
  if (!a)
    return -1
  if (!b)
    return 1
  const msA = Date.parse(a)
  const msB = Date.parse(b)
  if (Number.isFinite(msA) && Number.isFinite(msB) && msA !== msB)
    return msA - msB
  return a < b
    ? -1
    : 1
}

export function formatArtifactAge(iso: string, fallback = ''): string {
  if (!iso)
    return fallback
  const date = new Date(iso)
  if (Number.isNaN(date.getTime()))
    return fallback
  return formatCompactAge(date)
}

export async function copyCatalogEntryLink(
  entry: ArtifactCatalogEntry,
  workspaceId: string,
  linkOrigin: string | undefined,
): Promise<void> {
  const ref = entry.summary.latest?.revision?.ref
  if (!linkOrigin || !ref?.artifactId || !ref.revisionId)
    return
  await copyArtifactRevisionLink({
    workspaceId,
    workerId: entry.workerId,
    artifactId: ref.artifactId,
    revisionId: ref.revisionId,
    sourceKind: 'library',
    sourceId: '',
  }, linkOrigin)
}

export function catalogEntryInfo(
  entry: ArtifactCatalogEntry,
  openArtifacts: ReadonlyMap<string, OpenArtifactTabInfo> | undefined,
) {
  const rev = entry.summary.latest?.revision
  const origin = entry.summary.latest?.origin
  const artifactId = rev?.ref?.artifactId ?? ''
  const revId = rev?.ref?.revisionId ?? ''
  const key = artifactEntryKey(entry.workerId, artifactId)
  const openInfo = openArtifacts?.get(key)
  const isActive = Boolean(openInfo?.activeTab)
  const hasLatestOpen = Boolean(revId && openInfo?.tabForRevision(revId))
  const openBadge = openArtifactBadgeLabel(openInfo, revId)
  const title = rev?.title || 'Artifact'
  return {
    rev,
    origin,
    artifactId,
    revId,
    key,
    openInfo,
    isActive,
    hasLatestOpen,
    openBadge,
    title,
  }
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
    if (!shallowEqualArrays(a.agentIds ?? [], b.agentIds ?? []))
      return false
    if (!shallowEqualArrays(a.workingDirs ?? [], b.workingDirs ?? []))
      return false
    if (!shallowEqualArrays(a.openArtifactIds ?? [], b.openArtifactIds ?? []))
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
 * so `SCOPED` queries preserve open viewers even after their originating agent
 * or worktree closes.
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

    if (byWorker.size === 0) {
      const fallbackId = options.fallbackWorkerId?.()
      if (fallbackId && isOnline(fallbackId)) {
        const bucket = ensure(fallbackId)
        const fallbackDir = options.fallbackWorkingDir?.()
        if (fallbackDir)
          bucket.workingDirs.add(fallbackDir)
      }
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
  tabForRevision: (revisionId: string) => ArtifactTab | undefined
}

/**
 * Reactive workspace-wide index of open `TAB_TYPE_ARTIFACT` viewer tabs keyed
 * by `artifactEntryKey(workerId, artifactId)`.
 *
 * Splits grouping (driven by `tabs`) from active-tab marking so switching
 * between non-artifact tabs never rebuilds the index map.
 */
export function createOpenArtifactTabsIndex(
  tabs: Accessor<readonly Tab[]>,
  activeTabKey: Accessor<string | null>,
): Accessor<ReadonlyMap<string, OpenArtifactTabInfo>> {
  const groupedTabs = createMemo(() => {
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
    return grouped
  })

  const activeArtifact = createMemo<{ key: string, tab: ArtifactTab } | undefined>(() => {
    const active = activeTabKey()
    if (!active)
      return undefined
    for (const [key, list] of groupedTabs()) {
      for (const tab of list) {
        if (tabKey(tab) === active)
          return { key, tab }
      }
    }
    return undefined
  }, undefined, {
    equals: (prev, next) => prev?.key === next?.key && prev?.tab === next?.tab,
  })

  return createMemo(() => {
    const grouped = groupedTabs()
    const active = activeArtifact()
    const index = new Map<string, OpenArtifactTabInfo>()
    for (const [key, list] of grouped) {
      index.set(key, {
        tabs: list,
        activeTab: active?.key === key
          ? active.tab
          : undefined,
        tabForRevision: revisionId => list.find(t => t.artifactAddress?.ref?.revisionId === revisionId),
      })
    }
    return index
  })
}

function hasWorkspaceArtifactScope(target: ArtifactCatalogWorkerTarget): boolean {
  return Boolean(
    (target.agentIds && target.agentIds.length > 0)
    || (target.workingDirs && target.workingDirs.length > 0)
    || (target.openArtifactIds && target.openArtifactIds.length > 0),
  )
}

/**
 * Tracks whether the active workspace has at least one visible artifact (either
 * an open artifact viewer tab or a workspace-scoped saved artifact on any of
 * its online Workers).
 *
 * Lives above `CollapsibleSidebar` so the Artifacts sidebar section can gate
 * its visibility before `<ArtifactsSection>` mounts, while staying reactive to
 * live Worker artifact events and workspace switches without flickering on
 * intra-workspace tab changes.
 */
export function createWorkspaceArtifactsPresence(options: {
  workspaceId: Accessor<string | null>
  workers: Accessor<readonly ArtifactCatalogWorkerTarget[]>
  openArtifacts: Accessor<ReadonlyMap<string, OpenArtifactTabInfo>>
}): Accessor<boolean> {
  const [hasScopedArtifacts, setHasScopedArtifacts] = createSignal(false)
  const [refreshTick, setRefreshTick] = createSignal(0)
  const triggerRefresh = () => setRefreshTick(n => n + 1)

  const scopedTargets = createMemo<readonly ArtifactCatalogWorkerTarget[]>(
    () => options.workers().filter(hasWorkspaceArtifactScope),
    [],
    { equals: sameWorkerTargets },
  )

  const workerIds = createMemo(
    () => scopedTargets().map(w => w.workerId),
    [],
    { equals: shallowEqualArrays },
  )

  let requestController: AbortController | undefined
  let generation = 0
  let lastWorkspaceId: string | null | undefined

  const abortInFlight = () => {
    requestController?.abort()
    requestController = undefined
  }

  const reset = () => {
    generation++
    abortInFlight()
    lastWorkspaceId = undefined
    setHasScopedArtifacts(false)
  }

  onCleanup(abortInFlight)
  onCleanup(onStorageAccountChange(reset))

  createEffect(() => {
    const ids = workerIds()
    if (ids.length === 0)
      return
    const unsubs = ids.map(workerId => onArtifactHistoryChange(workerId, undefined, triggerRefresh))
    onCleanup(() => {
      for (const unsub of unsubs)
        unsub()
    })
  })

  createEffect(() => {
    const wsId = options.workspaceId()
    const targets = scopedTargets()
    void refreshTick()

    const workspaceChanged = wsId !== lastWorkspaceId
    lastWorkspaceId = wsId

    if (!wsId || targets.length === 0) {
      generation++
      abortInFlight()
      setHasScopedArtifacts(false)
      return
    }

    if (workspaceChanged)
      setHasScopedArtifacts(false)

    abortInFlight()
    const controller = new AbortController()
    requestController = controller
    const token = ++generation

    void Promise.allSettled(
      targets.map(target =>
        fetchArtifactCatalogPage(target.workerId, {
          scope: ArtifactListScope.SCOPED,
          agentIds: target.agentIds && target.agentIds.length > 0
            ? target.agentIds
            : undefined,
          workingDirs: target.workingDirs && target.workingDirs.length > 0
            ? target.workingDirs
            : undefined,
          artifactIds: target.openArtifactIds && target.openArtifactIds.length > 0
            ? target.openArtifactIds
            : undefined,
          includeHidden: false,
          limit: 1,
        }, { signal: controller.signal }),
      ),
    ).then((results) => {
      if (controller.signal.aborted || generation !== token)
        return
      if (requestController === controller)
        requestController = undefined
      let successes = 0
      let found = false
      for (const result of results) {
        if (result.status === 'fulfilled') {
          successes++
          if (result.value.items.length > 0)
            found = true
        }
      }
      if (successes > 0)
        setHasScopedArtifacts(found)
      else if (workspaceChanged)
        setHasScopedArtifacts(false)
    })
  })

  return createMemo(() => options.openArtifacts().size > 0 || hasScopedArtifacts())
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

function preserveCatalogEntryIdentity(
  previous: readonly ArtifactCatalogEntry[],
  next: ArtifactCatalogEntry[],
): ArtifactCatalogEntry[] {
  if (previous.length === 0 || next.length === 0)
    return next
  const priorByKey = new Map<string, ArtifactCatalogEntry>()
  for (const entry of previous) {
    const id = entry.summary.latest?.revision?.ref?.artifactId
    if (id)
      priorByKey.set(artifactEntryKey(entry.workerId, id), entry)
  }
  return next.map((entry) => {
    const id = entry.summary.latest?.revision?.ref?.artifactId
    if (!id)
      return entry
    const prev = priorByKey.get(artifactEntryKey(entry.workerId, id))
    if (prev && prev.workerName === entry.workerName && equals(ArtifactSummarySchema, prev.summary, entry.summary))
      return prev
    return entry
  })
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
    const timeDiff = compareIsoTimestamps(timeB, timeA)
    if (timeDiff !== 0)
      return timeDiff
    const idA = a.summary.latest?.revision?.ref?.artifactId ?? ''
    const idB = b.summary.latest?.revision?.ref?.artifactId ?? ''
    if (idA !== idB) {
      return idA < idB
        ? 1
        : -1
    }
    if (a.workerId !== b.workerId) {
      return a.workerId < b.workerId
        ? -1
        : 1
    }
    return 0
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

  return {
    items: mergeArtifactSummaries([], response.artifacts),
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
  const [rawWorkerFilter, setWorkerFilter] = createSignal('')
  const [showHidden, setShowHidden] = createSignal(false)
  const [entries, setEntries] = createSignal<ArtifactCatalogEntry[]>([])
  const [cursors, setCursors] = createSignal<ReadonlyMap<string, string>>(new Map())
  const [loading, setLoading] = createSignal(false)
  const [loadingMore, setLoadingMore] = createSignal(false)
  const [error, setError] = createSignal('')
  const [loadMoreError, setLoadMoreError] = createSignal('')
  const [partialError, setPartialError] = createSignal('')
  const [refreshTick, setRefreshTick] = createSignal(0)
  const [settledTick, setSettledTick] = createSignal(0)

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

  // Derive the effective worker filter synchronously so removing a Worker never
  // triggers an intermediate empty query before an effect can clear it.
  const workerFilter = createMemo(() => {
    const selected = rawWorkerFilter()
    if (!selected)
      return ''
    const current = opts.workers()
    if (current.length <= 1 || !current.some(w => w.workerId === selected))
      return ''
    return selected
  })

  const activeTargets = createMemo<readonly ArtifactCatalogWorkerTarget[]>(() => {
    const all = opts.workers()
    const selected = workerFilter()
    const filtered = selected
      ? all.filter(w => w.workerId === selected)
      : all
    if (scope() === 'worker') {
      // In 'worker' scope (`ARTIFACT_LIST_SCOPE_ALL`), agent IDs, working dirs,
      // and open artifact IDs are unused; stripping them keeps tab opens/closes
      // from triggering redundant multi-Worker list fan-outs.
      return filtered.map(w => ({
        workerId: w.workerId,
        workerName: w.workerName,
      }))
    }
    return filtered
  }, [], { equals: sameWorkerTargets })

  const workerIds = createMemo(
    () => opts.workers().map(w => w.workerId),
    [],
    { equals: shallowEqualArrays },
  )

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
    batch(() => {
      setEntries([])
      setCursors(new Map())
      setError('')
      setLoadMoreError('')
      setPartialError('')
      setLoading(false)
      setLoadingMore(false)
      setSettledTick(n => n + 1)
      opts.onResetPage?.()
    })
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
    const priorEntries = entries()
    const prior = append
      ? priorEntries
      : []

    batch(() => {
      if (append) {
        setLoadingMore(true)
        setLoadMoreError('')
      }
      else {
        setLoading(true)
        setError('')
        setLoadMoreError('')
        setPartialError('')
      }
    })

    const applyFailure = () => {
      batch(() => {
        if (append) {
          setLoadMoreError(opts.loadErrorMessage)
        }
        else {
          setEntries([])
          setCursors(new Map())
          setError(opts.loadErrorMessage)
          setLoadMoreError('')
          setPartialError('')
          opts.onResetPage?.()
        }
        setSettledTick(n => n + 1)
      })
    }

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
      const failedWorkers: string[] = []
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
        else {
          failedWorkers.push(target.workerName || target.workerId)
        }
      }

      if (successes === 0) {
        applyFailure()
        return
      }

      const merged = preserveCatalogEntryIdentity(priorEntries, mergeCatalogEntries(prior, incoming))
      const partialMessage = failedWorkers.length > 0
        ? `Could not load artifacts from ${failedWorkers.join(', ')}.`
        : ''
      batch(() => {
        setEntries(merged)
        setCursors(nextCursors)
        setPartialError(partialMessage)
        if (!append)
          opts.onResetPage?.()
        setSettledTick(n => n + 1)
      })
    }
    catch {
      if (!controller.signal.aborted && generation === token && isVisible())
        applyFailure()
    }
    finally {
      if (requestController === controller)
        requestController = undefined
      if (!controller.signal.aborted) {
        batch(() => {
          setLoading(false)
          setLoadingMore(false)
        })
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
      batch(() => {
        setLoading(false)
        setLoadingMore(false)
      })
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
    const ids = workerIds()
    if (!isVisible() || ids.length === 0)
      return
    const unsubs = ids.map(workerId => onArtifactHistoryChange(workerId, undefined, triggerRefresh))
    onCleanup(() => {
      for (const unsub of unsubs)
        unsub()
    })
  })

  const hasMore = () => cursors().size > 0
  const hasActiveFilters = () => Boolean(search().trim() || kindFilter() !== ArtifactKind.UNSPECIFIED || workerFilter())

  const resetFilters = (optsReset?: { scope?: ArtifactCatalogScope, keepWorkerId?: string }): boolean => {
    let changed = false
    batch(() => {
      if (search().trim()) {
        setSearch('')
        changed = true
      }
      if (kindFilter() !== ArtifactKind.UNSPECIFIED) {
        setKindFilter(ArtifactKind.UNSPECIFIED)
        changed = true
      }
      const keepWorkerId = optsReset?.keepWorkerId
      if (workerFilter() && (!keepWorkerId || workerFilter() !== keepWorkerId)) {
        setWorkerFilter('')
        changed = true
      }
      if (optsReset?.scope && scope() !== optsReset.scope) {
        setScope(optsReset.scope)
        changed = true
      }
    })
    return changed
  }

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
    hasActiveFilters,
    loading,
    loadingMore,
    error,
    loadMoreError,
    partialError,
    settledTick,
    resetFilters,
    loadMore: () => loadPage(true),
    triggerRefresh,
  }
}

export type ArtifactCatalogController = ReturnType<typeof createArtifactCatalogController>

export function catalogEntryOpenVerb(
  info: Pick<ReturnType<typeof catalogEntryInfo>, 'hasLatestOpen'>,
  workspaceArchived: boolean | undefined,
): 'Focus open tab' | 'Preview' | 'Open' {
  if (info.hasLatestOpen)
    return 'Focus open tab'
  if (workspaceArchived)
    return 'Preview'
  return 'Open'
}

export function openCatalogEntry(
  entry: ArtifactCatalogEntry,
  onOpenArtifact: ((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined,
): void {
  const addr = artifactSummaryAddress(entry.summary)
  if (!addr)
    return
  onOpenArtifact?.(entry.workerId, addr, entry.summary.latest?.revision?.title || 'Artifact')
}

export function openCatalogEntryAsChild(
  entry: ArtifactCatalogEntry,
  title: string,
  onOpenArtifactAsChild: ((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined,
): void {
  const addr = artifactSummaryAddress(entry.summary)
  if (addr)
    onOpenArtifactAsChild?.(entry.workerId, addr, title)
}

export function revealCatalogEntryOrigin(
  entry: ArtifactCatalogEntry,
  origin: ReturnType<typeof catalogEntryInfo>['origin'],
  onRevealOrigin: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string) => void | Promise<boolean>) | undefined,
): void {
  if (origin?.agentId)
    void onRevealOrigin?.(entry.workerId, origin.agentId, origin.messageSeq, origin.messageId)
}

export function catalogEntryHideItem(entry: ArtifactCatalogEntry): { artifactId: string, title: string } | undefined {
  const id = entry.summary.latest?.revision?.ref?.artifactId
  if (!id)
    return undefined
  return {
    artifactId: id,
    title: entry.summary.latest?.revision?.title ?? 'Artifact',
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
): Promise<void> {
  const address = artifactSummaryAddress(summary)
  if (!address)
    return
  try {
    const data = await readArtifactBody(workerId, address, ArtifactRepresentation.SOURCE)
    await saveBytesFile(data.bytes, artifactDownloadName(data.revision), 'application/octet-stream', 'dialog')
  }
  catch (err: unknown) {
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
