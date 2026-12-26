import type { AgentStartupPrompt } from '~/generated/proto/leapmux/v1/agent_pb'
import type { BaseTab, TabAttentionKind } from '~/stores/tab.types'
import { AgentActivityState, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { TabAttentionMode } from '~/generated/proto/leapmux/v1/tab_creation_pb'
import { TerminalStatus } from '~/generated/proto/leapmux/v1/terminal_pb'
import { TabAttentionKind as ProtoTabAttentionKind } from '~/generated/proto/leapmux/v1/worker_private_pb'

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
  /** Controls Tier-1 Needs Attention entries and input unread dots. */
  readonly showTier1Action: boolean
  /** Controls Tier-2 Needs Attention entries and error/exit unread dots. */
  readonly showTier2Error: boolean
  /** Controls Tier-3 Needs Attention entries and completion/activity unread dots. */
  readonly showTier3Ready: boolean
  readonly allowTurnEndSound: boolean
  readonly allowTerminalOsNotification: boolean
  readonly allowUserNotification: boolean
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
 * Single source of truth for all five human-facing attention surfaces:
 * 1. Needs Attention queue (`attentionQueue.ts`)
 * 2. Unread dot and collapsed-parent roll-up (`tabView.ts`)
 * 3. Turn-end notification sound (`tabHierarchy.ts` / `useAgentSettled.ts`)
 * 4. Terminal bell / OSC OS notifications (`terminalEvents.ts`)
 * 5. Explicit `leapmux notify` user notifications (`useWorkerPrivateStreams.ts`)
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
      allowTurnEndSound: false,
      allowTerminalOsNotification: false,
      allowUserNotification: false,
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
      allowTurnEndSound: false,
      allowTerminalOsNotification: false,
      allowUserNotification: true,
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
      allowTurnEndSound: false,
      allowTerminalOsNotification: false,
      allowUserNotification: true,
    }
  }

  return {
    mode: TabAttentionMode.NORMAL,
    isNativeSubagent: false,
    isFailOpenActive: false,
    showTier1Action: true,
    showTier2Error: true,
    showTier3Ready: true,
    allowTurnEndSound: true,
    allowTerminalOsNotification: true,
    allowUserNotification: true,
  }
}

/**
 * Resolves the surface attention policy directly from a `Tab`-shaped record
 * plus optional dynamic fail-open / live-control inputs.
 */
export function resolveTabAttentionPolicyForTab(
  tab: Pick<BaseTab, 'nativeRootAgentId' | 'attentionMode'> & { readonly parentAgentId?: string | undefined },
  opts?: {
    readonly hasLiveControlRequest?: boolean | undefined
    readonly parentFailOpen?: boolean | undefined
    readonly modeOverride?: TabAttentionMode | undefined
  },
): TabAttentionSurfacePolicy {
  return resolveTabAttentionPolicy({
    nativeRootAgentId: tab.nativeRootAgentId,
    parentAgentId: tab.parentAgentId,
    attentionMode: opts?.modeOverride ?? tab.attentionMode,
    hasLiveControlRequest: opts?.hasLiveControlRequest,
    parentFailOpen: opts?.parentFailOpen,
  })
}

/**
 * Reports whether a local or synced attention event kind may light a tab's
 * unread indicator under `policy`.
 */
export function allowsAttentionKind(
  policy: TabAttentionSurfacePolicy,
  kind: TabAttentionKind | ProtoTabAttentionKind,
): boolean {
  switch (kind) {
    case 'input':
    case ProtoTabAttentionKind.INPUT:
      return policy.showTier1Action
    case 'error':
    case 'exit':
    case ProtoTabAttentionKind.ERROR:
    case ProtoTabAttentionKind.EXIT:
      return policy.showTier2Error
    case 'completed':
    case 'activity':
    case ProtoTabAttentionKind.COMPLETED:
    case ProtoTabAttentionKind.ACTIVITY:
      return policy.showTier3Ready
    default:
      return false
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
