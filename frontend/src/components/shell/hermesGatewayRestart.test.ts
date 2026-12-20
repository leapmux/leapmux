import type { GatewayCheck, GatewayRoute } from './hermesGatewayRestart'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { GatewayRestartService, GatewayReviewRefusal, GatewayRestartOutcome as Outcome } from '~/generated/proto/leapmux/v1/worker_system_pb'
import { deferred } from '~/test-support/async'
import { receipt } from './agentRestart.test-support'
import { groupGatewayReviews, restartGateway, reviewGateways } from './hermesGatewayRestart'

const rpc = vi.hoisted(() => ({
  reviewHermesGatewayRestart: vi.fn(),
  restartHermesGateway: vi.fn(),
}))
vi.mock('~/api/workerRpc', () => ({ workerSystem: rpc }))

describe('gateway review for Hermes', () => {
  let channel: AbortController
  let account: AbortController
  let owned: boolean
  beforeEach(() => {
    vi.resetAllMocks()
    account = new AbortController()
    channel = new AbortController()
    owned = true
    rpc.reviewHermesGatewayRestart.mockImplementation(async (id, req, opts) => {
      opts.assertBeforeSend(channel.signal)
      return receipt(id, req.candidateAgentIds, id === 'b'
        ? 'a'
        : id, id !== 'd')
    })
    rpc.restartHermesGateway.mockImplementation(async (_id, _req, opts) => {
      opts.assertBeforeSend(channel.signal)
      return { outcome: Outcome.READY }
    })
  })
  afterEach(() => vi.useRealTimers())

  function route(workerId: string, members = [workerId]): GatewayRoute {
    return {
      workerId,
      workerName: `Worker ${workerId}`,
      candidates: new Map(members.map(id => [id, `Tab ${id}`])),
      current: () => owned,
      originAgentId: workerId === 'a'
        ? workerId
        : '',
      workerShortcut: !members.length,
    }
  }
  async function review(routes = [
    route('a'),
  ]) {
    const checks: GatewayCheck[] = []
    await reviewGateways(routes, account.signal, check => checks.push(check))
    return checks
  }
  it('freezes cleanup, membership and the receipt before the caller can modify a reply', async () => {
    const response = receipt('a', ['a'])
    const original = response.result.value
    rpc.reviewHermesGatewayRestart.mockImplementationOnce(async (_worker, _req, options) => {
      options.assertBeforeSend(channel.signal)
      return response
    })
    const [group] = groupGatewayReviews(await review(), 'a', true).groups
    original.reviewId = 'substitute'
    original.hasSharedCleanup = false
    original.profiles[0]!.agentIds = []
    expect(group!.primary.receipt.hasSharedCleanup).toBe(true)
    expect(group!.primary.receipt.profiles[0]!.agentIds).toEqual(['a'])
    await restartGateway(group!, account.signal)
    expect(rpc.restartHermesGateway).toHaveBeenCalledExactlyOnceWith('a', { reviewId: 'review-a' }, expect.anything())
  })

  it('pins a verified representative across aliases and refuses conflicting metadata', async () => {
    const checks = await review([
      route('b'),
      route('d'),
      route('a', ['a', 'second']),
      route('c'),
      route('e', []),
    ])
    expect(rpc.reviewHermesGatewayRestart).toHaveBeenCalledTimes(5)
    const { groups, errors } = groupGatewayReviews(checks, 'a', true)
    expect(groups.map(group => group.primary.workerId)).toEqual(['a', 'c', 'd'])
    expect(groups[0]!.routes).toHaveLength(2)
    expect(errors).toEqual(['All Workers excludes Worker e. No live tab was verified.'])
    expect(groupGatewayReviews(checks, 'e', false).groups).toHaveLength(1)
    const alias = checks.find(check => check.route.workerId === 'b')!.verified!
    alias.receipt.hasSharedCleanup = false
    expect(groupGatewayReviews(checks, 'a', true).groups).toHaveLength(2)
    alias.receipt.hasSharedCleanup = true
    alias.receipt.profiles.pop()
    expect(groupGatewayReviews(checks, 'a', true).groups).toHaveLength(2)
    expect(await restartGateway(groups[0]!, account.signal)).toMatchObject({ status: 'ready' })
    expect(rpc.restartHermesGateway).toHaveBeenCalledExactlyOnceWith('a', { reviewId: 'review-a' }, expect.objectContaining({
      signal: account.signal,
      retryUnavailable: false,
      waitWhileConnected: true,
      existingOnly: true,
    }))
  })

  it.each([
    'foreign',
    'missing',
    'duplicate',
    'service',
    'cleanup',
    'profile',
    'empty',
    'instance',
    'token',
  ])('rejects %s evidence', async (kind) => {
    const response = receipt('a', ['a'])
    const reply = response.result.value
    switch (kind) {
      case 'foreign': reply.profiles[0]!.agentIds.push('unrelated')
        break
      case 'missing': reply.profiles[0]!.agentIds = []
        break
      case 'duplicate': reply.profiles[1]!.agentIds.push('a')
        break
      case 'service': reply.service = GatewayRestartService.UNSPECIFIED
        break
      case 'cleanup': reply.service = GatewayRestartService.LAUNCH_AGENT
        break
      case 'profile': reply.profiles[0]!.label = 'ops'
        break
      case 'empty': reply.profiles = []
        break
      case 'instance': reply.instanceKey = 'not-a-run'
        break
      case 'token': reply.reviewId = ''
        break
    }
    rpc.reviewHermesGatewayRestart.mockImplementationOnce(async (_id, _req, opts) => {
      opts.assertBeforeSend(channel.signal)
      return response
    })
    const checks = await review()
    expect(checks[0]?.error).toBe('Could not verify activity.')
    expect(groupGatewayReviews(checks, 'a', false).groups).toEqual([])
    expect(rpc.restartHermesGateway).not.toHaveBeenCalled()
  })

  it.each([
    [GatewayReviewRefusal.BUSY, 'Gateway is busy.'],
    [GatewayReviewRefusal.UNVERIFIED, 'Could not verify activity.'],
    [GatewayReviewRefusal.STALE, 'Review expired or changed.'],
  ])('keeps refusal %s out of the selection', async (reason, message) => {
    rpc.reviewHermesGatewayRestart.mockImplementationOnce(async (_id, _req, opts) => {
      opts.assertBeforeSend(channel.signal)
      return {
        result: { case: 'refusal', value: reason },
      }
    })
    const [check] = await review()
    expect(check?.error).toBe(message)
    expect(check?.verified).toBeUndefined()
    expect(rpc.restartHermesGateway).not.toHaveBeenCalled()
  })

  it.each([
    [Outcome.STALE, 'skipped', 'Review expired or changed.'],
    [Outcome.UNSUPPORTED, 'refused', 'A verified Hermes user service is required.'],
    [Outcome.UNVERIFIED, 'refused', 'Could not verify activity.'],
  ])('reports a refused execution separately from review (%s)', async (outcome, status, message) => {
    rpc.restartHermesGateway.mockImplementationOnce(async (_id, _req, opts) => {
      opts.assertBeforeSend(channel.signal)
      return { outcome }
    })
    const [group] = groupGatewayReviews(await review(), 'a', false).groups
    expect(await restartGateway(group!, account.signal)).toEqual({ status, message })
    expect(rpc.restartHermesGateway).toHaveBeenCalledOnce()
  })

  it('discards a reply from a retired channel', async () => {
    const release = deferred<void>()
    rpc.reviewHermesGatewayRestart.mockImplementationOnce(async (_id, _req, opts) => {
      opts.assertBeforeSend(channel.signal)
      await release.promise
      return receipt('a', ['a'])
    })
    const pending = review()
    channel.abort()
    release.resolve()
    expect((await pending)[0]?.verified).toBeUndefined()
  })

  it.each([
    'expired',
    'retired',
    'reopened',
    'owner',
    'lost',
  ])('classifies %s without a second send', async (kind) => {
    vi.useFakeTimers()
    const group = groupGatewayReviews(await review(), 'a', true).groups[0]!
    const delivered = vi.fn()
    rpc.restartHermesGateway.mockImplementationOnce(async (_id, _req, opts) => {
      if (kind === 'owner')
        owned = false
      opts.assertBeforeSend(kind === 'reopened'
        ? new AbortController().signal
        : channel.signal)
      delivered()
      channel.abort()
      throw new Error('private diagnostic')
    })
    if (kind === 'expired')
      vi.advanceTimersByTime(60000)
    if (kind === 'retired')
      channel.abort()
    const result = await restartGateway(group, account.signal)
    expect(result.status).toBe(kind === 'lost'
      ? 'unconfirmed'
      : ['expired', 'retired'].includes(kind)
          ? 'not attempted'
          : 'refused')
    expect(result.message).not.toContain('private diagnostic')
    expect(delivered).toHaveBeenCalledTimes(kind === 'lost'
      ? 1
      : 0)
  })
})
