import type { AgentInputProcessRecovery, AgentInputQueueSnapshot } from '~/generated/proto/leapmux/v1/agent_pb'
import type { InputRecoveryActions, InputRecoveryDiscovery, InputRecoveryResult, InputRecoveryTarget, InputRecoveryWorkerFailure } from '~/models/agentInputRecovery'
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
import { isAgentTab } from '~/stores/tab.types'

export const REQUEST_CONCURRENCY = 4

type QueueStore = Pick<ReturnType<typeof createAgentInputQueueStore>, 'apply' | 'get'>

export function sameRecoverySnapshot(current: AgentInputQueueSnapshot | undefined, reply: AgentInputQueueSnapshot): boolean {
  return current?.revision === reply.revision && sameRecovery(current.processRecovery, reply.processRecovery)
    && (current.pauseReason === AgentInputQueuePauseReason.PROCESS_RECOVERY) === (reply.pauseReason === AgentInputQueuePauseReason.PROCESS_RECOVERY)
}

// The Worker samples the process separately from the persisted queue revision.
// Two replies at the same revision cannot order a change in process identity.
export function applyRecoverySnapshot(store: QueueStore, id: string, reply: AgentInputQueueSnapshot | undefined): reply is AgentInputQueueSnapshot {
  if (!reply || reply.revision < 0n || !Array.isArray(reply.items) || (reply.processRecovery && !validRecovery(reply.processRecovery)))
    return false
  const current = store.get(id)
  if (current?.revision === reply.revision && !sameRecoverySnapshot(current, reply))
    return false
  return store.apply(id, reply) && sameRecoverySnapshot(store.get(id), reply)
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
    throw new Error('The recovery target is incomplete. Reopen Recover login and try again.')
  return clone(AgentInputProcessRecoverySchema, recovery)
}

function copyTarget(target: InputRecoveryTarget): InputRecoveryTarget {
  if (!target.workerId || !target.agentId)
    throw new Error('Recovery requires an agent and its worker.')
  return {
    ...target,
    recovery: copyRecovery(target.recovery),
  }
}

type WorkerDiscovery = {
  kind: 'targets'
  targets: readonly InputRecoveryTarget[]
  originChanged: boolean
} | {
  kind: 'failure'
  failure: InputRecoveryWorkerFailure
}

export function createAgentInputRecoveryOperations(deps: {
  view: Pick<TabView, 'all' | 'getAgentTab'>
  store: QueueStore
  workerName: (workerId: string) => string
}): InputRecoveryActions {
  const captureTarget = (agentId: string, recovery: AgentInputProcessRecovery): InputRecoveryTarget => {
    const tab = deps.view.getAgentTab(agentId)
    const workerId = tab?.workerId
    if (!tab || !workerId)
      throw new Error('The worker for this tab is unavailable. Reopen the tab and try again.')
    return {
      workerId,
      workerName: deps.workerName(workerId),
      agentId,
      title: tab.title ?? '',
      recovery: copyRecovery(recovery),
    }
  }

  const discoverTargets: InputRecoveryActions['discoverTargets'] = async (current, placements, guard): Promise<InputRecoveryDiscovery> => {
    const captured = copyTarget(current)
    const currentKey = inputRecoveryTargetKey(captured)
    // Capture placement once. Tabs created after discovery are not approved by
    // an already open dialog, and tabs on other workers retain their channels.
    const knownTabs = placements ?? deps.view.all().filter(isAgentTab).flatMap(tab => tab.workerId
      ? [
          { workerId: tab.workerId, agentId: tab.id },
        ]
      : [])
    const knownKeys = new Set(knownTabs.map(inputRecoveryTargetKey))
    if (!placements)
      knownKeys.add(currentKey)
    const workerIds = [
      ...new Set([
        ...(!placements
          ? [captured.workerId]
          : []),
        ...knownTabs.map(tab => tab.workerId),
      ]),
    ]
    const readings = await mapWithConcurrency<string, WorkerDiscovery>(workerIds, REQUEST_CONCURRENCY, async (workerId) => {
      const workerName = deps.workerName(workerId)
      try {
        const assertBeforeSend = () => {
          if (guard && (guard.signal.aborted || !knownTabs.some(tab => tab.workerId === workerId && guard.current(tab.agentId, workerId))))
            throw new Error('The Worker is unavailable.')
        }
        assertBeforeSend()
        const request = { agentProvider: captured.recovery.agentProvider }
        const response = guard
          ? await workerAgentInput.listAgentInputRecoveries(workerId, request, { signal: guard.signal, assertBeforeSend, retryUnavailable: false })
          : await workerAgentInput.listAgentInputRecoveries(workerId, request)
        assertBeforeSend()
        const targets: InputRecoveryTarget[] = []
        const seen = new Set<string>()
        for (const record of response.targets) {
          if (!record.agentId)
            throw new Error('The worker returned an invalid recovery target. Retry the checks.')
          const key = inputRecoveryTargetKey({ workerId, agentId: record.agentId })
          if (!knownKeys.has(key))
            continue
          if (!record.recovery || record.recovery.agentProvider !== captured.recovery.agentProvider || seen.has(key))
            throw new Error('The worker returned an invalid recovery target. Retry the checks.')
          seen.add(key)
          const target: InputRecoveryTarget = {
            workerId,
            workerName,
            agentId: record.agentId,
            title: record.title,
            recovery: copyRecovery(record.recovery),
          }
          if (key === currentKey && !sameRecovery(captured.recovery, target.recovery))
            return { kind: 'targets', targets: [], originChanged: true }
          if (key !== currentKey)
            targets.push(target)
        }
        return { kind: 'targets', targets, originChanged: workerId === captured.workerId && !seen.has(currentKey) }
      }
      catch (error) {
        return {
          kind: 'failure',
          failure: {
            workerId,
            workerName,
            message: formatErrorMessage(error, 'The worker could not be checked.'),
          },
        }
      }
    })
    const related: InputRecoveryTarget[] = []
    const failures: InputRecoveryWorkerFailure[] = []
    for (const reading of readings) {
      if (reading.kind === 'failure')
        failures.push(reading.failure)
      else
        related.push(...reading.targets)
    }
    related.sort((left, right) => left.workerName.localeCompare(right.workerName) || left.title.localeCompare(right.title) || left.agentId.localeCompare(right.agentId))
    const originChanged = readings.some(reading => reading.kind === 'targets' && reading.originChanged)
    return {
      current: captured,
      originChanged,
      targets: originChanged
        ? []
        : knownKeys.has(currentKey)
          ? [captured, ...related]
          : related,
      failures,
    }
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
        return `Sign in on ${workerName}, then choose Recover login again.`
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
      && (!guard || (!guard.signal.aborted && guard.current(id, worker)))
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
        if (changed || !current(agentId, workerId) || guard?.canSend?.(agentId) === false) {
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
          ...(guard && { signal: guard.signal }),
        })
        if (!current(agentId, workerId) || !applyRecoverySnapshot(deps.store, agentId, snapshot))
          return { target, status: 'unconfirmed', message: 'Check this tab before trying again.' }
        if (requiresLoginRecovery(snapshot)) {
          return {
            target,
            status: 'failed',
            message: snapshot.processRecovery
              ? `Sign in on ${workerName}, then choose Recover login again.`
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
          const message = await reconcileLogin(target, { current, signal: guard?.signal ?? new AbortController().signal })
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
    discoverTargets,
    recoverTargets,
    reconcileLogin,
  }
}
