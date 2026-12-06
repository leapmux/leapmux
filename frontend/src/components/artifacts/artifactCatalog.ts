import type { Accessor } from 'solid-js'
import type { ArtifactAddress, ArtifactSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { createEffect, createMemo, createSignal, onCleanup } from 'solid-js'
import { workerArtifact } from '~/api/workerRpc'
import { showInfoToast, showNotificationToast, showWarnToast } from '~/components/common/Toast'
import { ArtifactAddressSchema, ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { invalidateArtifactHistory, onArtifactHistoryChange } from './artifactHistory'

export interface ArtifactCatalogQuery {
  kinds?: readonly ArtifactKind[] | undefined
  query?: string | undefined
  agentIds?: readonly string[] | undefined
  workingDirs?: readonly string[] | undefined
  sourcePath?: string | undefined
  includeHidden?: boolean | undefined
  limit?: number | undefined
}

export interface ArtifactCatalogPage {
  items: ArtifactSummary[]
  nextCursor: string
}

export type ArtifactCatalogScope = 'workspace' | 'worker'

const SEARCH_DEBOUNCE_MS = 150

export function sameStringList(prev: readonly string[], next: readonly string[]): boolean {
  return prev.length === next.length && prev.every((v, i) => v === next[i])
}

export interface WorkspaceArtifactScopeTab {
  id: string
  type: TabType
  workerId?: string | undefined
  workingDir?: string | undefined
}

/**
 * Memoized workspace-scoped agent IDs and working directories for artifact
 * catalog queries, stabilized with `sameStringList` so unrelated tab updates
 * do not trigger redundant `ListArtifacts` RPCs.
 */
export function createWorkspaceArtifactScope(options: {
  tabs: Accessor<readonly WorkspaceArtifactScopeTab[]>
  workerId: Accessor<string | undefined>
  extraWorkingDir?: Accessor<string | undefined>
}): {
  agentIds: Accessor<readonly string[]>
  workingDirs: Accessor<readonly string[]>
} {
  const agentIds = createMemo<readonly string[]>(() => {
    const wId = options.workerId()
    if (!wId)
      return []
    return options.tabs()
      .filter(t => t.type === TabType.AGENT && t.workerId === wId)
      .map(t => t.id)
  }, [], { equals: sameStringList })

  const workingDirs = createMemo<readonly string[]>(() => {
    const wId = options.workerId()
    if (!wId)
      return []
    const dirs = new Set<string>()
    const ownDir = options.extraWorkingDir?.()
    if (ownDir)
      dirs.add(ownDir)
    for (const t of options.tabs()) {
      if (t.workerId === wId && t.workingDir)
        dirs.add(t.workingDir)
    }
    return [...dirs]
  }, [], { equals: sameStringList })

  return { agentIds, workingDirs }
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
    agentIds: q.agentIds
      ? [...q.agentIds]
      : [],
    workingDirs: q.workingDirs
      ? [...q.workingDirs]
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
  workerId: Accessor<string>
  visible?: Accessor<boolean> | undefined
  workspaceAgentIds: Accessor<readonly string[] | undefined>
  workspaceWorkingDirs: Accessor<readonly string[] | undefined>
  loadErrorMessage: string
  onResetPage?: (() => void) | undefined
}

export function createArtifactCatalogController(opts: ArtifactCatalogControllerOptions) {
  const [search, setSearch] = createSignal('')
  const [debouncedSearch, setDebouncedSearch] = createSignal('')
  const [kindFilter, setKindFilter] = createSignal<ArtifactKind>(ArtifactKind.UNSPECIFIED)
  const [scope, setScope] = createSignal<ArtifactCatalogScope>('workspace')
  const [showHidden, setShowHidden] = createSignal(false)
  const [items, setItems] = createSignal<ArtifactSummary[]>([])
  const [nextCursor, setNextCursor] = createSignal('')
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

  const emptyWorkspaceScope = createMemo(() => {
    if (scope() !== 'workspace')
      return false
    const agents = opts.workspaceAgentIds()
    const dirs = opts.workspaceWorkingDirs()
    return (!agents || agents.length === 0) && (!dirs || dirs.length === 0)
  })

  const queryParams = createMemo<ArtifactCatalogQuery>(() => {
    const kind = kindFilter()
    const inWorkspace = scope() === 'workspace'
    const agents = opts.workspaceAgentIds()
    const dirs = opts.workspaceWorkingDirs()
    return {
      kinds: kind === ArtifactKind.UNSPECIFIED
        ? undefined
        : [kind],
      query: debouncedSearch() || undefined,
      agentIds: inWorkspace && agents && agents.length > 0
        ? agents
        : undefined,
      workingDirs: inWorkspace && dirs && dirs.length > 0
        ? dirs
        : undefined,
      includeHidden: showHidden(),
      limit: 50,
    }
  })

  let requestController: AbortController | undefined
  const abortInFlight = () => {
    requestController?.abort()
    requestController = undefined
  }
  const clearState = () => {
    abortInFlight()
    setItems([])
    setNextCursor('')
    setError('')
    setLoading(false)
    setLoadingMore(false)
    opts.onResetPage?.()
  }

  onCleanup(abortInFlight)
  // Switching accounts must drop in-memory catalog summaries and cursors immediately.
  onCleanup(onStorageAccountChange(clearState))

  async function loadPage(cursor: string, append: boolean) {
    const workerId = opts.workerId()
    if (!workerId || emptyWorkspaceScope()) {
      clearState()
      return
    }
    abortInFlight()
    const controller = new AbortController()
    requestController = controller
    const prior = append
      ? items()
      : undefined
    if (append)
      setLoadingMore(true)
    else
      setLoading(true)
    setError('')
    try {
      const page = await fetchArtifactCatalogPage(workerId, queryParams(), {
        cursor,
        priorItems: prior,
        signal: controller.signal,
      })
      if (controller.signal.aborted || opts.workerId() !== workerId || !isVisible())
        return
      setItems(page.items)
      setNextCursor(page.nextCursor)
      if (!append)
        opts.onResetPage?.()
    }
    catch {
      if (!controller.signal.aborted && opts.workerId() === workerId && isVisible())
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
    const workerId = opts.workerId()
    const visible = isVisible()
    if (!workerId) {
      clearState()
      return
    }
    if (!visible) {
      abortInFlight()
      setLoading(false)
      setLoadingMore(false)
      return
    }
    if (emptyWorkspaceScope()) {
      clearState()
      return
    }
    void queryParams()
    void refreshTick()
    void loadPage('', false)
  })

  createEffect(() => {
    const workerId = opts.workerId()
    if (!isVisible() || !workerId)
      return
    const unsubscribe = onArtifactHistoryChange(workerId, undefined, triggerRefresh)
    onCleanup(unsubscribe)
  })

  return {
    search,
    setSearch,
    kindFilter,
    setKindFilter,
    scope,
    setScope,
    showHidden,
    setShowHidden,
    items,
    nextCursor,
    loading,
    loadingMore,
    error,
    loadPage,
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
