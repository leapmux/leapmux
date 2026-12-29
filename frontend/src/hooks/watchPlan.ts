import type {
  WatchAgentEntry,
  WatchRejection,
  WatchTerminalEntry,
} from '~/generated/proto/leapmux/v1/watch_pb'
import type { DraftTabStore } from '~/stores/draftTabs.store'
import type { Tab } from '~/stores/tab.types'
import type { TabSelectionStore } from '~/stores/tabSelection.store'
import type { TabView } from '~/stores/tabView'
import { createMemo } from 'solid-js'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { WatchRejectionReason, WatchReplayMode } from '~/generated/proto/leapmux/v1/watch_pb'
import { isPayloadBackedTabType } from '~/stores/tab.types'

/**
 * State the channel's complete current FULL interest for one worker.
 * Only on-screen tabs and active detached terminals enter the plan; Option 1b
 * (`WatchWorkerPrivateEvents`) carries background status, titles, git, and attention.
 */
export interface WatchPlan {
  agents: WatchAgentEntry[]
  terminals: WatchTerminalEntry[]
  /**
   * Terminals that need a full snapshot because incremental catch-up cannot restore missing bytes.
   * Keep this local set outside the entries that the request serializes.
   * watchPlanKey includes this set so a resync change sends a new request.
   */
  terminalResync: Set<string>
  /** Local context that requires a new FULL replay when it changes. Never sent on the wire. */
  agentReplayIdentities?: ReadonlyMap<string, string>
}

interface TileDisplay {
  drafts?: Pick<DraftTabStore, 'displayedItem'> | undefined
  selection: Pick<TabSelectionStore, 'activeTabForTile'>
  view: Pick<TabView, 'forTile'>
}

export function resolveDisplayedTileItem(tileId: string, { selection, drafts, view }: TileDisplay) {
  const active = selection.activeTabForTile(tileId)
  return drafts?.displayedItem(tileId, active, view.forTile(tileId))
    ?? (active ? { kind: 'crdt' as const, tab: active } : undefined)
}

export function createVisibleTileSelection(opts: TileDisplay & {
  isMobileLayout: () => boolean
  layoutStore: { focusedTileId: () => string, getAllTileIds: () => readonly string[] }
  floatingTileIds: () => readonly string[]
}) {
  const keys = createMemo(() => {
    const tiles = opts.isMobileLayout()
      ? [opts.layoutStore.focusedTileId()]
      : [...opts.layoutStore.getAllTileIds(), ...opts.floatingTileIds()]
    const result = new Map<string, string>()
    for (const tileId of tiles) {
      const item = resolveDisplayedTileItem(tileId, opts)
      if (item?.kind === 'crdt')
        result.set(tileId, `${item.tab.type}:${item.tab.id}`)
    }
    return result
  })
  return function visibleKeyForTile(tileId: string): string | null {
    return keys().get(tileId) ?? null
  }
}

/**
 * Require the active workspace and the active tab in its placed tile.
 * Each visible tile receives FULL content in a split layout.
 * Document visibility does not demote a tab. Returning to the window therefore requires no new catch-up.
 * Shared with the terminal notification handlers so visibility decisions never diverge.
 */
// Tab rows carry explicit undefined fields. Accept a complete Tab without rebuilding it at each caller.
export function isTabOnScreen(
  tab: { tileId?: string | undefined, workspaceId?: string | undefined, type: TabType, id: string } | undefined,
  activeWorkspaceId: string | null,
  visibleKeyForTile: (tileId: string) => string | null,
): boolean {
  if (!tab || !tab.tileId)
    return false
  if (!activeWorkspaceId || tab.workspaceId !== activeWorkspaceId)
    return false
  return visibleKeyForTile(tab.tileId) === `${tab.type}:${tab.id}`
}

/**
 * Build a FULL WatchEvents agent entry from its resume cursor.
 * A zero cursor requests LATEST.
 * The worker uses cursor and replay for each new FULL lifetime.
 * windowTailSeq gives the loaded window tail, which can precede the cursor.
 * The worker measures the gap from that tail, which the browser uses to restore its position.
 */
export function agentWatchEntry(
  agentId: string,
  resumeSeq: bigint,
  windowTailSeq: bigint,
): WatchAgentEntry {
  const base = resumeSeq > 0n
    ? {
        agentId,
        replay: WatchReplayMode.AFTER_CURSOR_OR_NONE,
        cursorSeq: resumeSeq,
        windowTailSeq,
      }
    : {
        agentId,
        replay: WatchReplayMode.LATEST,
        cursorSeq: BigInt(0),
      }
  return base as WatchAgentEntry
}

/**
 * Describe an active terminal with no tab placement, such as an open quake shell in the focused tab's directory.
 * The caller includes only terminals that are currently visible on screen.
 */
export interface DetachedTerminalWatch {
  terminalId: string
  workerId: string
}

/**
 * Build one FULL watch plan per worker that currently hosts an on-screen tab or active detached terminal.
 * Exclude payload-backed tabs and all off-screen tabs.
 * Keep one entry per agent because the worker accepts the first entry for each agent ID.
 * Supply optional inputs through opts so callers cannot transpose positional cursor handlers that share one type.
 */
export interface BuildWatchPlansOpts {
  agentResumeSeq?: (agentId: string) => bigint
  agentWindowTailSeq?: (agentId: string) => bigint
  /** Capture the authority needed by each FULL replay. Empty means unresolved. */
  agentReplayIdentity?: (agentId: string) => string
  terminalAfterOffset?: (terminalId: string) => bigint | number
  terminalNeedsResync?: (terminalId: string) => boolean
  /**
   * Include active terminals with no tab placement, such as an open quake shell in the focused panel.
   * Without these entries, the worker sends no output and the panel stays blank while the shell runs.
   */
  detachedTerminals?: readonly DetachedTerminalWatch[]
}

export function buildWatchPlans(
  tabs: readonly Tab[],
  activeWorkspaceId: string | null,
  visibleKeyForTile: (tileId: string) => string | null,
  opts: BuildWatchPlansOpts = {},
): Map<string, WatchPlan> {
  const {
    agentResumeSeq = () => 0n,
    agentWindowTailSeq = () => 0n,
    agentReplayIdentity,
    terminalAfterOffset = () => 0,
    terminalNeedsResync = () => false,
    detachedTerminals = [],
  } = opts
  const plans = new Map<string, WatchPlan>()
  const agentIndices = new Map<string, Map<string, number>>()
  for (const tab of tabs) {
    // A tab that holds a payload runs no agent and needs no watch.
    if (isPayloadBackedTabType(tab.type))
      continue
    if (!tab.workerId || !tab.tileId)
      continue
    if (!isTabOnScreen(tab, activeWorkspaceId, visibleKeyForTile))
      continue
    const workerId = tab.workerId
    let plan = plans.get(workerId)
    if (!plan) {
      plan = {
        agents: [],
        terminals: [],
        terminalResync: new Set(),
      }
      plans.set(workerId, plan)
    }
    if (tab.type === TabType.AGENT) {
      let indices = agentIndices.get(workerId)
      if (!indices) {
        indices = new Map()
        agentIndices.set(workerId, indices)
      }
      const entry = agentWatchEntry(tab.id, agentResumeSeq(tab.id), agentWindowTailSeq(tab.id))
      const index = indices.get(tab.id)
      if (index === undefined) {
        indices.set(tab.id, plan.agents.length)
        plan.agents.push(entry)
      }
      else {
        plan.agents[index] = entry
      }
    }
    else if (tab.type === TabType.TERMINAL) {
      pushTerminal(plan, tab.id)
    }
  }
  // Add active detached terminals after placed tabs. The shared helper applies the same recovery rules to both.
  for (const detached of detachedTerminals) {
    if (!detached.workerId || !detached.terminalId)
      continue
    let plan = plans.get(detached.workerId)
    if (!plan) {
      plan = {
        agents: [],
        terminals: [],
        terminalResync: new Set(),
      }
      plans.set(detached.workerId, plan)
    }
    // The independent detached list can include a terminal that the tab list already supplied.
    if (plan.terminals.some(t => t.terminalId === detached.terminalId))
      continue
    pushTerminal(plan, detached.terminalId)
  }
  if (agentReplayIdentity) {
    for (const plan of plans.values()) {
      plan.agentReplayIdentities = new Map(plan.agents
        .map(entry => [
          entry.agentId,
          agentReplayIdentity(entry.agentId),
        ]))
    }
  }
  return plans

  /**
   * Add one terminal with the same resync and cursor rules for both loops.
   * A terminal that needs resync requests afterOffset zero. The worker then sends the full snapshot that restores missing bytes.
   * A separate rule for detached terminals could make a quake shell and a placed terminal recover differently.
   */
  function pushTerminal(plan: WatchPlan, terminalId: string): void {
    const resync = terminalNeedsResync(terminalId)
    const after = resync
      ? 0
      : terminalAfterOffset(terminalId)
    if (resync)
      plan.terminalResync.add(terminalId)
    plan.terminals.push({
      terminalId,
      afterOffset: typeof after === 'bigint'
        ? after
        : BigInt(after),
    } as WatchTerminalEntry)
  }
}

/**
 * Compare these interest fields:
 * - Entity IDs.
 * - Local FULL replay identities.
 * - Terminal resync state.
 * Exclude cursors because each message changes them.
 * Including cursors would send an interest update for each chat frame.
 * A resync change sends the plan with afterOffset zero, then sends the normal cursor when resync clears.
 */
export function watchPlanKey(plan: WatchPlan): string {
  const agents = plan.agents
    .map((entry) => {
      const identity = plan.agentReplayIdentities?.get(entry.agentId)
      return `${entry.agentId}${identity === undefined
        ? ''
        : `:${JSON.stringify(identity)}`}`
    })
    .toSorted()
    .join(',')
  const terminals = plan.terminals
    .map(t => `${t.terminalId}${plan.terminalResync.has(t.terminalId)
      ? ':r'
      : ''}`)
    .toSorted()
    .join(',')
  return `a:${agents}|t:${terminals}`
}

/**
 * Retry LOOKUP_FAILED only while a local tab still exists.
 * A durable or unknown rejection settles the request. A later real interest change can request that entity again.
 * Settling an unknown reason can leave a stale tab until that change. Retrying it could repeat forever.
 */
export function shouldRetryRejection(r: WatchRejection, tabExists: boolean): boolean {
  return tabExists && r.reason === WatchRejectionReason.LOOKUP_FAILED
}
