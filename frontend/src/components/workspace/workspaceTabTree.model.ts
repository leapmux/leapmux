/**
 * The pure model behind the sidebar's tab tree: root-anchored flat Places
 * (`Checkout`, `Directory`, `Viewers`, `Pending`), nested child/subagent
 * subtrees, structured cross-context child pills, and the fingerprint that
 * decides when the tree rebuilds.
 *
 * Separate from `./WorkspaceTabTree.tsx` on purpose. Nothing here touches a
 * Solid component, so tests, stores, and menus read the tree's shape without
 * loading UI row components.
 */
import type { PathFlavor } from '~/lib/paths'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { RepoGitStore } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { cleanPath, detectFlavor, parentDirectory } from '~/lib/paths'
import { shallowEqualExcept } from '~/lib/shallowEqual'
import { tildifyForWorker, workerPathFlavor } from '~/lib/workerPaths'
import { repoGitView } from '~/stores/repoGit'
import { isSubagentTab, tabKey } from '~/stores/tab.helpers'
import { isAgentTab, isFileTab, isTerminalTab } from '~/stores/tab.types'
import {
  branchKey,
  checkoutPlaceKey,
  compactDirectoryLabel,
  compositeKey,
  directoryPlaceKey,
  isLocalRepoKey,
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

/**
 * Effective directory used to place a non-git tab into a `DirectoryPlace`
 * or compare parent/child directory context.
 *
 * Terminals use `shellStartDir || workingDir` so interactive `cd` never moves
 * a terminal out of its folder Place. Files fall back to their parent directory.
 * Inline viewers (`IMAGE`, `ARTIFACT`) have no directory.
 */
export function effectiveTabDirectory(tab: Tab): string {
  if (tab.type === TabType.ARTIFACT || tab.type === TabType.IMAGE)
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
    t.workingDir ?? '',
    isTerminalTab(t)
      ? t.shellStartDir ?? ''
      : '',
    isFileTab(t)
      ? t.filePath ?? ''
      : '',
    git.branchLabel ?? '',
    tabGitToplevelForKey(t, store, git),
    git.repoRoot ?? '',
    git.isWorktree ? '1' : '0',
    git.originUrl ?? '',
    git.diffStats.added,
    git.diffStats.deleted,
    git.diffStats.untracked,
    t.tileId ?? '',
    t.position ?? '',
  ].join('\0')
}

/** One worker id and the info the tree resolved for it. */
export interface WorkerProjectionEntry {
  id: string
  info: WorkerInfo | null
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
    if (x.info === y.info)
      continue
    if (!x.info || !y.info)
      return false
    if (!shallowEqualExcept(x.info, y.info, ['updatedAt']))
      return false
  }
  return true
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
  workspaceId: string
  workerId: string
  gitToplevel: string
  isWorktree: boolean
  branchName: string | null
  tabs: Tab[]
}

export interface CheckoutPlace {
  kind: 'checkout'
  /** Stable key: `checkoutPlaceKey(workerId, gitToplevel)`. */
  key: string
  repoKey: string
  repoLabel: string
  shortRepo: string
  branchName: string | null
  /** Formatted label shown in the Depth-1 row: `<shortRepo> / <branch>` (with disambiguation if needed). */
  displayLabel: string
  workerId: string
  gitToplevel: string
  isWorktree: boolean
  homeDir: string
  flavor: PathFlavor | undefined
  /** Non-empty only when the same checkout label collides across workers. */
  workerLabel: string
  diffAdded: number
  diffDeleted: number
  diffUntracked: number
  nodes: TabNode[]
}

export interface DirectoryPlace {
  kind: 'directory'
  /** Stable key: `directoryPlaceKey(workerId, dir)`. */
  key: string
  workerId: string
  dir: string
  displayLabel: string
  homeDir: string
  flavor: PathFlavor | undefined
  workerLabel: string
  nodes: TabNode[]
}

export interface ViewersPlace {
  kind: 'viewers'
  key: 'viewers'
  displayLabel: 'Artifacts' | 'Images' | 'Artifacts & Images'
  nodes: TabNode[]
}

export interface PendingPlace {
  kind: 'pending'
  key: string
  workerId: string
  offline: boolean
  displayLabel: string
  nodes: TabNode[]
}

export type PlaceGroup = CheckoutPlace | DirectoryPlace | ViewersPlace | PendingPlace

export interface TabTree {
  places: PlaceGroup[]
  roots: TabNode[]
}

/**
 * Structured context pill rendered on a nested child row whenever the child
 * lives on a different checkout, directory, or Worker than its parent.
 */
export type ChildContext
  = | {
    kind: 'checkout'
    workerId: string
    gitToplevel: string
    repoKey: string
    repoLabel: string
    branchName: string | null
    isWorktree: boolean
    displayLabel: string
    homeDir: string
    flavor: PathFlavor | undefined
    workerLabel: string
    diffAdded: number
    diffDeleted: number
    diffUntracked: number
  }
  | {
    kind: 'directory'
    workerId: string
    dir: string
    displayLabel: string
    homeDir: string
    flavor: PathFlavor | undefined
    workerLabel: string
  }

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
  checkout: Pick<CheckoutPlace, 'workerId' | 'gitToplevel' | 'isWorktree' | 'branchName'>,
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
    tabs: matching,
  }
}

/**
 * Nest ordinary child tabs (via `parentTabId`) and native subagents (via
 * `parentAgentId || nativeRootAgentId`) into a workspace-wide forest.
 *
 * Checking `nativeRootAgentId` as a fallback prevents native subagent tabs from
 * flashing as top-level roots before `ListAgents` hydrates `parentAgentId`.
 */
export function nestSubagentTabs(tabs: readonly Tab[]): TabNode[] {
  const nodes = new Map<string, TabNode>(tabs.map(tab => [
    tabKey(tab),
    { tab, children: [] },
  ]))
  const ordinaryById = new Map(
    tabs
      .filter(tab => !isSubagentTab(tab) && !(isAgentTab(tab) && Boolean(tab.nativeRootAgentId)))
      .map(tab => [
        tab.id,
        tabKey(tab),
      ]),
  )
  const parents = new Map<string, string>()
  for (const [key, node] of nodes) {
    const tab = node.tab
    let parent: string | undefined
    if (tab.parentTabId) {
      parent = ordinaryById.get(tab.parentTabId)
    }
    else if (isAgentTab(tab) && (isSubagentTab(tab) || tab.nativeRootAgentId)) {
      const nativeParentId = tab.parentAgentId || tab.nativeRootAgentId
      if (nativeParentId)
        parent = tabKey({ type: TabType.AGENT, id: nativeParentId })
    }
    if (parent && parent !== key && nodes.get(parent)?.tab.workspaceId === tab.workspaceId)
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
    if (!git.originUrl && !git.toplevel && !t.gitToplevel)
      continue
    const { added: a, deleted: d, untracked: u } = git.diffStats
    if (a === 0 && d === 0 && u === 0)
      continue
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
 * Compute structured checkout/directory pill info when a nested child tab
 * differs from its parent's `(workerId, gitToplevel || effectiveDir)`.
 */
export function childContextFor(
  tab: Tab,
  parent: Tab,
  store: RepoGitStore,
  workerInfoFn?: (id: string) => WorkerInfo | null,
): ChildContext | undefined {
  if (tab.type === TabType.ARTIFACT || tab.type === TabType.IMAGE)
    return undefined

  const tabWorker = tab.workerId ?? ''
  const parentWorker = parent.workerId ?? ''
  const workerDiffers = tabWorker !== '' && tabWorker !== parentWorker
  const info = tabWorker
    ? workerInfoFn?.(tabWorker)
    : null
  const workerLabel = workerDiffers
    ? (info?.name || tabWorker)
    : ''

  const tabGit = repoGitView(tab, store)
  const parentGit = repoGitView(parent, store)
  const tabToplevel = tabGitToplevelForKey(tab, store, tabGit)
  const parentToplevel = tabGitToplevelForKey(parent, store, parentGit)
  const tabRepo = repoKeyAndLabel(tab, store, tabGit)

  if (tabRepo && tabToplevel) {
    if (!workerDiffers && tabToplevel === parentToplevel)
      return undefined
    const short = shortRepoLabel(tabRepo.label, new Set())
    const branch = tabGit.branchLabel || null
    const baseLabel = branch
      ? `${short} / ${branch}`
      : `${short} / ${NO_BRANCH_LABEL}`
    const displayLabel = workerLabel
      ? `${baseLabel} (${workerLabel})`
      : baseLabel
    return {
      kind: 'checkout',
      workerId: tabWorker,
      gitToplevel: tabToplevel,
      repoKey: tabRepo.key,
      repoLabel: tabRepo.label,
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
  const compact = compactDirectoryLabel(tildified)
  const displayLabel = workerLabel
    ? `${compact} (${workerLabel})`
    : compact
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

export function buildTree(
  tabs: Tab[],
  store: RepoGitStore,
  tileOrder?: readonly string[],
  workerInfoFn?: (id: string) => WorkerInfo | null,
  isWorkerKnownOnline?: (workerId: string) => boolean,
): TabTree {
  const tileIndex = new Map<string, number>()
  if (tileOrder) {
    for (let i = 0; i < tileOrder.length; i++) {
      const tile = tileOrder[i]
      if (tile !== undefined)
        tileIndex.set(tile, i)
    }
  }

  const sortedTabs = sortTabs(tabs, tileIndex)
  // Lineage first: build the workspace-wide forest before assigning Places, so
  // owned children/subagents always follow their root and never spawn ghost groups.
  const roots = nestSubagentTabs(sortedTabs)

  // Raw buckets for root nodes only.
  interface RawCheckout {
    key: string
    repoKey: string
    repoLabel: string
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
    offline: boolean
    nodes: TabNode[]
  }

  const checkouts = new Map<string, RawCheckout>()
  const directories = new Map<string, RawDirectory>()
  const viewerNodes: TabNode[] = []
  const pendings = new Map<string, RawPending>()

  for (const root of roots) {
    const tab = root.tab
    // 1. Inline viewers (Artifact, Image) always live in the Viewers Place.
    if (tab.type === TabType.ARTIFACT || tab.type === TabType.IMAGE) {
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

    // 3. Non-git Directory Place.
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

    // 4. Transient Pending / Offline Place.
    const offline = Boolean(workerId && isWorkerKnownOnline && !isWorkerKnownOnline(workerId))
    const pKey = offline
      ? compositeKey('pending', 'offline', workerId)
      : 'pending'
    let pBucket = pendings.get(pKey)
    if (!pBucket) {
      pBucket = {
        key: pKey,
        workerId: offline ? workerId : '',
        offline,
        nodes: [],
      }
      pendings.set(pKey, pBucket)
    }
    pBucket.nodes.push(root)
  }

  // --- Finalize Checkout Places ---
  // Detect short-repo collisions across distinct repoKeys so `org-a/app` vs `org-b/app` disambiguate.
  const reposByShort = new Map<string, Set<string>>()
  for (const c of checkouts.values()) {
    const short = shortRepoLabel(c.repoLabel, new Set())
    let set = reposByShort.get(short)
    if (!set) {
      set = new Set()
      reposByShort.set(short, set)
    }
    set.add(c.repoKey)
  }
  const collidingShorts = new Set<string>()
  for (const [short, keys] of reposByShort) {
    if (keys.size > 1)
      collidingShorts.add(short)
  }

  // Detect duplicate `(shortRepo, branchName)` labels across multiple clones/workers.
  const checkoutBaseCounts = new Map<string, { workerIds: Set<string>, toplevels: Set<string> }>()
  for (const c of checkouts.values()) {
    const short = shortRepoLabel(c.repoLabel, collidingShorts)
    const baseKey = compositeKey(short, c.branchName ?? NO_BRANCH_LABEL)
    let stats = checkoutBaseCounts.get(baseKey)
    if (!stats) {
      stats = {
        workerIds: new Set(),
        toplevels: new Set(),
      }
      checkoutBaseCounts.set(baseKey, stats)
    }
    stats.workerIds.add(c.workerId)
    stats.toplevels.add(c.gitToplevel)
  }

  const localRank = (key: string): number => isLocalRepoKey(key)
    ? 1
    : 0
  const checkoutPlaces: CheckoutPlace[] = [
    ...checkouts.values(),
  ]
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
      const aw = workerInfoFn?.(a.workerId)?.name ?? a.workerId
      const bw = workerInfoFn?.(b.workerId)?.name ?? b.workerId
      const wc = aw.localeCompare(bw)
      if (wc !== 0)
        return wc
      return a.gitToplevel.localeCompare(b.gitToplevel)
    })
    .map((c) => {
      let diffAdded = 0
      let diffDeleted = 0
      let diffUntracked = 0
      for (const node of c.nodes) {
        const stats = repoGitView(node.tab, store).diffStats
        if (stats.added > 0 || stats.deleted > 0 || stats.untracked > 0) {
          diffAdded = stats.added
          diffDeleted = stats.deleted
          diffUntracked = stats.untracked
          break
        }
      }
      const shortRepo = shortRepoLabel(c.repoLabel, collidingShorts)
      const branchLabel = c.branchName ?? NO_BRANCH_LABEL
      const baseKey = compositeKey(shortRepo, branchLabel)
      const stats = checkoutBaseCounts.get(baseKey)
      const workerCount = stats?.workerIds.size ?? 1
      const toplevelCount = stats?.toplevels.size ?? 1
      const info = workerInfoFn?.(c.workerId)
      const baseDisplay = `${shortRepo} / ${branchLabel}`
      const suffixes: string[] = []
      if (workerCount > 1)
        suffixes.push(info?.name || c.workerId)
      if (toplevelCount > 1)
        suffixes.push(tildifyForWorker(c.gitToplevel, info))
      const displayLabel = suffixes.length > 0
        ? `${baseDisplay} (${suffixes.join(', ')})`
        : baseDisplay
      return {
        kind: 'checkout',
        key: c.key,
        repoKey: c.repoKey,
        repoLabel: c.repoLabel,
        shortRepo,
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
        nodes: c.nodes,
      }
    })

  // --- Finalize Directory Places ---
  const dirMeta = [
    ...directories.values(),
  ].map((d) => {
    const info = workerInfoFn?.(d.workerId)
    const tildified = tildifyForWorker(d.dir, info)
    const short = compactDirectoryLabel(tildified, 1)
    return { raw: d, info, tildified, short }
  })
  // Disambiguate colliding compact directory names across distinct paths
  // (e.g. `/a/b/c/notes` vs `/x/y/z/notes` -> `…/c/notes` vs `…/z/notes`).
  const pathsByShort = new Map<string, Set<string>>()
  for (const m of dirMeta) {
    let set = pathsByShort.get(m.short)
    if (!set) {
      set = new Set()
      pathsByShort.set(m.short, set)
    }
    set.add(m.tildified)
  }
  const pathsByMedium = new Map<string, Set<string>>()
  const dirWithLabel = dirMeta.map((m) => {
    const medium = (pathsByShort.get(m.short)?.size ?? 0) > 1
      ? compactDirectoryLabel(m.tildified, 2)
      : m.short
    let set = pathsByMedium.get(medium)
    if (!set) {
      set = new Set()
      pathsByMedium.set(medium, set)
    }
    set.add(m.tildified)
    return { ...m, medium }
  })
  const dirLabelWorkers = new Map<string, Set<string>>()
  const dirResolved = dirWithLabel.map((m) => {
    const baseLabel = (pathsByMedium.get(m.medium)?.size ?? 0) > 1
      ? m.tildified
      : m.medium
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
        ? (info?.name || raw.workerId)
        : ''
      const displayLabel = workerLabel
        ? `${baseLabel} (${workerLabel})`
        : baseLabel
      return {
        kind: 'directory' as const,
        key: raw.key,
        workerId: raw.workerId,
        dir: raw.dir,
        displayLabel,
        homeDir: info?.homeDir ?? '',
        flavor: workerPathFlavor(info),
        workerLabel,
        nodes: raw.nodes,
      }
    })
    .toSorted((a, b) => {
      const lc = a.displayLabel.localeCompare(b.displayLabel)
      if (lc !== 0)
        return lc
      return a.dir.localeCompare(b.dir)
    })

  // --- Finalize Viewers Place ---
  const viewerPlaces: ViewersPlace[] = []
  if (viewerNodes.length > 0) {
    const hasArtifact = viewerNodes.some(n => n.tab.type === TabType.ARTIFACT)
    const hasImage = viewerNodes.some(n => n.tab.type === TabType.IMAGE)
    const displayLabel = hasArtifact && hasImage
      ? 'Artifacts & Images'
      : hasArtifact
        ? 'Artifacts'
        : 'Images'
    viewerPlaces.push({
      kind: 'viewers',
      key: 'viewers',
      displayLabel,
      nodes: viewerNodes,
    })
  }

  // --- Finalize Pending / Offline Places ---
  const pendingPlaces: PendingPlace[] = [
    ...pendings.values(),
  ]
    .map((p) => {
      const workerName = p.workerId
        ? (workerInfoFn?.(p.workerId)?.name || p.workerId)
        : ''
      const displayLabel = p.offline
        ? (workerName
            ? `Offline (${workerName})`
            : 'Offline')
        : 'Pending'
      return {
        kind: 'pending' as const,
        key: p.key,
        workerId: p.workerId,
        offline: p.offline,
        displayLabel,
        nodes: p.nodes,
      }
    })
    .toSorted((a, b) => a.displayLabel.localeCompare(b.displayLabel))

  return {
    places: [
      ...checkoutPlaces,
      ...directoryPlaces,
      ...viewerPlaces,
      ...pendingPlaces,
    ],
    roots,
  }
}

/**
 * Order tabs by their visual position in the workspace: tile index (top-left
 * first), then LexoRank `position`, then `id`.
 */
function sortTabs(tabs: Tab[], tileIndex: Map<string, number>): Tab[] {
  const rank = (tileId: string | undefined): number => {
    if (!tileId)
      return Number.POSITIVE_INFINITY
    const idx = tileIndex.get(tileId)
    return idx === undefined
      ? Number.POSITIVE_INFINITY
      : idx
  }
  return tabs.toSorted((a, b) => {
    const ra = rank(a.tileId)
    const rb = rank(b.tileId)
    if (ra !== rb)
      return ra - rb
    const pa = a.position ?? ''
    const pb = b.position ?? ''
    if (pa !== pb) {
      return pa < pb
        ? -1
        : 1
    }
    return a.id.localeCompare(b.id)
  })
}
