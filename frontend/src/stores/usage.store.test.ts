import type { UsageStoreDeps } from '~/stores/usage.store'
import { gzipSync } from 'node:zlib'
import { create } from '@bufbuild/protobuf'
import { createRoot } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { GetModelCatalogResponseSchema } from '~/generated/proto/leapmux/v1/model_catalog_pb'
import {
  GetUsageConfigResponseSchema,
  ListUsagePriceOverridesResponseSchema,
  QueryUsageOverviewResponseSchema,
  QueryUsageSessionsResponseSchema,
  QueryUsageSessionTurnsResponseSchema,
  RefreshUsageQuotasResponseSchema,
  SetUsagePriceOverrideResponseSchema,
  UpdateUsageConfigResponseSchema,
  UsageAccountSchema,
  UsageBurningTabSchema,
  UsageCostSource,
  UsageEventDedupDigestSchema,
  UsageHourlyBucketSchema,
  UsageLiveActivityLevelSchema,
  UsagePriceOverrideSchema,
  UsageQuotaPrimitive,
  UsageQuotaProvenance,
  UsageQuotaRefreshStatusSchema,
  UsageQuotaSnapshotSchema,
  UsageQuotaStateLevelSchema,
  UsageQuotaStatus,
  UsageScanConsent,
  UsageScheduledRetrySchema,
  UsageSessionSummarySchema,
  UsageSourceOrigin,
  UsageTokenBucketsSchema,
  UsageTurnEventSchema,
} from '~/generated/proto/leapmux/v1/usage_pb'
import {
  flushStorageWrites,
  KEY_USAGE_ACCOUNT_LINKS,
  localStorageGet,
  localStorageLoad,
  PREFIX_USAGE_WORKER_CACHE,
  setStorageAccountForTests,
} from '~/lib/browserStorage'
import { createUsageStore } from '~/stores/usage.store'
import { useTestStorage } from '~/test-support/persistentStorage'

useTestStorage()

function makeMockRpc() {
  return {
    queryUsageOverview: vi.fn(),
    queryUsageSessions: vi.fn(),
    queryUsageSessionTurns: vi.fn(),
    listUsageQuotas: vi.fn(),
    refreshUsageQuotas: vi.fn(),
    listUsagePriceOverrides: vi.fn(),
    setUsagePriceOverride: vi.fn(),
    getModelCatalog: vi.fn(),
    refreshModelCatalog: vi.fn(),
    getUsageConfig: vi.fn(),
    updateUsageConfig: vi.fn(),
  }
}

function makeDeps(rpc = makeMockRpc(), names: Record<string, string> = {}): {
  rpc: ReturnType<typeof makeMockRpc>
  deps: UsageStoreDeps
} {
  return {
    rpc,
    deps: {
      rpc: rpc as unknown as NonNullable<UsageStoreDeps['rpc']>,
      getWorkerName: id => names[id] ?? id,
      now: () => new Date('2030-01-08T17:00:00Z'),
    },
  }
}

describe('createUsageStore', () => {
  it('applies live WatchWorkerPrivateEvents quota and activity updates and marks disconnected Workers offline', async () => {
    await createRoot(async (dispose) => {
      const { deps } = makeDeps(undefined, { 'w-imac': 'imac', 'w-devbox': 'devbox' })
      const store = createUsageStore(deps)

      const account = create(UsageAccountSchema, {
        id: 'acc-1',
        agentProvider: AgentProvider.CLAUDE_CODE,
        identityKey: 'claude:sha256:shared',
        displayLabel: 'Claude Work',
        planTier: 'Max 20x',
      })
      const snapshot = create(UsageQuotaSnapshotSchema, {
        agentProvider: AgentProvider.CLAUDE_CODE,
        accountId: 'acc-1',
        bucketKey: 'five_hour',
        primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
        utilization: 0.74,
        status: UsageQuotaStatus.ALLOWED_WARNING,
        resetsAt: '2030-01-08T19:00:00Z',
        windowDurationSecs: 18000n,
        observedAt: '2030-01-08T16:59:00Z',
        sourceProvenance: UsageQuotaProvenance.PASSIVE_STREAM,
      })

      store.applyQuotaState('w-imac', create(UsageQuotaStateLevelSchema, {
        snapshots: [snapshot],
        accounts: [account],
      }))
      store.applyLiveActivity('w-imac', create(UsageLiveActivityLevelSchema, {
        burningTabs: [
          create(UsageBurningTabSchema, {
            agentId: 'ag-1',
            title: 'Refactor DB Pool',
            agentProvider: AgentProvider.CLAUDE_CODE,
            tokensPerMin: 24_000n,
            activeTurn: true,
          }),
        ],
        scheduledRetries: [
          create(UsageScheduledRetrySchema, {
            agentId: 'ag-2',
            inputId: 'inp-1',
            title: 'Retry Docs',
            agentProvider: AgentProvider.ZCODE,
            scheduledAt: '2030-01-08T17:15:00Z',
          }),
        ],
      }))

      expect(store.burningTabs()).toHaveLength(1)
      expect(store.burningTabs()[0]?.workerName).toBe('imac')
      expect(store.scheduledRetries()).toHaveLength(1)

      const dedup = store.getDeduplicatedQuotas()
      expect(dedup.rollingWindows).toHaveLength(1)
      expect(dedup.rollingWindows[0]?.snapshot.utilization).toBe(0.74)
      expect(dedup.rollingWindows[0]?.hasOnlineWorker).toBe(true)

      // Marking Worker offline clears ephemeral live activity while keeping cached quota stamped offline.
      store.markWorkerOffline('w-imac')
      expect(store.burningTabs()).toHaveLength(0)
      expect(store.scheduledRetries()).toHaveLength(0)
      const afterOffline = store.getDeduplicatedQuotas()
      expect(afterOffline.rollingWindows).toHaveLength(1)
      expect(afterOffline.rollingWindows[0]?.hasOnlineWorker).toBe(false)
      expect(afterOffline.rollingWindows[0]?.cachedAt).toBeDefined()

      await flushStorageWrites()
      const persisted = await localStorageLoad(`${PREFIX_USAGE_WORKER_CACHE}w-imac`)
      expect(persisted).toBeDefined()

      dispose()
    })
  })

  it('hydrates offline cache from browserStorage and serves cached overview summaries when a Worker is offline', async () => {
    await createRoot(async (dispose) => {
      const { rpc, deps } = makeDeps(undefined, { 'w-imac': 'imac', 'w-macbook': 'macbook' })
      const store1 = createUsageStore(deps)

      const overviewResp = create(QueryUsageOverviewResponseSchema, {
        buckets: [
          create(UsageHourlyBucketSchema, {
            utcHourBucket: '2030-01-08T16:00:00Z',
            agentProvider: AgentProvider.CODEX,
            modelId: 'gpt-5.4-codex',
            sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
            tokens: create(UsageTokenBucketsSchema, {
              uncachedInputTokens: 1000n,
              cacheReadTokens: 2000n,
              cacheWriteTokens: 0n,
              nonReasoningOutputTokens: 500n,
              reasoningTokens: 0n,
            }),
            totalTokens: 3500n,
            pricedTokens: 3500n,
            costUsdMicros: 250_000n,
            costSource: UsageCostSource.CATALOG_ESTIMATE,
            turnCount: 2n,
          }),
        ],
        distinctSessions: 1n,
        generatedAt: '2030-01-08T17:00:00Z',
      })
      rpc.queryUsageOverview.mockResolvedValueOnce(overviewResp)

      store1.applyQuotaState('w-macbook', create(UsageQuotaStateLevelSchema, {
        accounts: [
          create(UsageAccountSchema, {
            id: 'acc-mb',
            agentProvider: AgentProvider.CODEX,
            identityKey: 'codex:mb',
            displayLabel: 'Codex MacBook',
          }),
        ],
        snapshots: [
          create(UsageQuotaSnapshotSchema, {
            agentProvider: AgentProvider.CODEX,
            accountId: 'acc-mb',
            bucketKey: 'five_hour',
            primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
            utilization: 0.42,
            status: UsageQuotaStatus.ALLOWED,
            observedAt: '2030-01-08T16:55:00Z',
          }),
        ],
      }))

      await store1.queryOverview({}, {
        workers: [
          { id: 'w-macbook', name: 'macbook', online: true },
        ],
      })
      await flushStorageWrites()
      store1.dispose()

      // Simulate reload into a fresh store where w-macbook is offline.
      const rpc2 = makeMockRpc()
      const store2 = createUsageStore(makeDeps(rpc2, { 'w-macbook': 'macbook' }).deps)
      await store2.hydrateOfflineCache(['w-macbook'])

      const hydratedQuotas = store2.getDeduplicatedQuotas()
      expect(hydratedQuotas.rollingWindows).toHaveLength(1)
      expect(hydratedQuotas.rollingWindows[0]?.snapshot.utilization).toBe(0.42)
      expect(hydratedQuotas.rollingWindows[0]?.hasOnlineWorker).toBe(false)
      expect(hydratedQuotas.rollingWindows[0]?.cachedAt).toBeDefined()

      const offlineOverview = await store2.queryOverview({}, {
        workers: [
          { id: 'w-macbook', name: 'macbook', online: false },
        ],
      })
      expect(rpc2.queryUsageOverview).not.toHaveBeenCalled()
      expect(offlineOverview.totalTokens).toBe(3500n)
      expect(offlineOverview.workerStatuses[0]).toMatchObject({
        workerId: 'w-macbook',
        online: false,
      })
      expect(offlineOverview.workerStatuses[0]?.cachedAt).toBeDefined()

      const filtered = await store2.queryOverview({ providers: [AgentProvider.CLAUDE_CODE] }, {
        workers: [{ id: 'w-macbook', name: 'macbook', online: false }],
      })
      expect(filtered.totalTokens).toBe(0n)

      // Excluding an offline Worker omits its cached summary.
      const excludedOverview = await store2.queryOverview({}, {
        workers: [
          { id: 'w-macbook', name: 'macbook', online: false },
        ],
        includeOfflineCached: false,
      })
      expect(excludedOverview.totalTokens).toBe(0n)

      dispose()
    })
  })

  it('re-queries only overlapping online Workers with includeDedupDigests when session keys overlap', async () => {
    await createRoot(async (dispose) => {
      const { rpc, deps } = makeDeps(undefined, { 'w-a': 'imac', 'w-b': 'devbox', 'w-c': 'vault' })
      const store = createUsageStore(deps)

      const sharedBucket = create(UsageHourlyBucketSchema, {
        utcHourBucket: '2030-01-08T16:00:00Z',
        agentProvider: AgentProvider.CLAUDE_CODE,
        modelId: 'claude-opus-4-6',
        sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
        tokens: create(UsageTokenBucketsSchema, {
          uncachedInputTokens: 500n,
          cacheReadTokens: 0n,
          cacheWriteTokens: 0n,
          nonReasoningOutputTokens: 500n,
          reasoningTokens: 0n,
        }),
        totalTokens: 1000n,
        pricedTokens: 1000n,
        costUsdMicros: 100_000n,
        costSource: UsageCostSource.CATALOG_ESTIMATE,
        turnCount: 1n,
      })
      const sharedDigest = create(UsageEventDedupDigestSchema, {
        agentProvider: AgentProvider.CLAUDE_CODE,
        dedupKey: 'dup-1',
        utcHourBucket: '2030-01-08T16:00:00Z',
        modelId: 'claude-opus-4-6',
        sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
        agentSessionId: 'sess-shared',
        tokens: sharedBucket.tokens,
        costUsdMicros: 100_000n,
        costSource: UsageCostSource.CATALOG_ESTIMATE,
        pricedTokens: 1000n,
      })

      rpc.queryUsageOverview.mockImplementation(async (workerId: string, req: { includeDedupDigests?: boolean }) => {
        if (workerId === 'w-c') {
          return create(QueryUsageOverviewResponseSchema, {
            buckets: [sharedBucket],
            distinctSessions: 1n,
            sessionKeys: ['1:sess-only-c'],
          })
        }
        return create(QueryUsageOverviewResponseSchema, {
          buckets: [sharedBucket],
          distinctSessions: 1n,
          sessionKeys: ['1:sess-shared'],
          dedupDigests: req.includeDedupDigests
            ? [sharedDigest]
            : [],
        })
      })

      const merged = await store.queryOverview({}, {
        workers: [
          { id: 'w-a', name: 'imac', online: true },
          { id: 'w-b', name: 'devbox', online: true },
          { id: 'w-c', name: 'vault', online: true },
        ],
      })

      // Initial fast-path calls (3) + digest re-queries only for w-a & w-b (2) = 5 total.
      expect(rpc.queryUsageOverview).toHaveBeenCalledTimes(5)
      const requeryWorkerIds = rpc.queryUsageOverview.mock.calls
        .filter(([, req]) => (req as { includeDedupDigests?: boolean }).includeDedupDigests === true)
        .map(([id]) => id as string)
        .sort()
      expect(requeryWorkerIds).toEqual(['w-a', 'w-b'])

      // 1000 (shared, deduped once) + 1000 (w-c) = 2000 total.
      expect(merged.totalTokens).toBe(2000n)
      expect(merged.distinctSessions).toBe(2n)

      dispose()
    })
  })

  it('unpacks each version of the model catalog once, also when the Workers have different ones', async () => {
    await createRoot(async (dispose) => {
      const { rpc, deps } = makeDeps()
      const store = createUsageStore(deps)
      const versions: Record<string, string> = { 'w-1': 'v1', 'w-2': 'v2' }
      rpc.getModelCatalog.mockImplementation(async (workerId: string, { knownVersion }: { knownVersion: string }) => {
        const version = versions[workerId] ?? ''
        return create(GetModelCatalogResponseSchema, {
          status: { version },
          catalogJsonGzip: knownVersion === version
            ? new Uint8Array()
            : gzipSync(JSON.stringify({ version, models: {}, names: {} })),
        })
      })
      const sent = async (workerId: string) => {
        const loaded = await store.loadModelCatalog(workerId)
        expect(loaded.catalog.version).toBe(versions[workerId])
        return rpc.getModelCatalog.mock.lastCall?.[1]
      }

      expect(await sent('w-1')).toEqual({ knownVersion: '' })
      expect(await sent('w-1')).toEqual({ knownVersion: 'v1' })
      // Each answer belongs to the version of its own request.
      await Promise.all([
        sent('w-1'),
        sent('w-2'),
        sent('w-1'),
      ])
      versions['w-1'] = 'v3'
      await sent('w-1')

      // An answer without bytes for a version that the store does not have is an error of the Worker.
      rpc.getModelCatalog.mockResolvedValue(create(GetModelCatalogResponseSchema, {
        status: { version: 'v9' },
      }))
      await expect(store.loadModelCatalog('w-1')).rejects.toThrow('does not match')
      dispose()
    })
  })

  it('fans out setPriceOverrideAllOnline and updateConfigAllOnline across online Workers and reports offline Workers', async () => {
    await createRoot(async (dispose) => {
      const { rpc, deps } = makeDeps()
      const store = createUsageStore(deps)

      rpc.setUsagePriceOverride.mockResolvedValue(create(SetUsagePriceOverrideResponseSchema, {
        overrides: [
          create(UsagePriceOverrideSchema, { modelPattern: 'custom-model', aliasTarget: 'claude-sonnet-4-6' }),
        ],
      }))
      rpc.updateUsageConfig.mockResolvedValue(create(UpdateUsageConfigResponseSchema, {
        retentionDays: 30,
      }))
      rpc.getUsageConfig.mockResolvedValue(create(GetUsageConfigResponseSchema, {
        retentionDays: 92,
      }))
      rpc.listUsagePriceOverrides.mockResolvedValue(create(ListUsagePriceOverridesResponseSchema, {
        overrides: [
          create(UsagePriceOverrideSchema, { modelPattern: 'custom-model' }),
        ],
      }))

      const workers = [
        { id: 'w-1', name: 'imac', online: true },
        { id: 'w-2', name: 'devbox', online: true },
        { id: 'w-3', name: 'macbook', online: false },
      ]

      const priceResult = await store.setPriceOverrideAllOnline({
        override: { modelPattern: 'custom-model', aliasTarget: 'claude-sonnet-4-6' },
      }, workers)

      expect(priceResult.updatedWorkerIds.sort()).toEqual(['w-1', 'w-2'])
      expect(priceResult.offlineWorkerIds).toEqual(['w-3'])
      expect(Object.keys(priceResult.errors)).toEqual([])
      expect(rpc.setUsagePriceOverride).toHaveBeenCalledTimes(2)

      const configResult = await store.updateConfigAllOnline({
        retentionDays: 30,
        scanConsents: [
          { agentProvider: AgentProvider.CLAUDE_CODE, consent: UsageScanConsent.OPTED_IN },
        ],
        triggerScanNow: true,
      }, workers)

      expect(configResult.updatedWorkerIds.sort()).toEqual(['w-1', 'w-2'])
      expect(configResult.offlineWorkerIds).toEqual(['w-3'])
      expect(rpc.updateUsageConfig).toHaveBeenCalledTimes(2)

      expect((await store.getConfig('w-1')).retentionDays).toBe(92)
      expect((await store.listPriceOverrides('w-1')).overrides).toHaveLength(1)

      dispose()
    })
  })

  it('fans out querySessions, querySessionTurns, and refreshQuotas while isolating per-Worker failures', async () => {
    await createRoot(async (dispose) => {
      const { rpc, deps } = makeDeps(undefined, { 'w-1': 'imac', 'w-2': 'devbox' })
      const store = createUsageStore(deps)

      rpc.queryUsageSessions
        .mockResolvedValueOnce(create(QueryUsageSessionsResponseSchema, {
          sessions: [
            create(UsageSessionSummarySchema, {
              agentSessionId: 's-shared',
              agentProvider: AgentProvider.CLAUDE_CODE,
              sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
              isLiveTab: true,
              lastOccurredAt: '2030-01-08T16:50:00Z',
            }),
          ],
          nextCursor: 'cur-1',
        }))
        .mockResolvedValueOnce(create(QueryUsageSessionsResponseSchema, {
          sessions: [
            create(UsageSessionSummarySchema, {
              agentSessionId: 's-shared',
              agentProvider: AgentProvider.CLAUDE_CODE,
              sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
              isLiveTab: false,
              lastOccurredAt: '2030-01-08T16:50:00Z',
            }),
          ],
          nextCursor: '',
        }))

      const sessionsResult = await store.querySessions({}, {
        workers: [
          { id: 'w-1', name: 'imac', online: true },
          { id: 'w-2', name: 'devbox', online: true },
        ],
      })
      expect(sessionsResult.sessions).toHaveLength(1)
      expect(sessionsResult.sessions[0]?.workerId).toBe('w-1')
      expect(sessionsResult.hasMore).toBe(true)
      expect(sessionsResult.nextCursorByWorker).toEqual({ 'w-1': 'cur-1' })

      rpc.queryUsageSessionTurns.mockResolvedValueOnce(create(QueryUsageSessionTurnsResponseSchema, {
        turns: [
          create(UsageTurnEventSchema, { id: 't-1', agentSessionId: 's-shared' }),
        ],
      }))
      const turns = await store.querySessionTurns('w-1', AgentProvider.CLAUDE_CODE, 's-shared')
      expect(turns).toHaveLength(1)
      expect(turns[0]?.id).toBe('t-1')

      store.applyQuotaState('w-1', create(UsageQuotaStateLevelSchema, {
        snapshots: [{ agentProvider: AgentProvider.CODEX, bucketKey: 'weekly' }],
      }))
      store.applyLiveActivity('w-1', create(UsageLiveActivityLevelSchema, {
        burningTabs: [
          { agentProvider: AgentProvider.CODEX, agentId: 'other' },
          { agentProvider: AgentProvider.CLAUDE_CODE, agentId: 'finished' },
        ],
      }))
      rpc.refreshUsageQuotas
        .mockResolvedValueOnce(create(RefreshUsageQuotasResponseSchema, {
          snapshots: [
            create(UsageQuotaSnapshotSchema, {
              agentProvider: AgentProvider.CLAUDE_CODE,
              accountId: 'a-1',
              bucketKey: 'five_hour',
              primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
              utilization: 0.55,
              status: UsageQuotaStatus.ALLOWED,
              observedAt: '2030-01-08T17:00:00Z',
            }),
          ],
          accounts: [
            create(UsageAccountSchema, {
              id: 'a-1',
              agentProvider: AgentProvider.CLAUDE_CODE,
              identityKey: 'claude:1',
            }),
          ],
          providerStatuses: [
            create(UsageQuotaRefreshStatusSchema, {
              agentProvider: AgentProvider.CLAUDE_CODE,
              servedFromCache: false,
            }),
          ],
        }))
        .mockRejectedValueOnce(new Error('channel offline'))

      const refresh = await store.refreshQuotas([AgentProvider.CLAUDE_CODE], true, {
        workers: [
          { id: 'w-1', name: 'imac', online: true },
          { id: 'w-2', name: 'devbox', online: true },
          { id: 'w-3', name: 'macbook', online: false },
        ],
      })
      expect(refresh.refreshedWorkerIds).toEqual(['w-1'])
      expect(refresh.offlineWorkerIds).toEqual(['w-3'])
      expect(Object.keys(refresh.errors)).toEqual(['w-2'])
      expect(store.getDeduplicatedQuotas().rollingWindows[0]?.snapshot.utilization).toBe(0.55)
      expect(store.quotaByWorker['w-1']?.snapshots.map(s => s.bucketKey)).toContain('weekly')
      expect(store.burningTabs().map(item => item.tab.agentId)).toEqual(['other'])

      dispose()
    })
  })

  it('persists account links and flushes every in-memory map cleanly on account switch', async () => {
    await createRoot(async (dispose) => {
      const { deps } = makeDeps(undefined, { 'w-1': 'imac', 'w-2': 'devbox' })
      const store = createUsageStore(deps)

      store.applyQuotaState('w-1', create(UsageQuotaStateLevelSchema, {
        accounts: [
          create(UsageAccountSchema, { id: 'a1', agentProvider: AgentProvider.CODEX, identityKey: 'id-a' }),
        ],
        snapshots: [
          create(UsageQuotaSnapshotSchema, {
            agentProvider: AgentProvider.CODEX,
            accountId: 'a1',
            bucketKey: 'five_hour',
            primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
            utilization: 0.30,
            status: UsageQuotaStatus.ALLOWED,
            observedAt: '2030-01-08T16:50:00Z',
          }),
        ],
      }))
      store.applyQuotaState('w-2', create(UsageQuotaStateLevelSchema, {
        accounts: [
          create(UsageAccountSchema, { id: 'a2', agentProvider: AgentProvider.CODEX, identityKey: 'id-b' }),
        ],
        snapshots: [
          create(UsageQuotaSnapshotSchema, {
            agentProvider: AgentProvider.CODEX,
            accountId: 'a2',
            bucketKey: 'five_hour',
            primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
            utilization: 0.35,
            status: UsageQuotaStatus.ALLOWED,
            observedAt: '2030-01-08T16:55:00Z',
          }),
        ],
      }))
      store.applyLiveActivity('w-1', create(UsageLiveActivityLevelSchema, {
        burningTabs: [
          create(UsageBurningTabSchema, { agentId: 'ag-user-a', tokensPerMin: 5000n, activeTurn: true }),
        ],
      }))

      // Before linking: 2 separate quota windows.
      expect(store.getDeduplicatedQuotas().rollingWindows).toHaveLength(2)

      // Link id-b -> id-a: collapses into 1 deduplicated window and persists to KEY_USAGE_ACCOUNT_LINKS.
      store.linkAccounts(AgentProvider.CODEX, 'id-a', 'id-b')
      expect(store.getDeduplicatedQuotas().rollingWindows).toHaveLength(1)
      expect(store.getDeduplicatedQuotas().rollingWindows[0]?.workerLabel).toBe('imac + devbox')
      expect(localStorageGet<Record<string, string>>(KEY_USAGE_ACCOUNT_LINKS)).toEqual({
        [`${AgentProvider.CODEX}:id-b`]: `${AgentProvider.CODEX}:id-a`,
      })

      // Unlink restores 2 windows.
      store.unlinkAccount(AgentProvider.CODEX, 'id-b')
      expect(store.getDeduplicatedQuotas().rollingWindows).toHaveLength(2)

      // Re-link under User A, then switch to User B: User A's quota, live activity, and links MUST clear completely.
      store.linkAccounts(AgentProvider.CODEX, 'id-a', 'id-b')
      setStorageAccountForTests('user-b')

      expect(store.getDeduplicatedQuotas().snapshots).toHaveLength(0)
      expect(store.burningTabs()).toHaveLength(0)
      expect(store.scheduledRetries()).toHaveLength(0)
      expect(store.accountLinks()).toEqual({})

      dispose()
    })
  })

  it('skips exhausted Workers on paginated querySessions, keeps isLiveTab precedence, and sends digestsOnly on online overlap', async () => {
    await createRoot(async (dispose) => {
      const { rpc, deps } = makeDeps(undefined, { 'w-1': 'imac', 'w-2': 'devbox', 'w-off': 'air' })
      const store = createUsageStore(deps)

      // SWEEP-1 & SCAN-30: page 2 must only query w-2 (w-1 exhausted) and live tab beats non-live LEAPMUX_LIVE.
      rpc.queryUsageSessions.mockImplementation(async (workerId: string, req: { cursor?: string }) => {
        if (workerId === 'w-1') {
          return create(QueryUsageSessionsResponseSchema, {
            sessions: [
              create(UsageSessionSummarySchema, {
                agentProvider: AgentProvider.CODEX,
                agentSessionId: 'sess-tie',
                isLiveTab: true,
                sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
                lastOccurredAt: '2030-01-08T10:00:00Z',
              }),
            ],
            nextCursor: '',
          })
        }
        return create(QueryUsageSessionsResponseSchema, {
          sessions: [
            create(UsageSessionSummarySchema, {
              agentProvider: AgentProvider.CODEX,
              agentSessionId: req.cursor
                ? 'sess-page-2'
                : 'sess-tie',
              isLiveTab: false,
              sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
              lastOccurredAt: '2030-01-08T11:00:00Z',
            }),
          ],
          nextCursor: req.cursor
            ? ''
            : 'cur-w2-p2',
        })
      })

      const workers = [
        { id: 'w-1', name: 'imac', online: true },
        { id: 'w-2', name: 'devbox', online: true },
      ]
      const page1 = await store.querySessions({}, { workers })
      expect(page1.sessions).toHaveLength(1)
      expect(page1.sessions[0]?.session.isLiveTab).toBe(true)
      expect(page1.nextCursorByWorker).toEqual({ 'w-2': 'cur-w2-p2' })

      rpc.queryUsageSessions.mockClear()
      const page2 = await store.querySessions({}, { workers, cursorByWorker: page1.nextCursorByWorker })
      expect(rpc.queryUsageSessions).toHaveBeenCalledTimes(1)
      expect(rpc.queryUsageSessions).toHaveBeenCalledWith('w-2', expect.objectContaining({ cursor: 'cur-w2-p2' }), undefined)
      expect(page2.hasMore).toBe(false)

      // EFFICIENCY-5: pass-2 overlap sends digestsOnly: true.
      rpc.queryUsageOverview.mockImplementation(async (_workerId: string, req: { includeDedupDigests?: boolean, digestsOnly?: boolean }) => {
        if (req.includeDedupDigests) {
          expect(req.digestsOnly).toBe(true)
          return create(QueryUsageOverviewResponseSchema, { dedupDigests: [] })
        }
        return create(QueryUsageOverviewResponseSchema, {
          sessionKeys: ['1:shared-online'],
        })
      })
      await store.queryOverview({}, { workers })
      const digestCalls = rpc.queryUsageOverview.mock.calls.filter(
        ([, req]) => (req as { includeDedupDigests?: boolean }).includeDedupDigests === true,
      )
      expect(digestCalls).toHaveLength(2)

      dispose()
    })
  })
})
