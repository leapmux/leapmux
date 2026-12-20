import type { AgentInputProcessRecovery } from '~/generated/proto/leapmux/v1/agent_pb'

import { AgentProviderSchema } from '~/generated/proto/leapmux/v1/agent_pb'

export function validRecovery(proposal: AgentInputProcessRecovery | undefined): proposal is AgentInputProcessRecovery {
  return !!proposal && proposal.agentProvider > 0 && AgentProviderSchema.values.some(value => value.number === proposal.agentProvider) && proposal.outputGeneration > 0n
    && !!proposal.agentSessionId && !!proposal.processInstanceId
}

export function sameRecovery(left: AgentInputProcessRecovery | undefined, right: AgentInputProcessRecovery | undefined): boolean {
  return left === right || (!!left && !!right && left.agentProvider === right.agentProvider
    && left.outputGeneration === right.outputGeneration && left.processInstanceId === right.processInstanceId
    && left.agentSessionId === right.agentSessionId)
}

/** One immutable proposal in a user's recovery confirmation. */
export interface InputRecoveryTarget {
  readonly workerId: string
  readonly workerName: string
  readonly agentId: string
  readonly title: string
  readonly recovery: AgentInputProcessRecovery
}

export interface InputRecoveryWorkerFailure {
  readonly workerId: string
  readonly workerName: string
  readonly message: string
}

export interface InputRecoveryDiscovery {
  readonly originChanged: boolean
  readonly current: InputRecoveryTarget
  readonly targets: readonly InputRecoveryTarget[]
  readonly failures: readonly InputRecoveryWorkerFailure[]
}

export type InputRecoveryResult = {
  readonly target: InputRecoveryTarget
  readonly status: 'recovered'
} | {
  readonly target: InputRecoveryTarget
  readonly status: 'unconfirmed' | 'failed' | 'refused' | 'skipped'
  readonly message: string
}

export interface RecoveryGuard {
  canSend?: (agentId: string) => boolean
  signal: AbortSignal
  current: (agentId: string, workerId: string) => boolean
}

export interface InputRecoveryActions {
  captureTarget: (agentId: string, recovery: AgentInputProcessRecovery) => InputRecoveryTarget
  discoverTargets: (current: InputRecoveryTarget, placements?: readonly Pick<InputRecoveryTarget, 'workerId' | 'agentId'>[], guard?: RecoveryGuard) => Promise<InputRecoveryDiscovery>
  recoverTargets: (targets: readonly InputRecoveryTarget[], guard?: RecoveryGuard, completed?: (result: InputRecoveryResult) => void) => Promise<readonly InputRecoveryResult[]>
  reconcileLogin: (target: Pick<InputRecoveryTarget, 'workerId' | 'agentId' | 'workerName'>, guard: RecoveryGuard) => Promise<string>
}

/** Tab IDs belong to a Worker when they address its private RPC channel. */
export function inputRecoveryTargetKey(target: Pick<InputRecoveryTarget, 'workerId' | 'agentId'>): string {
  return JSON.stringify([target.workerId, target.agentId])
}
