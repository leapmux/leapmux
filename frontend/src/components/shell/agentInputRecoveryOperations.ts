import type { AgentInputProcessRecovery, AgentInputQueueSnapshot } from '~/generated/proto/leapmux/v1/agent_pb'
import type { InputRecoveryActions, InputRecoveryResult, InputRecoveryTarget } from '~/models/agentInputRecovery'
import type { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import type { TabView } from '~/stores/tabView'
import { clone } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { workspaceBootstrapTimeoutMs } from '~/api/transport'
import { workerAgentInput } from '~/api/workerRpc'
import { requiresLoginRecovery } from '~/components/chat/agentInputQueuePolicy'
import { AgentInputProcessRecoverySchema, AgentInputQueuePauseReason } from '~/generated/proto/leapmux/v1/agent_pb'
import { RpcErrorReason } from '~/generated/proto/leapmux/v1/channel_pb'
import { ChannelError } from '~/lib/channelError'
import { formatErrorMessage } from '~/lib/errors'
import { mapWithConcurrency } from '~/lib/mapWithConcurrency'
import { inputRecoveryTargetKey, sameRecovery, validRecovery } from '~/models/agentInputRecovery'
import { supersedesQueueSnapshot } from '~/stores/agentInputQueue.store'

export const REQUEST_CONCURRENCY = 4

type QueueStore = Pick<ReturnType<typeof createAgentInputQueueStore>, 'apply' | 'get'>

export function sameRecoverySnapshot(current: AgentInputQueueSnapshot | undefined, reply: AgentInputQueueSnapshot): boolean {
  return current?.revision === reply.revision && sameRecovery(current.processRecovery, reply.processRecovery)
    && (current.pauseReason === AgentInputQueuePauseReason.PROCESS_RECOVERY) === (reply.pauseReason === AgentInputQueuePauseReason.PROCESS_RECOVERY)
}

function validSnapshot(reply: AgentInputQueueSnapshot | undefined): reply is AgentInputQueueSnapshot {
  return !!reply && reply.revision >= 0n && Array.isArray(reply.items) && (!reply.processRecovery || validRecovery(reply.processRecovery))
}

// A single observation must agree across carriers. The queue store
// orders distinct observations even when no queue item changed.
export function applyRecoverySnapshot(store: QueueStore, id: string, reply: AgentInputQueueSnapshot | undefined): reply is AgentInputQueueSnapshot {
  if (!validSnapshot(reply))
    return false
  const current = store.get(id)
  if (current?.revision === reply.revision && current.workerBootId === reply.workerBootId
    && current.observationSequence === reply.observationSequence && !sameRecoverySnapshot(current, reply)) {
    return false
  }
  return store.apply(id, reply) && sameRecoverySnapshot(store.get(id), reply)
}

/**
 * Apply the reply to a successful recovery, and return the newest state of the queue.
 *
 * The recovery releases the queue, which can send the retained input at once. So a broadcast can deliver a newer state
 * before the reply arrives. The reply still confirms the recovery, and the newer state tells whether the new process
 * needs a login. The result is undefined for an invalid reply, and for one that contradicts the state of the same
 * observation.
 */
function settleRecoverySnapshot(store: QueueStore, id: string, reply: AgentInputQueueSnapshot | undefined): AgentInputQueueSnapshot | undefined {
  if (!validSnapshot(reply))
    return undefined
  if (applyRecoverySnapshot(store, id, reply))
    return reply
  const current = store.get(id)
  return current && supersedesQueueSnapshot(current, reply)
    ? current
    : undefined
}

export function replacementFailure(error: unknown) {
  if (error instanceof ChannelError && error.source === 'rpc') {
    if (error.reason === RpcErrorReason.AGENT_RESTART_FAILED
      && (error.code === Code.Internal || error.code === Code.FailedPrecondition)) {
      return 'failed'
    }
    if (error.code === Code.FailedPrecondition) {
      if (error.reason === RpcErrorReason.AGENT_LOGIN_REQUIRED)
        return 'login'
      if (error.reason === RpcErrorReason.AGENT_RESTART_STALE)
        return 'skipped'
    }
    if ([
      Code.Aborted,
      Code.InvalidArgument,
      Code.NotFound,
      Code.PermissionDenied,
      Code.Unauthenticated,
      Code.Unimplemented,
      Code.FailedPrecondition,
    ].includes(error.code)) {
      return 'refused'
    }
  }
  return 'unconfirmed'
}

function copyRecovery(recovery: AgentInputProcessRecovery): AgentInputProcessRecovery {
  if (!validRecovery(recovery))
    throw new Error('The recovery data is incomplete. Choose Recover Login again.')
  return clone(AgentInputProcessRecoverySchema, recovery)
}

function copyTarget(target: InputRecoveryTarget): InputRecoveryTarget {
  if (!target.workerId || !target.agentId)
    throw new Error('Recovery requires an agent and its Worker.')
  return {
    ...target,
    recovery: copyRecovery(target.recovery),
  }
}

export function createAgentInputRecoveryOperations(deps: {
  view: Pick<TabView, 'getAgentTab'>
  store: QueueStore
  workerName: (workerId: string) => string
}): InputRecoveryActions {
  const captureTarget = (agentId: string, recovery: AgentInputProcessRecovery): InputRecoveryTarget => {
    const tab = deps.view.getAgentTab(agentId)
    const workerId = tab?.workerId
    if (!tab || !workerId)
      throw new Error('The Worker for this tab is unavailable. Reopen the tab and try again.')
    return {
      workerId,
      workerName: deps.workerName(workerId),
      agentId,
      title: tab.title ?? '',
      recovery: copyRecovery(recovery),
    }
  }

  const discoverWorkerTargets: InputRecoveryActions['discoverWorkerTargets'] = async (current, workerId, agentIds, guard) => {
    const captured = copyTarget(current)
    const assertBeforeSend = () => {
      if (guard.signal.aborted || !Array.from(agentIds).some(id => guard.current(id, workerId)))
        throw new Error('The Worker is unavailable.')
    }
    assertBeforeSend()
    const agentProvider = captured.recovery.agentProvider
    const response = await workerAgentInput.listAgentInputRecoveries(workerId, { agentProvider }, {
      signal: guard.signal,
      assertBeforeSend,
      retryUnavailable: false,
    })
    assertBeforeSend()
    const targets = new Map<string, InputRecoveryTarget>()
    const workerName = deps.workerName(workerId)
    for (const { agentId, recovery, title } of response.targets) {
      if (!agentId)
        throw new Error('The Worker returned an invalid answer. Retry the checks.')
      if (!agentIds.has(agentId))
        continue
      if (!recovery || recovery.agentProvider !== agentProvider || targets.has(agentId))
        throw new Error('The Worker returned an invalid answer. Retry the checks.')
      targets.set(agentId, {
        agentId,
        workerId,
        workerName,
        title,
        recovery: copyRecovery(recovery),
      })
    }
    if (workerId === captured.workerId) {
      if (!sameRecovery(captured.recovery, targets.get(captured.agentId)?.recovery))
        return
      targets.set(captured.agentId, captured)
    }
    return targets
  }

  const reconcileLogin: InputRecoveryActions['reconcileLogin'] = async (target, guard) => {
    const { workerId, agentId, workerName } = target
    const assertBeforeSend = () => {
      if (guard.signal.aborted || !guard.current(agentId, workerId))
        throw new Error('The tab changed.')
    }
    const check = `Check the tab and its queue on ${workerName}.`
    try {
      assertBeforeSend()
      const { snapshot } = await workerAgentInput.listAgentInputQueue(workerId, { agentId }, {
        signal: guard.signal,
        assertBeforeSend,
        retryUnavailable: false,
      })
      assertBeforeSend()
      if (!applyRecoverySnapshot(deps.store, agentId, snapshot))
        return check
      if (snapshot.processRecovery)
        return `Sign in on ${workerName}, then choose Recover Login again.`
    }
    catch {
      // A failed read cannot change a known failure into a success.
    }
    return check
  }

  const recoverTargets: InputRecoveryActions['recoverTargets'] = async (targets, guard, completed) => {
    const captured = Array.from(targets, copyTarget)
    const keys = captured.map(inputRecoveryTargetKey)
    if (new Set(keys).size !== keys.length)
      throw new Error('Each tab can occur only once in a recovery approval.')
    const current = (id: string, worker: string) => deps.view.getAgentTab(id)?.workerId === worker
      && !guard.signal.aborted && guard.current(id, worker)
    const previous = new Map(captured.map(target => [
      target.agentId,
      deps.store.get(target.agentId),
    ]))
    const recover = async (target: InputRecoveryTarget): Promise<InputRecoveryResult> => {
      const { workerId, agentId, workerName, recovery } = target
      let refused = false
      let sendAccepted = false
      const assertCurrent = () => {
        const snapshot = deps.store.get(agentId)
        const proposal = snapshot?.processRecovery
        const changed = proposal
          ? !sameRecovery(proposal, recovery)
          : !!previous.get(agentId)?.processRecovery || previous.get(agentId)?.revision !== snapshot?.revision
        if (changed || !current(agentId, workerId) || guard.canSend?.(agentId) === false) {
          refused = true
          throw new Error('The tab or login issue changed.')
        }
      }
      try {
        assertCurrent()
        const { snapshot } = await workerAgentInput.recoverAgentInputProcess(workerId, { agentId, recovery }, {
          timeoutMs: workspaceBootstrapTimeoutMs(),
          retryUnavailable: false,
          assertBeforeSend() {
            assertCurrent()
            sendAccepted = true
          },
          signal: guard.signal,
        })
        const settled = current(agentId, workerId)
          ? settleRecoverySnapshot(deps.store, agentId, snapshot)
          : undefined
        if (!settled)
          return { target, status: 'unconfirmed', message: 'Recovery could not be confirmed.' }
        if (requiresLoginRecovery(settled)) {
          return {
            target,
            status: 'failed',
            message: settled.processRecovery
              ? `Sign in on ${workerName}, then choose Recover Login again.`
              : `Check the startup error and the queue on ${workerName}.`,
          }
        }
        return { target, status: 'recovered' }
      }
      catch (error) {
        if (!refused && !sendAccepted) {
          return {
            target,
            status: 'refused',
            message: 'Could not reach the Worker. No recovery request was sent.',
          }
        }
        const status = refused
          ? 'skipped'
          : replacementFailure(error)
        if (status === 'login') {
          const message = await reconcileLogin(target, { current, signal: guard.signal })
          return { target, status: 'failed', message }
        }
        return {
          target,
          status,
          message: formatErrorMessage(error, status === 'failed'
            ? `Check the startup error and the queue on ${workerName}.`
            : 'Recovery could not be confirmed.'),
        }
      }
    }
    return mapWithConcurrency(captured, REQUEST_CONCURRENCY, async (target) => {
      const result = await recover(target)
      completed?.(result)
      return result
    })
  }
  return {
    captureTarget,
    discoverWorkerTargets,
    recoverTargets,
    reconcileLogin,
  }
}
