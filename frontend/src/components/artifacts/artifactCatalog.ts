import type { LucideIcon } from 'lucide-solid'
import type { Accessor } from 'solid-js'
import type { ArtifactAddress, ArtifactGroupAddress, ArtifactGroupNode, ArtifactGroupSummary, ArtifactOrigin, ArtifactRevision, ArtifactSummary, ArtifactCatalogEntry as ProtoArtifactCatalogEntry } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactGroupTab, ArtifactTab, Tab } from '~/stores/tab.types'
import { create, equals } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import Folder from 'lucide-solid/icons/folder'
import { batch, createEffect, createMemo, createSignal, onCleanup, untrack } from 'solid-js'
import { workerArtifact } from '~/api/workerRpc'
import { showInfoToast, showNotificationToast, showWarnToast } from '~/components/common/Toast'
import {
  ArtifactAddressSchema,
  ArtifactGroupNodeSchema,
  ArtifactGroupSummarySchema,
  ArtifactKind,
  ArtifactListMode,
  ArtifactListScope,
  ArtifactRepresentation,
  ArtifactSummarySchema,
} from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { ChannelError } from '~/lib/channelError'
import { formatCompactAge } from '~/lib/dateFormat'
import { saveBytesFile } from '~/lib/fileDownload'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { tabKey } from '~/stores/tab.helpers'
import { isArtifactViewerTab } from '~/stores/tab.types'
import { readArtifactBody } from './artifactData'
import { artifactDownloadName } from './artifactExport'
import { artifactGroupAddress, ArtifactGroupChangedError, downloadArtifactGroupArchive } from './artifactGroupData'
import { invalidateArtifactHistory, onArtifactHistoryChange } from './artifactHistory'
import { artifactKindIcon, artifactKindLabel } from './artifactKind'
import { copyArtifactGroupLink, copyArtifactRevisionLink } from './artifactLinks'

export interface ArtifactCatalogQuery {
  kinds?: readonly ArtifactKind[] | undefined
  query?: string | undefined
  scope?: ArtifactListScope | undefined
  agentIds?: readonly string[] | undefined
  workingDirs?: readonly string[] | undefined
  artifactIds?: readonly string[] | undefined
  /** Selects which catalog entries to return. Omitting defaults to ARTIFACTS_ONLY. */
  mode?: ArtifactListMode | undefined
  /** The groups that stay in a SCOPED listing, because a tab shows them. */
  groupIds?: readonly string[] | undefined
  sourcePath?: string | undefined
  includeHidden?: boolean | undefined
  limit?: number | undefined
}

/** One row of the catalog: an artifact, or a group with everything in it. */
export type ArtifactCatalogItem = {
  /** The name inside its group. Absent for a row at the top level, which shows its title. */
  name?: string | undefined
} & (
  | { kind: 'artifact', summary: ArtifactSummary }
  | {
    kind: 'group'
    group: ArtifactGroupSummary
    /** The part of the tree that matches the active search or kind filter. Empty without one. */
    matchingNodes: readonly ArtifactGroupNode[]
    /** The Worker shortened `matchingNodes` to fit its reply. */
    matchingNodesTruncated: boolean
  }
)

export interface ArtifactCatalogPage {
  entries: ArtifactCatalogItem[]
  nextCursor: string
}

/** Extract artifact summaries from raw protobuf catalog entries. */
export function artifactSummariesFromEntries(entries: readonly ProtoArtifactCatalogEntry[]): ArtifactSummary[] {
  return entries.flatMap(entry => entry.item.case === 'artifact'
    ? [entry.item.value]
    : [])
}

/** Extract artifact summaries from a fetched catalog page. */
export function catalogPageArtifacts(page: ArtifactCatalogPage): ArtifactSummary[] {
  return page.entries.flatMap(entry => entry.kind === 'artifact'
    ? [entry.summary]
    : [])
}

export type ArtifactCatalogScope = 'workspace' | 'worker'

export interface ArtifactCatalogWorkerTarget {
  offline?: boolean | undefined
  workerId: string
  workerName?: string | undefined
  agentIds?: readonly string[] | undefined
  workingDirs?: readonly string[] | undefined
  openArtifactIds?: readonly string[] | undefined
  openGroupIds?: readonly string[] | undefined
}

export type ArtifactCatalogEntry = ArtifactCatalogItem & {
  workerId: string
  workerName?: string | undefined
}
export type CatalogGroupEntry = Extract<ArtifactCatalogEntry, { kind: 'group' }>

const SEARCH_DEBOUNCE_MS = 150

/** The key of an artifact or of a group on a Worker. The Worker never gives one ID to both. */
export function artifactEntryKey(workerId: string, id: string): string {
  return `${workerId}\0${id}`
}

/** The ID of the artifact or of the group. */
export function catalogItemId(item: ArtifactCatalogItem): string {
  return item.kind === 'group'
    ? item.group.groupId
    : item.summary.latest?.revision?.ref?.artifactId ?? ''
}

export function catalogEntryKey(entry: ArtifactCatalogEntry): string {
  return artifactEntryKey(entry.workerId, catalogItemId(entry))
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
  if (!linkOrigin)
    return
  if (entry.kind === 'group') {
    if (!entry.group.groupId)
      return
    await copyArtifactGroupLink({
      workspaceId,
      workerId: entry.workerId,
      groupId: entry.group.groupId,
      sourceKind: 'library',
      sourceId: '',
    }, linkOrigin)
    return
  }
  const ref = entry.summary.latest?.revision?.ref
  if (!ref?.artifactId || !ref.revisionId)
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

/** What the user sees of a catalog row, for an artifact and for a group. */
export interface CatalogItemDetails {
  title: string
  icon: LucideIcon
  /** The kind, such as "Markdown" or "Group". */
  kindLabel: string
  /** The version of an artifact. A group has none, because its artifacts keep their own. */
  ordinal: bigint | undefined
  updatedAt: string
  size: bigint
  hidden: boolean
  revision: ArtifactRevision | undefined
  origin: ArtifactOrigin | undefined
}

export function catalogItemDetails(item: ArtifactCatalogItem): CatalogItemDetails {
  if (item.kind === 'group') {
    const { group } = item
    return {
      title: item.name || group.title || 'Artifact Group',
      icon: Folder,
      kindLabel: 'Group',
      ordinal: undefined,
      updatedAt: group.updatedAt,
      size: group.totalSize,
      hidden: group.hidden,
      revision: undefined,
      origin: group.origin,
    }
  }
  const revision = item.summary.latest?.revision
  const kind = revision?.kind ?? ArtifactKind.UNSPECIFIED
  return {
    title: item.name || revision?.title || 'Artifact',
    icon: artifactKindIcon(kind),
    kindLabel: artifactKindLabel(kind),
    ordinal: revision?.ordinal ?? 1n,
    updatedAt: revision?.createdAt ?? '',
    size: revision?.sourceSize ?? 0n,
    hidden: item.summary.hidden,
    revision,
    origin: item.summary.latest?.origin,
  }
}

export function catalogEntryInfo(
  entry: ArtifactCatalogEntry,
  openArtifacts: ReadonlyMap<string, OpenArtifactTabInfo> | undefined,
) {
  const details = catalogItemDetails(entry)
  const id = catalogItemId(entry)
  const revId = details.revision?.ref?.revisionId ?? ''
  const key = artifactEntryKey(entry.workerId, id)
  const openInfo = openArtifacts?.get(key)
  return {
    ...details,
    id,
    key,
    isActive: Boolean(openInfo?.activeTab),
    hasLatestOpen: entry.kind === 'group'
      ? openInfo !== undefined
      : Boolean(revId && openInfo?.tabForRevision(revId)),
    openBadge: openArtifactBadgeLabel(openInfo, revId),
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
    if (a.workerId !== b.workerId || a.workerName !== b.workerName || a.offline !== b.offline)
      return false
    if (!shallowEqualArrays(a.agentIds ?? [], b.agentIds ?? []))
      return false
    if (!shallowEqualArrays(a.workingDirs ?? [], b.workingDirs ?? []))
      return false
    if (!shallowEqualArrays(a.openArtifactIds ?? [], b.openArtifactIds ?? []))
      return false
    if (!shallowEqualArrays(a.openGroupIds ?? [], b.openGroupIds ?? []))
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
  artifactGroupAddress?: ArtifactGroupAddress | undefined
}

/**
 * Memoized workspace-wide Worker targets for artifact catalog fan-out.
 *
 * Collects every Worker represented by tabs in the active workspace
 * (falling back to `fallbackWorkerId` when no tab Worker is online),
 * along with per-Worker agent IDs, working directories, and the IDs of open
 * artifacts and groups so `SCOPED` queries preserve open viewers even after their originating agent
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
      openGroupIds: Set<string>
    }>()
    const ensure = (workerId: string) => {
      let bucket = byWorker.get(workerId)
      if (!bucket) {
        bucket = {
          agentIds: [],
          workingDirs: new Set<string>(),
          openArtifactIds: new Set<string>(),
          openGroupIds: new Set<string>(),
        }
        byWorker.set(workerId, bucket)
      }
      return bucket
    }
    const isOnline = (workerId: string) => !options.isWorkerOnline || options.isWorkerOnline(workerId)

    for (const tab of options.tabs()) {
      const wId = tab.workerId
      if (!wId)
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
      if (tab.type === TabType.ARTIFACT_GROUP) {
        const groupId = tab.artifactGroupAddress?.ref?.groupId
        if (groupId)
          bucket.openGroupIds.add(groupId)
      }
    }

    if (![
      ...byWorker.keys(),
    ].some(isOnline)) {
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
        ...(isOnline(workerId)
          ? {}
          : { offline: true }),
        workerId,
        workerName,
        agentIds: bucket.agentIds.toSorted(),
        workingDirs: [...bucket.workingDirs].toSorted(),
        openArtifactIds: [...bucket.openArtifactIds].toSorted(),
        openGroupIds: [...bucket.openGroupIds].toSorted(),
      })
    }
    targets.sort((a, b) =>
      (a.workerName ?? a.workerId).localeCompare(b.workerName ?? b.workerId)
      || a.workerId.localeCompare(b.workerId))
    return targets
  }, [], { equals: sameWorkerTargets })
}

type ArtifactViewerTab = ArtifactTab | ArtifactGroupTab

export interface OpenArtifactTabInfo {
  tabs: readonly ArtifactViewerTab[]
  activeTab?: ArtifactViewerTab | undefined
  tabForRevision: (revisionId: string) => ArtifactTab | undefined
}

export function createOpenArtifactTabsIndex(
  tabs: Accessor<readonly Tab[]>,
  activeTabKey: Accessor<string | null>,
): Accessor<ReadonlyMap<string, OpenArtifactTabInfo>> {
  const groupedTabs = createMemo(() => {
    const grouped = new Map<string, ArtifactViewerTab[]>()
    for (const tab of tabs()) {
      if (!isArtifactViewerTab(tab))
        continue
      const id = tab.type === TabType.ARTIFACT_GROUP
        ? tab.artifactGroupAddress?.ref?.groupId
        : tab.artifactAddress?.ref?.artifactId
      const workerId = tab.workerId
      if (!id || !workerId)
        continue
      const key = artifactEntryKey(workerId, id)
      const list = grouped.get(key)
      if (list)
        list.push(tab)
      else
        grouped.set(key, [tab])
    }
    return grouped
  })

  const activeArtifact = createMemo<{ key: string, tab: ArtifactViewerTab } | undefined>(() => {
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
        tabForRevision: revisionId => list.find((t): t is ArtifactTab => t.type === TabType.ARTIFACT && t.artifactAddress?.ref?.revisionId === revisionId),
      })
    }
    return index
  })
}

function hasWorkspaceArtifactScope(target: ArtifactCatalogWorkerTarget): boolean {
  return Boolean(
    (target.agentIds && target.agentIds.length > 0)
    || (target.workingDirs && target.workingDirs.length > 0)
    || (target.openArtifactIds && target.openArtifactIds.length > 0)
    || (target.openGroupIds && target.openGroupIds.length > 0),
  )
}

function scopeFiltersForTarget(target: ArtifactCatalogWorkerTarget, enabled: boolean): Pick<ArtifactCatalogQuery, 'agentIds' | 'workingDirs' | 'artifactIds' | 'groupIds'> {
  return {
    agentIds: enabled && target.agentIds && target.agentIds.length > 0
      ? target.agentIds
      : undefined,
    workingDirs: enabled && target.workingDirs && target.workingDirs.length > 0
      ? target.workingDirs
      : undefined,
    artifactIds: enabled && target.openArtifactIds && target.openArtifactIds.length > 0
      ? target.openArtifactIds
      : undefined,
    groupIds: enabled && target.openGroupIds && target.openGroupIds.length > 0
      ? target.openGroupIds
      : undefined,
  }
}

function listSetIncludes<T>(superset: readonly T[] | undefined, subset: readonly T[] | undefined): boolean {
  if (!subset || subset.length === 0)
    return true
  const current = new Set(superset)
  return subset.every(id => current.has(id))
}

function targetIncludesScope(target: ArtifactCatalogWorkerTarget, prior: ArtifactCatalogWorkerTarget): boolean {
  return listSetIncludes(target.agentIds, prior.agentIds)
    && listSetIncludes(target.workingDirs, prior.workingDirs)
    && listSetIncludes(target.openArtifactIds, prior.openArtifactIds)
    && listSetIncludes(target.openGroupIds, prior.openGroupIds)
}

function queryExpandsScope(next: ArtifactCatalogQuery, prior: ArtifactCatalogQuery): boolean {
  return listSetIncludes(next.artifactIds, prior.artifactIds)
    && listSetIncludes(next.groupIds, prior.groupIds)
    && listSetIncludes(next.agentIds, prior.agentIds)
    && listSetIncludes(next.workingDirs, prior.workingDirs)
}

/**
 * Keep the sidebar mounted while an artifact tab is open or a member's
 * last successful probe found a family still within the workspace scope.
 * Disconnecting does not remove a Worker from the workspace.
 */
export function createWorkspaceArtifactsPresence(options: {
  workspaceId: Accessor<string | null>
  workers: Accessor<readonly ArtifactCatalogWorkerTarget[]>
  openArtifacts: Accessor<ReadonlyMap<string, OpenArtifactTabInfo>>
}): Accessor<boolean> {
  const [presentWorkerScopes, setPresentWorkerScopes] = createSignal(new Map<string, ArtifactCatalogWorkerTarget>())
  const [refreshTick, setRefreshTick] = createSignal(0)
  const triggerRefresh = () => setRefreshTick(n => n + 1)

  const scopedTargets = createMemo<readonly ArtifactCatalogWorkerTarget[]>(
    () => options.workers().filter(hasWorkspaceArtifactScope).map(worker => ({ ...worker, workerName: undefined })),
    [],
    { equals: sameWorkerTargets },
  )

  const workerIds = createMemo(
    () => scopedTargets().filter(w => !w.offline).map(w => w.workerId),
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
    setPresentWorkerScopes(new Map())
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
    const members = scopedTargets()
    const targets = members.filter(w => !w.offline)
    void refreshTick()

    const workspaceChanged = wsId !== lastWorkspaceId
    lastWorkspaceId = wsId

    if (!wsId || members.length === 0) {
      generation++
      abortInFlight()
      setPresentWorkerScopes(new Map())
      return
    }

    setPresentWorkerScopes(prior => workspaceChanged
      ? new Map()
      : new Map([...prior].filter(([id, scope]) =>
          members.some(w => w.workerId === id && (!w.offline || targetIncludesScope(w, scope))))))

    abortInFlight()
    const controller = new AbortController()
    requestController = controller
    const token = ++generation

    function applyPresence(target: ArtifactCatalogWorkerTarget, present: boolean) {
      if (controller.signal.aborted || generation !== token)
        return
      setPresentWorkerScopes((previous) => {
        const next = new Map(previous)
        if (present)
          next.set(target.workerId, target)
        else
          next.delete(target.workerId)
        return next
      })
    }

    void Promise.all(targets.map(async (target) => {
      try {
        const result = await fetchArtifactCatalogPage(target.workerId, {
          scope: ArtifactListScope.SCOPED,
          ...scopeFiltersForTarget(target, true),
          mode: ArtifactListMode.ALL,
          includeHidden: false,
          limit: 1,
        }, { signal: controller.signal })
        applyPresence(target, result.entries.length > 0)
      }
      catch (error) {
        // Keep the section mounted while an online probe revalidates a
        // narrower scope. An inconclusive result cannot validate old rows.
        const previous = presentWorkerScopes().get(target.workerId)
        if (permissionDenied(error) || (previous && !targetIncludesScope(target, previous)))
          applyPresence(target, false)
      }
    })).then(() => {
      if (requestController === controller)
        requestController = undefined
    })
  })

  return createMemo(() => options.openArtifacts().size > 0 || presentWorkerScopes().size > 0)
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
  if (sole.type === TabType.ARTIFACT_GROUP)
    return 'Open'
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

function sameCatalogItem(left: ArtifactCatalogItem, right: ArtifactCatalogItem): boolean {
  if (left.name !== right.name)
    return false
  if (left.kind === 'artifact')
    return right.kind === 'artifact' && equals(ArtifactSummarySchema, left.summary, right.summary)
  return right.kind === 'group'
    && equals(ArtifactGroupSummarySchema, left.group, right.group)
    && left.matchingNodesTruncated === right.matchingNodesTruncated
    && left.matchingNodes.length === right.matchingNodes.length
    && left.matchingNodes.every((node, index) => equals(ArtifactGroupNodeSchema, node, right.matchingNodes[index]!))
}

/** Reuse the object of each row that did not change, so that its DOM stays. */
export function preserveCatalogEntryIdentity(
  previous: readonly ArtifactCatalogEntry[],
  next: ArtifactCatalogEntry[],
): ArtifactCatalogEntry[] {
  if (previous.length === 0 || next.length === 0)
    return next
  const priorByKey = new Map(previous.map(entry => [catalogEntryKey(entry), entry]))
  return next.map((entry) => {
    const prev = priorByKey.get(catalogEntryKey(entry))
    return prev && prev.workerName === entry.workerName && sameCatalogItem(prev, entry)
      ? prev
      : entry
  })
}

export function mergeCatalogEntries(
  prior: readonly ArtifactCatalogEntry[],
  incoming: readonly ArtifactCatalogEntry[],
): ArtifactCatalogEntry[] {
  const byKey = new Map<string, ArtifactCatalogEntry>()
  for (const entry of [...prior, ...incoming]) {
    if (catalogItemId(entry))
      byKey.set(catalogEntryKey(entry), entry)
  }
  return [
    ...byKey.values(),
  ].toSorted((a, b) => {
    const left = boundary(a)
    const right = boundary(b)
    if (newer(left, right))
      return -1
    if (newer(right, left))
      return 1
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
    mode: q.mode ?? ArtifactListMode.UNSPECIFIED,
    groupIds: q.groupIds
      ? [...q.groupIds]
      : [],
    sourcePath: q.sourcePath ?? '',
    includeHidden: Boolean(q.includeHidden),
    limit: q.limit ?? 50,
    cursor: opts.cursor ?? '',
  }, opts.signal
    ? { signal: opts.signal }
    : undefined)

  return {
    entries: response.entries.flatMap(({ item, matchingNodes, matchingNodesTruncated }): ArtifactCatalogItem[] => {
      switch (item.case) {
        case 'artifact':
          return item.value.latest?.revision?.ref?.artifactId
            ? [{ kind: 'artifact', summary: item.value }]
            : []
        case 'group':
          return item.value.groupId
            ? [{ kind: 'group', group: item.value, matchingNodes, matchingNodesTruncated }]
            : []
        default:
          return []
      }
    }),
    nextCursor: response.nextCursor,
  }
}

interface CatalogBoundary {
  updatedAt: string
  isGroup: boolean
  id: string
}

function boundary(item: ArtifactCatalogItem): CatalogBoundary {
  return {
    updatedAt: item.kind === 'group'
      ? item.group.updatedAt
      : item.summary.latest?.revision?.createdAt ?? '',
    isGroup: item.kind === 'group',
    id: catalogItemId(item),
  }
}

// Match the order of ListArtifacts, independent of the column the reader sorts by: the
// newest change first, then artifacts before groups, then the ID from high to low.
function newer(left: CatalogBoundary, right: CatalogBoundary) {
  const time = compareIsoTimestamps(left.updatedAt, right.updatedAt)
  if (time !== 0)
    return time > 0
  if (left.isGroup !== right.isGroup)
    return right.isGroup
  return left.id > right.id
}

interface WorkerCatalogPage extends Pick<ArtifactCatalogPage, 'entries' | 'nextCursor'> {
  query: ArtifactCatalogQuery
  resume?: { depth: number, oldest: CatalogBoundary } | undefined
  failure?: 'append' | 'refresh' | undefined
}

function pageExtent(page: WorkerCatalogPage) {
  const last = page.entries.at(-1)
  return last
    ? {
        depth: page.entries.length,
        oldest: boundary(last),
      }
    : page.resume
}

function emptyPage(query: ArtifactCatalogQuery, prior?: WorkerCatalogPage): WorkerCatalogPage {
  return {
    query,
    entries: [],
    nextCursor: '',
    resume: prior && pageExtent(prior),
  }
}

function deniedPage(query: ArtifactCatalogQuery): WorkerCatalogPage {
  return {
    ...emptyPage(query),
    failure: 'refresh',
  }
}

function permissionDenied(error: unknown) {
  return error instanceof ChannelError && error.source === 'rpc' && error.code === Code.PermissionDenied
}

async function refreshWorkerPages(workerId: string, prior: WorkerCatalogPage, append: boolean, signal: AbortSignal): Promise<WorkerCatalogPage> {
  const extent = pageExtent(prior)
  let cursor = append ? prior.nextCursor : ''
  const entries = append
    ? [...prior.entries]
    : []
  const seen = new Set(entries.map(catalogItemId))
  const cursors = new Set<string>()
  let priorIndex = 0
  let limit = 50
  for (;;) {
    cursors.add(cursor)
    const page = await fetchArtifactCatalogPage(workerId, { ...prior.query, limit }, { cursor, signal })
    signal.throwIfAborted()
    const before = entries.length
    for (const item of page.entries) {
      const id = catalogItemId(item)
      if (!seen.has(id)) {
        seen.add(id)
        entries.push(item)
      }
    }
    cursor = page.nextCursor
    if (cursor && (cursors.has(cursor) || before === entries.length))
      throw new Error('The artifact catalog page did not advance.')
    if (append || !cursor || !extent)
      break
    if (entries.length < extent.depth) {
      limit = Math.min(50, extent.depth - entries.length)
      continue
    }
    const last = boundary(entries.at(-1)!)
    if (!newer(last, extent.oldest))
      break
    // A reconnect keeps the boundary but drops the old rows. Without
    // their order there is no estimate of how many arrivals remain.
    if (!prior.entries.length) {
      limit = 50
      continue
    }
    while (priorIndex < prior.entries.length && !newer(last, boundary(prior.entries[priorIndex]!)))
      priorIndex++
    limit = Math.max(1, Math.min(50, prior.entries.length - priorIndex))
  }
  return {
    entries,
    query: prior.query,
    nextCursor: cursor,
  }
}

export interface ArtifactCatalogControllerOptions {
  workspaceId: Accessor<string>
  beforeEntriesChange?: () => () => void
  onWorkerRefresh?: (workerId: string) => void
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
  const [pages, setPages] = createSignal(new Map<string, WorkerCatalogPage>())
  const [denied, setDenied] = createSignal(new Set<string>())
  const [loading, setLoading] = createSignal(false)
  const [loadingMore, setLoadingMore] = createSignal(false)
  const [session, resetSession] = createSignal(0)
  const isVisible = () => opts.visible?.() ?? true
  const workers = createMemo(opts.workers, [], { equals: sameWorkerTargets })
  const [labels, setLabels] = createSignal(new Map<string, string | undefined>())
  const workerFilter = createMemo(() => workers().some(w => w.workerId === rawWorkerFilter())
    ? rawWorkerFilter()
    : '')
  const selectedWorkerOffline = () => workers().some(w => w.workerId === workerFilter() && w.offline)
  const activeTargets = createMemo(() => workers().filter(w => (!workerFilter() || w.workerId === workerFilter()) && !w.offline))
  const canLocateWorker = (id: string) => workers().some(w => w.workerId === id && !w.offline) && !denied().has(id)
  const entries = createMemo<ArtifactCatalogEntry[]>((previous) => {
    const rows: ArtifactCatalogEntry[] = []
    for (const [workerId, page] of pages()) {
      const workerName = labels().get(workerId)
      for (const item of page.entries)
        rows.push({ workerId, workerName, ...item })
    }
    return preserveCatalogEntryIdentity(previous, mergeCatalogEntries([], rows))
  }, [])
  const failures = (kind: WorkerCatalogPage['failure']) => [
    ...pages(),
  ].filter(([, page]) => page.failure === kind)
  const error = () => !entries().length && failures('refresh').length
    ? opts.loadErrorMessage
    : ''
  const partialError = () => {
    const failed = failures('refresh')
    return entries().length && failed.length
      ? `Could not load artifacts from ${failed.map(([id]) => labels().get(id) || id).join(', ')}.`
      : ''
  }
  const loadMoreError = () => failures('append').length
    ? opts.loadErrorMessage
    : ''
  const hasMore = () => [
    ...pages().values(),
  ].some(page => page.nextCursor)

  createEffect(() => {
    const trimmed = search().trim()
    if (!trimmed) {
      setDebouncedSearch('')
      return
    }
    const timer = globalThis.setTimeout(setDebouncedSearch, SEARCH_DEBOUNCE_MS, trimmed)
    onCleanup(() => globalThis.clearTimeout(timer))
  })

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
      ...scopeFiltersForTarget(target, inWorkspace),
      mode: ArtifactListMode.ALL,
      includeHidden: showHidden(),
      limit: 50,
    }
  }

  type RefreshWaiter = (canLocate: boolean) => void
  interface WorkerRead {
    controller: AbortController
    request: number
    waiters: Set<RefreshWaiter>
  }
  interface CatalogLoad {
    append: boolean
    reads: Map<string, WorkerRead>
  }

  const dirty = new Set<string>()
  const queuedRefreshWaiters = new Map<string, Set<RefreshWaiter>>()
  const decisions = new Map<string, number>()
  let sequence = 0
  let current: CatalogLoad | undefined
  let lastWorkspace = untrack(opts.workspaceId)
  let lastFilter = ''
  let online = new Set<string>()
  let wasVisible = false
  const nextRequest = () => ++sequence

  function commit(next: Map<string, WorkerCatalogPage>, reset = false, nextLabels = labels()) {
    const after = !reset
      ? opts.beforeEntriesChange?.()
      : undefined
    batch(() => {
      setLabels(nextLabels)
      setPages(next)
      if (reset)
        opts.onResetPage?.()
      after?.()
    })
  }

  function denyWorker(id: string, request: number) {
    if (request < (decisions.get(id) ?? 0))
      return
    decisions.set(id, request)
    const page = pages().get(id)
    batch(() => {
      setDenied(previous => new Set(previous).add(id))
      if (page)
        commit(new Map(pages()).set(id, deniedPage(page.query)))
    })
  }

  function cancelWorker(id: string) {
    const read = current?.reads.get(id)
    if (read) {
      current?.reads.delete(id)
      read.controller.abort()
      for (const waiter of read.waiters)
        waiter(false)
    }
    const queued = queuedRefreshWaiters.get(id)
    if (queued) {
      queuedRefreshWaiters.delete(id)
      for (const waiter of queued)
        waiter(false)
    }
    dirty.delete(id)
  }

  function clearLoad() {
    current = undefined
    setLoading(false)
    setLoadingMore(false)
  }

  function abort() {
    for (const id of current?.reads.keys() ?? [])
      cancelWorker(id)
    for (const id of queuedRefreshWaiters.keys())
      cancelWorker(id)
    dirty.clear()
    clearLoad()
  }

  function clearAccess() {
    decisions.clear()
    setDenied(new Set<string>())
  }

  onCleanup(abort)
  onCleanup(onStorageAccountChange(() => {
    abort()
    clearAccess()
    resetSession(value => value + 1)
  }))

  async function loadPage(append: boolean) {
    if (!isVisible() || current)
      return
    const sources = activeTargets().filter(({ workerId }) => append
      ? pages().get(workerId)?.nextCursor
      : dirty.has(workerId))
    if (!sources.length)
      return
    const reads = new Map<string, WorkerRead>()
    for (const { workerId } of sources) {
      const waiters = append
        ? undefined
        : queuedRefreshWaiters.get(workerId)
      if (!append) {
        dirty.delete(workerId)
        queuedRefreshWaiters.delete(workerId)
      }
      reads.set(workerId, {
        controller: new AbortController(),
        request: nextRequest(),
        waiters: waiters ?? new Set(),
      })
    }
    const load = { append, reads }
    current = load
    if (append)
      setLoadingMore(true)
    else
      setLoading(true)

    // Decide access as each Worker answers. Wait for all Workers before
    // merging the new order so that the viewport moves only once.
    const results = await Promise.all([...reads].map(async ([workerId, { controller: { signal }, request }]) => {
      const prior = pages().get(workerId)
      if (!prior)
        return
      try {
        const page = await refreshWorkerPages(workerId, prior, append, signal)
        if (signal.aborted || request < (decisions.get(workerId) ?? 0))
          return
        decisions.set(workerId, request)
        if (denied().has(workerId)) {
          const allowed = new Set(denied())
          allowed.delete(workerId)
          setDenied(allowed)
        }
        return {
          workerId,
          request,
          page,
        }
      }
      catch (error) {
        if (signal.aborted)
          return
        if (permissionDenied(error)) {
          denyWorker(workerId, request)
          return
        }
        const failure: WorkerCatalogPage['failure'] = append ? 'append' : 'refresh'
        return {
          workerId,
          request,
          page: { ...prior, failure },
        }
      }
    }))
    if (current !== load)
      return
    const next = new Map(pages())
    const settled = new Set<string>()
    for (const result of results) {
      if (result && reads.has(result.workerId) && !denied().has(result.workerId)
        && result.request >= (decisions.get(result.workerId) ?? 0)) {
        next.set(result.workerId, result.page)
        settled.add(result.workerId)
      }
    }
    batch(() => {
      commit(next)
      clearLoad()
      if (dirty.size)
        void loadPage(false)
    })
    for (const [id, read] of reads) {
      if (!append && settled.has(id) && !next.get(id)?.failure)
        opts.onWorkerRefresh?.(id)
      for (const waiter of read.waiters)
        waiter(settled.has(id))
    }
  }

  async function findExactArtifact(workerId: string, artifactId: string, signal: AbortSignal) {
    const request = nextRequest()
    try {
      const page = await fetchArtifactCatalogPage(workerId, {
        scope: ArtifactListScope.SCOPED,
        artifactIds: [artifactId],
        includeHidden: true,
        limit: 1,
      }, { signal })
      return catalogPageArtifacts(page).find(item => item.latest?.revision?.ref?.artifactId === artifactId)
    }
    catch (error) {
      if (!signal.aborted && permissionDenied(error))
        denyWorker(workerId, request)
      throw error
    }
  }

  async function findExactGroup(workerId: string, groupId: string, signal: AbortSignal) {
    const request = nextRequest()
    try {
      const page = await fetchArtifactCatalogPage(workerId, {
        scope: ArtifactListScope.SCOPED,
        mode: ArtifactListMode.GROUPS_ONLY,
        groupIds: [groupId],
        includeHidden: true,
        limit: 1,
      }, { signal })
      return page.entries.find(entry => entry.kind === 'group' && entry.group.groupId === groupId)
        ?? page.entries.find(entry => entry.kind === 'group')
    }
    catch (error) {
      if (!signal.aborted && permissionDenied(error))
        denyWorker(workerId, request)
      throw error
    }
  }

  function refreshWorker(id: string): Promise<boolean> {
    if (!isVisible() || !activeTargets().some(target => target.workerId === id))
      return Promise.resolve(false)
    return new Promise((resolve) => {
      const read = current?.reads.get(id)
      if (read && !current?.append && read.request >= (decisions.get(id) ?? 0)) {
        read.waiters.add(resolve)
        return
      }
      const waiters = queuedRefreshWaiters.get(id) ?? new Set<RefreshWaiter>()
      waiters.add(resolve)
      queuedRefreshWaiters.set(id, waiters)
      dirty.add(id)
      void loadPage(false)
    })
  }

  function triggerRefresh() {
    for (const worker of activeTargets())
      dirty.add(worker.workerId)
    void loadPage(false)
  }

  createEffect(() => {
    const targets = workers()
    const visible = isVisible()
    const workspace = opts.workspaceId()
    const selected = workerFilter()
    const filter = JSON.stringify([
      session(),
      selected,
      scope(),
      debouncedSearch(),
      kindFilter(),
      showHidden(),
    ])
    const queries = targets.filter(w => !selected || w.workerId === selected).map(target => ({
      target,
      query: queryForTarget(target),
    }))
    untrack(() => {
      const reset = workspace !== lastWorkspace || lastFilter !== filter
      if (workspace !== lastWorkspace)
        clearAccess()
      lastWorkspace = workspace
      lastFilter = filter
      if (rawWorkerFilter() && !selected)
        setWorkerFilter('')
      for (const id of decisions.keys()) {
        if (!targets.some(w => w.workerId === id)) {
          decisions.delete(id)
          const remaining = new Set(denied())
          remaining.delete(id)
          setDenied(remaining)
        }
      }
      const next = new Map<string, WorkerCatalogPage>()
      const refresh = new Set<string>()
      for (const { target, query } of queries) {
        const id = target.workerId
        const old = reset
          ? undefined
          : pages().get(id)
        const same = old && JSON.stringify(query) === JSON.stringify(old.query)
        if (target.offline) {
          next.set(id, emptyPage(query, old))
          continue
        }
        if (!same || !wasVisible || !online.has(id))
          refresh.add(id)
        if (denied().has(id)) {
          next.set(id, deniedPage(query))
          continue
        }
        // Adding a tab can widen a scoped query. Its existing rows remain
        // eligible while the Worker fills the wider prefix.
        const expands = old && !same && queryExpandsScope(query, old.query)
        next.set(id, same
          ? old
          : expands
            ? { ...old, query, nextCursor: '' }
            : emptyPage(query, old))
      }
      const eligible = new Set(activeTargets().map(w => w.workerId))
      if (reset || !visible) {
        abort()
      }
      else {
        for (const id of online) {
          if (!eligible.has(id) || refresh.has(id))
            cancelWorker(id)
        }
        if (current?.reads.size === 0)
          clearLoad()
      }
      online = eligible
      wasVisible = visible
      commit(next, reset, new Map(targets.map(target => [target.workerId, target.workerName])))
      if (visible) {
        for (const id of refresh)
          dirty.add(id)
        void loadPage(false)
      }
    })
  })

  createEffect(() => {
    if (!isVisible())
      return
    for (const { workerId } of activeTargets()) {
      onCleanup(onArtifactHistoryChange(workerId, undefined, () => {
        dirty.add(workerId)
        void loadPage(false)
      }))
    }
  })

  const hasActiveFilters = () => Boolean(search().trim() || kindFilter() !== ArtifactKind.UNSPECIFIED || workerFilter())

  const resetFilters = (optsReset?: { scope?: ArtifactCatalogScope, keepWorkerId?: string }): boolean => {
    let changed = false
    batch(() => {
      if (search().trim()) {
        changed = debouncedSearch() !== ''
        setSearch('')
        setDebouncedSearch('')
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
    selectedWorkerOffline,
    awaitingRows: () => !entries().length && [
      ...pages().values(),
    ].some(page => page.resume),
    findExactArtifact,
    findExactGroup,
    canLocateWorker,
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
    refreshWorker,
    resetFilters,
    loadMore: () => loadPage(true),
    triggerRefresh,
  }
}

export type ArtifactCatalogController = ReturnType<typeof createArtifactCatalogController>

export function catalogEntryOpenVerb(
  info: Pick<ReturnType<typeof catalogEntryInfo>, 'hasLatestOpen'>,
  workspaceArchived: boolean | undefined,
): 'Focus Open Tab' | 'Preview' | 'Open' {
  if (info.hasLatestOpen)
    return 'Focus Open Tab'
  if (workspaceArchived)
    return 'Preview'
  return 'Open'
}

/** Where a catalog row opens: an artifact and a group have different tabs. */
export interface CatalogOpenHandlers {
  onOpenArtifact?: ((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined
  onOpenArtifactAsChild?: ((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined
  onOpenArtifactGroup?: ((workerId: string, address: ArtifactGroupAddress, title?: string) => void) | undefined
  onOpenArtifactGroupAsChild?: ((workerId: string, address: ArtifactGroupAddress, title?: string) => void) | undefined
}

function libraryGroupAddress(group: ArtifactGroupSummary): ArtifactGroupAddress {
  return artifactGroupAddress(group.groupId, { case: 'library', value: true })
}

export function openCatalogEntry(entry: ArtifactCatalogEntry, handlers: CatalogOpenHandlers): void {
  const { title } = catalogItemDetails(entry)
  if (entry.kind === 'group') {
    handlers.onOpenArtifactGroup?.(entry.workerId, libraryGroupAddress(entry.group), title)
    return
  }
  const addr = artifactSummaryAddress(entry.summary)
  if (addr)
    handlers.onOpenArtifact?.(entry.workerId, addr, title)
}

/** Tell whether the row has a place to open as a child tab. */
export function canOpenCatalogEntryAsChild(entry: ArtifactCatalogEntry, handlers: CatalogOpenHandlers): boolean {
  return (entry.kind === 'group'
    ? handlers.onOpenArtifactGroupAsChild
    : handlers.onOpenArtifactAsChild) !== undefined
}

export function openCatalogEntryAsChild(entry: ArtifactCatalogEntry, handlers: CatalogOpenHandlers): void {
  const { title } = catalogItemDetails(entry)
  if (entry.kind === 'group') {
    handlers.onOpenArtifactGroupAsChild?.(entry.workerId, libraryGroupAddress(entry.group), title)
    return
  }
  const addr = artifactSummaryAddress(entry.summary)
  if (addr)
    handlers.onOpenArtifactAsChild?.(entry.workerId, addr, title)
}

export function revealCatalogEntryOrigin(
  entry: ArtifactCatalogEntry,
  origin: ArtifactOrigin | undefined,
  onRevealOrigin: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string) => void | Promise<boolean>) | undefined,
): void {
  if (origin?.agentId)
    void onRevealOrigin?.(entry.workerId, origin.agentId, origin.messageSeq, origin.messageId)
}

export function artifactSummaryAddress(summary: ArtifactSummary): ArtifactAddress | undefined {
  const ref = summary.latest?.revision?.ref
  if (!ref?.artifactId || !ref.revisionId)
    return undefined
  return libraryArtifactAddress(ref.artifactId, ref.revisionId)
}

/** Download the original file of an artifact, or the ZIP file of a group. */
export async function downloadCatalogEntry(entry: ArtifactCatalogEntry): Promise<void> {
  try {
    if (entry.kind === 'group') {
      await downloadArtifactGroupArchive(entry.workerId, libraryGroupAddress(entry.group))
      return
    }
    const address = artifactSummaryAddress(entry.summary)
    if (!address)
      return
    const data = await readArtifactBody(entry.workerId, address, ArtifactRepresentation.SOURCE)
    await saveBytesFile(data.bytes, artifactDownloadName(data.revision), 'application/octet-stream', 'dialog')
  }
  catch (err: unknown) {
    if (err instanceof ArtifactGroupChangedError)
      showWarnToast(err.message)
    else
      showWarnToast(entry.kind === 'group' ? 'Could not download the archive.' : 'Could not download artifact.', err)
  }
}

/** Run one change for each entry. Return the entries that changed, and throw nothing before all of them ended. */
async function changeEntries(
  entries: readonly ArtifactCatalogItem[],
  workerId: string,
  change: (entry: ArtifactCatalogItem) => Promise<unknown>,
): Promise<{ changed: ArtifactCatalogItem[], failure: { reason: unknown } | undefined }> {
  const results = await Promise.allSettled(entries.map(change))
  const changed = entries.filter((_, index) => results[index]!.status === 'fulfilled')
  for (const entry of changed) {
    if (entry.kind === 'group') {
      const groupId = entry.group.rootGroupId || entry.group.groupId
      if (groupId)
        invalidateArtifactHistory(workerId, { groupId })
    }
    else {
      const artifactId = catalogItemId(entry)
      const groupId = entry.summary.rootGroupId || undefined
      if (artifactId)
        invalidateArtifactHistory(workerId, { artifactIds: [artifactId], ...(groupId ? { groupId } : {}) })
      else if (groupId)
        invalidateArtifactHistory(workerId, { groupId })
    }
  }
  const failure = results.find(result => result.status === 'rejected')
  return { changed, failure: failure && { reason: failure.reason } }
}

/** The noun for some entries, such as "artifact", "groups", or "items" for a mixture. */
function entriesNoun(entries: readonly ArtifactCatalogItem[]): string {
  const groups = entries.filter(entry => entry.kind === 'group').length
  const noun = groups === 0
    ? 'artifact'
    : groups === entries.length
      ? 'group'
      : 'item'
  return entries.length === 1
    ? noun
    : `${noun}s`
}

function hasEntryId(entry: ArtifactCatalogItem): boolean {
  return entry.kind === 'group'
    ? entry.group.groupId !== ''
    : catalogItemId(entry) !== ''
}

export async function hideCatalogEntries(workerId: string, entries: readonly ArtifactCatalogItem[]): Promise<void> {
  const valid = entries.filter(hasEntryId)
  if (valid.length === 0)
    return
  const { changed, failure } = await changeEntries(valid, workerId, entry => entry.kind === 'group'
    ? workerArtifact.hideArtifactGroup(workerId, { groupId: entry.group.groupId })
    : workerArtifact.hideArtifact(workerId, { artifactId: catalogItemId(entry) }))
  if (changed.length > 0) {
    const noun = entriesNoun(changed)
    showNotificationToast({
      title: changed.length === 1
        ? `Hidden "${catalogItemDetails(changed[0]!).title}"`
        : `Hidden ${changed.length} ${noun.charAt(0).toUpperCase()}${noun.slice(1)}`,
      body: 'Hidden from the Artifacts Library. Existing chat links stay readable.',
      sourceTabTitle: undefined,
      destination: {
        label: 'Undo',
        run: () => {
          void unhideCatalogEntries(workerId, changed).catch((err: unknown) => {
            showWarnToast(`Could not restore the hidden ${noun}.`, err)
          })
        },
      },
    })
  }
  if (failure)
    throw failure.reason
}

export async function unhideCatalogEntries(workerId: string, entries: readonly ArtifactCatalogItem[]): Promise<void> {
  const valid = entries.filter(hasEntryId)
  if (valid.length === 0)
    return
  const { changed, failure } = await changeEntries(valid, workerId, entry => entry.kind === 'group'
    ? workerArtifact.unhideArtifactGroup(workerId, { groupId: entry.group.groupId })
    : workerArtifact.unhideArtifact(workerId, { artifactId: catalogItemId(entry) }))
  if (changed.length > 0) {
    showInfoToast(changed.length === 1
      ? `Restored ${entriesNoun(changed)} to the Artifacts Library.`
      : `Restored ${changed.length} ${entriesNoun(changed)} to the Artifacts Library.`)
  }
  if (failure)
    throw failure.reason
}
