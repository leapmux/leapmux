import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { ControlRequest } from '~/stores/control.store'
import type { RepoGitStore } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { TabAttentionKind } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { assertNever } from '~/lib/assertNever'
import { resolveTabAttentionPolicy } from '~/lib/attentionPolicy'
import { tildifyForWorker } from '~/lib/workerPaths'
import { repoGitView } from '~/stores/repoGit'
import { tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { isAgentTab, isTerminalTab } from '~/stores/tab.types'
import { compactDirectoryLabel, repoKeyAndLabel, shortRepoLabel, tabGitToplevelForKey } from './branchKeys'
import { effectiveTabDirectory, formatCheckoutLabel } from './workspaceTabTree.model'

export type AttentionTier = 'action' | 'error' | 'ready'

export interface AttentionItem {
  /** Stable tab key (`${type}:${id}`). */
  key: string
  tab: Tab
  workspaceId: string
  workspaceTitle: string
  tier: AttentionTier
  /** Concise human-readable reason (e.g. "Needs permission", "Exited (1)", "Ready"). */
  reasonLabel: string
  /** Compact context subtitle: `<Workspace> · <shortRepo> · <branch>` or `<Workspace> · ~/dir` or `<Workspace> · <Parent>`. */
  subtitle: string
  /** Count of pending control requests on this tab (Tier 1 only; 0 otherwise). */
  pendingCount: number
  /** Ordering timestamp: FIFO for Tier 1, newest-first for Tiers 2 & 3. */
  timestamp: number
  /** False for Tier 1 (pinned until answered/canceled); true for Tiers 2 & 3. */
  dismissable: boolean
}

export interface BuildAttentionQueueOptions {
  workspaces: readonly Workspace[]
  isWorkspaceArchived: (workspaceId: string) => boolean
  getTabsForWorkspace: (workspaceId: string) => readonly Tab[]
  getControlRequests: (agentId: string) => readonly ControlRequest[]
  repoGitStore: RepoGitStore
  workerInfoFn?: (id: string) => WorkerInfo | null
  /** Tab keys currently visible on screen in the active workspace; excluded for Tiers 2 & 3 only. */
  visibleTabKeys?: ReadonlySet<string>
  /** Preferred on-screen visibility predicate (e.g. delegating to `isTabOnScreen`); excluded for Tiers 2 & 3 only. */
  isTabVisible?: (tab: Tab) => boolean
  /** Reactive optimistic local pending ack sequence for `tab` (`0` when none). */
  getPendingAckSeq?: (tab: Tab) => number
  /** Reactive predicate reporting whether a `DELEGATED` tab is currently in Tier-1 fail-open. */
  isDelegatedFailOpen?: (tabId: string) => boolean
}

const TIER_RANK: Record<AttentionTier, number> = {
  action: 0,
  error: 1,
  ready: 2,
}

function requestReasonLabel(request: ControlRequest): string {
  const prompt = request.prompt
  switch (prompt.kind) {
    case 'permission': {
      const title = prompt.permission.title?.trim()
      return title
        ? `Approve ${title}`
        : 'Needs permission'
    }
    case 'question':
      return 'Needs answer'
    case 'plan':
      return 'Approve plan'
    case 'elicitation':
      return prompt.elicitation.title?.trim() || 'Needs input'
    case 'dialog':
      return prompt.dialog.title.trim() || 'Needs input'
    default:
      return assertNever(prompt)
  }
}

function findParentTab(tab: Tab, tabById: ReadonlyMap<string, Tab>): Tab | undefined {
  if (tab.parentTabId)
    return tabById.get(tab.parentTabId)
  if (isAgentTab(tab)) {
    const parentId = tab.parentAgentId || tab.nativeRootAgentId
    if (parentId) {
      const candidate = tabById.get(parentId)
      if (candidate && isAgentTab(candidate))
        return candidate
    }
  }
  return undefined
}

function buildSubtitle(
  tab: Tab,
  workspaceTitle: string,
  tabById: ReadonlyMap<string, Tab>,
  repoGitStore: RepoGitStore,
  workerInfoFn?: (id: string) => WorkerInfo | null,
): string {
  const parent = findParentTab(tab, tabById)
  if (parent)
    return `${workspaceTitle} · ${tabDisplayLabel(parent)}`

  const git = repoGitView(tab, repoGitStore)
  const toplevel = tabGitToplevelForKey(tab, repoGitStore, git)
  if (toplevel) {
    const repo = repoKeyAndLabel(tab, repoGitStore, git)
    const shortRepo = repo
      ? shortRepoLabel(repo.label)
      : toplevel
    return `${workspaceTitle} · ${formatCheckoutLabel(shortRepo, git.branchLabel || null)}`
  }

  const dir = effectiveTabDirectory(tab)
  if (dir) {
    const info = tab.workerId
      ? (workerInfoFn?.(tab.workerId) ?? null)
      : null
    return `${workspaceTitle} · ${compactDirectoryLabel(tildifyForWorker(dir, info))}`
  }

  return workspaceTitle
}

function isStartupFailed(tab: Tab): boolean {
  if (isAgentTab(tab))
    return tab.agentStatus === AgentStatus.STARTUP_FAILED
  if (isTerminalTab(tab))
    return tab.status === TerminalStatus.STARTUP_FAILED
  return false
}

/**
 * Pure cross-workspace attention queue builder.
 *
 * Tiers (gated by `resolveTabAttentionPolicy`):
 * - Tier 1 (`action`, FIFO, non-dismissable): agents with ≥1 pending control
 *   request whose policy enables Tier 1 (`NORMAL` tabs, native subagents, and
 *   `DELEGATED` children currently in fail-open; never `MUTED` or supervised
 *   `DELEGATED` tabs).
 * - Tier 2 (`error`, newest-first, dismissable): `NORMAL` tabs and native
 *   subagents with an unseen error, startup failure, or terminal exit.
 * - Tier 3 (`ready`, newest-first, dismissable): `NORMAL` tabs (top-level or
 *   child, never `DELEGATED`, `MUTED`, or native subagents) with an unseen turn
 *   completion or terminal activity notification.
 *
 * Excludes archived workspaces for all tiers, and excludes tabs currently visible
 * on screen (`visibleTabKeys`) for Tiers 2 & 3.
 */
interface ClassifiedAttention {
  tier: AttentionTier
  reasonLabel: string
  pendingCount: number
  timestamp: number
  dismissable: boolean
}

function classifyAttentionTab(
  tab: Tab,
  key: string,
  opts: BuildAttentionQueueOptions,
): ClassifiedAttention | null {
  const requests = isAgentTab(tab)
    ? opts.getControlRequests(tab.id)
    : []
  const policy = resolveTabAttentionPolicy({
    tabType: tab.type,
    parentTabId: tab.parentTabId,
    nativeRootAgentId: tab.nativeRootAgentId,
    parentAgentId: isAgentTab(tab)
      ? tab.parentAgentId
      : undefined,
    attentionMode: tab.attentionMode,
    hasLiveControlRequest: requests.length > 0,
    parentFailOpen: opts.isDelegatedFailOpen?.(tab.id) ?? false,
  })

  // Tier 1: pending control requests (subject to attention policy, never hidden by visibility).
  if (requests.length > 0 && policy.showTier1Action) {
    const head = requests[0]!
    const oldestAt = requests.reduce(
      (min, req) => Math.min(min, req.receivedAt ?? Number.MAX_SAFE_INTEGER),
      Number.MAX_SAFE_INTEGER,
    )
    return {
      tier: 'action',
      reasonLabel: requestReasonLabel(head),
      pendingCount: requests.length,
      timestamp: oldestAt === Number.MAX_SAFE_INTEGER
        ? 0
        : oldestAt,
      dismissable: false,
    }
  }

  // Tiers 2 & 3 exclude tabs currently visible on screen.
  if (opts.isTabVisible?.(tab) || opts.visibleTabKeys?.has(key))
    return null

  const attentionSeq = Number(tab.attentionSeq ?? 0n)
  if (attentionSeq <= 0)
    return null
  const ackSeq = Number(tab.ackSeq ?? 0n)
  const localPendingAckSeq = opts.getPendingAckSeq?.(tab) ?? 0
  if (attentionSeq <= Math.max(ackSeq, localPendingAckSeq))
    return null

  const kind = tab.attentionKind
  if (kind === undefined || kind === TabAttentionKind.UNSPECIFIED)
    return null
  // Tier 1 above lists a request that waits. After that, only the badge of the tab states that it asked.
  if (kind === TabAttentionKind.INPUT)
    return null
  const timestamp = Number(tab.attentionOccurredAtMs ?? 0n)

  // Tier 2: error / startup failure / terminal exit.
  if (kind === TabAttentionKind.ERROR) {
    if (!policy.showTier2Error)
      return null
    return {
      tier: 'error',
      reasonLabel: isStartupFailed(tab)
        ? 'Failed to start'
        : 'Error',
      pendingCount: 0,
      timestamp,
      dismissable: true,
    }
  }

  if (kind === TabAttentionKind.EXIT) {
    if (!policy.showTier2Error)
      return null
    const code = tab.attentionExitCode
    return {
      tier: 'error',
      reasonLabel: code !== undefined && code !== 0
        ? `Exited (${code})`
        : 'Exited',
      pendingCount: 0,
      timestamp,
      dismissable: true,
    }
  }

  // Tier 3: turn completions & terminal activity.
  if (!policy.showTier3Ready)
    return null

  if (kind === TabAttentionKind.COMPLETED) {
    return {
      tier: 'ready',
      reasonLabel: 'Ready',
      pendingCount: 0,
      timestamp,
      dismissable: true,
    }
  }

  if (kind === TabAttentionKind.ACTIVITY) {
    return {
      tier: 'ready',
      reasonLabel: 'New output',
      pendingCount: 0,
      timestamp,
      dismissable: true,
    }
  }

  return assertNever(kind)
}

export function buildAttentionQueue(opts: BuildAttentionQueueOptions): AttentionItem[] {
  const items: AttentionItem[] = []

  for (const ws of opts.workspaces) {
    if (opts.isWorkspaceArchived(ws.id))
      continue
    const workspaceTitle = ws.title || 'Workspace'
    const tabs = opts.getTabsForWorkspace(ws.id)
    const tabById = new Map<string, Tab>()
    for (const tab of tabs)
      tabById.set(tab.id, tab)

    for (const tab of tabs) {
      const key = tabKey(tab)
      const classified = classifyAttentionTab(tab, key, opts)
      if (!classified)
        continue
      items.push({
        key,
        tab,
        workspaceId: ws.id,
        workspaceTitle,
        subtitle: buildSubtitle(tab, workspaceTitle, tabById, opts.repoGitStore, opts.workerInfoFn),
        ...classified,
      })
    }
  }

  items.sort((a, b) => {
    const rankDiff = TIER_RANK[a.tier] - TIER_RANK[b.tier]
    if (rankDiff !== 0)
      return rankDiff
    if (a.tier === 'action')
      return a.timestamp - b.timestamp
    return b.timestamp - a.timestamp
  })

  return items
}
