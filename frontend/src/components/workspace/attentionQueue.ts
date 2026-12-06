import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { ControlRequest } from '~/stores/control.store'
import type { RepoGitStore } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { tildifyForWorker } from '~/lib/workerPaths'
import { repoGitView } from '~/stores/repoGit'
import { isSubagentTab, tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { isAgentTab, isTerminalTab } from '~/stores/tab.types'
import { compactDirectoryLabel, repoKeyAndLabel, shortRepoLabel, tabGitToplevelForKey } from './branchKeys'
import { effectiveTabDirectory, NO_BRANCH_LABEL } from './workspaceTabTree.model'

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
  /** Compact context subtitle: `<Workspace> · <shortRepo>/<branch>` or `<Workspace> · ~/dir` or `<Workspace> · <Parent>`. */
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
}

const EMPTY_COLLISIONS: ReadonlySet<string> = new Set()

const TIER_RANK: Record<AttentionTier, number> = {
  action: 0,
  error: 1,
  ready: 2,
}

function isChildOrSubagent(tab: Tab): boolean {
  if (tab.parentTabId)
    return true
  if (isAgentTab(tab) && (isSubagentTab(tab) || Boolean(tab.nativeRootAgentId)))
    return true
  return false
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
      return 'Needs action'
  }
}

function findParentTab(tab: Tab, workspaceTabs: readonly Tab[]): Tab | undefined {
  if (tab.parentTabId)
    return workspaceTabs.find(t => t.id === tab.parentTabId)
  if (isAgentTab(tab)) {
    const parentId = tab.parentAgentId || tab.nativeRootAgentId
    if (parentId)
      return workspaceTabs.find(t => isAgentTab(t) && t.id === parentId)
  }
  return undefined
}

function buildSubtitle(
  tab: Tab,
  workspaceTitle: string,
  workspaceTabs: readonly Tab[],
  repoGitStore: RepoGitStore,
  workerInfoFn?: (id: string) => WorkerInfo | null,
): string {
  const parent = findParentTab(tab, workspaceTabs)
  if (parent)
    return `${workspaceTitle} · ${tabDisplayLabel(parent)}`

  const git = repoGitView(tab, repoGitStore)
  const toplevel = tabGitToplevelForKey(tab, repoGitStore, git)
  if (toplevel) {
    const repo = repoKeyAndLabel(tab, repoGitStore, git)
    const shortRepo = repo
      ? shortRepoLabel(repo.label, EMPTY_COLLISIONS)
      : toplevel
    const branch = git.branchLabel?.trim() || NO_BRANCH_LABEL
    return `${workspaceTitle} · ${shortRepo}/${branch}`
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
 * Tiers:
 * - Tier 1 (`action`, FIFO, non-dismissable): any agent (root, child, or native
 *   subagent) with ≥1 pending control request (blocking or non-blocking).
 * - Tier 2 (`error`, newest-first, dismissable): any tab (root, child, or native
 *   subagent) with an unseen error, startup failure, or terminal exit.
 * - Tier 3 (`ready`, newest-first, dismissable): root tabs only with an unseen
 *   turn completion or terminal activity notification.
 *
 * Excludes archived workspaces for all tiers, and excludes tabs currently visible
 * on screen (`visibleTabKeys`) for Tiers 2 & 3.
 */
export function buildAttentionQueue(opts: BuildAttentionQueueOptions): AttentionItem[] {
  const items: AttentionItem[] = []

  for (const ws of opts.workspaces) {
    if (opts.isWorkspaceArchived(ws.id))
      continue
    const workspaceTitle = ws.title || 'Workspace'
    const tabs = opts.getTabsForWorkspace(ws.id)

    for (const tab of tabs) {
      const key = tabKey(tab)

      // Tier 1: pending control requests (includes children & native subagents, never hidden by visibleTabKeys).
      if (isAgentTab(tab)) {
        const requests = opts.getControlRequests(tab.id)
        if (requests.length > 0) {
          const head = requests[0]!
          const oldestAt = requests.reduce(
            (min, req) => Math.min(min, req.receivedAt ?? Number.MAX_SAFE_INTEGER),
            Number.MAX_SAFE_INTEGER,
          )
          items.push({
            key,
            tab,
            workspaceId: ws.id,
            workspaceTitle,
            tier: 'action',
            reasonLabel: requestReasonLabel(head),
            subtitle: buildSubtitle(tab, workspaceTitle, tabs, opts.repoGitStore, opts.workerInfoFn),
            pendingCount: requests.length,
            timestamp: oldestAt === Number.MAX_SAFE_INTEGER
              ? 0
              : oldestAt,
            dismissable: false,
          })
          continue
        }
      }

      // Tiers 2 & 3 exclude tabs currently visible on screen.
      if (opts.visibleTabKeys?.has(key))
        continue

      const ev = tab.attentionEvent

      // Tier 2: error / startup failure / terminal exit (includes children & native subagents).
      if (ev?.kind === 'error' || (tab.hasNotification && isStartupFailed(tab))) {
        items.push({
          key,
          tab,
          workspaceId: ws.id,
          workspaceTitle,
          tier: 'error',
          reasonLabel: isStartupFailed(tab)
            ? 'Failed to start'
            : 'Error',
          subtitle: buildSubtitle(tab, workspaceTitle, tabs, opts.repoGitStore, opts.workerInfoFn),
          pendingCount: 0,
          timestamp: ev?.at ?? 0,
          dismissable: true,
        })
        continue
      }

      if (ev?.kind === 'exit') {
        const code = ev.exitCode
        const reasonLabel = code !== undefined && code !== 0
          ? `Exited (${code})`
          : 'Exited'
        items.push({
          key,
          tab,
          workspaceId: ws.id,
          workspaceTitle,
          tier: 'error',
          reasonLabel,
          subtitle: buildSubtitle(tab, workspaceTitle, tabs, opts.repoGitStore, opts.workerInfoFn),
          pendingCount: 0,
          timestamp: ev.at,
          dismissable: true,
        })
        continue
      }

      // Tier 3: root completions & terminal activity (children and native subagents excluded).
      if (isChildOrSubagent(tab))
        continue

      if (ev?.kind === 'completed') {
        items.push({
          key,
          tab,
          workspaceId: ws.id,
          workspaceTitle,
          tier: 'ready',
          reasonLabel: 'Ready',
          subtitle: buildSubtitle(tab, workspaceTitle, tabs, opts.repoGitStore, opts.workerInfoFn),
          pendingCount: 0,
          timestamp: ev.at,
          dismissable: true,
        })
        continue
      }

      if (ev?.kind === 'activity') {
        items.push({
          key,
          tab,
          workspaceId: ws.id,
          workspaceTitle,
          tier: 'ready',
          reasonLabel: 'New output',
          subtitle: buildSubtitle(tab, workspaceTitle, tabs, opts.repoGitStore, opts.workerInfoFn),
          pendingCount: 0,
          timestamp: ev.at,
          dismissable: true,
        })
        continue
      }

      if (tab.hasNotification) {
        items.push({
          key,
          tab,
          workspaceId: ws.id,
          workspaceTitle,
          tier: 'ready',
          reasonLabel: isAgentTab(tab)
            ? 'Ready'
            : 'New output',
          subtitle: buildSubtitle(tab, workspaceTitle, tabs, opts.repoGitStore, opts.workerInfoFn),
          pendingCount: 0,
          timestamp: 0,
          dismissable: true,
        })
      }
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
