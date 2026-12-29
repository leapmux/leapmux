import type { AutomationSubject } from './automationAttention'
import type { ControlAnswerResult } from '~/components/chat/controls/types'
import type { PermissionOption } from '~/components/chat/model/controlPrompt'
import type { PermissionPresetController } from '~/components/chat/providerSettings'
import type { MemoryNoticeItem } from '~/components/memory/memoryNotices'
import type { MemoryQuestion } from '~/components/memory/memoryQuestions'
import type { Workspace } from '~/generated/proto/leapmux/v1/workspace_pb'
import type { WorkerInfo } from '~/lib/workerInfoCache'
import type { WorkspaceTitleFn } from '~/lib/workspaceSort'
import type { KnownAutomation } from '~/stores/automations.store'
import type { ControlRequest } from '~/stores/control.store'
import type { QuestionAnswer } from '~/stores/memory.store'
import type { RepoGitStore } from '~/stores/repoGit'
import type { Tab } from '~/stores/tab.types'
import { timestampMs } from '@bufbuild/protobuf/wkt'
import { AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { TabAttentionKind } from '~/generated/proto/leapmux/v1/worker_private_pb'
import { assertNever } from '~/lib/assertNever'
import { resolveTabAttentionPolicyForTab } from '~/lib/attentionPolicy'
import { showHiddenCharacters, trimBlanks } from '~/lib/hiddenCharacters'
import { tildifyForWorker } from '~/lib/workerPaths'
import { workspaceTitleText } from '~/lib/workspaceTitle'
import { repoGitView } from '~/stores/repoGit'
import { tabDisplayLabel, tabKey } from '~/stores/tab.helpers'
import { isAgentTab, isTerminalTab } from '~/stores/tab.types'
import { AUTOMATION_ORDER, automationAttention } from './automationAttention'
import { compactDirectoryLabel, repoKeyAndLabel, shortRepoLabel, tabGitToplevelForKey } from './branchKeys'
import { effectiveTabDirectory, NO_BRANCH_LABEL } from './workspaceTabTree.model'

/**
 * What kind of attention an entry needs, which decides its icon and its color. A `warning` is about an Automation that has a problem,
 * and `news` is what an agent did with one.
 */
export type AttentionTier = 'action' | 'question' | 'warning' | 'news' | 'error' | 'ready'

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

/** A post-change review notice for shared memory, roles, instructions, settings, or launch defaults. */
export interface MemoryNoticeAttentionItem extends AttentionEntry {
  kind: 'memory-notice'
  notice: MemoryNoticeItem
}

/** What an Automation asks or reports. It belongs to no tab. */
export interface AutomationAttentionItem extends AttentionEntry {
  kind: 'automation'
  known: KnownAutomation
  /** The name of the entry at the machine of the Automation. */
  entry: string
  canSnooze: boolean
  subject: AutomationSubject
}

export type AttentionItem = TabAttentionItem | MemoryAttentionItem | MemoryNoticeAttentionItem | AutomationAttentionItem

/** What the entries can do without a look at the chat or at a dialog. */
export interface AttentionQueueActions {
  /** The permission presets that an approval of the request can select. */
  permissionPresets: (request: ControlRequest) => PermissionPresetController | undefined
  /** Send one option of a permission prompt. It rejects when the Worker does not take the answer. */
  answer: (request: ControlRequest, option: PermissionOption) => Promise<ControlAnswerResult>
  /** Answer a question about the memory. It never rejects, because it reports a failure itself. */
  answerQuestion: (question: MemoryQuestion, answer: Pick<QuestionAnswer, 'allow'>) => Promise<unknown>
  /** Show the whole text of an entry in a dialog, with its answers. It resolves when the dialog is closed. */
  review: (item: AttentionItem) => Promise<void>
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
  /** Post-change review notices for shared memory, roles, instructions, settings, and launch defaults. */
  memoryNotices?: readonly MemoryNoticeItem[]
  /** The Automations of the machines that the user can reach. */
  automations?: readonly KnownAutomation[]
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
  /** Epoch milliseconds. An entry whose snooze ends after this time does not show. */
  now?: number
}

/** The place of each kind of entry, from the top. Memory notices share the 'news' rank with Automation news. */
const ORDER: readonly string[] = [
  'action',
  'question',
  ...AUTOMATION_ORDER.map(kind => (kind === 'news' ? 'news' : `automation:${kind}`)),
  'error',
  'ready',
]

function rankOf(item: AttentionItem): number {
  if (item.kind === 'memory-notice')
    return ORDER.indexOf('news')
  if (item.kind === 'automation')
    return ORDER.indexOf(item.subject.kind === 'news' ? 'news' : `automation:${item.subject.kind}`)
  return ORDER.indexOf(item.tier)
}

/** An entry that waits for an answer. The oldest one stands first. */
function waitsForAnswer({ tier }: AttentionItem): boolean {
  return tier === 'action' || tier === 'question'
}

function requestReasonLabel(request: ControlRequest): string {
  const prompt = request.prompt
  const shown = (title = '') => showHiddenCharacters(trimBlanks(title))
  switch (prompt.kind) {
    case 'permission': {
      const title = shown(prompt.permission.title)
      return title
        ? `Approve ${title}`
        : 'Needs permission'
    }
    case 'question':
      return 'Needs answer'
    case 'plan':
      return 'Approve plan'
    case 'elicitation':
      return shown(prompt.elicitation.title) || 'Needs input'
    case 'dialog':
      return shown(prompt.dialog.title) || 'Needs input'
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
 * Tiers (controlled by `resolveTabAttentionPolicy`):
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
 * The questions about the memory (`question`, FIFO, non-dismissable) and then the entries of the Automations
 * (`automationAttention.ts`) stand between Tier 1 and Tier 2.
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

/** Whether a snooze hides a tab at a time in epoch milliseconds. */
export function isTabSnoozed(tab: Pick<Tab, 'attentionSnoozedUntilMs'>, now: number): boolean {
  return Number(tab.attentionSnoozedUntilMs ?? 0n) > now
}

/** When the oldest request came, in epoch milliseconds, or 0 when nobody knows it. */
function oldestRequestAt(requests: readonly ControlRequest[]): number {
  const oldest = Math.min(...requests.map(({ receivedAt }) => receivedAt ?? Number.POSITIVE_INFINITY))
  return Number.isFinite(oldest)
    ? oldest
    : 0
}

/** What the attention mode of a tab lets the user see. */
function policyOf(tab: Tab, requests: readonly ControlRequest[], opts: BuildAttentionQueueOptions) {
  return resolveTabAttentionPolicyForTab(tab, {
    hasLiveControlRequest: requests.length > 0,
    parentFailOpen: opts.isDelegatedFailOpen?.(tab.id) ?? false,
  })
}

/**
 * Whether a tab shows an open question of its agent, so that the Automation of its run need not. A snooze by the user hides
 * an entry that the user saw, so it counts as shown. One by an agent does not.
 */
function showsPrompt(tab: Tab, opts: BuildAttentionQueueOptions, now: number): boolean {
  const requests = opts.getControlRequests(tab.id)
  return requests.length > 0
    && policyOf(tab, requests, opts).showTier1Action
    && !(tab.attentionSnoozedByAgent && isTabSnoozed(tab, now))
}

function classifyAttentionTab(
  tab: Tab,
  key: string,
  opts: BuildAttentionQueueOptions,
): ClassifiedAttention | null {
  // A new event ends a snooze, so the entry of a new request shows at once.
  if (isTabSnoozed(tab, opts.now ?? Number.POSITIVE_INFINITY))
    return null

  const requests = isAgentTab(tab)
    ? opts.getControlRequests(tab.id)
    : []
  const policy = policyOf(tab, requests, opts)

  // Tier 1: pending control requests (subject to attention policy, never hidden by visibility).
  if (requests.length > 0 && policy.showTier1Action) {
    const head = requests[0]!
    return {
      tier: 'action',
      reasonLabel: requestReasonLabel(head),
      pendingCount: requests.length,
      timestamp: oldestRequestAt(requests),
      dismissable: false,
      request: head,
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
  // Tier 1 above lists a live pending request; once the last request clears, the Worker acknowledges INPUT attention.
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

function noticeItem(notice: MemoryNoticeItem): MemoryNoticeAttentionItem {
  return {
    kind: 'memory-notice',
    key: `memory-notice:${notice.noticeId}`,
    title: notice.title,
    tier: 'news',
    reasonLabel: notice.actor,
    subtitle: notice.levelLabel,
    timestamp: notice.changedAt,
    dismissable: true,
    notice,
  }
}

export function buildAttentionQueue(opts: BuildAttentionQueueOptions): AttentionItem[] {
  const now = opts.now ?? Number.POSITIVE_INFINITY
  /** The tabs of the workspaces that are not archived, by the IDs of their agents. */
  const tabOf = new Map<string, Tab>()
  const items: AttentionItem[] = [
    ...(opts.memoryQuestions ?? []).filter(question => questionSnoozedUntil(question) <= now).map(questionItem),
    ...(opts.memoryNotices ?? []).filter(notice => notice.snoozedUntil <= now).map(noticeItem),
  ]

  for (const ws of opts.workspaces) {
    if (opts.isWorkspaceArchived(ws.id))
      continue
    const workspaceTitle = workspaceTitleText(opts.titleOf(ws)) || 'Workspace'
    const tabs = opts.getTabsForWorkspace(ws.id)
    const tabById = new Map<string, Tab>()
    for (const tab of tabs) {
      tabById.set(tab.id, tab)
      tabOf.set(tab.id, tab)
    }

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

  items.push(...automationAttention({
    automations: opts.automations ?? [],
    now,
    showsQuestion: (agentId) => {
      const tab = tabOf.get(agentId)
      return tab !== undefined && showsPrompt(tab, opts, now)
    },
    hasTab: agentId => tabOf.has(agentId),
    askedAt: agentId => oldestRequestAt(opts.getControlRequests(agentId)),
  }))

  items.sort((a, b) => rankOf(a) - rankOf(b) || (waitsForAnswer(a)
    ? a.timestamp - b.timestamp
    : b.timestamp - a.timestamp))

  return items
}
