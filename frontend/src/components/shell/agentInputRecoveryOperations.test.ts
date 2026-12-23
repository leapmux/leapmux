import type { AgentInputProcessRecovery, AgentInputQueueSnapshot, AgentInputRecoveryTarget } from '~/generated/proto/leapmux/v1/agent_pb'
import type { InputRecoveryTarget } from '~/models/agentInputRecovery'
import type { AgentTab } from '~/stores/tab.types'
import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { workspaceBootstrapTimeoutMs } from '~/api/transport'
import { AgentInputProcessRecoverySchema, AgentInputQueuePauseReason, AgentInputQueueSnapshotSchema, AgentInputRecoveryTargetSchema, AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { RpcErrorReason } from '~/generated/proto/leapmux/v1/channel_pb'
import { TabType } from '~/generated/proto/leapmux/v1/common_pb'
import { ChannelError } from '~/lib/channelError'
import { createAgentInputQueueStore } from '~/stores/agentInputQueue.store'
import { deferred } from '~/test-support/async'
import { applyRecoverySnapshot, createAgentInputRecoveryOperations } from './agentInputRecoveryOperations'

const rpc = vi.hoisted(() => ({
  listAgentInputQueue: vi.fn(),
  listAgentInputRecoveries: vi.fn(),
  recoverAgentInputProcess: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({ workerAgentInput: rpc }))

function recovery(generation = 1n): AgentInputProcessRecovery {
  return create(AgentInputProcessRecoverySchema, {
    outputGeneration: generation,
    agentSessionId: `session-${generation}`,
    agentProvider: AgentProvider.CODEX,
    processInstanceId: `process-${generation}`,
  })
}

function tab(id: string, workerId: string): AgentTab {
  return {
    id,
    workerId,
    type: TabType.AGENT,
    workspaceId: 'workspace',
    title: id,
    agentProvider: AgentProvider.CODEX,
  }
}

function fixture(initial = [
  tab('current', 'worker-a'),
  tab('other', 'worker-b'),
]) {
  const tabs = [...initial]
  const store = createAgentInputQueueStore()
  const apply = vi.spyOn(store, 'apply')
  const operations = createAgentInputRecoveryOperations({
    view: {
      getAgentTab: id => tabs.find(candidate => candidate.id === id),
    },
    store,
    workerName: id => `Host ${id}`,
  })
  const guard = {
    signal: new AbortController().signal,
    current: () => true,
  }
  const actions = {
    ...operations,
    recoverTargets: (targets: InputRecoveryTarget[]) => operations.recoverTargets(targets, guard),
    discover: (target: InputRecoveryTarget, worker = target.workerId) => operations.discoverWorkerTargets(
      target,
      worker,
      new Set(tabs.filter(t => t.workerId === worker).map(t => t.id)),
      guard,
    ),
  }
  return { tabs, actions, apply, store }
}

function candidate(agentId: string, workerId = 'worker-a', generation = 1n): InputRecoveryTarget {
  return {
    agentId,
    workerId,
    workerName: `Host ${workerId}`,
    title: agentId,
    recovery: recovery(generation),
  }
}

beforeEach(() => {
  rpc.listAgentInputRecoveries.mockReset()
  rpc.recoverAgentInputProcess.mockReset()
})

describe('createAgentInputRecoveryOperations', () => {
  it('keeps a transport failure unconfirmed even when it carries a restart reason', async () => {
    const { actions, store } = fixture()
    rpc.recoverAgentInputProcess.mockImplementationOnce(async (_worker, _request, options) => {
      options.assertBeforeSend()
      throw new ChannelError('transport', 'connection lost', {
        code: Code.Internal,
        reason: RpcErrorReason.AGENT_RESTART_FAILED,
      })
    })
    const results = await actions.recoverTargets([
      candidate('current'),
    ])
    expect(results[0]?.status).toBe('unconfirmed')
    expect(store.get('current')).toBeUndefined()
    expect(rpc.recoverAgentInputProcess).toHaveBeenCalledOnce()
  })

  it('does not restore a cleared warning from a late sign-in read', async () => {
    const { actions, store } = fixture()
    const reading = deferred<void>()
    const release = deferred<void>()
    rpc.recoverAgentInputProcess.mockImplementationOnce(async (_worker, _request, options) => {
      options.assertBeforeSend(new AbortController().signal)
      throw new ChannelError('rpc', 'login', { code: Code.FailedPrecondition, reason: RpcErrorReason.AGENT_LOGIN_REQUIRED })
    })
    rpc.listAgentInputQueue.mockImplementationOnce(async () => {
      reading.resolve()
      await release.promise
      return {
        snapshot: create(AgentInputQueueSnapshotSchema, {
          revision: 8n,
          processRecovery: recovery(2n),
        }),
      }
    })
    const pending = actions.recoverTargets([
      candidate('current'),
    ])
    await reading.promise
    store.apply('current', create(AgentInputQueueSnapshotSchema, { revision: 8n }))
    release.resolve()
    const result = await pending
    expect(result[0]).toMatchObject({
      status: 'failed',
      message: expect.stringMatching(/Check the tab/),
    })
    expect(store.get('current')?.processRecovery).toBeUndefined()
  })

  it('accepts a newer Worker observation at the same queue revision', () => {
    const { store } = fixture()
    const observation = {
      ...create(AgentInputQueueSnapshotSchema, { revision: 2n }),
      workerBootId: 'worker',
      observationSequence: 1n,
    }
    store.apply('current', observation)
    expect(applyRecoverySnapshot(store, 'current', {
      ...observation,
      observationSequence: 2n,
      processRecovery: recovery(),
    })).toBe(true)
    expect(store.get('current')?.processRecovery).toEqual(recovery())
  })

  it('compares the process instance at equal revision and checks the stored result after listeners run', () => {
    const { store } = fixture()
    const current = create(AgentInputQueueSnapshotSchema, {
      revision: 2n,
      processRecovery: recovery(),
    })
    store.apply('current', current)
    const reply = create(AgentInputQueueSnapshotSchema, {
      revision: 2n,
      processRecovery: recovery(),
    })
    expect(applyRecoverySnapshot(store, 'current', reply)).toBe(true)
    const changed = {
      ...reply,
      processRecovery: {
        ...recovery(),
        processInstanceId: 'changed',
      },
    }
    expect(applyRecoverySnapshot(store, 'current', changed)).toBe(false)
    expect(applyRecoverySnapshot(store, 'current', { ...changed, revision: 3n })).toBe(true)
    const stop = store.onApply(() => {
      stop()
      store.apply('current', create(AgentInputQueueSnapshotSchema, { revision: 5n }))
    })
    expect(applyRecoverySnapshot(store, 'current', create(AgentInputQueueSnapshotSchema, { revision: 4n }))).toBe(false)
  })

  it.each([false, true])('distinguishes channel setup failure from a lost recovery reply after send (%s)', async (sent) => {
    const { actions, store } = fixture()
    rpc.recoverAgentInputProcess.mockImplementationOnce(async (_worker, _request, options) => {
      if (sent)
        options.assertBeforeSend(new AbortController().signal)
      throw new ChannelError('transport', 'connection lost')
    })

    const result = await actions.recoverTargets([
      candidate('current'),
    ])

    expect(result[0]?.status).toBe(sent ? 'unconfirmed' : 'refused')
    expect(store.get('current')).toBeUndefined()
    expect(rpc.recoverAgentInputProcess).toHaveBeenCalledOnce()
  })

  it('rejects a proposal cleared during channel setup', async () => {
    const { actions, store } = fixture()
    store.apply('current', create(AgentInputQueueSnapshotSchema, {
      revision: 2n,
      processRecovery: recovery(),
    }))
    const delivered = vi.fn()
    rpc.recoverAgentInputProcess.mockImplementationOnce(async (_id, _request, opts) => {
      store.apply('current', create(AgentInputQueueSnapshotSchema, { revision: 3n }))
      opts.assertBeforeSend()
      delivered()
      return {}
    })
    const result = await actions.recoverTargets([
      candidate('current'),
    ])
    expect(delivered).not.toHaveBeenCalled()
    expect(result[0]?.status).toBe('skipped')
  })

  it('copies the recovery proposal before later input changes', async () => {
    const { actions } = fixture()
    const original = recovery(9_007_199_254_740_993n)
    const target = actions.captureTarget('current', original)
    original.agentSessionId = 'changed-session'
    original.processInstanceId = 'changed-process'
    rpc.recoverAgentInputProcess.mockResolvedValue({
      snapshot: create(AgentInputQueueSnapshotSchema, { revision: 2n }),
    })
    await actions.recoverTargets([target])
    expect(rpc.recoverAgentInputProcess).toHaveBeenCalledExactlyOnceWith(
      'worker-a',
      {
        agentId: 'current',
        recovery: expect.objectContaining({
          outputGeneration: 9_007_199_254_740_993n,
          agentSessionId: 'session-9007199254740993',
          processInstanceId: 'process-9007199254740993',
        }),
      },
      {
        signal: expect.any(AbortSignal),
        timeoutMs: workspaceBootstrapTimeoutMs(),
        retryUnavailable: false,
        assertBeforeSend: expect.any(Function),
      },
    )
  })

  it('refuses a moved destination before sending', async () => {
    const { tabs, actions } = fixture()
    const target = actions.captureTarget('current', recovery())
    tabs[0]!.workerId = 'different-worker'
    expect(await actions.recoverTargets([target])).toMatchObject([
      { status: 'skipped' },
    ])
    expect(rpc.recoverAgentInputProcess).not.toHaveBeenCalled()
  })

  it.each([false, true])('invalidates the original proposal when missing or replaced (missing=%s)', async (missing) => {
    const { actions } = fixture([
      tab('current', 'worker-a'),
    ])
    rpc.listAgentInputRecoveries.mockResolvedValue({
      targets: missing
        ? []
        : [
            candidate('current', 'worker-a', 2n),
          ],
    })
    const found = await actions.discover(actions.captureTarget('current', recovery()))
    expect(found).toBeUndefined()
  })

  it('keeps a new watch proposal when an equal revision success arrives', async () => {
    const { store, actions } = fixture()
    const reply = deferred<{ snapshot: ReturnType<typeof create<typeof AgentInputQueueSnapshotSchema>> }>()
    rpc.recoverAgentInputProcess.mockReturnValue(reply.promise)
    const results = actions.recoverTargets([
      candidate('current'),
    ])
    store.apply('current', create(AgentInputQueueSnapshotSchema, {
      revision: 3n,
      processRecovery: recovery(2n),
    }))
    reply.resolve({
      snapshot: create(AgentInputQueueSnapshotSchema, { revision: 3n }),
    })
    expect(await results).toMatchObject([
      { status: 'unconfirmed' },
    ])
    expect(store.get('current')?.processRecovery).toEqual(recovery(2n))
  })

  describe('when a broadcast delivers a newer queue state before the reply', () => {
    /** Approve the recovery of one tab. `broadcast` arrives between the request and the reply, which has revision 3. */
    async function recoverWith(broadcast: Partial<AgentInputQueueSnapshot>, reply: Partial<AgentInputQueueSnapshot> = {}) {
      const { actions, store } = fixture()
      const snapshot = (values: Partial<AgentInputQueueSnapshot>) => ({
        ...create(AgentInputQueueSnapshotSchema, { revision: 3n, workerBootId: 'worker', observationSequence: 5n }),
        ...values,
      })
      store.apply('current', snapshot({
        revision: 2n,
        observationSequence: 1n,
        processRecovery: recovery(),
      }))
      rpc.recoverAgentInputProcess.mockImplementationOnce(async (_worker, _request, options) => {
        options.assertBeforeSend()
        store.apply('current', snapshot(broadcast))
        return {
          snapshot: snapshot(reply),
        }
      })
      const [result] = await actions.recoverTargets([
        candidate('current'),
      ])
      return {
        result,
        current: store.get('current'),
      }
    }

    it.each<[string, Partial<AgentInputQueueSnapshot>]>([
      [
        'the queue already sends the retained input',
        { revision: 4n, observationSequence: 6n },
      ],
      [
        'the Worker observed the same revision again',
        { observationSequence: 6n },
      ],
    ])('confirms the recovery: %s', async (_name, broadcast) => {
      const { result, current } = await recoverWith(broadcast)
      expect(result).toMatchObject({ status: 'recovered' })
      expect(current).toMatchObject(broadcast)
    })

    it('reports the login that the new process needs again', async () => {
      const { result, current } = await recoverWith({
        revision: 4n,
        observationSequence: 6n,
        processRecovery: recovery(2n),
      })
      expect(result).toMatchObject({ status: 'failed', message: 'Sign in on Host worker-a, then choose Recover Login again.' })
      expect(current?.processRecovery).toEqual(recovery(2n))
    })

    it('reports a queue that waits for a login without a process to recover', async () => {
      const { result } = await recoverWith({ revision: 4n, observationSequence: 6n, pauseReason: AgentInputQueuePauseReason.PROCESS_RECOVERY })
      expect(result).toMatchObject({ status: 'failed', message: 'Check the startup error and the queue on Host worker-a.' })
    })

    it('does not confirm an invalid reply', async () => {
      const { result } = await recoverWith({ revision: 4n, observationSequence: 6n }, {
        processRecovery: {
          ...recovery(),
          processInstanceId: '',
        },
      })
      expect(result).toMatchObject({ status: 'unconfirmed', message: 'Recovery could not be confirmed.' })
    })
  })

  it('does not confirm the recovery of a tab that moved before the reply', async () => {
    const { actions, apply, tabs } = fixture()
    rpc.recoverAgentInputProcess.mockImplementationOnce(async (_worker, _request, options) => {
      options.assertBeforeSend()
      tabs[0]!.workerId = 'different-worker'
      return {
        snapshot: create(AgentInputQueueSnapshotSchema, { revision: 3n }),
      }
    })
    expect(await actions.recoverTargets([
      candidate('current'),
    ])).toMatchObject([
      { status: 'unconfirmed', message: 'Recovery could not be confirmed.' },
    ])
    expect(apply).not.toHaveBeenCalled()
  })

  it('discovers all known workers without retargeting the original process', async () => {
    const { actions } = fixture()
    const current = actions.captureTarget('current', recovery())
    const otherRecovery = recovery(2n)
    const otherRecord = create(AgentInputRecoveryTargetSchema, { agentId: 'other', title: 'Other tab', recovery: otherRecovery })
    rpc.listAgentInputRecoveries.mockImplementation(async (workerId: string) => ({
      targets: workerId === 'worker-a'
        ? [
            create(AgentInputRecoveryTargetSchema, {
              agentId: 'current',
              title: 'Current process',
              recovery: recovery(),
            }),
          ]
        : [
            otherRecord,
            create(AgentInputRecoveryTargetSchema, {
              agentId: 'not-in-the-user-view',
              recovery: recovery(),
            }),
          ],
    }))
    const local = await actions.discover(current)
    const remote = await actions.discover(current, 'worker-b')
    otherRecord.recovery!.agentSessionId = 'mutated-after-discovery'
    otherRecord.recovery!.processInstanceId = 'mutated-process-after-discovery'
    for (const id of ['worker-a', 'worker-b'])
      expect(rpc.listAgentInputRecoveries).toHaveBeenCalledWith(id, { agentProvider: AgentProvider.CODEX }, expect.objectContaining({ retryUnavailable: false }))
    expect(rpc.listAgentInputRecoveries).toHaveBeenCalledTimes(2)
    expect(Array.from(local!.keys())).toEqual(['current'])
    expect(Array.from(remote!.keys())).toEqual(['other'])
    expect(local!.get('current')!.recovery.outputGeneration).toBe(1n)
    expect(local!.get('current')!.recovery.processInstanceId).toBe('process-1')
    expect(remote!.get('other')!.recovery.agentSessionId).toBe('session-2')
    expect(remote!.get('other')!.recovery.processInstanceId).toBe('process-2')
  })

  it('excludes tabs that appear after the discovery snapshot', async () => {
    const { tabs, actions } = fixture([
      tab('current', 'worker-a'),
    ])
    const response = deferred<{ targets: AgentInputRecoveryTarget[] }>()
    rpc.listAgentInputRecoveries.mockReturnValue(response.promise)
    const pending = actions.discover(actions.captureTarget('current', recovery()))
    tabs.push(tab('late', 'worker-a'))
    response.resolve({
      targets: [
        create(AgentInputRecoveryTargetSchema, {
          agentId: 'current',
          recovery: recovery(),
        }),
        create(AgentInputRecoveryTargetSchema, {
          agentId: 'late',
          recovery: recovery(2n),
        }),
      ],
    })
    const found = await pending
    expect(Array.from(found!.keys())).toEqual(['current'])
  })

  it('reports failed and invalid worker discovery without losing the current target', async () => {
    const { actions } = fixture()
    rpc.listAgentInputRecoveries.mockImplementation(async (workerId: string) => {
      if (workerId === 'worker-b')
        throw new Error('Worker disconnected')
      return {
        targets: [
          create(AgentInputRecoveryTargetSchema, { agentId: 'current' }),
        ],
      }
    })
    const original = actions.captureTarget('current', recovery())
    await expect(actions.discover(original)).rejects.toThrow('invalid answer')
    await expect(actions.discover(original, 'worker-b')).rejects.toThrow('Worker disconnected')
    expect(original.recovery).toEqual(recovery())
    expect(rpc.recoverAgentInputProcess).not.toHaveBeenCalled()
  })

  it('keeps independent results and applies snapshots only after a confirmed response', async () => {
    const { actions, apply } = fixture([
      tab('first', 'worker-a'),
      tab('second', 'worker-b'),
    ])
    const snapshot = create(AgentInputQueueSnapshotSchema, { revision: 7n })
    rpc.recoverAgentInputProcess.mockImplementation(async (workerId: string, _request, options) => {
      options.assertBeforeSend(new AbortController().signal)
      if (workerId === 'worker-b')
        throw new Error('The process changed')
      return { snapshot }
    })
    const targets = [
      candidate('first'),
      candidate('second', 'worker-b'),
    ]
    const results = await actions.recoverTargets(targets)
    expect(results.map(result => result.status)).toEqual(['recovered', 'unconfirmed'])
    expect(results[1]).toMatchObject({
      target: { workerId: 'worker-b', agentId: 'second' },
      message: 'The process changed',
    })
    expect(apply).toHaveBeenCalledExactlyOnceWith('first', snapshot)
    expect(rpc.recoverAgentInputProcess).toHaveBeenCalledTimes(2)
  })

  it('does not claim recovery when the queue response is missing or still reports an issue', async () => {
    const { actions, apply } = fixture([
      tab('first', 'worker-a'),
      tab('second', 'worker-a'),
    ])
    const stillRequired = create(AgentInputQueueSnapshotSchema, {
      revision: 3n,
      processRecovery: recovery(3n),
    })
    rpc.recoverAgentInputProcess.mockResolvedValueOnce({}).mockResolvedValueOnce({ snapshot: stillRequired })
    const results = await actions.recoverTargets([
      candidate('first'),
      candidate('second'),
    ])
    expect(results.map(result => result.status)).toEqual(['unconfirmed', 'failed'])
    expect(apply).toHaveBeenCalledExactlyOnceWith('second', stillRequired)
    expect(rpc.recoverAgentInputProcess).toHaveBeenCalledTimes(2)
  })

  it('limits concurrent recovery requests to four and preserves result order', async () => {
    const { actions } = fixture(Array.from({ length: 21 }, (_, index) => tab(`agent-${index}`, 'worker-a')))
    const release = deferred<void>()
    let active = 0
    let maximum = 0
    rpc.recoverAgentInputProcess.mockImplementation(async () => {
      active++
      maximum = Math.max(maximum, active)
      try {
        await release.promise
        return {
          snapshot: create(AgentInputQueueSnapshotSchema),
        }
      }
      finally {
        active--
      }
    })
    const targets = Array.from({ length: 21 }, (_, index) => candidate(`agent-${index}`))
    const pending = actions.recoverTargets(targets)
    expect(rpc.recoverAgentInputProcess).toHaveBeenCalledTimes(4)
    release.resolve()
    const results = await pending
    expect(maximum).toBe(4)
    expect(results.map(result => result.target.agentId)).toEqual(targets.map(target => target.agentId))
    expect(results.every(result => result.status === 'recovered')).toBe(true)
  })

  it('accepts an empty batch and rejects duplicate approvals before making a request', async () => {
    const { actions } = fixture()
    await expect(actions.recoverTargets([])).resolves.toEqual([])
    await expect(actions.recoverTargets([
      candidate('same'),
      candidate('same', 'worker-a', 2n),
    ])).rejects.toThrow('only once')
    expect(rpc.recoverAgentInputProcess).not.toHaveBeenCalled()
  })

  it('refuses an unavailable worker and an incomplete process target', () => {
    const { actions } = fixture()
    expect(() => actions.captureTarget('absent', recovery())).toThrow('Worker')
    expect(() => actions.captureTarget('current', recovery(0n))).toThrow('incomplete')
    const missingInstance = recovery()
    missingInstance.processInstanceId = ''
    expect(() => actions.captureTarget('current', missingInstance)).toThrow('incomplete')
    expect(() => actions.captureTarget('current', create(AgentInputProcessRecoverySchema))).toThrow('incomplete')
  })
})
