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

  it.each(['order', 'challenge', 'reason'])('stops on a malformed %s reply without reusing consent', async (mode) => {
    const f = restartFixture()
    const review = f.open()
    review.chooseScope('worker')
    await waitFor(() => expect(review.canSubmit()).toBe(true))
    if (mode === 'order') {
      rpc.restartAgent.mockResolvedValueOnce(success(AgentProvider.CODEX, ['z', 'a']))
    }
    else if (mode === 'challenge') {
      rpc.restartAgent.mockResolvedValueOnce({
        result: {
          case: 'confirmationRequired',
          value: observation('0'),
        },
        identityPending: true,
      })
    }
    else {
      rpc.restartAgent.mockRejectedValueOnce(new ChannelError('rpc', 'lost', { code: Code.Unavailable, reason: RpcErrorReason.AGENT_RESTART_STALE }))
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

  it.each([
    'missing',
    'disconnect',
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
    rpc.restartAgent.mockReturnValueOnce(reply.promise)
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
        pausedChildIds: [],
      })
        break
      case 'disconnect': reply.reject(new ChannelError('transport', 'lost'))
        break
      case 'failed': reply.reject(refusal(RpcErrorReason.AGENT_RESTART_FAILED))
        break
      case 'stale': reply.reject(refusal(RpcErrorReason.AGENT_RESTART_STALE))
        break
      case 'refused': reply.reject(refusal())
        break
    }
    await pending
    const uncertain = kind === 'missing' || kind === 'disconnect'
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
    mutation.mockRejectedValueOnce(refusal(RpcErrorReason.AGENT_LOGIN_REQUIRED))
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

  it.each(['busy', 'lost', 'expire', 'owner'])('handles %s during a dismissed gateway batch', async (mode) => {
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
      return {
        outcome: mode === 'busy'
          ? GatewayRestartOutcome.BUSY
          : GatewayRestartOutcome.READY,
      }
    })
    vi.useFakeTimers()
    const pending = r.submit()
    r.cancel()
    expect(f.restart.review()).toBeUndefined()
    if (mode === 'expire')
      vi.advanceTimersByTime(60001)
    if (mode === 'owner')
      f.setOwner(false)
    finish.resolve()
    await pending
    expect(rpc.restartHermesGateway.mock.calls.map(([id]) => id)).toEqual(mode === 'busy'
      ? ['a', 'c']
      : ['a'])
    expect(r.results().map(row => row.status)).toEqual([
      mode === 'lost'
        ? 'unconfirmed'
        : mode === 'busy'
          ? 'busy'
          : 'ready',
      mode === 'busy'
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
