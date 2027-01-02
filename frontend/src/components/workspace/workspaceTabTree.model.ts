import type { BuildNotice } from '~/lib/buildComparison'
import type { PathFlavor } from '~/lib/paths'
import type { LocationSortOrder, TabSortOrder } from '~/lib/sidebarSort'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { ResolvedPin } from '~/stores/checkoutPins.store'
import type { DiffStats, RepoGitStore } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { buildNoticeLabels } from '~/lib/buildComparison'
import { comparePinnedFirst } from '~/lib/layout/state'
import { basename, cleanPath, detectFlavor, parentDirectory } from '~/lib/paths'
import { shallowEqualExcept } from '~/lib/shallowEqual'
import { compareSidebarValue, MANUAL_ORDER } from '~/lib/sidebarSort'
import { cmpStr } from '~/lib/sync/id'
import { tildifyForWorker, workerPathFlavor } from '~/lib/workerPaths'
import { diffStatsFromRepo, hasDiffStats, repoGitView, repoKey } from '~/stores/repoGit'
import { isSubagentTab, tabDisplayLabel, tabKey, tabTypeDisplayLabel } from '~/stores/tab.helpers'
/**
 * The pure model behind the sidebar's tab tree: root-anchored flat Places
 * (`Checkout`, `Directory`, `Scratch`, `Viewers`, `Pending`), nested child/subagent
 * subtrees, structured cross-context child location buttons, and the fingerprint that
 * decides when the tree rebuilds.
 *
 * Separate from `./WorkspaceTabTree.tsx` on purpose. Nothing here touches a
 * Solid component, so tests, stores, and menus read the tree's shape without
 * loading UI row components.
 */
import { isAgentTab, isArtifactViewerTabType, isBrowserTab, isComputerTab, isFileTab, isTerminalTab, isUtilityTabType, tabScratchId } from '~/stores/tab.types'
import { workerInfoStore } from '~/stores/workerInfo.store'
import {
  branchKey,
  checkoutPlaceKey,
  compactDirectoryLabel,
  compositeKey,
  directoryPlaceKey,
  directorySegmentCount,
  disambiguateTrailingSegments,
  isLocalRepoKey,
  repoIdentity,
  repoKeyAndLabel,
  shortRepoLabel,
  tabBranchKey,
  tabGitToplevelForKey,
} from './branchKeys'

/**
 * Display fallback for tabs whose git state has no branch name yet
 * (e.g. an unborn HEAD with no commits yet). Internally a missing branch is
 * represented as `null` so it can never collide with a real branch literally
 * named `(no branch)`.
 */
export const NO_BRANCH_LABEL = '(no branch)'

/** How much of the random name of a scratch folder tells it apart from another one. */
const SCRATCH_NAME_LENGTH = 6

function branchText(branchName: string | null): string {
  return branchName?.trim() || NO_BRANCH_LABEL
}

export function checkoutBranchText(branchName: string | null) {
  return ` · ${branchText(branchName)}`
}

export function checkoutQualifierText(qualifier: string) {
  return ` (${qualifier})`
}

/**
 * Shared `<shortRepo> · <branch>` formatting for checkout Places, cross-context
 * child location buttons, and Needs Attention subtitles.
 */
export function formatCheckoutLabel(shortRepo: string, branchName: string | null): string {
  return shortRepo + checkoutBranchText(branchName)
}

function isViewerPlaceTab(tab: Tab): boolean {
  return isArtifactViewerTabType(tab.type)
    || tab.type === TabType.IMAGE
    || tab.type === TabType.ARTIFACTS
    || tab.type === TabType.USAGE
    || tab.type === TabType.SIDE_CHATS
    || isUtilityTabType(tab.type)
}

export function isKnownViewer(tab: Tab): boolean {
  return isViewerPlaceTab(tab)
    || (isBrowserTab(tab) && !tab.workingDir && (Boolean(tab.url) || tab.offline === true))
    || isComputerTab(tab)
}

/**
 * Effective directory used to place a non-git tab into a `DirectoryPlace`
 * or compare parent/child directory context.
 *
 * Terminals use `shellStartDir || workingDir` so interactive `cd` never moves
 * a terminal out of its folder Place. Files fall back to their parent directory.
 * Viewer tabs (`isViewerPlaceTab`) have no directory.
 */
export function effectiveTabDirectory(tab: Tab): string {
  if (isViewerPlaceTab(tab))
    return ''
  if (isTerminalTab(tab))
    return normalizeDir(tab.shellStartDir || tab.workingDir || '')
  if (tab.workingDir)
    return normalizeDir(tab.workingDir)
  if (isFileTab(tab) && tab.filePath)
    return normalizeDir(parentDirectory(tab.filePath))
  return ''
}

function normalizeDir(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed)
    return ''
  return cleanPath(trimmed, detectFlavor(trimmed))
}

/**
 * Compact per-tab fingerprint used by `tabsProjection`. Mirrors every field
 * `buildTree` reads from a Tab, joined with `\0` so adjacent field boundaries
 * are unambiguous.
 *
 * STRUCTURE ONLY. Everything a row renders live (title, status, notification,
 * attentionEvent, provider, PTY title, progress) is deliberately excluded so
 * high-frequency updates never rebuild the tree.
 */
export function tabBuildKey(t: Tab, store: RepoGitStore): string {
  const git = repoGitView(t, store)
  return [
    t.id,
    t.type,
    t.parentTabId ?? '',
    isAgentTab(t)
      ? t.parentAgentId ?? ''
      : '',
    isAgentTab(t)
      ? t.nativeRootAgentId ?? ''
      : '',
    t.workerId ?? '',
    tabScratchId(t),
    t.workingDir ?? '',
    isTerminalTab(t)
      ? t.shellStartDir ?? ''
      : '',
    isFileTab(t)
      ? t.filePath ?? ''
      : '',
    isBrowserTab(t)
      ? (t.url ? '1' : '0')
      : '',
    isBrowserTab(t)
      ? (t.offline ? '1' : '0')
      : '',
    git.branchLabel ?? '',
    tabGitToplevelForKey(t, store, git),
    git.repoRoot ?? '',
    git.isWorktree ? '1' : '0',
    git.originUrl ?? '',
    git.repositoryKey ?? '',
    git.diffStats.added,
    git.diffStats.deleted,
    git.diffStats.untracked,
    t.tileId ?? '',
    t.position ?? '',
    t.pinned ? '1' : '0',
  ].join('\0')
}

/** One worker id and the info the tree resolved for it. */
export interface WorkerProjectionEntry {
  id: string
  info: WorkerInfo | null
  cachedName?: string | undefined
}

/**
 * Equality for `workersProjection`: compares every `WorkerInfo` field except
 * `updatedAt` so TTL probes that return identical data do not rebuild the tree.
 */
export function workerProjectionsEqual(
  a: readonly WorkerProjectionEntry[],
  b: readonly WorkerProjectionEntry[],
): boolean {
  if (a.length !== b.length)
    return false
  for (let i = 0; i < a.length; i++) {
    const x = a[i]
    const y = b[i]
    if (x === undefined || y === undefined)
      return false
    if (x.id !== y.id)
      return false
    if (x.cachedName !== y.cachedName)
      return false
    if (x.info === y.info)
      continue
    if (!x.info || !y.info)
      return false
    if (!shallowEqualExcept(x.info, y.info, ['updatedAt']))
      return false
  }
  return true
}

function resolveWorkerDisplayName(
  workerId: string,
  workerInfoFn?: (id: string) => WorkerInfo | null,
): string {
  const fromInfo = workerInfoFn?.(workerId)?.name
  if (fromInfo)
    return fromInfo
  if (workerInfoFn === workerInfoStore.workerInfo) {
    const cached = workerInfoStore.getName(workerId)
    if (cached)
      return cached
  }
  return workerId
}

// --- Tree & Place types ---

/** One row of the sidebar's tab tree, plus the child/subagent rows hanging under it. */
export interface TabNode {
  tab: Tab
  children: TabNode[]
}

/**
 * Identifies a checkout row for both the Change Branch and Delete Branch dialogs.
 * `tabs` gathers every live workspace tab on that checkout, including nested
 * cross-repo children anchored under another root.
 */
export interface BranchRef {
  checkoutPinId?: string | undefined
  workspaceId: string
  workerId: string
  gitToplevel: string
  isWorktree: boolean
  branchName: string | null
  tabs: Tab[]
}

/** Shared checkout metadata carried by both `CheckoutPlace` rows and `ChildContext` buttons. */
export interface CheckoutDescriptor {
  pinIds?: string[] | undefined
  workerId: string
  gitToplevel: string
  repoKey: string
  repoLabel: string
  /** The URL of `origin`, or empty for a repository without one. */
  originUrl: string
  branchName: string | null
  isWorktree: boolean
  /** Formatted label: `<shortRepo> · <branch>` (with disambiguation if needed). */
  displayLabel: string
  homeDir: string
  flavor: PathFlavor | undefined
  /** Non-empty only when the same checkout label collides across workers. */
  workerLabel: string
  diffAdded: number
  diffDeleted: number
  diffUntracked: number
}

/** Shared directory metadata carried by both `DirectoryPlace` rows and `ChildContext` buttons. */
export interface DirectoryDescriptor {
  pinIds?: string[] | undefined
  workerId: string
  dir: string
  displayLabel: string
  homeDir: string
  flavor: PathFlavor | undefined
  workerLabel: string
}

export interface CheckoutPlace extends CheckoutDescriptor {
  kind: 'checkout'
  /** Stable key: `checkoutPlaceKey(workerId, gitToplevel)`. */
  key: string
  shortRepo: string
  qualifier?: string
  nodes: TabNode[]
}

export interface DirectoryPlace extends DirectoryDescriptor {
  kind: 'directory'
  /** Stable key: `directoryPlaceKey(workerId, dir)`. */
  key: string
  nodes: TabNode[]
}

export interface ViewersPlace {
  kind: 'viewers'
  key: 'viewers'
  displayLabel: 'Viewers'
  nodes: TabNode[]
}

export type PendingReason
  = | 'loading'
    | 'offline'
    | 'unavailable'
    | BuildNotice
    | 'key_pin_rejected'
    | 'stalled'
    | 'disconnected'

export interface PendingPlace {
  kind: 'pending'
  key: string
  workerId: string
  reason: PendingReason
  displayLabel: string
  nodes: TabNode[]
}

export interface UnavailablePinPlace {
  kind: 'unavailable'
  pin: ResolvedPin
  statusLabel: string
  workerId: string
  key: string
  pinIds: string[]
  displayLabel: string
  nodes: TabNode[]
}

/** A scratch folder without a repository. `git init` in it makes the place a checkout. */
export interface ScratchPlace extends DirectoryDescriptor {
  kind: 'scratch'
  key: string
  nodes: TabNode[]
}

export type PlaceGroup = ScratchPlace | UnavailablePinPlace | CheckoutPlace | DirectoryPlace | ViewersPlace | PendingPlace

export interface TabTree {
  places: PlaceGroup[]
  roots: TabNode[]
}

/** The places that a row of their own workspace can show. */
export type MergeablePlace = CheckoutPlace | DirectoryPlace | ScratchPlace

/**
 * The place that shares one row with its workspace, or undefined when both levels show. A
 * workspace with one folder needs no second level.
 */
export function mergedPlace(tree: TabTree): MergeablePlace | undefined {
  const [only, second] = tree.places
  if (!only || second)
    return undefined
  return only.kind === 'checkout' || only.kind === 'directory' || only.kind === 'scratch'
    ? only
    : undefined
}

/** The path of a folder, with the name of its Worker when the account has several. */
export function directoryTooltipText(dir: DirectoryDescriptor, multiWorker: boolean): string {
  const workerName = dir.workerLabel || (multiWorker && dir.workerId
    ? workerInfoStore.getName(dir.workerId) || dir.workerId
    : '')
  return workerName
    ? `${dir.dir} (${workerName})`
    : dir.dir
}

/**
 * What a workspace shows beside its title: the branch, the folder, or "Scratch". Undefined when
 * the workspace has no single place, and when the title says the same, also when only the name of the
 * folder is the title. The tooltip of the row has the whole path.
 */
export function workspacePlaceText(tree: TabTree, title: string): string | undefined {
  const place = mergedPlace(tree)
  if (!place)
    return undefined
  const text = place.kind === 'checkout'
    ? branchText(place.branchName)
    : place.kind === 'scratch'
      ? 'Scratch'
      : place.displayLabel
  return text === title || (place.kind === 'directory' && basename(place.dir) === title)
    ? undefined
    : text
}

/**
 * Location button rendered on a nested child row whenever the child
 * lives on a different checkout, directory, or Worker than its parent.
 */
export type ChildContext
  = | ({ kind: 'checkout' } & CheckoutDescriptor)
    | ({ kind: 'directory' } & DirectoryDescriptor)

/** Collect every tab inside a subtree list (root + all descendants). */
export function flattenTabNodes(nodes: readonly TabNode[]): Tab[] {
  const out: Tab[] = []
  const queue = [...nodes]
  for (let i = 0; i < queue.length; i++) {
    const node = queue[i]!
    out.push(node.tab)
    for (const child of node.children)
      queue.push(child)
  }
  return out
}

/**
 * Snapshot one checkout for the Change Branch and Delete Branch dialogs.
 *
 * Scans ALL live workspace tabs (roots AND nested cross-repo children) matching
 * the checkout's branch key (or `(workerId, gitToplevel)` when `branchName` is
 * null), so a child terminal nested under another root is still accounted for.
 */
export function buildBranchRef(
  workspaceId: string,
  checkout: Pick<CheckoutPlace, 'pinIds' | 'workerId' | 'gitToplevel' | 'isWorktree' | 'branchName'>,
  allLiveWorkspaceTabs: readonly Tab[],
  store: RepoGitStore,
): BranchRef {
  const targetKey = branchKey(checkout.branchName, checkout.workerId, checkout.gitToplevel)
  const matching = allLiveWorkspaceTabs.filter((tab) => {
    const git = repoGitView(tab, store)
    if (tabBranchKey(tab, store, git) === targetKey)
      return true
    return checkout.branchName === null
      && (tab.workerId ?? '') === checkout.workerId
      && tabGitToplevelForKey(tab, store, git) === checkout.gitToplevel
  })
  return {
    workspaceId,
    workerId: checkout.workerId,
    gitToplevel: checkout.gitToplevel,
    isWorktree: checkout.isWorktree,
    branchName: checkout.branchName,
    ...(checkout.pinIds?.[0]
      ? { checkoutPinId: checkout.pinIds[0] }
      : {}),
    tabs: matching,
  }
}

/**
 * Resolve ordinary child tabs (via `parentTabId`) and native subagents (via
 * `parentAgentId || nativeRootAgentId`) into a workspace-wide forest.
 *
 * Checking `nativeRootAgentId` as a fallback prevents native subagent tabs from
 * flashing as top-level roots before `ListAgents` hydrates `parentAgentId`.
 */
function tabParentKeys(tabs: readonly Tab[]) {
  const byKey = new Map(tabs.map(tab => [tabKey(tab), tab]))
  const ordinaryById = new Map(
    tabs
      .filter(tab => !isSubagentTab(tab))
      .map(tab => [
        tab.id,
        tabKey(tab),
      ]),
  )
  const parents = new Map<string, string>()
  for (const [key, tab] of byKey) {
    let parent: string | undefined
    if (tab.parentTabId) {
      parent = ordinaryById.get(tab.parentTabId)
    }
    else if (isAgentTab(tab) && isSubagentTab(tab)) {
      const nativeParentId = tab.parentAgentId || tab.nativeRootAgentId
      if (nativeParentId)
        parent = tabKey({ type: TabType.AGENT, id: nativeParentId })
    }
    if (parent && parent !== key && byKey.get(parent)?.workspaceId === tab.workspaceId)
      parents.set(key, parent)
  }

  // Break any cycle defensively.
  const visited = new Set<string>()
  for (const key of parents.keys()) {
    if (visited.has(key))
      continue
    const chain = new Map<string, number>()
    const path: string[] = []
    let current: string | undefined = key
    while (current && !visited.has(current)) {
      const cycle = chain.get(current)
      if (cycle !== undefined) {
        for (const member of path.slice(cycle))
          parents.delete(member)
        break
      }
      chain.set(current, path.length)
      path.push(current)
      current = parents.get(current)
    }
    for (const processed of path)
      visited.add(processed)
  }

  return parents
}

/** Count direct children across tiles with the same parent rules as the sidebar. */
export function tabChildCounts(tabs: readonly Tab[]) {
  const counts: Record<string, number> = {}
  for (const parent of tabParentKeys(tabs).values())
    counts[parent] = (counts[parent] ?? 0) + 1
  return counts
}

export function nestSubagentTabs(tabs: readonly Tab[]): TabNode[] {
  const parents = tabParentKeys(tabs)
  const nodes = new Map<string, TabNode>(tabs.map(tab => [
    tabKey(tab),
    { tab, children: [] },
  ]))
  const roots: TabNode[] = []
  for (const [key, node] of nodes) {
    const parentKey = parents.get(key)
    const parent = parentKey
      ? nodes.get(parentKey)
      : undefined
    if (parent)
      parent.children.push(node)
    else
      roots.push(node)
  }
  return roots
}

/** Whether any of these tabs carries the unseen-activity marker. */
export function anyTabHasNotification(tabs: readonly Tab[]): boolean {
  return tabs.some(t => t.hasNotification === true)
}

/**
 * The changes in the checkout of a place. A pinned checkout without a tab has no fresh status in
 * the tree, so its counts come from the store, and only after a read that succeeded.
 */
export function checkoutPlaceStats(place: CheckoutPlace, store: RepoGitStore): DiffStats | undefined {
  if (place.nodes.length > 0)
    return diffStatsFromRepo(place)
  const repo = store.peek(repoKey(place.workerId, place.gitToplevel))
  return repo?.gitStatusSeen && !repo.errorHint
    ? diffStatsFromRepo(repo)
    : undefined
}

/**
 * Sum diff stats across all distinct git checkouts touched by `tabs` (roots and
 * nested children alike), deduplicated by `tabBranchKey`.
 */
export function sumDiffStatsFromTabs(tabs: Tab[], store: RepoGitStore): { added: number, deleted: number, untracked: number } {
  const seen = new Set<string>()
  let added = 0
  let deleted = 0
  let untracked = 0
  for (const t of tabs) {
    const git = repoGitView(t, store)
    if (!git.toplevel && !t.gitToplevel)
      continue
    if (!hasDiffStats(git.diffStats))
      continue
    const { added: a, deleted: d, untracked: u } = git.diffStats
    const key = tabBranchKey(t, store, git)
    if (seen.has(key))
      continue
    seen.add(key)
    added += a
    deleted += d
    untracked += u
  }
  return { added, deleted, untracked }
}

/**
 * Compute checkout or directory details when a nested child tab
 * differs from its parent's `(workerId, gitToplevel || effectiveDir)`.
 */
export function childContextFor(
  tab: Tab,
  parent: Tab,
  store: RepoGitStore,
  workerInfoFn?: (id: string) => WorkerInfo | null,
): ChildContext | undefined {
  if (isViewerPlaceTab(tab))
    return undefined

  const tabWorker = tab.workerId ?? ''
  const parentWorker = parent.workerId ?? ''
  const workerDiffers = tabWorker !== '' && tabWorker !== parentWorker
  const info = tabWorker
    ? workerInfoFn?.(tabWorker)
    : null
  const workerLabel = workerDiffers
    ? resolveWorkerDisplayName(tabWorker, workerInfoFn)
    : ''

  const tabGit = repoGitView(tab, store)
  const parentGit = repoGitView(parent, store)
  const tabToplevel = tabGitToplevelForKey(tab, store, tabGit)
  const parentToplevel = tabGitToplevelForKey(parent, store, parentGit)
  const tabRepo = repoKeyAndLabel(tab, store, tabGit)

  if (tabRepo && tabToplevel) {
    if (!workerDiffers && tabToplevel === parentToplevel)
      return undefined
    const short = shortRepoLabel(tabRepo.label)
    const branch = tabGit.branchLabel || null
    const displayLabel = formatCheckoutLabel(short, branch)
    return {
      kind: 'checkout',
      workerId: tabWorker,
      gitToplevel: tabToplevel,
      repoKey: tabRepo.key,
      repoLabel: tabRepo.label,
      originUrl: tabGit.originUrl ?? '',
      branchName: branch,
      isWorktree: tabGit.isWorktree ?? false,
      displayLabel,
      homeDir: info?.homeDir ?? '',
      flavor: workerPathFlavor(info),
      workerLabel,
      diffAdded: tabGit.diffStats.added,
      diffDeleted: tabGit.diffStats.deleted,
      diffUntracked: tabGit.diffStats.untracked,
    }
  }

  const tabDir = effectiveTabDirectory(tab)
  const parentDir = parentToplevel || effectiveTabDirectory(parent)
  if (!tabDir)
    return undefined
  if (!workerDiffers && tabDir === parentDir)
    return undefined
  const tildified = tildifyForWorker(tabDir, info)
  const displayLabel = compactDirectoryLabel(tildified)
  return {
    kind: 'directory',
    workerId: tabWorker,
    dir: tabDir,
    displayLabel,
    homeDir: info?.homeDir ?? '',
    flavor: workerPathFlavor(info),
    workerLabel,
  }
}

function formatPendingLabel(reason: PendingReason, workerName: string): string {
  const withWorker = (prefix: string) => workerName
    ? `${prefix} (${workerName})`
    : prefix
  switch (reason) {
    case 'offline':
      return withWorker('Offline')
    case 'unavailable':
      return withWorker('Unavailable')
    case 'version_mismatch':
    case 'newer_than_hub':
    case 'update_available':
      return withWorker(buildNoticeLabels[reason])
    case 'stalled':
      return withWorker('Connection stalled')
    case 'disconnected':
      return withWorker('Connection failed')
    case 'key_pin_rejected':
      return withWorker('Key verification needed')
    case 'loading':
      return 'Pending'
  }
}

/**
 * Reports whether `tab` lacks a viewer, git checkout, or directory
 * placement and can therefore land in a Pending/Diagnostic Place. Purely reads
 * tab fields without touching `RepoGitStore` so callers inside `createMemo`
 * never trigger lazy store writes.
 */
export function isPendingCandidateTab(tab: Tab): boolean {
  if (isViewerPlaceTab(tab))
    return false
  if (tab.gitToplevel)
    return false
  return !effectiveTabDirectory(tab)
}

export function buildTree(
  tabs: Tab[],
  store: RepoGitStore,
  order?: TreeOrder,
  workerInfoFn?: (id: string) => WorkerInfo | null,
  resolvePendingReason?: (workerId: string) => PendingReason,
  pins: readonly ResolvedPin[] = [],
): TabTree {
  const sortedTabs = sortTabs(tabs, order?.tabs ?? MANUAL_ORDER)
  // Lineage first: build the workspace-wide forest before assigning Places, so
  // owned children/subagents always follow their root and never spawn ghost groups.
  const roots = nestSubagentTabs(sortedTabs)

  // Raw buckets for root nodes only.
  interface RawCheckout {
    key: string
    repoKey: string
    repoLabel: string
    originUrl: string
    branchName: string | null
    workerId: string
    gitToplevel: string
    isWorktree: boolean
    nodes: TabNode[]
  }
  interface RawDirectory {
    key: string
    workerId: string
    dir: string
    nodes: TabNode[]
  }
  interface RawPending {
    key: string
    workerId: string
    reason: PendingReason
    nodes: TabNode[]
  }

  const checkouts = new Map<string, RawCheckout>()
  const directories = new Map<string, RawDirectory>()
  const viewerNodes: TabNode[] = []
  const pendings = new Map<string, RawPending>()
  const pendingReasonCache = new Map<string, PendingReason>()
  const resolveCachedPendingReason = (workerId: string): PendingReason => {
    if (!workerId || !resolvePendingReason)
      return 'loading'
    let cached = pendingReasonCache.get(workerId)
    if (cached === undefined) {
      cached = resolvePendingReason(workerId)
      pendingReasonCache.set(workerId, cached)
    }
    return cached
  }

  // A folder is a scratch folder when any tab of it says so, because a terminal or a file
  // that opened there later does not know it.
  const scratchKeys = new Set<string>()
  for (const tab of tabs) {
    const dir = tabScratchId(tab)
      ? effectiveTabDirectory(tab)
      : ''
    if (dir)
      scratchKeys.add(directoryPlaceKey(tab.workerId ?? '', dir))
  }
  const unavailable: UnavailablePinPlace[] = []
  const pinIds = new Map<string, string[]>()
  for (const root of roots) {
    const tab = root.tab
    // 1. Inline viewers (Artifact, Image) always live in the Viewers Place.
    if (isViewerPlaceTab(tab)) {
      viewerNodes.push(root)
      continue
    }

    // 2. Git checkout Place (keyed stably by workerId + gitToplevel).
    const git = repoGitView(tab, store)
    const rk = repoKeyAndLabel(tab, store, git)
    const gitToplevel = tabGitToplevelForKey(tab, store, git)
    const workerId = tab.workerId ?? ''
    if (rk && gitToplevel) {
      const key = checkoutPlaceKey(workerId, gitToplevel)
      let bucket = checkouts.get(key)
      if (!bucket) {
        bucket = {
          key,
          repoKey: rk.key,
          repoLabel: rk.label,
          originUrl: git.originUrl ?? '',
          branchName: git.branchLabel || null,
          workerId,
          gitToplevel,
          isWorktree: git.isWorktree ?? false,
          nodes: [],
        }
        checkouts.set(key, bucket)
      }
      else if (bucket.branchName === null && git.branchLabel) {
        bucket.branchName = git.branchLabel
      }
      bucket.nodes.push(root)
      continue
    }

    // 3. Non-git Directory Place, or a scratch folder. `scratchKeys` splits them below.
    const dir = effectiveTabDirectory(tab)
    if (dir) {
      const key = directoryPlaceKey(workerId, dir)
      let bucket = directories.get(key)
      if (!bucket) {
        bucket = {
          key,
          workerId,
          dir,
          nodes: [],
        }
        directories.set(key, bucket)
      }
      bucket.nodes.push(root)
      continue
    }

    // 4. Transient Pending / Diagnostic Place.
    const reason: PendingReason = resolveCachedPendingReason(workerId)
    const isOffline = reason === 'offline' || reason === 'unavailable'
    // A hydrated live Browser tab with no workingDir (such as an offline
    // artifact preview opened from an Artifact tab) has no directory to place
    // it under, so route it to Viewers. Unhydrated tabs (no payload URL and
    // not offline yet) stay in Pending until GetTabPayload supplies workingDir.
    if (!isOffline && isKnownViewer(tab)) {
      viewerNodes.push(root)
      continue
    }
    const pKey = reason === 'loading'
      ? 'pending'
      : compositeKey('pending', reason, workerId)
    let pBucket = pendings.get(pKey)
    if (!pBucket) {
      pBucket = {
        key: pKey,
        workerId: reason === 'loading'
          ? ''
          : workerId,
        reason,
        nodes: [],
      }
      pendings.set(pKey, pBucket)
    }
    pBucket.nodes.push(root)
  }

  for (const pin of pins) {
    const { workerId, path, gitToplevel, pinId } = pin
    // Keep pins with transient connectivity or verification states in their
    // regular checkout/directory place (or as a plain "Pinned location" before
    // the first resolution) so row labels stay stable while a Worker is offline
    // or retrying. The row shows Worker connectivity separately from disk errors.
    const showStatus = pin.state === 'missing' || pin.state === 'replaced' || pin.state === 'inaccessible'
    if (showStatus || !path) {
      const displayLabel = path
        ? compactDirectoryLabel(tildifyForWorker(path, workerInfoFn?.(workerId)))
        : 'Pinned location'
      unavailable.push({
        kind: 'unavailable',
        pin,
        statusLabel: showStatus
          ? pin.state.charAt(0).toUpperCase() + pin.state.slice(1)
          : '',
        key: compositeKey('pin', pinId),
        pinIds: [pinId],
        workerId,
        nodes: [],
        displayLabel,
      })
      continue
    }
    const key = gitToplevel
      ? checkoutPlaceKey(workerId, gitToplevel)
      : directoryPlaceKey(workerId, path)
    const ids = pinIds.get(key) ?? []
    ids.push(pinId)
    pinIds.set(key, ids)
    if (gitToplevel && !checkouts.has(key)) {
      const repo = repoIdentity({
        workerId,
        repositoryKey: pin.repositoryKey,
        originUrl: pin.originUrl,
        root: pin.repoRoot || path,
        name: pin.repoLabel || path,
      })
      checkouts.set(key, {
        key,
        workerId,
        gitToplevel,
        nodes: [],
        repoKey: repo.key,
        repoLabel: repo.label,
        originUrl: pin.originUrl ?? '',
        isWorktree: !!pin.isWorktree,
        branchName: pin.branchName || null,
      })
    }
    else if (!gitToplevel && !directories.has(key)) {
      directories.set(key, { key, workerId, dir: path, nodes: [] })
    }
  }

  // --- Finalize Checkout Places ---
  // Disambiguate colliding repo labels incrementally across distinct repoKeys
  // (e.g. `org-a/app` vs `org-b/app`, or `github.com/org/app` vs `gitlab.com/org/app`).
  const rawCheckouts = [
    ...checkouts.values(),
  ]
  const shortRepoByCheckout = disambiguateTrailingSegments(rawCheckouts, {
    identity: c => c.repoKey,
    format: (c, segments) => shortRepoLabel(c.repoLabel, segments),
    maxSegments: c => c.repoLabel.split('/').filter(Boolean).length,
  })

  // Detect duplicate `(shortRepo, branchName)` labels across multiple clones/workers.
  const checkoutBaseGroups = new Map<string, { workerIds: Set<string>, toplevels: Set<string>, members: RawCheckout[] }>()
  for (const c of rawCheckouts) {
    const short = shortRepoByCheckout.get(c)!
    const baseKey = compositeKey(short, c.branchName ?? NO_BRANCH_LABEL)
    let group = checkoutBaseGroups.get(baseKey)
    if (!group) {
      group = {
        workerIds: new Set(),
        toplevels: new Set(),
        members: [],
      }
      checkoutBaseGroups.set(baseKey, group)
    }
    group.workerIds.add(c.workerId)
    group.toplevels.add(c.gitToplevel)
    group.members.push(c)
  }

  // Disambiguate colliding checkout toplevel paths incrementally per baseKey.
  const toplevelSuffixByCheckout = new Map<RawCheckout, string>()
  for (const group of checkoutBaseGroups.values()) {
    if (group.toplevels.size <= 1)
      continue
    const entries = group.members.map(c => ({
      raw: c,
      tildified: tildifyForWorker(c.gitToplevel, workerInfoFn?.(c.workerId)),
    }))
    const suffixes = disambiguateTrailingSegments(entries, {
      identity: e => e.tildified,
      format: (e, segments) => compactDirectoryLabel(e.tildified, segments),
      maxSegments: e => directorySegmentCount(e.tildified),
    })
    for (const entry of entries)
      toplevelSuffixByCheckout.set(entry.raw, suffixes.get(entry)!)
  }

  const localRank = (key: string): number => isLocalRepoKey(key)
    ? 1
    : 0
  const checkoutPlaces: CheckoutPlace[] = rawCheckouts
    .toSorted((a, b) => {
      const aRank = localRank(a.repoKey)
      const bRank = localRank(b.repoKey)
      if (aRank !== bRank)
        return aRank - bRank
      const repoCmp = a.repoLabel.localeCompare(b.repoLabel)
      if (repoCmp !== 0)
        return repoCmp
      if (a.branchName === null && b.branchName !== null)
        return 1
      if (a.branchName !== null && b.branchName === null)
        return -1
      if (a.branchName !== null && b.branchName !== null) {
        const bc = a.branchName.localeCompare(b.branchName)
        if (bc !== 0)
          return bc
      }
      const aw = resolveWorkerDisplayName(a.workerId, workerInfoFn)
      const bw = resolveWorkerDisplayName(b.workerId, workerInfoFn)
      const wc = aw.localeCompare(bw)
      if (wc !== 0)
        return wc
      return a.gitToplevel.localeCompare(b.gitToplevel) || cmpStr(a.key, b.key)
    })
    .map((c) => {
      let diffAdded = 0
      let diffDeleted = 0
      let diffUntracked = 0
      for (const node of c.nodes) {
        const stats = repoGitView(node.tab, store).diffStats
        if (hasDiffStats(stats)) {
          diffAdded = stats.added
          diffDeleted = stats.deleted
          diffUntracked = stats.untracked
          break
        }
      }
      const shortRepo = shortRepoByCheckout.get(c)!
      const branchLabel = c.branchName ?? NO_BRANCH_LABEL
      const baseKey = compositeKey(shortRepo, branchLabel)
      const group = checkoutBaseGroups.get(baseKey)
      const workerCount = group?.workerIds.size ?? 1
      const toplevelSuffix = toplevelSuffixByCheckout.get(c)
      const info = workerInfoFn?.(c.workerId)
      const baseDisplay = formatCheckoutLabel(shortRepo, c.branchName)
      // Cross-Worker collisions are now distinguished visually by the colored
      // Worker icon on every multi-Worker checkout row (and confirmed by the
      // Worker row inside WorkingTreeRows on hover), so only same-Worker
      // multiple-clone path collisions keep a text qualifier.
      const qualifier = toplevelSuffix ?? ''
      const displayLabel = qualifier
        ? baseDisplay + checkoutQualifierText(qualifier)
        : baseDisplay
      return {
        kind: 'checkout',
        key: c.key,
        repoKey: c.repoKey,
        repoLabel: c.repoLabel,
        originUrl: c.originUrl,
        shortRepo,
        ...(qualifier
          ? { qualifier }
          : {}),
        branchName: c.branchName,
        displayLabel,
        workerId: c.workerId,
        gitToplevel: c.gitToplevel,
        isWorktree: c.isWorktree,
        homeDir: info?.homeDir ?? '',
        flavor: workerPathFlavor(info),
        workerLabel: workerCount > 1
          ? (info?.name || c.workerId)
          : '',
        diffAdded,
        diffDeleted,
        diffUntracked,
        ...(pinIds.has(c.key)
          ? {
              pinIds: pinIds.get(c.key),
            }
          : {}),
        nodes: c.nodes,
      }
    })

  // --- Finalize Directory Places ---
  const rawDirectories = [
    ...directories.values(),
  ]
  const dirMeta = rawDirectories.filter(d => !scratchKeys.has(d.key)).map((d) => {
    const info = workerInfoFn?.(d.workerId)
    const tildified = tildifyForWorker(d.dir, info)
    return { raw: d, info, tildified }
  })
  // Disambiguate colliding compact directory names incrementally across distinct paths
  // (e.g. `/a/b/c/notes` vs `/x/y/z/notes` -> `…/c/notes` vs `…/z/notes`).
  const baseLabelByDir = disambiguateTrailingSegments(dirMeta, {
    identity: m => m.tildified,
    format: (m, segments) => compactDirectoryLabel(m.tildified, segments),
    maxSegments: m => directorySegmentCount(m.tildified),
  })
  const dirLabelWorkers = new Map<string, Set<string>>()
  const dirResolved = dirMeta.map((m) => {
    const baseLabel = baseLabelByDir.get(m)!
    let set = dirLabelWorkers.get(baseLabel)
    if (!set) {
      set = new Set()
      dirLabelWorkers.set(baseLabel, set)
    }
    set.add(m.raw.workerId)
    return { ...m, baseLabel }
  })
  const directoryPlaces: DirectoryPlace[] = dirResolved
    .map(({ raw, info, baseLabel }) => {
      const workerCount = dirLabelWorkers.get(baseLabel)?.size ?? 1
      const workerLabel = workerCount > 1
        ? resolveWorkerDisplayName(raw.workerId, workerInfoFn)
        : ''
      const displayLabel = baseLabel
      return {
        kind: 'directory' as const,
        key: raw.key,
        workerId: raw.workerId,
        dir: raw.dir,
        displayLabel,
        homeDir: info?.homeDir ?? '',
        flavor: workerPathFlavor(info),
        workerLabel,
        ...(pinIds.has(raw.key)
          ? {
              pinIds: pinIds.get(raw.key),
            }
          : {}),
        nodes: raw.nodes,
      }
    })
    .toSorted((a, b) => {
      const lc = a.displayLabel.localeCompare(b.displayLabel)
      if (lc !== 0)
        return lc
      const dc = a.dir.localeCompare(b.dir)
      if (dc !== 0)
        return dc
      return a.workerId.localeCompare(b.workerId)
    })

  // --- Finalize Scratch Places ---
  // The Worker chooses the name of a scratch folder, so the name says nothing. It only tells
  // two scratch folders on one Worker apart.
  const rawScratch = rawDirectories.filter(d => scratchKeys.has(d.key))
  const scratchPlaces: ScratchPlace[] = rawScratch.map((raw) => {
    const info = workerInfoFn?.(raw.workerId)
    const label = `Scratch · ${resolveWorkerDisplayName(raw.workerId, workerInfoFn)}`
    const shared = rawScratch.some(other => other !== raw && other.workerId === raw.workerId)
    return {
      kind: 'scratch' as const,
      key: raw.key,
      workerId: raw.workerId,
      dir: raw.dir,
      displayLabel: shared
        ? `${label}${checkoutQualifierText(basename(raw.dir).slice(0, SCRATCH_NAME_LENGTH))}`
        : label,
      homeDir: info?.homeDir ?? '',
      flavor: workerPathFlavor(info),
      workerLabel: '',
      ...(pinIds.has(raw.key)
        ? { pinIds: pinIds.get(raw.key) }
        : {}),
      nodes: raw.nodes,
    }
  })

  // --- Finalize Viewers Place ---
  const viewerPlaces: ViewersPlace[] = []
  if (viewerNodes.length > 0) {
    viewerPlaces.push({
      kind: 'viewers',
      key: 'viewers',
      displayLabel: 'Viewers',
      nodes: viewerNodes,
    })
  }

  // --- Finalize Pending / Diagnostic Places ---
  const pendingPlaces: PendingPlace[] = [
    ...pendings.values(),
  ]
    .map((p) => {
      const workerName = p.workerId
        ? resolveWorkerDisplayName(p.workerId, workerInfoFn)
        : ''
      return {
        kind: 'pending' as const,
        key: p.key,
        workerId: p.workerId,
        reason: p.reason,
        displayLabel: formatPendingLabel(p.reason, workerName),
        nodes: p.nodes,
      }
    })
    .toSorted((a, b) => a.displayLabel.localeCompare(b.displayLabel) || cmpStr(a.key, b.key))

  return {
    places: [
      ...orderLocations([...checkoutPlaces, ...directoryPlaces], order?.locations ?? MANUAL_ORDER, order?.manual, workerInfoFn),
      // In the order of the tabs, a pin inside one place would move that place.
      ...scratchPlaces.toSorted((a, b) => a.displayLabel.localeCompare(b.displayLabel) || cmpStr(a.key, b.key)),
      ...unavailable,
      ...viewerPlaces,
      ...pendingPlaces,
    ],
    roots,
  }
}

export type SidebarLocation = CheckoutPlace | DirectoryPlace

export interface TreeOrder {
  tabs?: TabSortOrder
  locations?: LocationSortOrder
  manual?: ReadonlyMap<string, number>
}

export function orderLocations(
  locations: SidebarLocation[],
  order: LocationSortOrder,
  manual?: ReadonlyMap<string, number>,
  workerInfo?: (id: string) => WorkerInfo | null,
  identity?: (key: string) => string | undefined,
): SidebarLocation[] {
  if (order.key === 'checkouts') {
    if (order.direction === 'asc')
      return locations
    const reversed = locations.toReversed()
    return [...reversed.filter(p => p.kind === 'checkout'), ...reversed.filter(p => p.kind === 'directory')]
  }
  if (order.key === 'manual' && !manual?.size)
    return locations
  const name = (p: SidebarLocation) => basename(p.kind === 'checkout' ? p.repoLabel : p.dir)
  const branch = (p: SidebarLocation) => p.kind === 'checkout' ? p.branchName ?? undefined : undefined
  const compare = (a?: string, b?: string) => compareSidebarValue(a, b, order.direction)
  return locations.toSorted((a, b) => {
    if (order.key !== 'manual') {
      const byWorker = order.key === 'worker' ? compare(workerInfo?.(a.workerId)?.name, workerInfo?.(b.workerId)?.name) : 0
      const byName = byWorker || compare(name(a), name(b)) || compare(branch(a), branch(b))
      if (byName)
        return byName
    }
    const byRank = (manual?.get(a.key) ?? Infinity) - (manual?.get(b.key) ?? Infinity)
    if (byRank)
      return byRank
    const aId = identity?.(a.key)
    const bId = identity?.(b.key)
    if (aId === bId)
      return 0
    if (aId === undefined)
      return 1
    if (bId === undefined)
      return -1
    return cmpStr(aId, bId)
  })
}

/** Sorting the input once orders each sibling list without moving a child out of its parent. */
function sortTabs(tabs: Tab[], { key, direction }: TabSortOrder): Tab[] {
  const labels = key === 'title' || key === 'type' ? new Map(tabs.map(tab => [tab, tabDisplayLabel(tab)])) : undefined
  return tabs.toSorted((a, b) => {
    const pinned = comparePinnedFirst(a, b)
    if (pinned)
      return pinned
    const byType = key === 'type' ? compareSidebarValue(tabTypeDisplayLabel(a.type), tabTypeDisplayLabel(b.type), direction) : 0
    const byValue = key === 'created'
      ? compareSidebarValue(a.createdRev, b.createdRev, direction)
      : labels ? compareSidebarValue(labels.get(a), labels.get(b), direction) : 0
    return byType || byValue || cmpStr(a.position ?? '', b.position ?? '') || cmpStr(a.id, b.id)
  })
}
