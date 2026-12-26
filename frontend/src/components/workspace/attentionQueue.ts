import type { ControlAnswerResult } from '~/components/chat/controls/types'
import type { PermissionOption, PermissionPrompt } from '~/components/chat/model/controlPrompt'
import type { PermissionPresetController } from '~/components/chat/providerSettings'
import type { MemoryQuestion } from '~/components/memory/memoryQuestions'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { WorkspaceTitleFn } from '~/lib/workspaceSort'
import type { ControlRequest } from '~/stores/control.store'
import type { QuestionAnswer } from '~/stores/memory.store'
import type { RepoGitStore } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { timestampMs } from '@bufbuild/protobuf/wkt'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { TabAttentionKind } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { assertNever } from '~/lib/assertNever'
import { isObject } from '~/lib/jsonPick'
import { tildifyForWorker } from '~/lib/workerPaths'
import { workspaceTitleText } from '~/lib/workspaceTitle'
import { repoGitView } from '~/stores/repoGit'
import { isSubagentTab, tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { isAgentTab, isTerminalTab } from '~/stores/tab.types'
import { compactDirectoryLabel, repoKeyAndLabel, shortRepoLabel, tabGitToplevelForKey } from './branchKeys'
import { effectiveTabDirectory, NO_BRANCH_LABEL } from './workspaceTabTree.model'

/** The rank of an entry. A question about the memory stops no agent, so it stands below every prompt. */
export type AttentionTier = 'action' | 'question' | 'error' | 'ready'

/** What the section shows of every entry. */
interface AttentionEntry {
  /** Stays the same while the entry can change. */
  key: string
  title: string
  tier: AttentionTier
  /** Concise human-readable reason (e.g. "Needs permission", "Exited (1)", "Ready"). */
  reasonLabel: string
  /** Where the entry belongs. */
  subtitle: string
  /** Ordering timestamp: FIFO for the tiers that wait for an answer, newest-first for the others. */
  timestamp: number
  /** False for an entry that waits for an answer. */
  dismissable: boolean
}

/** A tab that waits for the user, failed, or finished. */
export interface TabAttentionItem extends AttentionEntry {
  kind: 'tab'
  /** The subtitle is `<Workspace> · <shortRepo> · <branch>` or `<Workspace> · ~/dir` or `<Workspace> · <Parent>`. */
  tab: Tab
  workspaceId: string
  workspaceTitle: string
  /** Count of pending control requests on this tab (`action` only; 0 otherwise). */
  pendingCount: number
  /** The request that the entry shows (`action` only). An agent can wait for more than one. */
  request?: ControlRequest | undefined
}

/** A question about the shared memory. It belongs to no tab. */
export interface MemoryAttentionItem extends AttentionEntry {
  kind: 'memory'
  question: MemoryQuestion
}

export type AttentionItem = TabAttentionItem | MemoryAttentionItem

/** What the entries can do without a look at the chat or at a dialog. */
export interface AttentionQueueActions {
  /** The permission presets that an approval of the request can select. */
  permissionPresets: (request: ControlRequest) => PermissionPresetController | undefined
  /** Send one option of a permission prompt. It rejects when the Worker does not take the answer. */
  answer: (request: ControlRequest, option: PermissionOption) => Promise<ControlAnswerResult>
  /** Answer a question about the memory. It never rejects, because it reports a failure itself. */
  answerQuestion: (question: MemoryQuestion, answer: Pick<QuestionAnswer, 'allow' | 'level'>) => Promise<unknown>
  /** Let the user write the text of the entry before they allow it. */
  editQuestion: (question: MemoryQuestion) => void
  /** Hide an entry until a time, or until its tab needs attention for something new. */
  snooze: (item: AttentionItem, until: Date) => Promise<unknown>
}

export interface BuildAttentionQueueOptions {
  workspaces: readonly Workspace[]
  titleOf: WorkspaceTitleFn
  isWorkspaceArchived: (workspaceId: string) => boolean
  getTabsForWorkspace: (workspaceId: string) => readonly Tab[]
  getControlRequests: (agentId: string) => readonly ControlRequest[]
  /** The questions about the memory, also the snoozed ones. */
  memoryQuestions?: readonly MemoryQuestion[]
  repoGitStore: RepoGitStore
  workerInfoFn?: (id: string) => WorkerInfo | null
  /** Tab keys currently visible on screen in the active workspace; excluded for Tiers 2 & 3 only. */
  visibleTabKeys?: ReadonlySet<string>
  /** Preferred on-screen visibility predicate (e.g. delegating to `isTabOnScreen`); excluded for Tiers 2 & 3 only. */
  isTabVisible?: (tab: Tab) => boolean
  /** Reactive optimistic local pending ack sequence for `tab` (`0` when none). */
  getPendingAckSeq?: (tab: Tab) => number
  /** Epoch milliseconds. A tab or a question whose snooze ends after this time has no entry. */
  now?: number
}

const TIER_RANK: Record<AttentionTier, number> = {
  action: 0,
  question: 1,
  error: 2,
  ready: 3,
}

function isChildOrSubagent(tab: Tab): boolean {
  return Boolean(tab.parentTabId) || isSubagentTab(tab)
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

/** The arguments that hold the file or the folder of a call, in the order of preference. */
const PATH_ARGUMENTS = ['file_path', 'filePath', 'notebook_path', 'path', 'fileName', 'directory']

/**
 * What a permission prompt is about, on as few lines as possible: the command, the path, or the
 * text that the agent asks to approve. Empty when the prompt states none of them.
 */
export function permissionSubject(permission: PermissionPrompt): string {
  const command = permission.command?.trim()
  if (command)
    return command
  const { input } = permission
  const path = isObject(input)
    ? PATH_ARGUMENTS.map(key => input[key]).find(value => typeof value === 'string' && value.trim() !== '')
    : undefined
  return typeof path === 'string'
    ? path.trim()
    : permission.text?.trim() ?? ''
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

/** The workspace and its place. A title that already says the repository or the branch shows it once. */
function subtitleOf(...parts: string[]): string {
  return [...new Set(parts)].join(' · ')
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
    return subtitleOf(workspaceTitle, shortRepo, git.branchLabel || NO_BRANCH_LABEL)
  }

  const dir = effectiveTabDirectory(tab)
  if (dir) {
    const info = tab.workerId
      ? (workerInfoFn?.(tab.workerId) ?? null)
      : null
    return subtitleOf(workspaceTitle, compactDirectoryLabel(tildifyForWorker(dir, info)))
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
 * The questions about the memory (`question`, FIFO, non-dismissable) stand between Tier 1 and Tier 2.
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
  request?: ControlRequest
}

function classifyAttentionTab(
  tab: Tab,
  key: string,
  opts: BuildAttentionQueueOptions,
): ClassifiedAttention | null {
  // A new event ends a snooze, so the entry of a new request shows at once.
  if (Number(tab.attentionSnoozedUntilMs ?? 0n) > (opts.now ?? Number.POSITIVE_INFINITY))
    return null

  // Tier 1: pending control requests (includes children & native subagents, never hidden by visibility).
  if (isAgentTab(tab)) {
    const requests = opts.getControlRequests(tab.id)
    if (requests.length > 0) {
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
        request: head,
      }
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

  // Tier 2: error / startup failure / terminal exit (includes children & native subagents).
  if (kind === TabAttentionKind.ERROR) {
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

  // Tier 3: root completions & terminal activity (children and native subagents excluded).
  if (isChildOrSubagent(tab))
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

/** When the snooze of a question ends, in epoch milliseconds. 0 without a snooze. */
export function questionSnoozedUntil({ request }: MemoryQuestion): number {
  return request.snoozedUntil
    ? timestampMs(request.snoozedUntil)
    : 0
}

function questionItem(question: MemoryQuestion): MemoryAttentionItem {
  return {
    kind: 'memory',
    key: `memory:${question.view.requestId}`,
    title: question.title,
    tier: 'question',
    reasonLabel: question.reason,
    subtitle: question.place,
    timestamp: question.askedAt,
    dismissable: false,
    question,
  }
}

export function buildAttentionQueue(opts: BuildAttentionQueueOptions): AttentionItem[] {
  const now = opts.now ?? Number.POSITIVE_INFINITY
  const items: AttentionItem[] = (opts.memoryQuestions ?? []).filter(question => questionSnoozedUntil(question) <= now).map(questionItem)

  for (const ws of opts.workspaces) {
    if (opts.isWorkspaceArchived(ws.id))
      continue
    const workspaceTitle = workspaceTitleText(opts.titleOf(ws)) || 'Workspace'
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
        kind: 'tab',
        key,
        title: tabDisplayLabel(tab),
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
    return a.tier === 'action' || a.tier === 'question'
      ? a.timestamp - b.timestamp
      : b.timestamp - a.timestamp
  })

  return items
}
