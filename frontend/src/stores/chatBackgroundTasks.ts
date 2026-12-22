import type { AgentTab, Tab } from './tab.types'
import type { BackgroundTaskStatusToken } from '~/generated/contracts/worker-vocab'
import type { BackgroundTaskItem as ProtoBackgroundTaskItem } from '~/generated/proto/leapmux/v1/agent_pb'
import { BACKGROUND_TASK_ROLE_CAPABILITIES } from '~/generated/contracts/background-task-roles'
import { BACKGROUND_TASK_STATUS_TOKEN } from '~/generated/contracts/worker-vocab'
import { AgentActivityState, AgentStatus, BackgroundTaskKind, BackgroundTaskRole, BackgroundTaskStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { assignDefined } from '~/lib/jsonPick'
import { isSubagentTab, rootAgentIdFor } from './tab.helpers'

// ---------------------------------------------------------------------------
// Provider-neutral background-task registry model + conversions
//
// The store-shape BackgroundTaskItem and the helpers that normalize the proto
// wire form into it, plus the sort/group/count helpers the sidebar and the
// close guard share. Near-leaf: it imports the generated proto types plus
// `rootAgentIdFor`, for the one helper that has to resolve a child tab's
// registry owner -- so the chat store, the sidebar section, and the
// indicator chips share one shape without routing conversions through the
// window store.
// ---------------------------------------------------------------------------

export interface BackgroundTaskItem {
  displayType?: never
  role: BackgroundTaskRole
  /** The wire ordinal when this client does not know the role. */
  rawRole?: number
  rowKey: string
  kind: 'subagent' | 'shell' | 'workflow' | 'unknown'
  /** The wire ordinal when this client does not know the kind. */
  rawKind?: number
  childAgentId?: string
  parentAgentId?: string
  groupKey?: string
  groupLabel?: string
  title: string
  /**
   * Whether `title` is a verbatim shell command rather than prose, so the row
   * can set it as code. Only a provider that hands the command over ITSELF
   * reports it: an ACP terminal/create carries the command and nothing else,
   * while Claude's task_started carries `description || command`, so a Claude
   * shell row's title is prose whenever the model wrote any and nothing says
   * which it was. False is the safe answer.
   */
  titleIsCommand?: boolean
  description?: string
  activity: string
  status: Exclude<BackgroundTaskStatusToken, typeof BACKGROUND_TASK_STATUS_TOKEN.Unspecified>
  createdAt?: string
  updatedAt?: string
  endedAt?: string
}

export interface BackgroundTaskGroup<T extends BackgroundTaskDisplayItem = BackgroundTaskItem> {
  key: string
  label: string
  items: T[]
}

export interface GroupedBackgroundTasks<T extends BackgroundTaskDisplayItem = BackgroundTaskItem> {
  ungrouped: T[]
  groups: BackgroundTaskGroup<T>[]
}

// protoBackgroundTaskToStore converts a wire item to the store shape, collapsing
// empty optionals to ABSENCE (not a present-undefined key) so shallow-equal
// comparisons, which compare key counts first, stay stable.
export function protoBackgroundTaskToStore(t: ProtoBackgroundTaskItem): BackgroundTaskItem {
  const normalizedKind = normalizeBackgroundTaskKind(t.kind)
  const item: BackgroundTaskItem = {
    rowKey: t.id,
    role: BACKGROUND_TASK_ROLE_CAPABILITIES[t.role] ? t.role : BackgroundTaskRole.UNSPECIFIED,
    kind: normalizedKind.kind,
    title: t.title,
    activity: t.activeForm,
    status: normalizeBackgroundTaskStatus(t.status),
  }
  assignDefined(item, 'rawKind', normalizedKind.rawKind)
  if (!BACKGROUND_TASK_ROLE_CAPABILITIES[t.role] && t.role !== BackgroundTaskRole.UNSPECIFIED)
    assignDefined(item, 'rawRole', t.role)
  assignDefined(item, 'childAgentId', t.childAgentId || undefined)
  assignDefined(item, 'parentAgentId', t.parentAgentId || undefined)
  assignDefined(item, 'groupKey', t.groupKey || undefined)
  assignDefined(item, 'groupLabel', t.groupLabel || undefined)
  assignDefined(item, 'titleIsCommand', t.titleIsCommand || undefined)
  assignDefined(item, 'description', t.description || undefined)
  assignDefined(item, 'createdAt', t.createdAt || undefined)
  assignDefined(item, 'updatedAt', t.updatedAt || undefined)
  assignDefined(item, 'endedAt', t.endedAt || undefined)
  return item
}

function normalizeBackgroundTaskKind(kind: BackgroundTaskKind): Pick<BackgroundTaskItem, 'kind' | 'rawKind'> {
  switch (kind) {
    case BackgroundTaskKind.SUBAGENT:
      return { kind: 'subagent' }
    case BackgroundTaskKind.SHELL:
      return { kind: 'shell' }
    case BackgroundTaskKind.WORKFLOW:
      return { kind: 'workflow' }
    default:
      return {
        kind: 'unknown',
        rawKind: Number(kind),
      }
  }
}

function normalizeBackgroundTaskStatus(s: BackgroundTaskStatus): BackgroundTaskItem['status'] {
  switch (s) {
    case BackgroundTaskStatus.RUNNING:
      return BACKGROUND_TASK_STATUS_TOKEN.Running
    case BackgroundTaskStatus.PAUSED:
      return BACKGROUND_TASK_STATUS_TOKEN.Paused
    case BackgroundTaskStatus.SUCCEEDED:
      return BACKGROUND_TASK_STATUS_TOKEN.Succeeded
    case BackgroundTaskStatus.FAILED:
      return BACKGROUND_TASK_STATUS_TOKEN.Failed
    case BackgroundTaskStatus.STOPPED:
      return BACKGROUND_TASK_STATUS_TOKEN.Stopped
    case BackgroundTaskStatus.INTERRUPTED:
      return BACKGROUND_TASK_STATUS_TOKEN.Interrupted
    case BackgroundTaskStatus.ENDED_WITH_UNKNOWN_OUTCOME:
      return BACKGROUND_TASK_STATUS_TOKEN.EndedWithUnknownOutcome
    default:
      return BACKGROUND_TASK_STATUS_TOKEN.Pending
  }
}

export function isActiveBackgroundTaskStatus(s: BackgroundTaskItem['status']): boolean {
  return s === BACKGROUND_TASK_STATUS_TOKEN.Pending || s === BACKGROUND_TASK_STATUS_TOKEN.Running
}

export function isOpenBackgroundTaskStatus(s: BackgroundTaskItem['status']): boolean {
  return isActiveBackgroundTaskStatus(s) || s === BACKGROUND_TASK_STATUS_TOKEN.Paused
}

/**
 * Whether the Background tasks section belongs on screen.
 *
 * ANY row keeps it alive, finished ones included -- reading what a subagent did
 * after it ended is a first-class use case, so this is the registry's size, not
 * its active count.
 *
 * A failed LOAD keeps it alive too, and that half is the one worth stating: the
 * section is hidden when the registry is empty, so a worker that cannot answer
 * renders identically to an agent that has run nothing, and the section leaves
 * the screen with nothing to say why. A worker database missing a column did
 * exactly that, and the only trace was a warn in the worker log.
 *
 * Here rather than inline in the shell, so the rule sits with the registry's
 * other rules and can be tested without mounting AppShell.
 */
export function shouldShowBackgroundTasksSection(
  tasks: BackgroundTaskDisplayItem[],
  loadFailed: boolean,
): boolean {
  return tasks.length > 0 || loadFailed
}

/**
 * Which kind of row the background-task list shows: one kind, or every kind.
 *
 * Unknown wire kinds remain visible under All but get no behavior-specific tab.
 * Add a supported kind here only when the panel also supplies its label and icon.
 */
export type BackgroundTaskKindFilter = 'all' | 'subagent' | 'shell' | 'workflow'

// filterBackgroundTasksByKind returns the rows the given tab shows. `all`
// returns the input array itself, so the identity a memo upstream established
// survives the filter.
export function filterBackgroundTasksByKind<T extends BackgroundTaskDisplayItem>(
  items: T[],
  filter: BackgroundTaskKindFilter,
): T[] {
  return filter === 'all'
    ? items
    : items.filter(it => it.kind === filter)
}

// countActiveBackgroundTasks counts pending/running tasks for the rail and tab chips.
// Activity-only child rows remain visible without counting another task.
export function countActiveBackgroundTasks(items: BackgroundTaskDisplayItem[]): number {
  let n = 0
  for (const it of items) {
    if (it.displayType !== 'child-tab' && BACKGROUND_TASK_ROLE_CAPABILITIES[it.role]?.countsAsTask && isActiveBackgroundTaskStatus(it.status))
      n++
  }
  return n
}

/**
 * The rows a tab's background-tasks CHIP should show: the work that tab is
 * running, never the tab itself.
 *
 * A root owns the registry, so it sees every descendant's row -- that roll-up
 * is what the chip on a root tab has always meant. A child sees only the rows
 * IT spawned (`parentAgentId` identifies the immediate parent), which excludes its
 * own row by construction: that row belongs to its parent. Without the scoping
 * a subagent tab read its PARENT's count, siblings and itself included.
 */
export function chipTasksFor(
  agentId: string,
  rootTasks: BackgroundTaskItem[],
  isChild: boolean,
): BackgroundTaskItem[] {
  return isChild
    ? rootTasks.filter(t => t.parentAgentId === agentId)
    : rootTasks
}

/**
 * The registry rows that belong to ONE tab, resolving the tab's registry owner
 * on the way. Two callers need this and must not disagree: the chip on the tab,
 * and the close guard that lists what a close would interrupt.
 *
 * The scoping rule is chipTasksFor's -- a root sees every descendant's row, a
 * child sees only the rows IT spawned -- and the root resolution is what makes
 * a child tab read its owner's registry rather than an empty one.
 */
export function createTabTaskScope(deps: {
  getAgentTab: (id: string) => AgentTab | undefined
  tasksForRoot: (rootAgentId: string) => BackgroundTaskItem[]
}) {
  const rootFor = (agentId: string): string => rootAgentIdFor(deps.getAgentTab, agentId)
  return {
    rootFor,
    // Named for what it does rather than for the dependency it calls: the
    // dependency takes a ROOT id, while this takes ANY tab's agent id and
    // resolves the owner first. Sharing one name for both meanings made every
    // reader decide which one they were looking at.
    rootTasksFor: (agentId: string) => deps.tasksForRoot(rootFor(agentId)),
    tasksForTab: (agentId: string) => chipTasksFor(
      agentId,
      deps.tasksForRoot(rootFor(agentId)),
      isSubagentTab(deps.getAgentTab(agentId)),
    ),
  }
}

/** One tab-scoped view of the background-task registry. */
export type TabTaskScope = ReturnType<typeof createTabTaskScope>

/**
 * Whether a subagent or workflow row owns a child transcript that a click can open. A shell row
 * owns none, and a subagent whose provider never linked one owns none either.
 * Shared, so the Background tasks list and the SendMessage card cannot disagree
 * about which rows are a link.
 *
 * The row property only. Whether the HOST supplied an open handler is the call
 * site's own question, and folding it in here would make a pure registry
 * predicate depend on a component's props.
 */
export function opensSubagentTranscript(item: BackgroundTaskItem): boolean {
  return (item.kind === 'subagent' || item.kind === 'workflow') && !!item.childAgentId
}

// backgroundTaskStatusLabel spells a status out in full. The row shows status as a
// colored dot, so this is what the dot's tooltip (and its accessible name)
// says -- the color alone cannot distinguish failed from interrupted, or
// pending from running.
export function backgroundTaskStatusLabel(s: BackgroundTaskItem['status']): string {
  switch (s) {
    case BACKGROUND_TASK_STATUS_TOKEN.Pending:
      return 'Pending'
    case BACKGROUND_TASK_STATUS_TOKEN.Running:
      return 'Running'
    case BACKGROUND_TASK_STATUS_TOKEN.Paused:
      return 'Paused'
    default:
      return backgroundTaskEndLabel(s)
  }
}

// backgroundTaskEndLabel renders the final-status secondary line.
export function backgroundTaskEndLabel(s: BackgroundTaskItem['status']): string {
  switch (s) {
    case BACKGROUND_TASK_STATUS_TOKEN.Succeeded:
      return 'Succeeded'
    case BACKGROUND_TASK_STATUS_TOKEN.Failed:
      return 'Failed'
    case BACKGROUND_TASK_STATUS_TOKEN.Stopped:
      return 'Stopped'
    case BACKGROUND_TASK_STATUS_TOKEN.Interrupted:
      return 'Interrupted'
    case BACKGROUND_TASK_STATUS_TOKEN.EndedWithUnknownOutcome:
      return 'Ended with unknown outcome'
    default:
      return ''
  }
}

// backgroundTaskEndTooltip returns an optional explanatory tooltip for a
// final status, or undefined when the label alone is clear enough. The
// interrupted status is a worker/agent-process restart cutting the task off,
// which is not obvious from the bare "Interrupted" label.
export function backgroundTaskEndTooltip(s: BackgroundTaskItem['status']): string | undefined {
  if (s === BACKGROUND_TASK_STATUS_TOKEN.Interrupted)
    return 'stopped by a restart of the Worker'
  if (s === BACKGROUND_TASK_STATUS_TOKEN.EndedWithUnknownOutcome)
    return 'The agent reported the end, but not the result'
  return undefined
}

// sortBackgroundTasks returns a new array ordered running, pending, paused,
// then finished. It preserves input order within each status group.
export function sortBackgroundTasks<T extends BackgroundTaskDisplayItem>(items: T[]): T[] {
  const open: T[] = []
  const finished: T[] = []
  for (const it of items) {
    if (isOpenBackgroundTaskStatus(it.status))
      open.push(it)
    else
      finished.push(it)
  }
  const order: Record<BackgroundTaskItem['status'], number> = {
    [BACKGROUND_TASK_STATUS_TOKEN.Running]: 0,
    [BACKGROUND_TASK_STATUS_TOKEN.Pending]: 1,
    [BACKGROUND_TASK_STATUS_TOKEN.Paused]: 2,
    [BACKGROUND_TASK_STATUS_TOKEN.Succeeded]: 3,
    [BACKGROUND_TASK_STATUS_TOKEN.Failed]: 3,
    [BACKGROUND_TASK_STATUS_TOKEN.Stopped]: 3,
    [BACKGROUND_TASK_STATUS_TOKEN.Interrupted]: 3,
    [BACKGROUND_TASK_STATUS_TOKEN.EndedWithUnknownOutcome]: 3,
  }
  open.sort((a, b) => {
    const ar = order[a.status]
    const br = order[b.status]
    return ar - br
  })
  return [
    ...open,
    ...finished,
  ]
}

// groupBackgroundTasks splits sorted items into an ungrouped block first, then
// one block per group in first-seen order. Used by the sidebar list and the
// indicator popover.
//
// A group's heading is the first label of its rows that states text, whichever
// row sorts first. A group whose rows state none heads itself "Workflow" when
// it holds a workflow row, else its key: a provider that leaves the label blank
// must not show an internal key where a word fits.
export function groupBackgroundTasks<T extends BackgroundTaskDisplayItem>(items: T[]): GroupedBackgroundTasks<T> {
  const ungrouped: T[] = []
  const groups: BackgroundTaskGroup<T>[] = []
  const indexByKey = new Map<string, number>()
  for (const it of items) {
    if (it.displayType === 'child-tab' || !it.groupKey) {
      ungrouped.push(it)
      continue
    }
    let gi = indexByKey.get(it.groupKey)
    if (gi === undefined) {
      gi = groups.length
      indexByKey.set(it.groupKey, gi)
      groups.push({ key: it.groupKey, label: '', items: [] })
    }
    const group = groups[gi]
    if (!group)
      continue
    group.items.push(it)
    if (!group.label && it.groupLabel?.trim())
      group.label = it.groupLabel
  }
  for (const group of groups) {
    if (!group.label) {
      group.label = group.items.some(it => it.kind === 'workflow')
        ? 'Workflow'
        : group.key
    }
  }
  return { ungrouped, groups }
}

/** The sidebar shows an ordinary child tab alongside provider tasks. */
export interface ChildTabBackgroundTask extends Pick<BackgroundTaskItem, 'rowKey' | 'title' | 'status'> {
  displayType: 'child-tab'
  kind: 'subagent'
  childTabId: string
  childState: 'Starting' | 'Working' | 'Waiting for input' | 'Idle' | 'Failed'
}

export type BackgroundTaskDisplayItem = BackgroundTaskItem | ChildTabBackgroundTask

export function childTabBackgroundTask(
  tab: AgentTab,
  activity: AgentActivityState,
): ChildTabBackgroundTask {
  const childState = tab.agentStatus === AgentStatus.STARTUP_FAILED || tab.startupError
    ? 'Failed'
    : tab.agentStatus === AgentStatus.STARTING
      ? 'Starting'
      : activity === AgentActivityState.WORKING
        ? 'Working'
        : activity === AgentActivityState.WAITING_FOR_USER
          ? 'Waiting for input'
          : 'Idle'
  return {
    displayType: 'child-tab',
    rowKey: `tab:${tab.id}`,
    kind: 'subagent',
    childTabId: tab.id,
    title: tab.title || tab.cachedTitle || 'Agent',
    childState,
    status: childState === 'Failed'
      ? BACKGROUND_TASK_STATUS_TOKEN.Failed
      : childState === 'Working'
        ? BACKGROUND_TASK_STATUS_TOKEN.Running
        : BACKGROUND_TASK_STATUS_TOKEN.Paused,
  }
}

export function childTabBackgroundTasks(
  parentTabId: string,
  tabs: readonly Tab[],
  activityFor: (tabId: string) => AgentActivityState,
): ChildTabBackgroundTask[] {
  const tasks: ChildTabBackgroundTask[] = []
  for (const tab of tabs) {
    if (tab.type === TabType.AGENT && tab.parentTabId === parentTabId)
      tasks.push(childTabBackgroundTask(tab, activityFor(tab.id)))
  }
  return tasks
}
