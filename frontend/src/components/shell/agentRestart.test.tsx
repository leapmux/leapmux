import { create } from '@bufbuild/protobuf'
import { Code } from '@connectrpc/connect'
import { waitFor } from '@solidjs/testing-library'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { AgentInputQueueSnapshotSchema, AgentProvider, AgentStartupPromptSchema, AgentStatus } from '~/generated/proto/leapmux/v1/agent_pb'
import { RpcErrorReason } from '~/generated/proto/leapmux/v1/channel_pb'
import { GatewayRestartOutcome } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { ChannelError } from '~/lib/channelError'
import { deferred, settle } from '~/test-support/async'
import { observation, receipt, recoveryFor, restartFixture, success } from './agentRestart.test-support'

const rpc = vi.hoisted(() => ({
  inspectAgentRestart: vi.fn(),
  restartAgent: vi.fn(),
  listAgents: vi.fn(),
  listAgentInputRecoveries: vi.fn(),
  recoverAgentInputProcess: vi.fn(),
  listAgentInputQueue: vi.fn(),
  reviewHermesGatewayRestart: vi.fn(),
  restartHermesGateway: vi.fn(),
  showInfoToast: vi.fn(),
  showWarnToast: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({ workerAgent: rpc, workerAgentInput: rpc, workerSystem: rpc }))
vi.mock('~/components/common/Toast', () => rpc)

function refusal(reason?: RpcErrorReason) {
  return new ChannelError('rpc', 'The Worker refused this request.', {
    code: Code.FailedPrecondition,
    ...(reason && { reason }),
  })
}

describe('createAgentRestart', () => {
  let channel: AbortController
  beforeEach(() => {
    channel = new AbortController()
    vi.resetAllMocks()
    rpc.inspectAgentRestart.mockImplementation(async (_id, { agentId }) => ({
      snapshot: observation(agentId),
    }))
    rpc.restartAgent.mockResolvedValue(success())
    rpc.showInfoToast.mockImplementation(() => vi.fn())
    rpc.listAgentInputRecoveries.mockImplementation(async worker => ({
      targets: (worker === 'a'
        ? ['0', '1']
        : worker === 'b'
          ? ['3']
          : []).map(agentId => ({
        agentId,
        recovery: recoveryFor(agentId),
      })),
    }))
    rpc.recoverAgentInputProcess.mockResolvedValue({
      snapshot: create(AgentInputQueueSnapshotSchema, { revision: 2n }),
    })
    rpc.reviewHermesGatewayRestart.mockImplementation(async (worker, req, opts) => {
      opts.assertBeforeSend(channel.signal)
      return receipt(worker, req.candidateAgentIds, worker === 'b'
        ? 'a'
        : worker)
    })
    rpc.restartHermesGateway.mockImplementation(async (_id, _req, opts) => {
      opts.assertBeforeSend(channel.signal)
      return { outcome: GatewayRestartOutcome.READY }
    })
  })

  afterEach(() => {
    vi.useRealTimers()
    expect(rpc.listAgents).not.toHaveBeenCalled()
  })

  it('checks local login targets concurrently and publishes each completed scope once', async () => {
    const f = restartFixture()
    f.update(tabs => tabs.map(tab => ({ ...tab, workerId: 'a' })))
    rpc.listAgentInputRecoveries.mockResolvedValue({
      targets: f.tabs().map(tab => ({
        agentId: tab.id,
        recovery: recoveryFor(tab.id),
      })),
    })
    const holds = f.tabs().map(() => deferred<void>())
    rpc.inspectAgentRestart.mockImplementation(async (_worker, { agentId }) => {
      await holds[Number(agentId)]!.promise
      return {
        snapshot: observation(agentId),
      }
    })
    const review = f.open('login')
    try {
      await settle()
      expect(rpc.inspectAgentRestart).toHaveBeenCalledTimes(4)
      holds[0]!.resolve()
      await waitFor(() => expect(review.canSubmit()).toBe(true))
      const local = review.check('tab')
      expect(review.check('worker').checking).toBe(true)
      for (const h of holds.slice(1).reverse())
        h.resolve()
      await waitFor(() => expect(review.check('all').checking).toBe(false))
      expect(review.check('tab')).toBe(local)
      expect(review.check('worker').targets.map(t => t.kind !== 'gateway' && t.placement.agentId)).toEqual(f.tabs().map(t => t.id))
    }
    finally {
      for (const h of holds)
        h.resolve()
    }
  })

  it('keeps the completed local gateway review stable while other Workers reply', async () => {
    const f = restartFixture(AgentProvider.HERMES)
    const remote = deferred<void>()
    rpc.reviewHermesGatewayRestart.mockImplementation(async (worker, req, opts) => {
      opts.assertBeforeSend(channel.signal)
      if (worker !== 'a')
        await remote.promise
      return receipt(worker, req.candidateAgentIds)
    })
    const r = f.open('gateway')
    await waitFor(() => expect(r.canSubmit()).toBe(true))
    const local = r.check('worker')
    expect(r.check('all').checking).toBe(true)
    remote.resolve()
    await waitFor(() => expect(r.check('all').checking).toBe(false))
    expect(r.check('worker')).toBe(local)
    expect(r.check('all').targets).toHaveLength(3)
  })

  it('keeps an incomplete local login inventory from enabling This Worker', async () => {
    const f = restartFixture()
    f.patch('2', { agentStatus: AgentStatus.STARTING })
    const r = f.open('login')
    await waitFor(() => expect(r.check('all').checking).toBe(false))
    expect(r.canSubmit()).toBe(true)
    r.chooseScope('worker')
    expect(r.canSubmit()).toBe(false)
    r.chooseScope('all')
    expect(r.canSubmit()).toBe(false)
    expect(rpc.recoverAgentInputProcess).not.toHaveBeenCalled()
  })

  it.each([
    'order',
    'challenge',
    'missing status',
    'reason',
  ])('stops on a malformed %s reply without reusing consent', async (mode) => {
    const f = restartFixture()
    const review = f.open()
    review.chooseScope('worker')
    await waitFor(() => expect(review.canSubmit()).toBe(true))
    if (mode === 'order') {
      rpc.restartAgent.mockResolvedValueOnce(success(AgentProvider.CODEX, ['z', 'a']))
    }
    else if (mode === 'missing status') {
      rpc.restartAgent.mockResolvedValueOnce({
        result: {
          case: 'restarted',
          value: { pausedChildIds: [] },
        },
      })
    }
    else if (mode === 'challenge') {
      rpc.restartAgent.mockResolvedValueOnce({
        result: {
          case: 'confirmationRequired',
          value: {
            ...observation('0'),
            turnActive: true,
            sessionLifetimeId: '',
          },
        },
      })
    }
    else {
      rpc.restartAgent.mockImplementationOnce(async (_worker, _request, options) => {
        options.assertBeforeSend(channel.signal)
        throw new ChannelError('rpc', 'lost', { code: Code.Unavailable, reason: RpcErrorReason.AGENT_RESTART_STALE })
      })
    }
    await review.submit()
    expect(rpc.restartAgent).toHaveBeenCalledOnce()
    expect(review.results().map(r => r.status)).toEqual(['unconfirmed', 'not attempted', 'not attempted'])
  })

  it('refuses a related proposal cleared after discovery and before approval', async () => {
    const f = restartFixture()
    const review = f.open('login')
    review.chooseScope('worker')
    await waitFor(() => expect(review.canSubmit()).toBe(true))
    f.queues.apply('1', create(AgentInputQueueSnapshotSchema, { revision: 3n }))
    await review.submit()
    expect(rpc.recoverAgentInputProcess.mock.calls.some(([, req]) => req.agentId === '1')).toBe(false)
  })

  it.each(['login', 'process'] as const)('captures one immutable %s review across focus changes and excludes late tabs', async (kind) => {
    const f = restartFixture()
    const release = deferred<void>()
    rpc.inspectAgentRestart.mockImplementationOnce(async () => {
      await release.promise
      return {
        snapshot: observation('0'),
      }
    })
    const r = f.open(kind)
    f.setFocused('4')
    f.action('3')!.run()
    f.update(tabs => [
      ...tabs,
      { ...tabs[0]!, id: 'late' },
    ])
    expect(f.restart.review()).toBe(r)
    expect(r.canSubmit()).toBe(false)
    await r.submit()
    expect(rpc.restartAgent).not.toHaveBeenCalled()
    expect(rpc.recoverAgentInputProcess).not.toHaveBeenCalled()
    release.resolve()
    await waitFor(() => expect(r.check('all').checking).toBe(false))
    expect([
      r.check('tab'),
      r.check('worker'),
      r.check('all'),
    ].map(c => c.targets.length)).toEqual(kind === 'process'
      ? [1, 3, 6]
      : [1, 2, 3])
    expect(rpc.inspectAgentRestart).toHaveBeenCalledTimes(kind === 'process'
      ? 6
      : 3)
    await Promise.all([
      r.submit(),
      r.submit(),
    ])
    const mutation = kind === 'process'
      ? rpc.restartAgent
      : rpc.recoverAgentInputProcess
    expect(mutation).toHaveBeenCalledExactlyOnceWith('a', expect.objectContaining({ agentId: '0' }), expect.objectContaining({ retryUnavailable: false }))
    expect(f.reveal).not.toHaveBeenCalled()
  })

  it.each([
    'capability',
    'move',
    'reparent',
    'owner',
    'settings',
    'archive',
    'close',
    'account',
    'offline',
    'child',
    'native',
    'provider',
  ])('refuses a held trigger after %s changes', (change) => {
    const f = restartFixture(change === 'owner'
      ? AgentProvider.HERMES
      : AgentProvider.CODEX)
    const held = f.action()!
    switch (change) {
      case 'capability': f.patch('0', { supportsAgentRestart: false })
        break
      case 'move': f.setPendingMove(true)
        break
      case 'reparent': f.patch('0', { parentTabId: 'parent' })
        break
      case 'provider': f.patch('0', { agentProvider: AgentProvider.HERMES })
        break
      case 'owner': f.setOwner(false)
        break
      case 'settings': f.setBlocked(true)
        break
      case 'archive': f.setWritable(false)
        break
      case 'close': f.update(tabs => tabs.slice(1))
        break
      case 'account': f.account.abort()
        break
      case 'offline': f.setOnline(false)
        break
      case 'child': f.patch('0', { parentAgentId: 'root' })
        break
      case 'native': f.patch('0', { nativeRootAgentId: 'root' })
        break
    }
    held.run()
    expect(held.disabled).toBe(true)
    expect(f.restart.review()).toBeUndefined()
    expect(rpc.inspectAgentRestart).not.toHaveBeenCalled()
    expect(rpc.reviewHermesGatewayRestart).not.toHaveBeenCalled()
  })

  it.each(['login', 'process'] as const)('invalidates a %s approval on an unresolved move but permits a reorder', async (kind) => {
    const f = restartFixture()
    const r = f.open(kind)
    await waitFor(() => expect(r.canSubmit()).toBe(true))
    f.patch('0', { position: 'p32' })
    expect(r.canSubmit()).toBe(true)
    f.setPendingMove(true)
    await r.submit()
    expect(f.restart.review()).toBeUndefined()
    expect(rpc.restartAgent).not.toHaveBeenCalled()
    expect(rpc.recoverAgentInputProcess).not.toHaveBeenCalled()
  })

  it('inspects unknown roots twice and skips a changed observation without replacing the approval', async () => {
    const f = restartFixture()
    f.patch('1', { agentProvider: undefined, supportsAgentRestart: undefined })
    f.patch('2', { agentProvider: AgentProvider.HERMES })
    f.patch('3', { workerId: 'offline' })
    f.patch('4', { parentAgentId: '0' })
    f.patch('5', { supportsAgentRestart: false })
    const r = f.open()
    r.chooseScope('all')
    await waitFor(() => expect(r.canSubmit()).toBe(true))
    expect(r.selected()).toHaveLength(2)
    expect(r.check().errors.join(' ')).toContain('offline')
    rpc.inspectAgentRestart.mockResolvedValueOnce({
      snapshot: {
        ...observation('1'),
        turnActive: true,
      },
    })
    await r.submit()
    expect(rpc.inspectAgentRestart).toHaveBeenCalledTimes(3)
    expect(rpc.restartAgent).toHaveBeenCalledOnce()
    expect(r.results().map(row => row.status)).toEqual(['restarted', 'skipped'])
    expect(f.tabs()[1]!.agentProvider).toBeUndefined()
  })

  it.each(['login', 'process'] as const)('keeps the Worker diagnostic after a confirmed %s storage failure', async (kind) => {
    const f = restartFixture()
    const r = f.open(kind)
    r.chooseScope('worker')
    await waitFor(() => expect(r.canSubmit()).toBe(true))
    const mutation = kind === 'process'
      ? rpc.restartAgent
      : rpc.recoverAgentInputProcess
    const diagnostic = 'The agent started but its queue could not resume.'
    mutation.mockImplementationOnce(async (_worker, _request, options) => {
      options.assertBeforeSend(channel.signal)
      throw new ChannelError('rpc', diagnostic, { code: Code.Internal, reason: RpcErrorReason.AGENT_RESTART_FAILED })
    })
    await r.submit()
    expect(r.results()[0]).toMatchObject({
      status: 'failed',
      message: expect.stringContaining(diagnostic),
    })
    expect(r.results()[1]?.status).toBe(kind === 'process'
      ? 'restarted'
      : 'recovered')
    expect(mutation).toHaveBeenCalledTimes(kind === 'process'
      ? 3
      : 2)
  })

  it.each([
    'missing',
    'disconnect',
    'internal',
    'failed',
    'stale',
    'refused',
    'challenge',
  ])('classifies %s without an automatic second attempt', async (kind) => {
    const f = restartFixture()
    const r = f.open()
    r.chooseScope('all')
    await waitFor(() => expect(r.canSubmit()).toBe(true))
    const reply = deferred<unknown>()
    rpc.restartAgent.mockImplementationOnce(async (_worker, _request, options) => {
      options.assertBeforeSend(channel.signal)
      return reply.promise
    })
    const pending = r.submit()
    expect(f.restart.review()).toBeUndefined()
    expect(f.action()!.disabled).toBe(true)
    expect(rpc.restartAgent).toHaveBeenCalledOnce()
    switch (kind) {
      case 'missing': reply.resolve({ result: {} })
        break
      case 'challenge': reply.resolve({
        result: {
          case: 'confirmationRequired',
          value: {
            ...observation('0'),
            promptPending: true,
          },
        },
      })
        break
      case 'disconnect': reply.reject(new ChannelError('transport', 'lost'))
        break
      case 'internal': reply.reject(new ChannelError('rpc', 'unknown', { code: Code.Internal }))
        break
      case 'failed': reply.reject(refusal(RpcErrorReason.AGENT_RESTART_FAILED))
        break
      case 'stale': reply.reject(refusal(RpcErrorReason.AGENT_RESTART_STALE))
        break
      case 'refused': reply.reject(refusal())
        break
    }
    await pending
    const uncertain = kind === 'missing' || kind === 'disconnect' || kind === 'internal'
    expect(r.results()[0]!.status).toBe(uncertain
      ? 'unconfirmed'
      : kind === 'stale' || kind === 'challenge'
        ? 'skipped'
        : kind)
    expect(r.results().slice(1).every(row => row.status === (uncertain ? 'not attempted' : 'restarted'))).toBe(true)
    f.setOnline(false)
    f.setOnline(true)
    expect(rpc.restartAgent).toHaveBeenCalledTimes(uncertain ? 1 : 6)
    expect(f.action()!.disabled).toBe(false)
    rpc.showInfoToast.mock.calls.at(-1)![1].run()
    expect(f.restart.review()?.phase()).toBe('results')
    await r.submit()
    expect(rpc.restartAgent).toHaveBeenCalledTimes(uncertain ? 1 : 6)
  })

  it.each(['login', 'process'] as const)('reconciles a %s sign-in failure once without assuming recovery', async (kind) => {
    const f = restartFixture()
    const r = f.open(kind)
    await waitFor(() => expect(r.canSubmit()).toBe(true))
    const changed = {
      ...recoveryFor('0'),
      processInstanceId: 'new',
    }
    rpc.listAgentInputQueue.mockResolvedValue({
      snapshot: create(AgentInputQueueSnapshotSchema, { revision: 8n, processRecovery: changed }),
    })
    const mutation = kind === 'process'
      ? rpc.restartAgent
      : rpc.recoverAgentInputProcess
    mutation.mockImplementationOnce(async (_worker, _request, options) => {
      options.assertBeforeSend(channel.signal)
      throw refusal(RpcErrorReason.AGENT_LOGIN_REQUIRED)
    })
    await r.submit()
    expect(r.results()[0]!.status).toBe('failed')
    expect(r.results()[0]!.message).toContain('Sign in on Worker a')
    expect(f.queues.get('0')?.processRecovery).toEqual(changed)
    expect(mutation).toHaveBeenCalledOnce()
    expect(rpc.listAgentInputQueue).toHaveBeenCalledOnce()
  })

  it('keeps the delayed identity qualification and both paused children without sending input', async () => {
    const f = restartFixture(AgentProvider.CLAUDE_CODE)
    rpc.inspectAgentRestart.mockImplementation(async (_id, { agentId }) => ({
      snapshot: observation(agentId, AgentProvider.CLAUDE_CODE),
    }))
    rpc.restartAgent.mockResolvedValue(success(AgentProvider.CLAUDE_CODE, ['4', 'missing'], true))
    const r = f.open()
    await waitFor(() => expect(r.canSubmit()).toBe(true))
    await r.submit()
    expect(r.results()[0]).toMatchObject({
      status: 'restarted',
      pausedChildIds: ['4', 'missing'],
      identityPending: true,
    })
    expect(rpc.showInfoToast.mock.calls.at(-1)![0]).toMatch(/Tab 4 \(4\).*child missing.*next message/)
    expect(rpc.restartAgent).toHaveBeenCalledOnce()
  })

  it('continues after a matching provider defers identity verification', async () => {
    const f = restartFixture()
    const r = f.open()
    r.chooseScope('worker')
    await waitFor(() => expect(r.canSubmit()).toBe(true))
    rpc.restartAgent.mockResolvedValueOnce(success(AgentProvider.CODEX, [], true))
    await r.submit()
    expect(r.results()[0]?.message).toContain('next message')
    expect(r.results().map(row => row.status)).toEqual(['restarted', 'restarted', 'restarted'])
  })

  it('continues a manual batch after channel setup fails before the send hook', async () => {
    const f = restartFixture()
    const review = f.open()
    review.chooseScope('worker')
    await waitFor(() => expect(review.canSubmit()).toBe(true))
    rpc.restartAgent.mockRejectedValueOnce(new ChannelError('transport', 'channel setup failed'))

    await review.submit()

    expect(review.results().map(row => row.status)).toEqual(['refused', 'restarted', 'restarted'])
    expect(rpc.restartAgent.mock.calls.map(([, request]) => request.agentId)).toEqual(['0', '1', '2'])
  })

  it.each([
    ['refused', 'Could not reach the Worker. No restart request was sent.'],
    ['unconfirmed', 'Check Tab 0 on Worker a before trying again.'],
    ['failed', 'The Worker refused this request.'],
  ] as const)('reports a new %s result when the visible startup error is from the previous launch', async (status, message) => {
    const f = restartFixture()
    f.patch('0', { agentStatus: AgentStatus.STARTUP_FAILED, startupError: 'The previous launch failed.' })
    const review = f.open()
    await waitFor(() => expect(review.canSubmit()).toBe(true))
    rpc.restartAgent.mockImplementationOnce(async (_worker, _request, options) => {
      if (status !== 'refused')
        options.assertBeforeSend(channel.signal)
      throw status === 'failed'
        ? refusal(RpcErrorReason.AGENT_RESTART_FAILED)
        : new ChannelError('transport', 'The connection closed.')
    })

    await review.submit()

    expect(review.results().map(row => row.status)).toEqual([status])
    expect(rpc.showWarnToast).toHaveBeenCalledExactlyOnceWith(expect.stringContaining(message))
  })

  it.each(['unchanged error text', 'updated error text'])('uses the visible banner for a completed replacement failure with %s', async (mode) => {
    const f = restartFixture()
    const previousError = 'The provider could not start.'
    f.patch('0', { agentStatus: AgentStatus.STARTUP_FAILED, startupError: previousError })
    const review = f.open()
    await waitFor(() => expect(review.canSubmit()).toBe(true))
    rpc.restartAgent.mockImplementationOnce(async (_worker, _request, options) => {
      options.assertBeforeSend(channel.signal)
      if (mode === 'unchanged error text')
        f.patch('0', { agentStatus: AgentStatus.STARTING, startupError: undefined })
      f.patch('0', {
        agentStatus: AgentStatus.STARTUP_FAILED,
        startupError: mode === 'unchanged error text'
          ? previousError
          : 'The replacement could not start.',
      })
      throw refusal(RpcErrorReason.AGENT_RESTART_FAILED)
    })

    await review.submit()

    expect(review.results().map(row => row.status)).toEqual(['failed'])
    expect(rpc.showWarnToast).not.toHaveBeenCalled()
  })

  it('keeps restart feedback while the focused reader is away from the live history', async () => {
    const f = restartFixture()
    f.setHistoryWindowed(true)
    const review = f.open()
    await waitFor(() => expect(review.canSubmit()).toBe(true))
    const finish = deferred<void>()
    rpc.restartAgent.mockImplementationOnce(async (_worker, _request, options) => {
      options.assertBeforeSend(channel.signal)
      await finish.promise
      throw refusal(RpcErrorReason.AGENT_RESTART_FAILED)
    })

    const pending = review.submit()
    const progress = rpc.showInfoToast.mock.results[0]!.value
    f.patch('0', { agentStatus: AgentStatus.STARTING })
    expect(progress).not.toHaveBeenCalled()
    f.patch('0', { agentStatus: AgentStatus.STARTUP_FAILED })
    finish.resolve()
    await pending

    expect(rpc.showWarnToast).toHaveBeenCalledExactlyOnceWith(expect.stringContaining('Could not restart Tab 0.'))
    expect(f.historyWindowed()).toBe(true)
  })

  it('gives a focused startup prompt precedence even with older history open', async () => {
    const f = restartFixture()
    f.setHistoryWindowed(true)
    const review = f.open()
    await waitFor(() => expect(review.canSubmit()).toBe(true))
    const finish = deferred<unknown>()
    rpc.restartAgent.mockReturnValueOnce(finish.promise)
    const pending = review.submit()
    const dismiss = rpc.showInfoToast.mock.results[0]!.value

    f.patch('0', {
      agentStatus: AgentStatus.STARTING,
      startupPrompt: create(AgentStartupPromptSchema, { promptId: 'instructions' }),
    })
    expect(dismiss).toHaveBeenCalledOnce()
    expect(rpc.showInfoToast).toHaveBeenCalledOnce()

    f.account.abort()
    finish.resolve(success())
    await pending
  })

  it.each(['new review', 'account end'])('dismisses an existing restart warning on %s', async (event) => {
    const f = restartFixture()
    const review = f.open()
    await waitFor(() => expect(review.canSubmit()).toBe(true))
    const dismiss = vi.fn()
    rpc.showWarnToast.mockReturnValueOnce(dismiss)
    rpc.restartAgent.mockImplementationOnce(async (_worker, _request, options) => {
      options.assertBeforeSend(channel.signal)
      throw new ChannelError('transport', 'lost reply')
    })
    await review.submit()
    expect(rpc.showWarnToast).toHaveBeenCalledOnce()
    expect(dismiss).not.toHaveBeenCalled()

    if (event === 'new review')
      f.open()
    else
      f.account.abort()
    expect(dismiss).toHaveBeenCalledOnce()
  })

  it.each(['new review', 'account end'])('dismisses the replaced login proposal warning on %s', async (event) => {
    const f = restartFixture()
    const dismiss = vi.fn()
    rpc.showWarnToast.mockReturnValueOnce(dismiss)
    rpc.listAgentInputRecoveries.mockResolvedValueOnce({
      targets: [
        {
          agentId: '0',
          recovery: {
            ...recoveryFor('0'),
            processInstanceId: 'replacement-instance',
          },
        },
      ],
    })
    f.open('login')
    await waitFor(() => {
      expect(rpc.showWarnToast).toHaveBeenCalledExactlyOnceWith('The login issue changed. Check the current queue.')
      expect(f.restart.review()).toBeUndefined()
    })
    expect(dismiss).not.toHaveBeenCalled()

    if (event === 'new review')
      f.open()
    else
      f.account.abort()
    expect(dismiss).toHaveBeenCalledOnce()
  })

  it('drops a superseded prompt action and keeps focus on the selected tab', async () => {
    const f = restartFixture()
    f.setFocused('1')
    const r = f.open()
    await waitFor(() => expect(r.canSubmit()).toBe(true))
    const pending = deferred<unknown>()
    rpc.restartAgent.mockReturnValueOnce(pending.promise)
    const sending = r.submit()
    f.patch('0', {
      agentStatus: AgentStatus.STARTING,
      startupPrompt: create(AgentStartupPromptSchema, { promptId: 'old' }),
    })
    const previous = rpc.showInfoToast.mock.calls.at(-1)![1]
    const shown = rpc.showInfoToast.mock.calls.length
    f.patch('2', { title: 'Unrelated tab' })
    expect(rpc.showInfoToast).toHaveBeenCalledTimes(shown)
    f.patch('0', {
      startupPrompt: create(AgentStartupPromptSchema, { promptId: 'new' }),
    })
    previous.run()
    expect(f.reveal).not.toHaveBeenCalled()
    rpc.showInfoToast.mock.calls.at(-1)![1].run()
    expect(f.reveal).toHaveBeenCalledExactlyOnceWith(f.tabs()[0])
    f.account.abort()
    pending.resolve(success())
    await sending
    expect(r.results()).toEqual([])
  })

  it.each(['1', '2'])('checks only the verified gateway viewers after moving tab %s', async (id) => {
    const f = restartFixture(AgentProvider.HERMES)
    rpc.reviewHermesGatewayRestart.mockImplementationOnce(async (worker, _req, opts) => {
      opts.assertBeforeSend(channel.signal)
      return receipt(worker, ['0', '1'])
    })
    const r = f.open('gateway')
    await waitFor(() => expect(r.canSubmit()).toBe(true))
    f.patch(id, { tileId: 'moved' })
    expect(r.canSubmit()).toBe(id === '2')
    await r.submit()
    expect(rpc.restartHermesGateway).toHaveBeenCalledTimes(id === '2'
      ? 1
      : 0)
  })

  it('rejects an expired or disconnected gateway and starts a new review only on request', async () => {
    const f = restartFixture(AgentProvider.HERMES)
    const r = f.open('gateway')
    await waitFor(() => expect(r.canSubmit()).toBe(true))
    channel.abort()
    await r.submit()
    expect(r.canSubmit()).toBe(false)
    expect(rpc.restartHermesGateway).not.toHaveBeenCalled()
    channel = new AbortController()
    r.recheck()
    await waitFor(() => expect(f.restart.review()?.canSubmit()).toBe(true))
    expect(rpc.reviewHermesGatewayRestart).toHaveBeenCalledTimes(6)
  })

  it.each([
    'busy',
    'access refused',
    'lost',
    'expire',
    'owner',
  ])('handles %s during a dismissed gateway batch', async (mode) => {
    const f = restartFixture(AgentProvider.HERMES)
    const r = f.open('gateway')
    r.chooseScope('all')
    await waitFor(() => expect(r.canSubmit()).toBe(true))
    expect(r.selected()).toHaveLength(2)
    const finish = deferred<void>()
    rpc.restartHermesGateway.mockImplementationOnce(async (_worker, _req, opts) => {
      opts.assertBeforeSend(channel.signal)
      await finish.promise
      if (mode === 'lost')
        throw new Error('lost')
      if (mode === 'access refused')
        throw new ChannelError('rpc', 'private refusal diagnostic', { code: Code.PermissionDenied })
      return {
        outcome: mode === 'busy'
          ? GatewayRestartOutcome.BUSY
          : GatewayRestartOutcome.READY,
      }
    })
    vi.useFakeTimers()
    const pending = r.submit()
    r.cancel()
    f.restart.requestGatewayRestart('a')
    await r.submit()
    expect(f.restart.review()).toBeUndefined()
    expect(rpc.restartHermesGateway).toHaveBeenCalledOnce()
    if (mode === 'expire')
      vi.advanceTimersByTime(60001)
    if (mode === 'owner')
      f.setOwner(false)
    finish.resolve()
    await pending
    if (mode === 'access refused')
      expect(r.results()[0]?.message).toBe('Only the connected Worker owner can restart the gateway.')
    expect(rpc.restartHermesGateway.mock.calls.map(([id]) => id)).toEqual(mode === 'busy' || mode === 'access refused'
      ? ['a', 'c']
      : ['a'])
    expect(r.results().map(row => row.status)).toEqual([
      mode === 'lost'
        ? 'unconfirmed'
        : mode === 'busy'
          ? 'busy'
          : mode === 'access refused'
            ? 'refused'
            : 'ready',
      mode === 'busy' || mode === 'access refused'
        ? 'ready'
        : 'not attempted',
    ])
    rpc.showInfoToast.mock.calls.at(-1)![1].run()
    expect(f.restart.review()).toBe(r)
    expect(r.phase()).toBe('results')
    expect(rpc.restartAgent).not.toHaveBeenCalled()
  })

  it('permits a tabless Worker shortcut without adding it to the fleet', async () => {
    const f = restartFixture(AgentProvider.HERMES)
    f.update([])
    f.restart.requestGatewayRestart('a')
    await settle()
    const r = f.restart.review()!
    await waitFor(() => expect(r.canSubmit()).toBe(true))
    expect(r.check('all').targets).toEqual([])
    expect(rpc.reviewHermesGatewayRestart).toHaveBeenCalledExactlyOnceWith('a', {
      workerShortcut: true,
      originAgentId: '',
      candidateAgentIds: [],
    }, expect.anything())
    await r.submit()
    expect(r.results()[0]?.status).toBe('ready')
  })
})
