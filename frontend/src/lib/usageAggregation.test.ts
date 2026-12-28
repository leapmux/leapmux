import type { MessageInitShape } from '@bufbuild/protobuf'
import type { WorkerOverviewEntry, WorkerQuotaEntry } from '~/lib/usageAggregation'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  QueryUsageOverviewResponseSchema,
  UsageAccountSchema,
  UsageCostSource,
  UsageEventDedupDigestSchema,
  UsageHourlyBucketSchema,
  UsagePriorDedupDigestSchema,
  UsageQuotaPrimitive,
  UsageQuotaProvenance,
  UsageQuotaSnapshotSchema,
  UsageQuotaStatus,
  UsageSourceOrigin,
  UsageTokenBucketsSchema,
} from '~/generated/proto/leapmux/v1/usage_pb'
import {
  accountCompositeKey,
  deduplicateQuotas,
  detectOverlappingWorkers,
  formatCreditQuotaReadout,
  formatUsageCost,
  formatUsdMicros,
  isBalanceOnlyCreditQuota,
  mergeUsageOverviews,
  planWeightForTier,
  UNASSIGNED_WORKSPACE_LABEL,
  utcHourBucketToLocal,
} from '~/lib/usageAggregation'
import { PINNED_TEST_TIMEZONE } from '../../vitest.node'

function makeTokens(
  uncachedInput: bigint,
  cacheRead: bigint,
  cacheWrite: bigint,
  output: bigint,
  reasoning = 0n,
) {
  return create(UsageTokenBucketsSchema, {
    uncachedInputTokens: uncachedInput,
    cacheReadTokens: cacheRead,
    cacheWriteTokens: cacheWrite,
    nonReasoningOutputTokens: output,
    reasoningTokens: reasoning,
  })
}

function makeBucket(overrides: MessageInitShape<typeof UsageHourlyBucketSchema> = {}) {
  const { tokens: overrideTokens, ...restOverrides } = overrides
  const tokens = create(UsageTokenBucketsSchema, overrideTokens ?? makeTokens(1000n, 4000n, 500n, 300n, 200n))
  const total = tokens.uncachedInputTokens
    + tokens.cacheReadTokens
    + tokens.cacheWriteTokens
    + tokens.nonReasoningOutputTokens
    + tokens.reasoningTokens
  const costSource = overrides.costSource ?? UsageCostSource.CATALOG_ESTIMATE
  const pricedTokens = overrides.pricedTokens
    ?? (costSource === UsageCostSource.UNPRICED || costSource === UsageCostSource.CREDITS_ONLY
      ? 0n
      : total)
  return create(UsageHourlyBucketSchema, {
    utcHourBucket: '2030-03-10T05:00:00Z',
    agentProvider: AgentProvider.CLAUDE_CODE,
    accountId: 'acc-1',
    modelId: 'claude-opus-4-6',
    workingDir: '/work/repo',
    workspaceHint: 'leapmux',
    sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
    costUsdMicros: costSource === UsageCostSource.UNPRICED || costSource === UsageCostSource.CREDITS_ONLY
      ? 0n
      : 500_000n,
    costSource,
    pricedTokens,
    totalTokens: total,
    turnCount: 2n,
    subagentTokens: 0n,
    zeroCacheTurns: 0n,
    cacheSavingsUsdMicros: 120_000n,
    creditsAmountMicros: 0n,
    creditsUnit: '',
    ...restOverrides,
    tokens,
  })
}

describe('the pinned test timezone', () => {
  it('runs in America/New_York so DST transitions are exercised', () => {
    expect(new Intl.DateTimeFormat().resolvedOptions().timeZone).toBe(PINNED_TEST_TIMEZONE)
    expect(new Date(2030, 0, 1).getTimezoneOffset()).toBe(300)
  })
})

describe('utcHourBucketToLocal', () => {
  it('maps UTC hours to local days and hours accurately across spring-forward and fall-back DST', () => {
    // Spring-forward: 2030-03-10 in America/New_York.
    // 04:00Z = 2030-03-09 23:00 EST -> previous local day.
    expect(utcHourBucketToLocal('2030-03-10T04:00:00Z')).toMatchObject({
      localDayKey: '2030-03-09',
      localHourLabel: '23:00',
      offsetMinutes: -300,
    })
    // 06:00Z = 2030-03-10 01:00 EST; 07:00Z = 2030-03-10 03:00 EDT (02:00 skipped).
    expect(utcHourBucketToLocal('2030-03-10T06:00:00Z')).toMatchObject({
      localDayKey: '2030-03-10',
      localHourLabel: '01:00',
      offsetMinutes: -300,
    })
    expect(utcHourBucketToLocal('2030-03-10T07:00:00Z')).toMatchObject({
      localDayKey: '2030-03-10',
      localHourLabel: '03:00',
      offsetMinutes: -240,
    })

    // Fall-back: 2030-11-03 in America/New_York.
    // 05:00Z = 01:00 EDT (-04:00) and 06:00Z = 01:00 EST (-05:00) stay distinct by offset.
    const firstOneAm = utcHourBucketToLocal('2030-11-03T05:00:00Z')
    const secondOneAm = utcHourBucketToLocal('2030-11-03T06:00:00Z')
    expect(firstOneAm.localDayKey).toBe('2030-11-03')
    expect(secondOneAm.localDayKey).toBe('2030-11-03')
    expect(firstOneAm.localHourKey).toBe('2030-11-03T01:00-04:00')
    expect(secondOneAm.localHourKey).toBe('2030-11-03T01:00-05:00')
    expect(firstOneAm.localHourKey).not.toBe(secondOneAm.localHourKey)
  })
})

describe('detectOverlappingWorkers', () => {
  it('detects shared session keys across Workers including prior-period-only overlap', () => {
    const workerA: WorkerOverviewEntry = {
      workerId: 'w-a',
      workerName: 'imac',
      online: true,
      response: create(QueryUsageOverviewResponseSchema, {
        sessionKeys: ['1:sess-current-a', '1:sess-prior-shared'],
      }),
    }
    const workerB: WorkerOverviewEntry = {
      workerId: 'w-b',
      workerName: 'devbox',
      online: true,
      response: create(QueryUsageOverviewResponseSchema, {
        sessionKeys: ['1:sess-current-b', '1:sess-prior-shared'],
      }),
    }
    const workerC: WorkerOverviewEntry = {
      workerId: 'w-c',
      workerName: 'vault',
      online: true,
      response: create(QueryUsageOverviewResponseSchema, {
        sessionKeys: ['2:sess-only-c', '2:sess-only-c'],
      }),
    }

    const overlapping = detectOverlappingWorkers([workerA, workerB, workerC])
    expect([...overlapping].sort()).toEqual(['w-a', 'w-b'])
  })

  it('returns an empty set when every Worker has disjoint session keys', () => {
    const a: WorkerOverviewEntry = {
      workerId: 'w-a',
      workerName: 'imac',
      online: true,
      response: create(QueryUsageOverviewResponseSchema, {
        sessionKeys: ['1:s1', '1:s1'],
      }),
    }
    const b: WorkerOverviewEntry = {
      workerId: 'w-b',
      workerName: 'devbox',
      online: true,
      response: create(QueryUsageOverviewResponseSchema, {
        sessionKeys: ['1:s2'],
      }),
    }
    expect(detectOverlappingWorkers([a, b]).size).toBe(0)
  })
})

describe('mergeUsageOverviews', () => {
  it('merges multi-Worker rollups across DST boundaries and keeps repeated fall-back hours distinct', () => {
    const entryA: WorkerOverviewEntry = {
      workerId: 'w-a',
      workerName: 'imac',
      online: true,
      response: create(QueryUsageOverviewResponseSchema, {
        buckets: [
          makeBucket({
            utcHourBucket: '2030-11-03T05:00:00Z',
            tokens: makeTokens(100n, 0n, 0n, 50n),
          }),
          makeBucket({
            utcHourBucket: '2030-11-03T06:00:00Z',
            tokens: makeTokens(200n, 0n, 0n, 50n),
          }),
        ],
        distinctSessions: 2n,
      }),
    }
    const entryB: WorkerOverviewEntry = {
      workerId: 'w-b',
      workerName: 'devbox',
      online: true,
      response: create(QueryUsageOverviewResponseSchema, {
        buckets: [
          makeBucket({
            utcHourBucket: '2030-11-03T06:00:00Z',
            tokens: makeTokens(300n, 0n, 0n, 50n),
          }),
        ],
        distinctSessions: 1n,
      }),
    }

    const daily = mergeUsageOverviews([entryA, entryB], { granularity: 'day' })
    expect(daily.timeSeries).toHaveLength(1)
    expect(daily.timeSeries[0]?.key).toBe('2030-11-03')
    expect(daily.timeSeries[0]?.totalTokens).toBe(750n)
    expect(daily.activeDays).toBe(1)

    const hourly = mergeUsageOverviews([entryA, entryB], { granularity: 'hour' })
    expect(hourly.timeSeries).toHaveLength(2)
    expect(hourly.timeSeries[0]?.key).toBe('2030-11-03T01:00-04:00')
    expect(hourly.timeSeries[0]?.totalTokens).toBe(150n)
    expect(hourly.timeSeries[1]?.key).toBe('2030-11-03T01:00-05:00')
    expect(hourly.timeSeries[1]?.totalTokens).toBe(600n)
  })

  it('deduplicates shared-FS events across LEAPMUX_LIVE and NATIVE_SCAN plus prior-period-only overlap without negative drift', () => {
    const sharedTokens = makeTokens(1000n, 4000n, 500n, 300n, 200n) // 6000 total
    const subagentTokens = makeTokens(400n, 600n, 0n, 200n, 0n) // 1200 total

    // Worker A ran the session live (root + 1 subagent) and also has a unique prior event + shared prior event.
    const workerA: WorkerOverviewEntry = {
      workerId: 'w-a',
      workerName: 'imac',
      online: true,
      response: create(QueryUsageOverviewResponseSchema, {
        buckets: [
          makeBucket({
            utcHourBucket: '2030-03-10T10:00:00Z',
            sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
            tokens: makeTokens(1400n, 4600n, 500n, 500n, 200n), // 7200
            totalTokens: 7200n,
            pricedTokens: 7200n,
            costUsdMicros: 700_000n,
            turnCount: 2n,
            subagentTokens: 1200n,
            zeroCacheTurns: 1n,
            cacheSavingsUsdMicros: 150_000n,
          }),
        ],
        distinctSessions: 1n,
        distinctSubagentRuns: 1n,
        priorPeriodTotalTokens: 10_000n,
        priorPeriodCostUsdMicros: 1_000_000n,
        sessionKeys: ['1:sess-shared', '1:sess-prior-only'],
        dedupDigests: [
          create(UsageEventDedupDigestSchema, {
            agentProvider: AgentProvider.CLAUDE_CODE,
            dedupKey: 'msg-root-1',
            utcHourBucket: '2030-03-10T10:00:00Z',
            accountId: 'acc-1',
            modelId: 'claude-opus-4-6',
            workingDir: '/work/repo',
            workspaceHint: 'leapmux',
            sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
            agentSessionId: 'sess-shared',
            isSubagent: false,
            zeroCacheTurn: true,
            tokens: sharedTokens,
            costUsdMicros: 500_000n,
            costSource: UsageCostSource.CATALOG_ESTIMATE,
            pricedTokens: 6000n,
            cacheSavingsUsdMicros: 120_000n,
          }),
          create(UsageEventDedupDigestSchema, {
            agentProvider: AgentProvider.CLAUDE_CODE,
            dedupKey: 'msg-sub-1',
            utcHourBucket: '2030-03-10T10:00:00Z',
            accountId: 'acc-1',
            modelId: 'claude-opus-4-6',
            workingDir: '/work/repo',
            workspaceHint: 'leapmux',
            sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
            agentSessionId: 'sess-sub-1',
            isSubagent: true,
            zeroCacheTurn: false,
            tokens: subagentTokens,
            costUsdMicros: 200_000n,
            costSource: UsageCostSource.CATALOG_ESTIMATE,
            pricedTokens: 1200n,
            cacheSavingsUsdMicros: 30_000n,
          }),
        ],
        priorPeriodDedupDigests: [
          create(UsagePriorDedupDigestSchema, {
            agentProvider: AgentProvider.CLAUDE_CODE,
            dedupKey: 'prior-shared-1',
            totalTokens: 4000n,
            costUsdMicros: 400_000n,
          }),
        ],
      }),
    }

    // Worker B mounted the same NFS home dir and NATIVE_SCAN'd the exact same events,
    // plus one unique turn of its own.
    const uniqueBTokens = makeTokens(500n, 500n, 0n, 100n, 0n) // 1100
    const workerB: WorkerOverviewEntry = {
      workerId: 'w-b',
      workerName: 'devbox',
      online: true,
      response: create(QueryUsageOverviewResponseSchema, {
        buckets: [
          makeBucket({
            utcHourBucket: '2030-03-10T10:00:00Z',
            sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
            tokens: makeTokens(1900n, 5100n, 500n, 600n, 200n), // 8300
            totalTokens: 8300n,
            pricedTokens: 8300n,
            costUsdMicros: 850_000n,
            turnCount: 3n,
            subagentTokens: 1200n,
            zeroCacheTurns: 1n,
            cacheSavingsUsdMicros: 165_000n,
          }),
        ],
        distinctSessions: 2n,
        distinctSubagentRuns: 1n,
        priorPeriodTotalTokens: 4000n,
        priorPeriodCostUsdMicros: 400_000n,
        sessionKeys: ['1:sess-shared', '1:sess-b-only', '1:sess-prior-only'],
        dedupDigests: [
          create(UsageEventDedupDigestSchema, {
            agentProvider: AgentProvider.CLAUDE_CODE,
            dedupKey: 'msg-root-1',
            utcHourBucket: '2030-03-10T10:00:00Z',
            accountId: 'acc-1',
            modelId: 'claude-opus-4-6',
            workingDir: '/work/repo',
            workspaceHint: 'leapmux',
            sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
            agentSessionId: 'sess-shared',
            isSubagent: false,
            zeroCacheTurn: true,
            tokens: sharedTokens,
            costUsdMicros: 500_000n,
            costSource: UsageCostSource.CATALOG_ESTIMATE,
            pricedTokens: 6000n,
            cacheSavingsUsdMicros: 120_000n,
          }),
          create(UsageEventDedupDigestSchema, {
            agentProvider: AgentProvider.CLAUDE_CODE,
            dedupKey: 'msg-sub-1',
            utcHourBucket: '2030-03-10T10:00:00Z',
            accountId: 'acc-1',
            modelId: 'claude-opus-4-6',
            workingDir: '/work/repo',
            workspaceHint: 'leapmux',
            sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
            agentSessionId: 'sess-sub-1',
            isSubagent: true,
            zeroCacheTurn: false,
            tokens: subagentTokens,
            costUsdMicros: 200_000n,
            costSource: UsageCostSource.CATALOG_ESTIMATE,
            pricedTokens: 1200n,
            cacheSavingsUsdMicros: 30_000n,
          }),
          create(UsageEventDedupDigestSchema, {
            agentProvider: AgentProvider.CLAUDE_CODE,
            dedupKey: 'msg-b-unique',
            utcHourBucket: '2030-03-10T10:00:00Z',
            accountId: 'acc-1',
            modelId: 'claude-opus-4-6',
            workingDir: '/work/repo',
            workspaceHint: 'leapmux',
            sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
            agentSessionId: 'sess-b-only',
            isSubagent: false,
            zeroCacheTurn: false,
            tokens: uniqueBTokens,
            costUsdMicros: 150_000n,
            costSource: UsageCostSource.CATALOG_ESTIMATE,
            pricedTokens: 1100n,
            cacheSavingsUsdMicros: 15_000n,
          }),
        ],
        priorPeriodDedupDigests: [
          create(UsagePriorDedupDigestSchema, {
            agentProvider: AgentProvider.CLAUDE_CODE,
            dedupKey: 'prior-shared-1',
            totalTokens: 4000n,
            costUsdMicros: 400_000n,
          }),
        ],
      }),
    }

    // Pass workerB FIRST to verify LEAPMUX_LIVE on workerA still wins over NATIVE_SCAN on workerB.
    const merged = mergeUsageOverviews([workerB, workerA])

    expect(merged.overlappingWorkerIds).toEqual(['w-a', 'w-b'])
    expect(merged.deduplicatedEventCount).toBe(2)
    expect(merged.deduplicatedPriorEventCount).toBe(1)

    // Total tokens = 7200 (A) + 1100 (B unique) = 8300 (never 15500).
    expect(merged.totalTokens).toBe(8300n)
    expect(merged.costUsdMicros).toBe(850_000n)
    expect(merged.turnCount).toBe(3n)
    expect(merged.subagentTokens).toBe(1200n)
    expect(merged.zeroCacheTurns).toBe(1n)
    expect(merged.cacheSavingsUsdMicros).toBe(165_000n)
    expect(merged.distinctSessions).toBe(2n)
    expect(merged.distinctSubagentRuns).toBe(1n)

    // Prior period: 10000 + 4000 - 4000 = 10000 tokens, $1.00.
    expect(merged.priorPeriodTotalTokens).toBe(10_000n)
    expect(merged.priorPeriodCostUsdMicros).toBe(1_000_000n)

    // Worker A kept its LEAPMUX_LIVE contribution; Worker B kept only its unique turn.
    const rowA = merged.byWorker.find(r => r.key === 'w-a')
    const rowB = merged.byWorker.find(r => r.key === 'w-b')
    expect(rowA?.totalTokens).toBe(7200n)
    expect(rowB?.totalTokens).toBe(1100n)
  })

  it('tracks partial pricing, estimated pricing, credits, and keeps null cost from rendering as $0.00', () => {
    const partialEntry: WorkerOverviewEntry = {
      workerId: 'w-1',
      workerName: 'imac',
      online: true,
      response: create(QueryUsageOverviewResponseSchema, {
        buckets: [
          makeBucket({
            modelId: 'claude-opus-4-6',
            tokens: makeTokens(1000n, 0n, 0n, 0n),
            totalTokens: 1000n,
            pricedTokens: 1000n,
            costUsdMicros: 2_500_000n,
            costSource: UsageCostSource.CATALOG_ESTIMATE,
          }),
          makeBucket({
            modelId: 'unknown-local-model',
            tokens: makeTokens(1000n, 0n, 0n, 0n),
            totalTokens: 1000n,
            pricedTokens: 0n,
            costUsdMicros: 0n,
            costSource: UsageCostSource.UNPRICED,
          }),
        ],
      }),
    }

    const mergedPartial = mergeUsageOverviews([partialEntry])
    expect(mergedPartial.costUsdMicros).toBe(2_500_000n)
    expect(mergedPartial.isPartialCost).toBe(true)
    expect(mergedPartial.isEstimatedCost).toBe(true)
    expect(mergedPartial.pricedRatio).toBeCloseTo(0.5, 6)
    expect(formatUsageCost(mergedPartial)).toBe('~$2.50+')

    const unpricedOnly = mergeUsageOverviews([
      {
        workerId: 'w-1',
        workerName: 'imac',
        online: true,
        response: create(QueryUsageOverviewResponseSchema, {
          buckets: [
            makeBucket({
              modelId: 'mystery-model',
              costSource: UsageCostSource.UNPRICED,
              costUsdMicros: 0n,
              pricedTokens: 0n,
            }),
          ],
        }),
      },
    ])
    expect(unpricedOnly.costUsdMicros).toBeNull()
    expect(unpricedOnly.costBadge).toBe('unpriced')
    expect(formatUsageCost(unpricedOnly)).toBe('Unpriced')
    expect(formatUsageCost(unpricedOnly)).not.toContain('$0.00')

    const creditsOnly = mergeUsageOverviews([
      {
        workerId: 'w-1',
        workerName: 'imac',
        online: true,
        response: create(QueryUsageOverviewResponseSchema, {
          buckets: [
            makeBucket({
              agentProvider: AgentProvider.GITHUB_COPILOT,
              costSource: UsageCostSource.CREDITS_ONLY,
              costUsdMicros: 0n,
              pricedTokens: 0n,
              creditsAmountMicros: 1_500_000n,
              creditsUnit: 'AIC',
            }),
          ],
        }),
      },
    ])
    expect(creditsOnly.costUsdMicros).toBeNull()
    expect(creditsOnly.costBadge).toBe('credits')
    expect(formatUsageCost(creditsOnly)).toBe('1.5 AIC')
  })
})

describe('deduplicateQuotas', () => {
  const now = new Date('2030-01-08T17:00:00Z')

  it('deduplicates identical accounts across Workers, keeping freshest observedAt and never summing utilization', () => {
    const imac: WorkerQuotaEntry = {
      workerId: 'w-imac',
      workerName: 'imac',
      online: true,
      accounts: [
        create(UsageAccountSchema, {
          id: 'acct-imac-1',
          agentProvider: AgentProvider.CLAUDE_CODE,
          identityKey: 'claude:sha256:abc',
          displayLabel: 'Claude Work',
          planTier: 'Max 20x',
          updatedAt: '2030-01-08T16:50:00Z',
        }),
      ],
      snapshots: [
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          accountId: 'acct-imac-1',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          label: '5-Hour',
          utilization: 0.70,
          status: UsageQuotaStatus.ALLOWED,
          resetsAt: '2030-01-08T19:00:00Z',
          windowDurationSecs: 18000n,
          observedAt: '2030-01-08T16:55:00Z',
          sourceProvenance: UsageQuotaProvenance.PASSIVE_STREAM,
        }),
      ],
    }

    const devbox: WorkerQuotaEntry = {
      workerId: 'w-devbox',
      workerName: 'devbox',
      online: true,
      accounts: [
        create(UsageAccountSchema, {
          id: 'acct-devbox-9',
          agentProvider: AgentProvider.CLAUDE_CODE,
          identityKey: 'claude:sha256:abc',
          displayLabel: 'Claude Work',
          planTier: 'Max 20x',
          updatedAt: '2030-01-08T16:58:00Z',
        }),
      ],
      snapshots: [
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          accountId: 'acct-devbox-9',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          label: '5-Hour',
          utilization: 0.74,
          status: UsageQuotaStatus.ALLOWED,
          resetsAt: '2030-01-08T19:00:00Z',
          windowDurationSecs: 18000n,
          observedAt: '2030-01-08T16:58:00Z',
          sourceProvenance: UsageQuotaProvenance.ACTIVE_RPC,
        }),
      ],
    }

    const result = deduplicateQuotas([imac, devbox], { now, paceMode: 'workday' })
    expect(result.rollingWindows).toHaveLength(1)
    const snap = result.rollingWindows[0]!
    expect(snap.snapshot.utilization).toBe(0.74)
    expect(snap.workerLabel).toBe('imac + devbox')
    expect(snap.workerIds).toEqual(['w-imac', 'w-devbox'])
  })

  it('merges distinct Worker identities when linked by user account links', () => {
    const entries: WorkerQuotaEntry[] = [
      {
        workerId: 'w-1',
        workerName: 'imac',
        online: true,
        accounts: [
          create(UsageAccountSchema, {
            id: 'a1',
            agentProvider: AgentProvider.CODEX,
            identityKey: 'id-canonical',
            displayLabel: 'Codex Pro',
            planTier: 'Pro',
          }),
        ],
        snapshots: [
          create(UsageQuotaSnapshotSchema, {
            agentProvider: AgentProvider.CODEX,
            accountId: 'a1',
            bucketKey: 'five_hour',
            primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
            utilization: 0.40,
            status: UsageQuotaStatus.ALLOWED,
            observedAt: '2030-01-08T16:50:00Z',
          }),
        ],
      },
      {
        workerId: 'w-2',
        workerName: 'devbox',
        online: true,
        accounts: [
          create(UsageAccountSchema, {
            id: 'a2',
            agentProvider: AgentProvider.CODEX,
            identityKey: 'id-alias',
            displayLabel: 'Codex Devbox',
            planTier: 'Pro',
          }),
        ],
        snapshots: [
          create(UsageQuotaSnapshotSchema, {
            agentProvider: AgentProvider.CODEX,
            accountId: 'a2',
            bucketKey: 'five_hour',
            primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
            utilization: 0.45,
            status: UsageQuotaStatus.ALLOWED,
            observedAt: '2030-01-08T16:59:00Z',
          }),
        ],
      },
    ]

    const links = {
      [accountCompositeKey(AgentProvider.CODEX, 'id-alias')]: accountCompositeKey(AgentProvider.CODEX, 'id-canonical'),
    }

    const result = deduplicateQuotas(entries, { accountLinks: links, now })
    expect(result.rollingWindows).toHaveLength(1)
    expect(result.rollingWindows[0]?.effectiveIdentityKey).toBe('id-canonical')
    expect(result.rollingWindows[0]?.snapshot.utilization).toBe(0.45)
    expect(result.rollingWindows[0]?.workerLabel).toBe('imac + devbox')
  })

  it('sorts globally by exhaustion risk and picks tightestWindow per account', () => {
    const entry: WorkerQuotaEntry = {
      workerId: 'w-1',
      workerName: 'imac',
      online: true,
      accounts: [
        create(UsageAccountSchema, {
          id: 'a-allowed',
          agentProvider: AgentProvider.CODEX,
          identityKey: 'k-allowed',
          planTier: 'Pro',
        }),
        create(UsageAccountSchema, {
          id: 'a-warn',
          agentProvider: AgentProvider.ZCODE,
          identityKey: 'k-warn',
          planTier: 'Pro',
        }),
        create(UsageAccountSchema, {
          id: 'a-burn',
          agentProvider: AgentProvider.CLAUDE_CODE,
          identityKey: 'k-burn',
          planTier: 'Max 20x',
        }),
        create(UsageAccountSchema, {
          id: 'a-exceeded',
          agentProvider: AgentProvider.ANTIGRAVITY_CLI,
          identityKey: 'k-exceeded',
          planTier: 'Ultra',
        }),
      ],
      snapshots: [
        // ALLOWED, slow pace (10% used at 60% elapsed).
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CODEX,
          accountId: 'a-allowed',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          utilization: 0.10,
          status: UsageQuotaStatus.ALLOWED,
          resetsAt: '2030-01-08T19:00:00Z',
          windowDurationSecs: 18000n,
          observedAt: '2030-01-08T16:59:00Z',
        }),
        // ALLOWED_WARNING at 82% but without reset window so not projected to run out.
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.ZCODE,
          accountId: 'a-warn',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          utilization: 0.82,
          status: UsageQuotaStatus.ALLOWED_WARNING,
          observedAt: '2030-01-08T16:59:00Z',
        }),
        // Runs out before reset (85% used at 60% elapsed) + looser 7d window on same account.
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          accountId: 'a-burn',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          utilization: 0.85,
          status: UsageQuotaStatus.ALLOWED_WARNING,
          resetsAt: '2030-01-08T19:00:00Z',
          windowDurationSecs: 18000n,
          observedAt: '2030-01-08T16:59:00Z',
        }),
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          accountId: 'a-burn',
          bucketKey: 'seven_day',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          utilization: 0.30,
          status: UsageQuotaStatus.ALLOWED,
          resetsAt: '2030-01-13T17:00:00Z',
          windowDurationSecs: 604800n,
          observedAt: '2030-01-08T16:59:00Z',
        }),
        // EXCEEDED.
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.ANTIGRAVITY_CLI,
          accountId: 'a-exceeded',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          utilization: 1.0,
          status: UsageQuotaStatus.EXCEEDED,
          resetsAt: '2030-01-08T18:00:00Z',
          windowDurationSecs: 18000n,
          observedAt: '2030-01-08T16:59:00Z',
        }),
      ],
    }

    const result = deduplicateQuotas([entry], { now, paceMode: 'continuous' })
    expect(result.tightestWindows.map(w => w.effectiveIdentityKey)).toEqual([
      'k-exceeded',
      'k-burn',
      'k-warn',
      'k-allowed',
    ])

    const claudeAcct = result.accounts.find(a => a.effectiveIdentityKey === 'k-burn')
    expect(claudeAcct?.tightestWindow?.bucketKey).toBe('five_hour')
  })

  it('pools multi-account provider bars with plan-tier weights and falls back to equal weights when unknown', () => {
    expect(planWeightForTier('Max 20x')).toBe(20)
    expect(planWeightForTier('Pro')).toBe(1)
    expect(planWeightForTier('Custom Tier')).toBeNull()

    const knownEntry: WorkerQuotaEntry = {
      workerId: 'w-1',
      workerName: 'imac',
      online: true,
      accounts: [
        create(UsageAccountSchema, {
          id: 'c1',
          agentProvider: AgentProvider.CLAUDE_CODE,
          identityKey: 'work',
          planTier: 'Max 20x',
        }),
        create(UsageAccountSchema, {
          id: 'c2',
          agentProvider: AgentProvider.CLAUDE_CODE,
          identityKey: 'personal',
          planTier: 'Pro',
        }),
        create(UsageAccountSchema, {
          id: 'z1',
          agentProvider: AgentProvider.ZCODE,
          identityKey: 'z-a',
          planTier: 'Pro',
        }),
        create(UsageAccountSchema, {
          id: 'z2',
          agentProvider: AgentProvider.ZCODE,
          identityKey: 'z-b',
          planTier: '',
        }),
      ],
      snapshots: [
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          accountId: 'c1',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          utilization: 0.80,
          status: UsageQuotaStatus.ALLOWED_WARNING,
          observedAt: '2030-01-08T16:59:00Z',
        }),
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          accountId: 'c2',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          utilization: 0.20,
          status: UsageQuotaStatus.ALLOWED,
          observedAt: '2030-01-08T16:59:00Z',
        }),
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.ZCODE,
          accountId: 'z1',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          utilization: 0.60,
          status: UsageQuotaStatus.ALLOWED,
          observedAt: '2030-01-08T16:59:00Z',
        }),
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.ZCODE,
          accountId: 'z2',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          utilization: 0.40,
          status: UsageQuotaStatus.ALLOWED,
          observedAt: '2030-01-08T16:59:00Z',
        }),
      ],
    }

    const result = deduplicateQuotas([knownEntry], { now })
    const claudePool = result.pooledProviders.find(p => p.agentProvider === AgentProvider.CLAUDE_CODE)!
    expect(claudePool.weightingMode).toBe('plan_tier')
    expect(claudePool.segments).toHaveLength(2)
    expect(claudePool.segments[0]?.share).toBeCloseTo(20 / 21, 6)
    expect(claudePool.segments[1]?.share).toBeCloseTo(1 / 21, 6)
    expect(claudePool.weightedUtilization).toBeCloseTo((0.8 * 20 + 0.2 * 1) / 21, 6)

    const zcodePool = result.pooledProviders.find(p => p.agentProvider === AgentProvider.ZCODE)!
    expect(zcodePool.weightingMode).toBe('equal')
    expect(zcodePool.segments[0]?.share).toBeCloseTo(0.5, 6)
    expect(zcodePool.segments[1]?.share).toBeCloseTo(0.5, 6)
    expect(zcodePool.weightedUtilization).toBeCloseTo(0.5, 6)
  })

  it('handles subagent-only shared sessions, LEAPMUX_LIVE prior preference, EXCEEDED pooling without utilization, balance-only credits, and worker-scoped pooling', () => {
    // DESIGN-3 / ALTITUDE-2 / SCAN-28: subagent-only shared root session + LEAPMUX_LIVE prior cost preference.
    const subDigestLive = create(UsageEventDedupDigestSchema, {
      agentProvider: AgentProvider.CLAUDE_CODE,
      dedupKey: 'sub-evt-1',
      utcHourBucket: '2030-03-10T10:00:00Z',
      modelId: 'claude-opus-4-6',
      workspaceHint: '',
      workingDir: '/tmp/unassigned-dir',
      sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
      agentSessionId: 'sub-run-1',
      parentSessionId: 'root-parent-1',
      isSubagent: true,
      tokens: makeTokens(100n, 0n, 0n, 50n),
      costUsdMicros: 200_000n,
      costSource: UsageCostSource.PROVIDER_REPORTED,
      pricedTokens: 150n,
    })
    const subDigestScan = create(UsageEventDedupDigestSchema, {
      ...subDigestLive,
      sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
      costUsdMicros: 100_000n,
    })
    const merged = mergeUsageOverviews([
      {
        workerId: 'w-scan',
        workerName: 'devbox',
        online: true,
        response: create(QueryUsageOverviewResponseSchema, {
          sessionKeys: ['1:root-parent-1'],
          dedupDigests: [subDigestScan],
          priorPeriodTotalTokens: 1000n,
          priorPeriodCostUsdMicros: 100_000n,
          priorPeriodDedupDigests: [
            create(UsagePriorDedupDigestSchema, {
              agentProvider: AgentProvider.CLAUDE_CODE,
              dedupKey: 'prior-1',
              totalTokens: 1000n,
              costUsdMicros: 100_000n,
              sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
            }),
          ],
        }),
      },
      {
        workerId: 'w-live',
        workerName: 'imac',
        online: true,
        response: create(QueryUsageOverviewResponseSchema, {
          sessionKeys: ['1:root-parent-1'],
          dedupDigests: [subDigestLive],
          priorPeriodTotalTokens: 1000n,
          priorPeriodCostUsdMicros: 250_000n,
          priorPeriodDedupDigests: [
            create(UsagePriorDedupDigestSchema, {
              agentProvider: AgentProvider.CLAUDE_CODE,
              dedupKey: 'prior-1',
              totalTokens: 1000n,
              costUsdMicros: 250_000n,
              sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
            }),
          ],
        }),
      },
    ])
    expect(merged.distinctSessions).toBe(1n)
    expect(merged.distinctSubagentRuns).toBe(1n)
    expect(merged.costUsdMicros).toBe(200_000n)
    expect(merged.priorPeriodCostUsdMicros).toBe(250_000n)
    // DESIGN-8 / SCAN-22 / SCAN-24 / ALTITUDE-3: filterValue separates raw modelId / effective workspace from UI keys.
    expect(merged.byModel[0]?.filterValue).toBe('claude-opus-4-6')
    expect(merged.byWorkspace[0]?.filterValue).toBe('/tmp/unassigned-dir')
    expect(merged.byWorkspace[0]?.isUnassigned).toBeUndefined()
    expect(UNASSIGNED_WORKSPACE_LABEL).toBe('Unassigned')

    // SCAN-29 / SCAN-26 / DESIGN-5: EXCEEDED snapshot without numeric utilization pools at 1.0,
    // and the Worker filter recomputes pooledProviders.
    const now = new Date('2030-01-08T17:00:00Z')
    const w1: WorkerQuotaEntry = {
      workerId: 'w-1',
      workerName: 'imac',
      online: true,
      accounts: [
        create(UsageAccountSchema, {
          id: 'a1',
          agentProvider: AgentProvider.CLAUDE_CODE,
          identityKey: 'id-1',
          planTier: 'Pro',
        }),
      ],
      snapshots: [
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          accountId: 'a1',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          status: UsageQuotaStatus.EXCEEDED,
          observedAt: '2030-01-08T16:59:00Z',
        }),
      ],
    }
    const w2: WorkerQuotaEntry = {
      workerId: 'w-2',
      workerName: 'devbox',
      online: true,
      accounts: [
        create(UsageAccountSchema, {
          id: 'a2',
          agentProvider: AgentProvider.CLAUDE_CODE,
          identityKey: 'id-2',
          planTier: 'Pro',
        }),
      ],
      snapshots: [
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          accountId: 'a2',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          utilization: 0.2,
          status: UsageQuotaStatus.ALLOWED,
          observedAt: '2030-01-08T16:59:00Z',
        }),
      ],
    }
    const pooledAll = deduplicateQuotas([w1, w2], { now })
    expect(pooledAll.pooledProviders[0]?.weightedUtilization).toBeCloseTo(0.6, 6)
    const pooledW2 = deduplicateQuotas([w1, w2], { now, workerIds: ['w-2'] })
    expect(pooledW2.pooledProviders[0]?.segments).toHaveLength(1)
    expect(pooledW2.pooledProviders[0]?.weightedUtilization).toBeCloseTo(0.2, 6)

    // SCAN-27: balance-only credit snapshot formats as remaining balance without a fabricated limit ratio.
    const balanceOnly = create(UsageQuotaSnapshotSchema, {
      agentProvider: AgentProvider.DEEPSEEK_HARNESS,
      bucketKey: 'wallet',
      primitiveKind: UsageQuotaPrimitive.CREDIT_BALANCE,
      amountLimitMicros: 0n,
      amountRemainingMicros: 18_500_000n,
      amountCurrency: 'USD',
    })
    expect(isBalanceOnlyCreditQuota(balanceOnly)).toBe(true)
    expect(formatCreditQuotaReadout(balanceOnly)).toBe('$18.50 remaining')

    // Unlimited credit balance formats as "Unlimited" without a fabricated limit ratio.
    const unlimitedCredits = create(UsageQuotaSnapshotSchema, {
      agentProvider: AgentProvider.CODEX,
      bucketKey: 'primary:credits',
      primitiveKind: UsageQuotaPrimitive.CREDIT_BALANCE,
      isUnlimited: true,
      isUsingOverage: true,
      amountCurrency: 'USD',
    })
    expect(isBalanceOnlyCreditQuota(unlimitedCredits)).toBe(true)
    expect(formatCreditQuotaReadout(unlimitedCredits)).toBe('Unlimited')
  })

  it('aggregates overage tokens and overage share across both rollup buckets and dedup digests', () => {
    const rollupMerged = mergeUsageOverviews([
      {
        workerId: 'w-1',
        workerName: 'imac',
        online: true,
        response: create(QueryUsageOverviewResponseSchema, {
          buckets: [
            create(UsageHourlyBucketSchema, {
              utcHourBucket: '2030-01-08T10:00:00Z',
              agentProvider: AgentProvider.CODEX,
              modelId: 'gpt-5.4-codex',
              tokens: create(UsageTokenBucketsSchema, {
                uncachedInputTokens: 600n,
                nonReasoningOutputTokens: 400n,
              }),
              totalTokens: 1000n,
              overageTokens: 250n,
              turnCount: 2n,
            }),
          ],
        }),
      },
    ])
    expect(rollupMerged.overageTokens).toBe(250n)
    expect(rollupMerged.overageShare).toBeCloseTo(0.25, 6)
    expect(rollupMerged.byProvider[0]?.overageTokens).toBe(250n)
    expect(rollupMerged.byModel[0]?.overageTokens).toBe(250n)
    expect(rollupMerged.timeSeries[0]?.overageTokens).toBe(250n)

    const digestMerged = mergeUsageOverviews([
      {
        workerId: 'w-1',
        workerName: 'imac',
        online: true,
        response: create(QueryUsageOverviewResponseSchema, {
          dedupDigests: [
            create(UsageEventDedupDigestSchema, {
              agentProvider: AgentProvider.CLAUDE_CODE,
              dedupKey: 'ev-1',
              utcHourBucket: '2030-01-08T10:00:00Z',
              modelId: 'claude-opus-4-6',
              sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
              tokens: create(UsageTokenBucketsSchema, {
                uncachedInputTokens: 300n,
                nonReasoningOutputTokens: 100n,
              }),
              isOverage: true,
            }),
            create(UsageEventDedupDigestSchema, {
              agentProvider: AgentProvider.CLAUDE_CODE,
              dedupKey: 'ev-2',
              utcHourBucket: '2030-01-08T10:00:00Z',
              modelId: 'claude-opus-4-6',
              sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
              tokens: create(UsageTokenBucketsSchema, {
                uncachedInputTokens: 400n,
                nonReasoningOutputTokens: 200n,
              }),
              isOverage: false,
            }),
          ],
        }),
      },
      {
        workerId: 'w-2',
        workerName: 'devbox',
        online: true,
        response: create(QueryUsageOverviewResponseSchema, {
          dedupDigests: [
            create(UsageEventDedupDigestSchema, {
              agentProvider: AgentProvider.CLAUDE_CODE,
              dedupKey: 'ev-1',
              utcHourBucket: '2030-01-08T10:00:00Z',
              modelId: 'claude-opus-4-6',
              sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
              tokens: create(UsageTokenBucketsSchema, {
                uncachedInputTokens: 300n,
                nonReasoningOutputTokens: 100n,
              }),
              isOverage: false,
            }),
          ],
        }),
      },
    ])
    // LEAPMUX_LIVE wins dedup over NATIVE_SCAN so ev-1 preserves isOverage=true without double counting.
    expect(digestMerged.totalTokens).toBe(1000n)
    expect(digestMerged.overageTokens).toBe(400n)
    expect(digestMerged.overageShare).toBeCloseTo(0.4, 6)
  })

  it('formats USD amounts with 3-digit comma separators across magnitudes', () => {
    expect(formatUsdMicros(0n)).toBe('$0.00')
    expect(formatUsdMicros(2_500n)).toBe('$0.0025')
    expect(formatUsdMicros(18_500_000n)).toBe('$18.50')
    expect(formatUsdMicros(1_234_560_000n)).toBe('$1,234.56')
    expect(formatUsdMicros(91_388_270_000n)).toBe('$91,388.27')
    expect(formatUsdMicros(-30_289_180_000n)).toBe('-$30,289.18')
  })
})
