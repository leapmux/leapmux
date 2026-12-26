import type { AgentStartupPrompt } from '~/generated/proto/leapmux/v1/agent_pb'
import { AgentActivityState, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'

/**
 * Continuous grace window (milliseconds) before a live pending control request
 * on a `DELEGATED` tab escalates to the user when its parent is `IDLE` or on an
 * offline/reconnecting Worker.
 */
export const DELEGATED_FAIL_OPEN_GRACE_MS = 5_000

/** Health of a `DELEGATED` tab's parent with respect to Tier-1 fail-open. */
export type DelegatedParentHealth = 'supervising' | 'immediate_fail_open' | 'grace'

/** Raw parent fields read from layout projection + metadata stores (acyclic). */
export interface DelegatedParentDescriptor {
  readonly tabId: string
  readonly tabType: TabType
  readonly workerId?: string | undefined
  readonly agentStatus?: AgentStatus | undefined
  readonly terminalStatus?: TerminalStatus | undefined
  readonly startupPrompt?: AgentStartupPrompt | null | undefined
}

export interface ClassifyDelegatedParentHealthOpts {
  readonly isWorkerOnline: (workerId: string) => boolean
  readonly isWorkerStreamReady?: ((workerId: string) => boolean) | undefined
  readonly getPublishedActivityStateIfKnown: (agentId: string) => AgentActivityState | undefined
}

export interface TabAttentionPolicyInput {
  readonly tabType?: TabType | undefined
  readonly parentTabId?: string | undefined
  readonly nativeRootAgentId?: string | undefined
  readonly parentAgentId?: string | undefined
  readonly attentionMode?: TabAttentionMode | undefined
  readonly hasLiveControlRequest?: boolean | undefined
  readonly parentFailOpen?: boolean | undefined
}

export interface TabAttentionSurfacePolicy {
  readonly mode: TabAttentionMode
  readonly isNativeSubagent: boolean
  readonly isFailOpenActive: boolean
  readonly showTier1Action: boolean
  readonly showTier2Error: boolean
  readonly showTier3Ready: boolean
  readonly showDotForInput: boolean
  readonly showDotForError: boolean
  readonly showDotForReady: boolean
  readonly allowTurnEndSound: boolean
  readonly allowTerminalOsNotification: boolean
}

/**
 * Returns the canonical `TabAttentionMode` for a tab, coercing `UNSPECIFIED`,
 * absent, or unknown values to `TabAttentionMode.NORMAL`.
 */
export function effectiveTabAttentionMode(tab: { attentionMode?: TabAttentionMode | undefined }): TabAttentionMode {
  if (tab.attentionMode === TabAttentionMode.DELEGATED || tab.attentionMode === TabAttentionMode.MUTED)
    return tab.attentionMode
  return TabAttentionMode.NORMAL
}

/**
 * Classifies whether a `DELEGATED` tab's parent is actively supervising it,
 * has stopped/disappeared (`immediate_fail_open`), or is `IDLE`/offline/reconnecting
 * (`grace`).
 *
 * Offline/reconnecting Worker checks intentionally run BEFORE `AgentStatus.INACTIVE`,
 * because `useWorkspaceConnection` rewrites offline `ACTIVE` agents to `INACTIVE`
 * and `onSubscribed` flips `isWorkerOnline` back to `true` before bootstrap
 * `AgentStateLevel` frames restore `ACTIVE`.
 */
export function classifyDelegatedParentHealth(
  parent: DelegatedParentDescriptor | undefined,
  opts: ClassifyDelegatedParentHealthOpts,
): DelegatedParentHealth {
  if (!parent)
    return 'immediate_fail_open'

  if (parent.workerId) {
    if (!opts.isWorkerOnline(parent.workerId))
      return 'grace'
    if (opts.isWorkerStreamReady && !opts.isWorkerStreamReady(parent.workerId))
      return 'grace'
  }

  if (parent.tabType === TabType.AGENT) {
    const status = parent.agentStatus
    if (status === undefined || status === AgentStatus.UNSPECIFIED)
      return 'supervising'
    if (status === AgentStatus.INACTIVE || status === AgentStatus.STARTUP_FAILED)
      return 'immediate_fail_open'
    if (status === AgentStatus.STARTING) {
      return parent.startupPrompt != null
        ? 'immediate_fail_open'
        : 'supervising'
    }
    if (status === AgentStatus.ACTIVE) {
      const activity = opts.getPublishedActivityStateIfKnown(parent.tabId)
      return activity === AgentActivityState.IDLE
        ? 'grace'
        : 'supervising'
    }
    return 'immediate_fail_open'
  }

  if (parent.tabType === TabType.TERMINAL) {
    const status = parent.terminalStatus
    if (status === undefined || status === TerminalStatus.UNSPECIFIED)
      return 'supervising'
    if (status === TerminalStatus.EXITED || status === TerminalStatus.STARTUP_FAILED)
      return 'immediate_fail_open'
    if (status === TerminalStatus.STARTING || status === TerminalStatus.READY)
      return 'supervising'
    return 'immediate_fail_open'
  }

  return 'immediate_fail_open'
}

/**
 * Single source of truth for all four human-facing attention surfaces:
 * 1. Needs Attention queue (`attentionQueue.ts`)
 * 2. Unread dot and collapsed-parent roll-up (`tabView.ts`)
 * 3. Turn-end notification sound (`tabHierarchy.ts` / `useAgentSettled.ts`)
 * 4. Terminal bell / OSC OS notifications (`terminalEvents.ts`)
 */
export function resolveTabAttentionPolicy(input: TabAttentionPolicyInput): TabAttentionSurfacePolicy {
  const mode = effectiveTabAttentionMode(input)
  const isNativeSubagent = Boolean(input.nativeRootAgentId || input.parentAgentId)

  if (mode === TabAttentionMode.MUTED) {
    return {
      mode,
      isNativeSubagent,
      isFailOpenActive: false,
      showTier1Action: false,
      showTier2Error: false,
      showTier3Ready: false,
      showDotForInput: false,
      showDotForError: false,
      showDotForReady: false,
      allowTurnEndSound: false,
      allowTerminalOsNotification: false,
    }
  }

  if (isNativeSubagent) {
    return {
      mode,
      isNativeSubagent: true,
      isFailOpenActive: false,
      showTier1Action: true,
      showTier2Error: true,
      showTier3Ready: false,
      showDotForInput: true,
      showDotForError: true,
      showDotForReady: false,
      allowTurnEndSound: false,
      allowTerminalOsNotification: false,
    }
  }

  if (mode === TabAttentionMode.DELEGATED) {
    const isFailOpenActive = Boolean(input.hasLiveControlRequest && input.parentFailOpen)
    return {
      mode,
      isNativeSubagent: false,
      isFailOpenActive,
      showTier1Action: isFailOpenActive,
      showTier2Error: false,
      showTier3Ready: false,
      showDotForInput: isFailOpenActive,
      showDotForError: false,
      showDotForReady: false,
      allowTurnEndSound: false,
      allowTerminalOsNotification: false,
    }
  }

  return {
    mode: TabAttentionMode.NORMAL,
    isNativeSubagent: false,
    isFailOpenActive: false,
    showTier1Action: true,
    showTier2Error: true,
    showTier3Ready: true,
    showDotForInput: true,
    showDotForError: true,
    showDotForReady: true,
    allowTurnEndSound: true,
    allowTerminalOsNotification: true,
  }
}

/**
 * Reports whether human-facing attention is currently suppressed for a tab
 * (`MUTED`, or `DELEGATED` without active Tier-1 fail-open).
 */
export function isTabAttentionSuppressed(policy: TabAttentionSurfacePolicy): boolean {
  return policy.mode === TabAttentionMode.MUTED
    || (policy.mode === TabAttentionMode.DELEGATED && !policy.isFailOpenActive)
}
