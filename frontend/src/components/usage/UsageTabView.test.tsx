import type { UsageStore, UsageStoreDeps, UsageWorkerTarget } from '~/stores/usage.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import { loadChartRuntime } from '~/components/charts/chartRuntime'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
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
  UsageHourlyBucketSchema,
  UsageLiveActivityLevelSchema,
  UsagePriceOverrideSchema,
  UsageProviderScanStatusSchema,
  UsageQuotaPrimitive,
  UsageQuotaProvenance,
  UsageQuotaRefreshStatusSchema,
  UsageQuotaSnapshotSchema,
  UsageQuotaStateLevelSchema,
  UsageQuotaStatus,
  UsageScanConsent,
  UsageScheduledRetrySchema,
  UsageScopeFilter,
  UsageSessionSummarySchema,
  UsageSourceOrigin,
  UsageTokenBucketsSchema,
  UsageTurnEventSchema,
} from '~/generated/proto/leapmux/v1/usage_pb'
import { createTabMetadataStore } from '~/stores/tabMetadata.store'
import { createUsageStore } from '~/stores/usage.store'
import { clippedText } from '~/styles/shared.css'
import { deferred } from '~/test-support/async'
import { hoverForTooltip, stubClipped, stubFitting } from '~/test-support/clipStub'
import { useTestStorage } from '~/test-support/persistentStorage'
import { withPreferences } from '~/test-support/preferencesProvider'
import { UsageQuotaMeter } from './UsageQuotaMeter'
import { UsageScanConsentBanner } from './UsageScanConsentBanner'
import { UsageTabView } from './UsageTabView'
import '~/components/chat/providers'

const deleteQueuedAgentInputMock = vi.hoisted(() => vi.fn())
const downloadUsageBlobMock = vi.hoisted(() => vi.fn())

vi.mock('~/api/workerRpc', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/workerRpc')>()
  return {
    ...actual,
    workerAgentInput: {
      ...actual.workerAgentInput,
      deleteQueuedAgentInput: deleteQueuedAgentInputMock,
    },
  }
})

vi.mock('~/lib/usageExport', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/lib/usageExport')>()
  return {
    ...actual,
    downloadUsageBlob: downloadUsageBlobMock,
  }
})

useTestStorage()

const FIXED_NOW = new Date('2026-12-21T12:00:00.000Z')

beforeAll(async () => {
  await loadChartRuntime()
  if (!HTMLDialogElement.prototype.showModal) {
    HTMLDialogElement.prototype.showModal = function (this: HTMLDialogElement) {
      this.setAttribute('open', '')
    }
  }
  if (!HTMLDialogElement.prototype.close) {
    HTMLDialogElement.prototype.close = function (this: HTMLDialogElement) {
      this.removeAttribute('open')
      this.dispatchEvent(new Event('close'))
    }
  }
})

afterEach(() => {
  deleteQueuedAgentInputMock.mockReset()
  downloadUsageBlobMock.mockReset()
})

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

function makeFixtureOverview(workerTag: 'imac' | 'offline-mbp' = 'imac') {
  const isOffline = workerTag === 'offline-mbp'
  const claudeTokens = isOffline ? 5_000_000n : 60_000_000n
  const cacheRead = isOffline ? 4_000_000n : 50_000_000n
  const uncachedIn = isOffline ? 500_000n : 5_000_000n
  const cacheWrite = isOffline ? 200_000n : 2_000_000n
  const output = isOffline ? 200_000n : 2_000_000n
  const reasoning = isOffline ? 100_000n : 1_000_000n

  return create(QueryUsageOverviewResponseSchema, {
    buckets: [
      create(UsageHourlyBucketSchema, {
        utcHourBucket: '2026-12-18T10:00:00Z',
        agentProvider: AgentProvider.CLAUDE_CODE,
        accountId: 'acc-claude',
        modelId: 'claude-opus-4-6',
        workingDir: '/Users/dev/leapmux',
        workspaceHint: 'leapmux/leapmux',
        sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
        tokens: create(UsageTokenBucketsSchema, {
          uncachedInputTokens: uncachedIn,
          cacheReadTokens: cacheRead,
          cacheWriteTokens: cacheWrite,
          nonReasoningOutputTokens: output,
          reasoningTokens: reasoning,
        }),
        costUsdMicros: isOffline ? 10_000_000n : 120_000_000n,
        costSource: UsageCostSource.PROVIDER_REPORTED,
        pricedTokens: claudeTokens,
        totalTokens: claudeTokens,
        turnCount: isOffline ? 4n : 28n,
        subagentTokens: isOffline ? 0n : 12_000_000n,
        zeroCacheTurns: 1n,
        cacheSavingsUsdMicros: isOffline ? 20_000_000n : 300_000_000n,
      }),
      create(UsageHourlyBucketSchema, {
        utcHourBucket: '2026-12-20T14:00:00Z',
        agentProvider: AgentProvider.ZCODE,
        accountId: 'acc-zcode',
        modelId: 'GLM-5.3-Flash',
        workingDir: '/Users/dev/infra',
        workspaceHint: 'infra/deploy',
        sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
        tokens: create(UsageTokenBucketsSchema, {
          uncachedInputTokens: 1_000_000n,
          cacheReadTokens: 8_000_000n,
          cacheWriteTokens: 500_000n,
          nonReasoningOutputTokens: 300_000n,
          reasoningTokens: 200_000n,
        }),
        costUsdMicros: 0n,
        costSource: UsageCostSource.UNPRICED,
        pricedTokens: 0n,
        totalTokens: 10_000_000n,
        turnCount: 10n,
        subagentTokens: 1_000_000n,
        zeroCacheTurns: 0n,
        cacheSavingsUsdMicros: 0n,
      }),
    ],
    accounts: [
      create(UsageAccountSchema, {
        id: 'acc-claude',
        agentProvider: AgentProvider.CLAUDE_CODE,
        identityKey: 'claude-work-key',
        displayLabel: 'Work',
        emailRedacted: 'dev@company.com',
        planTier: 'Max 20x',
        orgName: 'Acme Corp',
        updatedAt: '2026-12-21T11:55:00Z',
      }),
    ],
    distinctSessions: isOffline ? 2n : 14n,
    distinctSubagentRuns: isOffline ? 0n : 5n,
    priorPeriodTotalTokens: isOffline ? 4_000_000n : 55_000_000n,
    priorPeriodCostUsdMicros: isOffline ? 8_000_000n : 100_000_000n,
    retentionDays: 90,
    generatedAt: '2026-12-21T11:59:30Z',
    sessionKeys: [],
  })
}

function seedQuotasAndLive(store: UsageStore) {
  store.applyQuotaState('w-imac', create(UsageQuotaStateLevelSchema, {
    accounts: [
      create(UsageAccountSchema, {
        id: 'acc-claude',
        agentProvider: AgentProvider.CLAUDE_CODE,
        identityKey: 'claude-work-key',
        displayLabel: 'Work',
        emailRedacted: 'dev@company.com',
        planTier: 'Max 20x',
        orgName: 'Acme Corp',
        updatedAt: '2026-12-21T11:58:00Z',
      }),
      create(UsageAccountSchema, {
        id: 'acc-copilot',
        agentProvider: AgentProvider.GITHUB_COPILOT,
        identityKey: 'copilot-ent',
        displayLabel: 'Enterprise',
        planTier: 'Enterprise',
        updatedAt: '2026-12-21T11:58:00Z',
      }),
    ],
    snapshots: [
      create(UsageQuotaSnapshotSchema, {
        agentProvider: AgentProvider.CLAUDE_CODE,
        accountId: 'acc-claude',
        bucketKey: 'five_hour',
        primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
        label: '5-Hour Window',
        utilization: 0.87,
        status: UsageQuotaStatus.ALLOWED_WARNING,
        resetsAt: '2026-12-21T14:00:00Z',
        windowDurationSecs: 18000n,
        sourceProvenance: UsageQuotaProvenance.PASSIVE_STREAM,
        observedAt: '2026-12-21T11:59:00Z',
      }),
      create(UsageQuotaSnapshotSchema, {
        agentProvider: AgentProvider.GITHUB_COPILOT,
        accountId: 'acc-copilot',
        bucketKey: 'ai_credits',
        primitiveKind: UsageQuotaPrimitive.CREDIT_BALANCE,
        label: 'AI Credits',
        amountUsedMicros: 740_000_000n,
        amountLimitMicros: 1_500_000_000n,
        amountCurrency: 'AIC',
        status: UsageQuotaStatus.ALLOWED,
        resetsOn: '2027-01-01',
        sourceProvenance: UsageQuotaProvenance.ACTIVE_RPC,
        observedAt: '2026-12-21T11:55:00Z',
      }),
      create(UsageQuotaSnapshotSchema, {
        agentProvider: AgentProvider.DEEPSEEK_HARNESS,
        accountId: '',
        bucketKey: 'wallet_cny',
        primitiveKind: UsageQuotaPrimitive.CREDIT_BALANCE,
        label: 'CNY Wallet',
        amountUsedMicros: 73_570_000n,
        amountLimitMicros: 0n,
        amountCurrency: 'CNY',
        status: UsageQuotaStatus.ALLOWED,
        sourceProvenance: UsageQuotaProvenance.ACTIVE_RPC,
        observedAt: '2026-12-21T11:55:00Z',
      }),
      create(UsageQuotaSnapshotSchema, {
        agentProvider: AgentProvider.PI,
        accountId: '',
        bucketKey: 'payg_usd',
        primitiveKind: UsageQuotaPrimitive.PAYG_SPEND,
        label: 'BYOK Spend',
        amountUsedMicros: 11_240_000n,
        amountCurrency: 'USD',
        status: UsageQuotaStatus.ALLOWED,
        sourceProvenance: UsageQuotaProvenance.PASSIVE_STREAM,
        observedAt: '2026-12-21T11:55:00Z',
      }),
    ],
  }))

  store.applyLiveActivity('w-imac', create(UsageLiveActivityLevelSchema, {
    burningTabs: [
      create(UsageBurningTabSchema, {
        agentId: 'agent-burn-1',
        title: 'Refactor Worker DB Pool',
        agentProvider: AgentProvider.CLAUDE_CODE,
        tokensPerMin: 142_000n,
        contextPercent: 68,
        cacheHitPercent: 91,
        sessionWindowTokens: 4_800_000n,
        activeTurn: true,
      }),
    ],
    scheduledRetries: [
      create(UsageScheduledRetrySchema, {
        agentId: 'agent-retry-1',
        inputId: 'input-retry-42',
        title: 'Docs Media Verification',
        agentProvider: AgentProvider.ZCODE,
        scheduledAt: '2026-12-21T14:45:00Z',
        reason: '5h quota window reset',
      }),
    ],
  }))
}

function setupHarness(opts?: {
  workers?: UsageWorkerTarget[]
  notAskedConsent?: boolean
  existingOverride?: boolean
}) {
  const rpc = makeMockRpc()
  const workers: UsageWorkerTarget[] = opts?.workers ?? [
    { id: 'w-imac', name: 'imac', online: true },
    { id: 'w-devbox', name: 'devbox', online: true },
    { id: 'w-mbp', name: 'macbook-air', online: false },
  ]

  rpc.queryUsageOverview.mockImplementation(async (workerId: string) => {
    if (workerId === 'w-imac')
      return makeFixtureOverview('imac')
    return create(QueryUsageOverviewResponseSchema, {
      buckets: [],
      accounts: [],
      distinctSessions: 0n,
      distinctSubagentRuns: 0n,
      priorPeriodTotalTokens: 0n,
      priorPeriodCostUsdMicros: 0n,
      retentionDays: 90,
      generatedAt: '2026-12-21T11:59:00Z',
      sessionKeys: [],
    })
  })

  rpc.getUsageConfig.mockImplementation(async () => create(GetUsageConfigResponseSchema, {
    retentionDays: 90,
    providerScans: opts?.notAskedConsent
      ? [
          create(UsageProviderScanStatusSchema, {
            agentProvider: AgentProvider.CLAUDE_CODE,
            consent: UsageScanConsent.NOT_ASKED,
          }),
          create(UsageProviderScanStatusSchema, {
            agentProvider: AgentProvider.CODEX,
            consent: UsageScanConsent.NOT_ASKED,
          }),
        ]
      : [
          create(UsageProviderScanStatusSchema, {
            agentProvider: AgentProvider.CLAUDE_CODE,
            consent: UsageScanConsent.OPTED_IN,
          }),
        ],
  }))

  rpc.updateUsageConfig.mockResolvedValue(create(UpdateUsageConfigResponseSchema, {
    retentionDays: 90,
    providerScans: [],
  }))

  rpc.listUsagePriceOverrides.mockResolvedValue(create(ListUsagePriceOverridesResponseSchema, {
    overrides: opts?.existingOverride
      ? [
          create(UsagePriceOverrideSchema, {
            modelPattern: 'GLM-5.3-Flash',
            inputUsdPerMtokMicros: 1_500_000n,
            outputUsdPerMtokMicros: 4_000_000n,
          }),
        ]
      : [],
  }))
  // The dialog works without the price list. UsagePriceOverrideDialog.test.tsx covers the list.
  rpc.getModelCatalog.mockRejectedValue(new Error('no price list'))

  rpc.setUsagePriceOverride.mockResolvedValue(create(SetUsagePriceOverrideResponseSchema, {
    overrides: [],
  }))

  rpc.queryUsageSessions.mockResolvedValue(create(QueryUsageSessionsResponseSchema, {
    sessions: [
      create(UsageSessionSummarySchema, {
        agentSessionId: 'sess-root-1',
        agentId: 'agent-burn-1',
        agentProvider: AgentProvider.CLAUDE_CODE,
        sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
        title: 'Refactor Worker DB Pool',
        primaryModelId: 'claude-opus-4-6',
        workspaceHint: 'leapmux/leapmux',
        isLiveTab: true,
        turnCount: 28n,
        subagentCount: 1n,
        tokens: create(UsageTokenBucketsSchema, {
          uncachedInputTokens: 1_000_000n,
          cacheReadTokens: 12_000_000n,
          cacheWriteTokens: 500_000n,
          nonReasoningOutputTokens: 500_000n,
          reasoningTokens: 200_000n,
        }),
        costUsdMicros: 26_800_000n,
        costSource: UsageCostSource.PROVIDER_REPORTED,
        firstOccurredAt: '2026-12-21T10:00:00Z',
        lastOccurredAt: '2026-12-21T11:50:00Z',
      }),
      create(UsageSessionSummarySchema, {
        agentSessionId: 'sess-ext-2',
        agentId: '',
        agentProvider: AgentProvider.ZCODE,
        sourceOrigin: UsageSourceOrigin.NATIVE_SCAN,
        title: 'CLI Quick Fix',
        primaryModelId: 'GLM-5.3-Flash',
        workspaceHint: 'infra/deploy',
        isLiveTab: false,
        turnCount: 11n,
        subagentCount: 0n,
        tokens: create(UsageTokenBucketsSchema, {
          uncachedInputTokens: 400_000n,
          cacheReadTokens: 2_600_000n,
          cacheWriteTokens: 200_000n,
          nonReasoningOutputTokens: 150_000n,
          reasoningTokens: 50_000n,
        }),
        costUsdMicros: 0n,
        costSource: UsageCostSource.UNPRICED,
        firstOccurredAt: '2026-12-20T09:00:00Z',
        lastOccurredAt: '2026-12-20T09:30:00Z',
      }),
    ],
    nextCursor: '',
  }))

  rpc.queryUsageSessionTurns.mockResolvedValue(create(QueryUsageSessionTurnsResponseSchema, {
    turns: [
      create(UsageTurnEventSchema, {
        id: 'turn-root-28',
        agentProvider: AgentProvider.CLAUDE_CODE,
        agentId: 'agent-burn-1',
        agentSessionId: 'sess-root-1',
        parentSessionId: '',
        modelId: 'claude-opus-4-6',
        occurredAt: '2026-12-21T11:40:00Z',
        tokens: create(UsageTokenBucketsSchema, {
          uncachedInputTokens: 18_400n,
          cacheReadTokens: 612_000n,
          cacheWriteTokens: 42_100n,
          nonReasoningOutputTokens: 14_200n,
          reasoningTokens: 6_800n,
        }),
        costUsdMicros: 1_420_000n,
        costSource: UsageCostSource.PROVIDER_REPORTED,
      }),
      create(UsageTurnEventSchema, {
        id: 'turn-child-sql',
        agentProvider: AgentProvider.CLAUDE_CODE,
        agentId: 'agent-child-sql',
        agentSessionId: 'sess-child-1',
        parentSessionId: 'sess-root-1',
        subagentRole: 'SQL Audit',
        modelId: 'claude-sonnet-4-6',
        occurredAt: '2026-12-21T11:45:00Z',
        tokens: create(UsageTokenBucketsSchema, {
          uncachedInputTokens: 9_200n,
          cacheReadTokens: 248_000n,
          cacheWriteTokens: 18_000n,
          nonReasoningOutputTokens: 6_100n,
          reasoningTokens: 2_200n,
        }),
        costUsdMicros: 310_000n,
        costSource: UsageCostSource.PROVIDER_REPORTED,
      }),
    ],
  }))

  const workerNames = new Map(workers.map(w => [w.id, w.name]))
  const store = createUsageStore({
    rpc: rpc as unknown as UsageStoreDeps['rpc'],
    getWorkerName: id => workerNames.get(id) ?? id,
    now: () => FIXED_NOW,
  })
  seedQuotasAndLive(store)

  rpc.refreshUsageQuotas.mockImplementation(async (workerId: string) => {
    const existing = store.quotaByWorker[workerId]
    return create(RefreshUsageQuotasResponseSchema, {
      snapshots: [
        ...(existing?.snapshots ?? []),
      ],
      accounts: [
        ...(existing?.accounts ?? []),
      ],
      providerStatuses: [
        create(UsageQuotaRefreshStatusSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          servedFromCache: true,
        }),
      ],
    })
  })

  return { rpc, store, workers }
}

describe('UsageTabView', () => {
  it('shows a spinner before the loading message only while waiting for the first overview', async () => {
    const { rpc, store, workers } = setupHarness()
    const result = deferred<ReturnType<typeof makeFixtureOverview>>()
    rpc.queryUsageOverview.mockReturnValueOnce(result.promise)
    render(withPreferences(() => (
      <UsageTabView tabId="usage" visible workers={workers} store={store} now={() => FIXED_NOW} />
    )))
    const loading = screen.getByText('Loading usage overview…')
    expect(loading.firstElementChild).toHaveClass('lucide-loader-circle')
    expect(loading).toHaveAttribute('role', 'status')
    result.resolve(makeFixtureOverview())
    await screen.findByTestId('usage-hero-value')
    expect(loading).not.toBeInTheDocument()
  })

  it('switches between overview, limits, and sessions modes and honors usageModeTarget', async () => {
    const { store, workers } = setupHarness()
    const tabMetadata = createTabMetadataStore()
    tabMetadata.patch('usage-tab-1', {
      usageModeTarget: { mode: 'limits', nonce: 1 },
    })

    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-1"
        visible
        workers={workers}
        tabMetadata={tabMetadata}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    await waitFor(() => {
      expect(screen.getByTestId('usage-limits-pane')).toBeTruthy()
    })
    expect(tabMetadata.get('usage-tab-1')?.usageModeTarget).toBeNull()

    fireEvent.click(screen.getByRole('radio', { name: 'Overview' }))
    await waitFor(() => {
      expect(screen.getByTestId('usage-overview-pane')).toBeTruthy()
      expect(screen.getByTestId('usage-hero-value').textContent).toBe('70.0M')
    })

    fireEvent.click(screen.getByRole('radio', { name: 'Sessions' }))
    await waitFor(() => {
      expect(screen.getByTestId('usage-sessions-pane')).toBeTruthy()
    })
  })

  it('calls the place of a session a folder', async () => {
    const { store, workers } = setupHarness()
    render(withPreferences(() => <UsageTabView tabId="usage-tab-1" visible workers={workers} store={store} now={() => FIXED_NOW} />))
    const filter = await screen.findByTestId('usage-filter-workspace')
    expect(filter).toHaveAccessibleName('Filter by folder')
    expect(filter).toHaveTextContent('All folders')
  })

  it('switches time ranges including custom date inputs and primary metric', async () => {
    const { store, workers } = setupHarness()
    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-1"
        visible
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    await waitFor(() => {
      expect(screen.getByTestId('usage-hero-value').textContent).toBe('70.0M')
    })

    fireEvent.click(screen.getByRole('radio', { name: 'Est. cost' }))
    await waitFor(() => {
      expect(screen.getByTestId('usage-hero-value').textContent).toBe('$120.00+')
    })

    fireEvent.click(screen.getByRole('radio', { name: 'Custom…' }))
    expect(screen.getByTestId('usage-custom-range-bar')).toBeTruthy()
    const startInput = screen.getByTestId('usage-custom-start') as HTMLInputElement
    fireEvent.input(startInput, {
      target: { value: '2026-11-01' },
    })
    expect(startInput.value).toBe('2026-11-01')

    fireEvent.click(screen.getByTestId('usage-align-billing-cycle'))
    expect(startInput.value).toBe('2026-12-01')
  })

  it('toggles scope between all activity and leapmux only and redacts pii', async () => {
    const { rpc, store, workers } = setupHarness()
    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-1"
        visible
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    await waitFor(() => {
      expect(screen.getByTestId('usage-breakdown-panel')).toBeTruthy()
    })

    const scopeBtn = screen.getByTestId('usage-scope-toggle')
    expect(scopeBtn.textContent).toContain('Scope: All Activity')
    fireEvent.click(scopeBtn)

    await waitFor(() => {
      expect(scopeBtn.textContent).toContain('Scope: LeapMux Only')
      const lastCall = rpc.queryUsageOverview.mock.calls.at(-1)
      expect(lastCall?.[1]?.filter?.scope).toBe(UsageScopeFilter.LEAPMUX_ONLY)
    })

    // Switch Breakdown to Folder and verify PII redaction hides folder labels.
    fireEvent.click(screen.getByRole('radio', { name: 'Folder' }))
    await waitFor(() => {
      expect(screen.getByTestId('usage-breakdown-workspace').textContent).toContain('leapmux/leapmux')
    })

    fireEvent.click(screen.getByTestId('usage-redact-toggle'))
    await waitFor(() => {
      expect(screen.getByTestId('usage-breakdown-workspace').textContent).not.toContain('leapmux/leapmux')
      expect(screen.getByTestId('usage-breakdown-workspace').textContent).toContain('[redacted folder]')
    })
  })

  it('rescales the stacked chart y-axis when toggling the cache read legend chip', async () => {
    const { store, workers } = setupHarness()
    const { container } = render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-1"
        visible
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    await waitFor(() => {
      expect(screen.getByTestId('usage-chart-y-max')).toBeTruthy()
    })

    const svgBefore = screen.getByTestId('usage-chart-svg')
    expect(screen.getByTestId('usage-chart-y-max').textContent).toBe('60.0M')

    const survivingBarBefore = container.querySelector('g.ts-chart__bar-y path[data-ts-key*="uncachedInput"]')
    expect(survivingBarBefore).toBeTruthy()

    const cacheReadChip = container.querySelector('button[data-series="cacheRead"]') as HTMLButtonElement
    fireEvent.click(cacheReadChip)

    await waitFor(() => {
      expect(screen.getByTestId('usage-chart-y-max').textContent).toBe('10.0M')
    })

    // Surviving SVG and uncachedInput mark stay mounted across the rescale.
    expect(screen.getByTestId('usage-chart-svg')).toBe(svgBefore)
    const survivingBarAfter = container.querySelector('g.ts-chart__bar-y path[data-ts-key*="uncachedInput"]')
    expect(survivingBarAfter).toBe(survivingBarBefore)
  })

  it('fans out first-open scan consent across every online worker with not-asked providers', async () => {
    const { rpc, store, workers } = setupHarness({ notAskedConsent: true })
    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-1"
        visible
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    await waitFor(() => {
      expect(screen.getByTestId('usage-scan-consent-banner')).toBeTruthy()
    })

    fireEvent.click(screen.getByTestId('usage-consent-enable-all'))

    await waitFor(() => {
      expect(rpc.updateUsageConfig).toHaveBeenCalledTimes(2)
      expect(screen.queryByTestId('usage-scan-consent-banner')).toBeNull()
    })

    const workerIds = rpc.updateUsageConfig.mock.calls.map(c => c[0]).sort()
    expect(workerIds).toEqual(['w-devbox', 'w-imac'])
    expect(rpc.updateUsageConfig.mock.calls[0]?.[1]).toMatchObject({
      triggerScanNow: true,
      scanConsents: [
        { agentProvider: AgentProvider.CLAUDE_CODE, consent: UsageScanConsent.OPTED_IN },
        { agentProvider: AgentProvider.CODEX, consent: UsageScanConsent.OPTED_IN },
      ],
    })
  })

  it('opens the price override dialog from the model breakdown and saves or deletes across online workers', async () => {
    const { rpc, store, workers } = setupHarness({ existingOverride: true })
    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-1"
        visible
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    await waitFor(() => {
      expect(screen.getByTestId('usage-set-price-GLM-5.3-Flash')).toBeTruthy()
    })

    fireEvent.click(screen.getByTestId('usage-set-price-GLM-5.3-Flash'))
    await waitFor(() => {
      expect(screen.getByTestId('usage-price-override-dialog')).toBeTruthy()
    })

    const inputRate = screen.getByTestId('usage-override-input-rate') as HTMLInputElement
    fireEvent.input(inputRate, {
      target: { value: '2.50' },
    })
    fireEvent.click(screen.getByTestId('usage-override-save-btn'))

    await waitFor(() => {
      expect(rpc.setUsagePriceOverride).toHaveBeenCalledTimes(2)
      expect(screen.queryByTestId('usage-price-override-dialog')).toBeNull()
    })
    const savedWorkers = rpc.setUsagePriceOverride.mock.calls.map(c => c[0]).sort()
    expect(savedWorkers).toEqual(['w-devbox', 'w-imac'])
    expect(rpc.setUsagePriceOverride.mock.calls[0]?.[1]).toMatchObject({
      delete: false,
      override: {
        modelPattern: 'GLM-5.3-Flash',
        inputUsdPerMtokMicros: 2_500_000n,
      },
    })

    // Reopen and verify two-click delete via ConfirmButton.
    rpc.setUsagePriceOverride.mockClear()
    fireEvent.click(screen.getByTestId('usage-set-price-GLM-5.3-Flash'))
    await waitFor(() => {
      expect(screen.getByTestId('usage-override-delete-btn')).toBeTruthy()
    })
    const deleteBtn = screen.getByTestId('usage-override-delete-btn')
    fireEvent.click(deleteBtn)
    expect(rpc.setUsagePriceOverride).not.toHaveBeenCalled()
    expect(deleteBtn.getAttribute('data-armed')).toBe('true')

    fireEvent.click(deleteBtn)
    await waitFor(() => {
      expect(rpc.setUsagePriceOverride).toHaveBeenCalledTimes(2)
      expect(rpc.setUsagePriceOverride.mock.calls[0]?.[1]).toMatchObject({
        delete: true,
        override: { modelPattern: 'GLM-5.3-Flash' },
      })
    })
  })

  it('renders limits primitives, requires two clicks to interrupt a burning tab, and cancels scheduled retries', async () => {
    const { store, workers } = setupHarness()
    const onFocusTab = vi.fn()
    const onInterruptAgent = vi.fn(async () => {})
    deleteQueuedAgentInputMock.mockResolvedValue({})

    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-1"
        visible
        workers={workers}
        store={store}
        onFocusTab={onFocusTab}
        onInterruptAgent={onInterruptAgent}
        now={() => FIXED_NOW}
      />
    )))

    fireEvent.click(screen.getByRole('radio', { name: 'Limits' }))
    await waitFor(() => {
      expect(screen.getByTestId('usage-limits-pane')).toBeTruthy()
    })

    // Rolling window, native credit balance (both capped AIC and uncapped CNY wallet), and PAYG section render.
    const paneText = screen.getByTestId('usage-limits-pane').textContent ?? ''
    expect(paneText).toContain('5-Hour Window')
    expect(paneText).toContain('740 AIC / 1,500 AIC')
    expect(paneText).toContain('¥73.57')
    expect(paneText).toContain('$11.24')

    // Focus tab on burning row.
    fireEvent.click(screen.getByTestId('usage-focus-tab-agent-burn-1'))
    expect(onFocusTab).toHaveBeenCalledWith('agent-burn-1')

    // Two-click ConfirmButton Interrupt.
    const interruptBtn = screen.getByTestId('usage-interrupt-tab-agent-burn-1')
    fireEvent.click(interruptBtn)
    expect(onInterruptAgent).not.toHaveBeenCalled()
    expect(interruptBtn.textContent).toContain('Confirm Interrupt')

    fireEvent.click(interruptBtn)
    await waitFor(() => {
      expect(onInterruptAgent).toHaveBeenCalledWith('w-imac', 'agent-burn-1')
    })

    // Cancel scheduled retry calls workerAgentInput.deleteQueuedAgentInput with the retry's source workerId.
    fireEvent.click(screen.getByTestId('usage-cancel-retry-input-retry-42'))
    await waitFor(() => {
      expect(deleteQueuedAgentInputMock).toHaveBeenCalledWith('w-imac', {
        agentId: 'agent-retry-1',
        inputId: 'input-retry-42',
      })
    })
  })

  it('shows the primary model efforts and keeps the native variant separate from the turn label', async () => {
    const { rpc, store, workers } = setupHarness()
    const agentProvider = AgentProvider.ANTIGRAVITY_CLI
    const agentSessionId = 'neon'
    const modelId = 'gemini-4-neon'
    rpc.queryUsageSessions.mockResolvedValue(create(QueryUsageSessionsResponseSchema, {
      sessions: [{ agentSessionId, agentProvider, primaryModelId: modelId, primaryModelEfforts: ['high', 'low'] }],
    }))
    rpc.queryUsageSessionTurns.mockResolvedValue(create(QueryUsageSessionTurnsResponseSchema, {
      turns: [
        { id: 'one', agentSessionId, agentProvider, modelId, effort: 'low', nativeModelId: 'gemini-4-neon-low', servingModelId: 'wire' },
        { id: 'two', agentSessionId, agentProvider, modelId: 'gemini-3.5-flash-lite' },
      ],
    }))
    render(withPreferences(() => (
      <UsageTabView tabId="usage" visible workers={workers} store={store} now={() => FIXED_NOW} />
    )))
    fireEvent.click(screen.getByRole('radio', { name: 'Sessions' }))
    const toggle = await screen.findByTestId('usage-session-toggle-neon')
    expect(toggle).toHaveTextContent('gemini-4-neon · Effort: high, low')
    fireEvent.click(toggle)
    await screen.findByText('Effort: low')
    const turns = screen.getByTestId('usage-session-turns-neon')
    expect(turns).toHaveTextContent(modelId)
    expect(turns).toHaveTextContent('gemini-3.5-flash-lite')
    expect(turns).not.toHaveTextContent('gemini-4-neon-low')
    expect(turns).not.toHaveTextContent('wire')
  })

  it('expands sessions to show root turns and nested child subagents with jump and open child actions', async () => {
    const { rpc, store, workers } = setupHarness()
    const onFocusTab = vi.fn()
    const onJumpToAgentTurn = vi.fn()

    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-1"
        visible
        workers={workers}
        store={store}
        onFocusTab={onFocusTab}
        onJumpToAgentTurn={onJumpToAgentTurn}
        now={() => FIXED_NOW}
      />
    )))

    fireEvent.click(screen.getByRole('radio', { name: 'Sessions' }))
    await waitFor(() => {
      expect(screen.getByTestId('usage-session-card-sess-root-1')).toBeTruthy()
      expect(screen.getByTestId('usage-session-card-sess-ext-2')).toBeTruthy()
    })

    expect(screen.getByTestId('usage-session-card-sess-root-1').textContent).toContain('Live tab')
    expect(screen.getByTestId('usage-session-card-sess-ext-2').textContent).toContain('External')

    fireEvent.click(screen.getByTestId('usage-session-toggle-sess-root-1'))
    await waitFor(() => {
      expect(rpc.queryUsageSessionTurns).toHaveBeenCalledWith(
        'w-imac',
        { agentProvider: AgentProvider.CLAUDE_CODE, agentSessionId: 'sess-root-1' },
        { signal: expect.any(AbortSignal) },
      )
      const turnsRegion = screen.getByTestId('usage-session-turns-sess-root-1')
      expect(turnsRegion.textContent).toContain('Turn #1 (Root)')
      expect(turnsRegion.textContent).toContain('Subagent: SQL Audit')
    })

    fireEvent.click(screen.getByTestId('usage-jump-turn-turn-root-28'))
    expect(onJumpToAgentTurn).toHaveBeenCalledWith('agent-burn-1', '2026-12-21T11:40:00Z')

    fireEvent.click(screen.getByTestId('usage-open-child-turn-child-sql'))
    expect(onFocusTab).toHaveBeenCalledWith('agent-child-sql')
    fireEvent.click(screen.getByTestId('usage-session-toggle-sess-ext-2'))
    expect(rpc.queryUsageSessionTurns).toHaveBeenCalledTimes(2)
  })

  it('classifies direct child subagent turns with an empty role as nested children', async () => {
    const { rpc, store, workers } = setupHarness()
    const onFocusTab = vi.fn()

    rpc.queryUsageSessionTurns.mockResolvedValue(create(QueryUsageSessionTurnsResponseSchema, {
      turns: [
        create(UsageTurnEventSchema, {
          id: 'turn-root-only',
          agentProvider: AgentProvider.CLAUDE_CODE,
          agentId: 'agent-burn-1',
          agentSessionId: 'sess-root-1',
          parentSessionId: '',
          subagentRole: '',
          modelId: 'claude-opus-4-6',
          occurredAt: '2026-12-21T11:40:00Z',
          tokens: create(UsageTokenBucketsSchema, { uncachedInputTokens: 1000n }),
          costUsdMicros: 100_000n,
          costSource: UsageCostSource.PROVIDER_REPORTED,
        }),
        create(UsageTurnEventSchema, {
          id: 'turn-child-unnamed',
          agentProvider: AgentProvider.CLAUDE_CODE,
          agentId: 'agent-child-unnamed',
          agentSessionId: 'sess-child-unnamed',
          parentSessionId: 'sess-root-1',
          subagentRole: '',
          modelId: 'claude-sonnet-4-6',
          occurredAt: '2026-12-21T11:41:00Z',
          tokens: create(UsageTokenBucketsSchema, { uncachedInputTokens: 500n }),
          costUsdMicros: 50_000n,
          costSource: UsageCostSource.PROVIDER_REPORTED,
        }),
      ],
    }))

    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-1"
        visible
        workers={workers}
        store={store}
        onFocusTab={onFocusTab}
        now={() => FIXED_NOW}
      />
    )))

    fireEvent.click(screen.getByRole('radio', { name: 'Sessions' }))
    await waitFor(() => {
      expect(screen.getByTestId('usage-session-toggle-sess-root-1')).toBeTruthy()
    })

    fireEvent.click(screen.getByTestId('usage-session-toggle-sess-root-1'))
    await waitFor(() => {
      const turnsRegion = screen.getByTestId('usage-session-turns-sess-root-1')
      expect(turnsRegion.textContent).toContain('Turn #1 (Root)')
      expect(turnsRegion.textContent).not.toContain('Turn #2 (Root)')
      expect(turnsRegion.textContent).toContain('Subagent: Child')
    })

    fireEvent.click(screen.getByTestId('usage-open-child-turn-child-unnamed'))
    expect(onFocusTab).toHaveBeenCalledWith('agent-child-unnamed')
  })

  it('selects multiple Workers and shows offline status in the filter before export', async () => {
    const { store, workers } = setupHarness()
    const spyQueryOverview = vi.spyOn(store, 'queryOverview')
    render(withPreferences(() => (
      <UsageTabView tabId="usage" visible workers={workers} store={store} now={() => FIXED_NOW} />
    )))
    await screen.findByTestId('usage-hero-value')
    expect(screen.queryByTestId('usage-worker-health')).toBeNull()
    fireEvent.click(screen.getByTestId('usage-filter-worker'))
    const selectWorker = (name: RegExp) => fireEvent.click(screen.getByRole('menuitemcheckbox', { name, hidden: true }))
    selectWorker(/imac/)
    selectWorker(/devbox/)
    expect(spyQueryOverview.mock.calls.at(-1)?.[1].workers.map(w => w.id)).toEqual(['w-imac', 'w-devbox'])
    selectWorker(/macbook-air.*offline/i)
    selectWorker(/devbox/)
    expect(spyQueryOverview.mock.calls.at(-1)?.[1].workers.map(w => w.id)).toEqual(['w-imac', 'w-mbp'])
    selectWorker(/All Workers/)
    expect(spyQueryOverview.mock.calls.at(-1)?.[1].workers).toEqual(workers)

    // Trigger CSV and JSON exports.
    fireEvent.click(screen.getByTestId('usage-export-csv'))
    expect(downloadUsageBlobMock).toHaveBeenCalledTimes(1)
    expect(downloadUsageBlobMock.mock.calls[0]?.[1]).toBe('usage-2026-12-21.csv')

    fireEvent.click(screen.getByTestId('usage-export-json'))
    expect(downloadUsageBlobMock).toHaveBeenCalledTimes(2)
    expect(downloadUsageBlobMock.mock.calls[1]?.[1]).toBe('usage-2026-12-21.json')
  })

  it('rejects an empty model and negative rates in the price override dialog without sending RPCs', async () => {
    const { rpc, store, workers } = setupHarness()

    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-1"
        visible
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    const setPriceBtn = await screen.findByTestId('usage-set-price-claude-opus-4-6')
    fireEvent.click(setPriceBtn)

    const patternInput = await screen.findByTestId<HTMLInputElement>('usage-override-pattern-input')
    fireEvent.input(patternInput, {
      target: { value: '   ' },
    })
    fireEvent.click(screen.getByTestId('usage-override-save-btn'))

    expect(screen.getByRole('alert').textContent).toContain('Model is required.')
    expect(rpc.setUsagePriceOverride).not.toHaveBeenCalled()

    fireEvent.input(patternInput, {
      target: { value: 'custom-model' },
    })
    fireEvent.input(screen.getByTestId('usage-override-input-rate'), {
      target: { value: '-2.5' },
    })
    fireEvent.click(screen.getByTestId('usage-override-save-btn'))

    expect(screen.getByRole('alert').textContent).toContain('Input rate must be a non-negative number.')
    expect(rpc.setUsagePriceOverride).not.toHaveBeenCalled()
  })

  it('resets the agent filter from the ranking and combines agent, model and workspace filters', async () => {
    const { rpc, store, workers } = setupHarness()
    render(withPreferences(() => (
      <UsageTabView tabId="usage" visible workers={workers} store={store} now={() => FIXED_NOW} />
    )))
    const rank = await screen.findByTestId('usage-provider-rank')
    const row = () => rank.querySelector('button')!
    fireEvent.click(row())
    expect(screen.getByText(/Click to reset/)).toBeTruthy()
    expect(row()).toHaveAttribute('aria-pressed', 'true')
    fireEvent.click(row())
    expect(screen.getByText(/Click to filter/)).toBeTruthy()
    const select = (name: RegExp) => fireEvent.click(screen.getByRole('menuitemcheckbox', { name, hidden: true }))
    fireEvent.click(screen.getByTestId('usage-filter-provider'))
    select(/^Codex$/)
    select(/^Claude Code$/)
    fireEvent.click(screen.getByTestId('usage-filter-model'))
    select(/claude-opus-4-6/)
    await waitFor(() => expect(rpc.queryUsageOverview.mock.calls.at(-1)?.[1].filter.modelIds).toEqual(['claude-opus-4-6']))
    select(/GLM-5.3-Flash/)
    fireEvent.click(screen.getByTestId('usage-filter-workspace'))
    select(/infra\/deploy/)
    select(/leapmux\/leapmux/)
    const filter = rpc.queryUsageOverview.mock.calls.at(-1)?.[1].filter
    expect(filter.providers).toEqual([AgentProvider.CODEX, AgentProvider.CLAUDE_CODE])
    expect(filter.modelIds).toEqual(['claude-opus-4-6', 'GLM-5.3-Flash'])
    expect(filter.workspaceHints).toEqual(['infra/deploy', 'leapmux/leapmux'])
    fireEvent.click(screen.getByRole('radio', { name: 'Sessions' }))
    expect(rpc.queryUsageSessions.mock.calls.at(-1)?.[1].filter).toEqual(filter)
  })

  it('keeps the other models available after the Worker narrows the result', async () => {
    const { rpc, store, workers } = setupHarness()
    render(withPreferences(() => (
      <UsageTabView tabId="usage" visible workers={workers} store={store} now={() => FIXED_NOW} />
    )))
    await screen.findByTestId('usage-hero-value')
    const narrowed = makeFixtureOverview()
    narrowed.buckets.pop()
    rpc.queryUsageOverview.mockResolvedValueOnce(narrowed)
    fireEvent.click(screen.getByTestId('usage-filter-model'))
    fireEvent.click(screen.getByRole('menuitemcheckbox', { name: /claude-opus-4-6/, hidden: true }))
    await waitFor(() => expect(screen.getByTestId('usage-hero-value')).toHaveTextContent('60.0M'))
    fireEvent.click(screen.getByRole('menuitemcheckbox', { name: /GLM-5.3-Flash/, hidden: true }))
    expect(rpc.queryUsageOverview.mock.calls.at(-1)?.[1].filter.modelIds).toEqual(['claude-opus-4-6', 'GLM-5.3-Flash'])
    fireEvent.click(screen.getByRole('menuitemcheckbox', { name: /All models/, hidden: true }))
    expect(rpc.queryUsageOverview.mock.calls.at(-1)?.[1].filter.modelIds).toEqual([])
  })

  it('refreshes the current range, sessions and selected limits without resetting filters', async () => {
    const { rpc, store, workers } = setupHarness()
    let now = FIXED_NOW
    render(withPreferences(() => (
      <UsageTabView tabId="usage" visible workers={workers} store={store} now={() => now} />
    )))
    await screen.findByTestId('usage-hero-value')
    fireEvent.click(screen.getByTestId('usage-filter-provider'))
    fireEvent.click(screen.getByRole('menuitemcheckbox', { name: /^Codex$/, hidden: true }))
    fireEvent.click(screen.getByRole('radio', { name: 'Sessions' }))
    await screen.findByTestId('usage-sessions-pane')
    const refresh = screen.getByTestId('usage-refresh')
    await waitFor(() => expect(refresh).not.toBeDisabled())
    fireEvent.click(screen.getByTestId('usage-session-toggle-sess-root-1'))
    await screen.findByText('Turn #1 (Root)')
    rpc.queryUsageSessionTurns.mockClear()
    const prevEnd = rpc.queryUsageOverview.mock.calls.at(-1)?.[1].filter.endRfc3339
    now = new Date(now.getTime() + 86_400_000)
    rpc.queryUsageSessions.mockClear()
    rpc.refreshUsageQuotas.mockClear()
    fireEvent.click(refresh)
    await waitFor(() => expect(rpc.queryUsageOverview.mock.calls.at(-1)?.[1].filter.endRfc3339).not.toBe(prevEnd))
    expect(rpc.queryUsageSessions).toHaveBeenCalledTimes(2)
    await waitFor(() => expect(rpc.queryUsageSessionTurns).toHaveBeenCalledOnce())
    expect(rpc.refreshUsageQuotas).toHaveBeenCalledTimes(2)
    expect(rpc.refreshUsageQuotas.mock.calls[0]?.[1]).toEqual({ providers: [AgentProvider.CODEX], force: true, scanHistory: true })
    await waitFor(() => expect(refresh).not.toBeDisabled())
    fireEvent.click(screen.getByRole('radio', { name: 'Limits' }))
    expect(screen.queryByTestId('usage-filter-model')).toBeNull()
    expect(screen.queryByTestId('usage-scope-toggle')).toBeNull()
    fireEvent.click(refresh)
    expect(rpc.refreshUsageQuotas.mock.calls.at(-1)?.[1]).toEqual({ providers: [AgentProvider.CODEX], force: true })
    await waitFor(() => expect(refresh).not.toBeDisabled())
  })

  it('triggers a cached on-demand quota refresh when opened and skips offline workers', async () => {
    const { rpc, store, workers } = setupHarness()

    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-1"
        visible
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    await waitFor(() => {
      expect(rpc.refreshUsageQuotas).toHaveBeenCalledTimes(2)
    })
    const refreshedWorkers = rpc.refreshUsageQuotas.mock.calls.map(c => c[0]).sort()
    expect(refreshedWorkers).toEqual(['w-devbox', 'w-imac'])
    for (const call of rpc.refreshUsageQuotas.mock.calls) {
      expect(call[1]).toEqual({ providers: [], force: false })
    }
  })

  it('does not trigger quota refresh while hidden', () => {
    const { rpc, store, workers } = setupHarness()

    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-hidden"
        visible={false}
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    expect(rpc.refreshUsageQuotas).not.toHaveBeenCalled()
  })

  it('validates overflowing price rates, uses single Plan quota tag and Title Case Set Price, renders aggregate Est. cost bars, retries failed session turns, and preserves consent checkboxes', async () => {
    const { rpc, store, workers } = setupHarness()
    rpc.queryUsageSessionTurns.mockRejectedValueOnce(new Error('transient worker error'))

    const { container } = render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-reg"
        visible
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    await waitFor(() => {
      expect(screen.getByTestId('usage-breakdown-model')).toBeTruthy()
    })

    // HANDOFF-14 & CONVENTIONS-2: Unpriced model renders a single "Plan quota" badge and Title Case "Set Price".
    const setPriceBtn = screen.getByTestId('usage-set-price-GLM-5.3-Flash')
    expect(setPriceBtn.textContent?.trim()).toBe('Set Price')
    const unpricedRow = setPriceBtn.closest('tr')
    expect((unpricedRow?.textContent?.match(/Plan quota/g) ?? [])).toHaveLength(1)

    // TRAPS-2: Overflowing rate shows validation error instead of throwing BigInt(Infinity).
    fireEvent.click(setPriceBtn)
    const rateInput = await screen.findByTestId<HTMLInputElement>('usage-override-input-rate')
    fireEvent.input(rateInput, {
      target: { value: '1e308' },
    })
    fireEvent.click(screen.getByTestId('usage-override-save-btn'))
    await waitFor(() => {
      expect(screen.getByTestId('usage-price-override-dialog').textContent).toContain('maximum supported rate')
    })
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))

    // SCAN-33: Est. Cost mode renders truthful aggregate cost bars without token-category legend chips.
    fireEvent.click(screen.getByRole('radio', { name: 'Est. cost' }))
    await waitFor(() => {
      expect(container.querySelector('g.ts-chart__bar-y path[data-ts-key*="cost"]')).toBeTruthy()
      expect(container.querySelector('[data-series="cacheRead"]')).toBeNull()
    })

    // SCAN-31: Failed session turn fetch renders a Retry button that succeeds on retry.
    fireEvent.click(screen.getByRole('radio', { name: 'Sessions' }))
    const sessionToggle = await screen.findByTestId('usage-session-toggle-sess-root-1')
    fireEvent.click(sessionToggle)
    const retryBtn = await screen.findByTestId('usage-session-retry-sess-root-1')
    fireEvent.click(retryBtn)
    await waitFor(() => {
      expect(rpc.queryUsageSessionTurns).toHaveBeenCalledTimes(2)
      expect(screen.getByTestId('usage-session-turns-sess-root-1').textContent).toContain('Turn #1 (Root)')
    })
  })

  it('preserves unchecked consent providers when pendingWorkers updates', async () => {
    const [pending, setPending] = createSignal([
      {
        workerId: 'w-1',
        workerName: 'imac',
        providers: [AgentProvider.CLAUDE_CODE, AgentProvider.CODEX],
      },
    ])
    const onApply = vi.fn(async () => {})
    render(() => (
      <UsageScanConsentBanner
        pendingWorkers={pending()}
        onApplyConsent={onApply}
      />
    ))

    fireEvent.click(screen.getByTestId('usage-consent-choose'))
    const checkboxes = await screen.findAllByRole<HTMLInputElement>('checkbox')
    expect(checkboxes).toHaveLength(2)
    expect(checkboxes[0]?.checked).toBe(true)
    fireEvent.click(checkboxes[0]!)
    expect(checkboxes[0]?.checked).toBe(false)

    // Updating pendingWorkers (adding a second worker) must preserve the unchecked provider.
    setPending([
      {
        workerId: 'w-1',
        workerName: 'imac',
        providers: [AgentProvider.CLAUDE_CODE, AgentProvider.CODEX],
      },
      {
        workerId: 'w-2',
        workerName: 'devbox',
        providers: [AgentProvider.CLAUDE_CODE, AgentProvider.CODEX, AgentProvider.ZCODE],
      },
    ])
    const updatedCheckboxes = await screen.findAllByRole<HTMLInputElement>('checkbox')
    expect(updatedCheckboxes).toHaveLength(3)
    expect(updatedCheckboxes[0]?.checked).toBe(false)
    expect(updatedCheckboxes[1]?.checked).toBe(true)
    expect(updatedCheckboxes[2]?.checked).toBe(true)
  })

  it('uses canonical account filters, explicit unassigned workspace flag, and Worker-computed or hidden burning-tab context percent', async () => {
    const { rpc, store, workers } = setupHarness()
    const overview = makeFixtureOverview()
    overview.accounts.push(create(UsageAccountSchema, {
      id: 'acc-zcode',
      agentProvider: AgentProvider.ZCODE,
      identityKey: 'zcode:home',
      displayLabel: 'Home',
    }))
    overview.buckets[1]!.workspaceHint = ''
    overview.buckets[1]!.workingDir = ''
    rpc.queryUsageOverview.mockImplementation(async workerId =>
      workerId === 'w-imac' ? overview : create(QueryUsageOverviewResponseSchema))
    store.applyLiveActivity('w-imac', create(UsageLiveActivityLevelSchema, {
      burningTabs: [
        create(UsageBurningTabSchema, {
          agentId: 'agent-claude-ctx',
          title: 'Claude Buffer Tab',
          agentProvider: AgentProvider.CLAUDE_CODE,
          tokensPerMin: 50_000n,
          contextTokens: 100_000n,
          contextWindow: 200_000n,
          contextPercent: 59.88,
          cacheHitPercent: 80,
          sessionWindowTokens: 100_000n,
          activeTurn: true,
        }),
        create(UsageBurningTabSchema, {
          agentId: 'agent-qoder-ctx',
          title: 'Reported Percent Tab',
          agentProvider: AgentProvider.QODER,
          tokensPerMin: 20_000n,
          contextTokens: 12_040n,
          contextPercent: 9.375,
          cacheHitPercent: 0,
          sessionWindowTokens: 12_040n,
          activeTurn: true,
        }),
        create(UsageBurningTabSchema, {
          agentId: 'agent-unknown-ctx',
          title: 'Unknown Window Tab',
          agentProvider: AgentProvider.CODEX,
          tokensPerMin: 10_000n,
          cacheHitPercent: 0,
          sessionWindowTokens: 10_000n,
          activeTurn: true,
        }),
      ],
      scheduledRetries: [],
    }))

    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-altitude"
        visible
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    await waitFor(() => {
      expect(screen.getByTestId('usage-hero-value').textContent).toBe('70.0M')
    })

    // ALTITUDE-3: Selecting an account sends canonical (agentProvider, identityKey) rather than local accountIds.
    const accountTrigger = screen.getByTestId('usage-filter-account')
    fireEvent.click(accountTrigger)
    const claudeAcctOption = await screen.findByRole('menuitemcheckbox', { name: /Claude Code · Work/, hidden: true })
    fireEvent.click(claudeAcctOption)
    await waitFor(() => {
      const lastCall = rpc.queryUsageOverview.mock.calls.at(-1)
      expect(lastCall?.[1]?.filter?.accounts).toEqual([
        { agentProvider: AgentProvider.CLAUDE_CODE, identityKey: 'claude-work-key' },
      ])
    })

    fireEvent.click(screen.getByRole('menuitemcheckbox', { name: /ZCode · Home/, hidden: true }))
    fireEvent.click(screen.getByTestId('usage-filter-workspace'))
    fireEvent.click(screen.getByRole('menuitemcheckbox', { name: /Unassigned/, hidden: true }))
    fireEvent.click(screen.getByRole('menuitemcheckbox', { name: /leapmux\/leapmux/, hidden: true }))
    expect(rpc.queryUsageOverview.mock.calls.at(-1)?.[1].filter).toMatchObject({
      accounts: [
        { agentProvider: AgentProvider.CLAUDE_CODE, identityKey: 'claude-work-key' },
        { agentProvider: AgentProvider.ZCODE, identityKey: 'zcode:home' },
      ],
      workspaceHints: ['leapmux/leapmux'],
      includeUnassignedWorkspace: true,
    })

    // ALTITUDE-6: Limits pane takes the percent that the Worker computed from the compaction threshold (100k / 167k),
    // prefers a reported percent to a share of the default window (12,040 / 200k = 6%),
    // and omits Context altogether when no context tokens or percent exist.
    fireEvent.click(screen.getByRole('radio', { name: 'Limits' }))
    await waitFor(() => {
      expect(screen.getByTestId('usage-burning-row-agent-claude-ctx').textContent).toContain('Context 60%')
      expect(screen.getByTestId('usage-burning-row-agent-qoder-ctx').textContent).toContain('Context 9%')
      expect(screen.getByTestId('usage-burning-row-agent-unknown-ctx').textContent).not.toContain('Context')
    })
  })

  it('surfaces overage token share in Overview, inline credit balance & unlimited status in Limits, and overage badges in Sessions', async () => {
    const { rpc, store, workers } = setupHarness()
    const baseOverview = makeFixtureOverview('imac')
    baseOverview.buckets[0]!.overageTokens = 15_000_000n
    rpc.queryUsageOverview.mockResolvedValue(baseOverview)
    rpc.queryUsageSessions.mockResolvedValue(create(QueryUsageSessionsResponseSchema, {
      sessions: [
        create(UsageSessionSummarySchema, {
          agentSessionId: 'sess-overage-1',
          agentId: 'ag-codex-1',
          agentProvider: AgentProvider.CODEX,
          sourceOrigin: UsageSourceOrigin.LEAPMUX_LIVE,
          title: 'Codex overage run',
          primaryModelId: 'gpt-5.4-codex',
          isLiveTab: true,
          turnCount: 2n,
          tokens: create(UsageTokenBucketsSchema, {
            uncachedInputTokens: 20_000n,
            nonReasoningOutputTokens: 5_000n,
          }),
          overageTokens: 15_000n,
          costUsdMicros: 500_000n,
          costSource: UsageCostSource.CATALOG_ESTIMATE,
          firstOccurredAt: '2026-12-21T11:00:00Z',
          lastOccurredAt: '2026-12-21T11:30:00Z',
        }),
      ],
    }))
    rpc.queryUsageSessionTurns.mockResolvedValue(create(QueryUsageSessionTurnsResponseSchema, {
      turns: [
        create(UsageTurnEventSchema, {
          id: 'turn-ov-1',
          agentProvider: AgentProvider.CODEX,
          agentSessionId: 'sess-overage-1',
          modelId: 'gpt-5.4-codex',
          occurredAt: '2026-12-21T11:10:00Z',
          tokens: create(UsageTokenBucketsSchema, {
            uncachedInputTokens: 12_000n,
            nonReasoningOutputTokens: 3_000n,
          }),
          isOverage: true,
        }),
      ],
    }))

    store.applyQuotaState('w-imac', create(UsageQuotaStateLevelSchema, {
      accounts: [
        create(UsageAccountSchema, {
          id: 'acc-codex',
          agentProvider: AgentProvider.CODEX,
          identityKey: 'codex-pro-key',
          displayLabel: 'Pro',
          planTier: 'Plus',
          updatedAt: '2026-12-21T11:58:00Z',
        }),
        create(UsageAccountSchema, {
          id: 'acc-copilot',
          agentProvider: AgentProvider.GITHUB_COPILOT,
          identityKey: 'copilot-ent-key',
          displayLabel: 'Enterprise',
          updatedAt: '2026-12-21T11:58:00Z',
        }),
      ],
      snapshots: [
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CODEX,
          accountId: 'acc-codex',
          bucketKey: 'primary:seven_day',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          label: '7d',
          utilization: 1.0,
          status: UsageQuotaStatus.EXCEEDED,
          isUsingOverage: true,
          resetsAt: '2026-12-24T12:00:00Z',
          windowDurationSecs: 604800n,
          observedAt: '2026-12-21T11:59:00Z',
          sourceProvenance: UsageQuotaProvenance.PASSIVE_STREAM,
        }),
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CODEX,
          accountId: 'acc-codex',
          bucketKey: 'primary:credits',
          primitiveKind: UsageQuotaPrimitive.CREDIT_BALANCE,
          label: 'Codex Credits',
          amountRemainingMicros: 18_500_000n,
          amountCurrency: 'USD',
          status: UsageQuotaStatus.ALLOWED,
          isUsingOverage: true,
          observedAt: '2026-12-21T11:59:00Z',
          sourceProvenance: UsageQuotaProvenance.PASSIVE_STREAM,
        }),
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.GITHUB_COPILOT,
          accountId: 'acc-copilot',
          bucketKey: 'chat',
          primitiveKind: UsageQuotaPrimitive.CREDIT_BALANCE,
          label: 'Chat',
          isUnlimited: true,
          status: UsageQuotaStatus.ALLOWED,
          observedAt: '2026-12-21T11:59:00Z',
          sourceProvenance: UsageQuotaProvenance.PASSIVE_STREAM,
        }),
      ],
    }))

    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-overage"
        visible
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    // Overview shows live-session overage token share (15M per online Worker = 30.0M total) and active overage on the tightest limit card.
    const overageNote = await screen.findByTestId('usage-overview-overage')
    expect(overageNote.textContent).toContain('30.0M')
    expect(overageNote.textContent).toContain('21.4%')
    expect(overageNote.textContent).toContain('Overage')

    // Redundant provider prefix ("Codex Credits" under "Codex") is stripped cleanly on Overview & Limits cards.
    const tightestStrip = screen.getByTestId('usage-tightest-limits-strip')
    expect(tightestStrip.textContent).not.toContain('Codex · Codex')
    expect(tightestStrip.textContent).toContain('Credits')
    expect(screen.getByTestId('usage-tightest-limits-strip').textContent).toContain('Overage active')

    // Limits shows Codex balance inline on the account card, Overage active on the balance-only card, and Unlimited for Copilot.
    fireEvent.click(screen.getByRole('radio', { name: 'Limits' }))
    const inlineBal = await screen.findByTestId('usage-account-balance-primary:credits')
    expect(inlineBal.textContent).toContain('$18.50 remaining')
    expect(inlineBal.textContent).toContain('Overage active')

    const creditCard = screen.getByTestId('usage-credit-card-primary:credits')
    expect(creditCard.textContent).toContain('$18.50 remaining')
    expect(creditCard.textContent).toContain('Overage active')

    const unlimitedCard = screen.getByTestId('usage-credit-card-chat')
    expect(unlimitedCard.textContent).toContain('Unlimited')

    // Sessions shows session-level overage tokens and turn-level Overage badge.
    fireEvent.click(screen.getByRole('radio', { name: 'Sessions' }))
    const sessOverage = await screen.findByTestId('usage-session-overage-sess-overage-1')
    expect(sessOverage.textContent).toContain('15.0K overage')

    fireEvent.click(screen.getByTestId('usage-session-toggle-sess-overage-1'))
    const turnOverage = await screen.findByTestId('usage-turn-overage-turn-ov-1')
    expect(turnOverage.textContent).toContain('Overage')
  })

  it('labels an unlinked account in a pooled provider bar as Default rather than a numeric provider ID', async () => {
    const { store, workers } = setupHarness()
    store.applyQuotaState('w-imac', create(UsageQuotaStateLevelSchema, {
      accounts: [
        create(UsageAccountSchema, {
          id: 'acc-codex-pro',
          agentProvider: AgentProvider.CODEX,
          identityKey: 'codex-pro-key',
          displayLabel: 'Pro',
          updatedAt: '2026-12-21T11:58:00Z',
        }),
      ],
      snapshots: [
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CODEX,
          accountId: 'acc-codex-pro',
          bucketKey: 'primary:five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          label: '5h',
          utilization: 0.4,
          status: UsageQuotaStatus.ALLOWED,
          observedAt: '2026-12-21T11:59:00Z',
        }),
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CODEX,
          accountId: '',
          bucketKey: 'primary:five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          label: '5h',
          utilization: 0.8,
          status: UsageQuotaStatus.ALLOWED_WARNING,
          observedAt: '2026-12-21T11:59:00Z',
        }),
      ],
    }))

    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-pool-fallback"
        visible
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    fireEvent.click(await screen.findByRole('radio', { name: 'Limits' }))
    const pooled = await screen.findByTestId('usage-pooled-providers')
    expect(pooled.textContent).toContain('Default 80%')
    expect(pooled.textContent).toContain('Pro 40%')
    expect(pooled.textContent).not.toContain('2: 80%')
  })

  it('reveals tooltips on clipped Usage labels via ClippedText and respects PII redaction on session subtitles', async () => {
    const { store, workers } = setupHarness()
    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-tab-clipped"
        visible
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    await waitFor(() => {
      expect(screen.getByTestId('usage-hero-value').textContent).toBe('70.0M')
    })
    const miniCards = await screen.findAllByTestId('usage-limit-mini-card')
    const miniTitle = miniCards[0]!.querySelector<HTMLElement>(`.${clippedText}`)!
    expect(miniTitle).toBeTruthy()

    vi.useFakeTimers()
    try {
      stubFitting(miniTitle)
      expect(hoverForTooltip(miniTitle)).toBeNull()

      stubClipped(miniTitle)
      expect(hoverForTooltip(miniTitle)?.textContent).toContain('Claude Code')
    }
    finally {
      vi.useRealTimers()
    }

    // Switch to Sessions and enable Redact PII: clipped subtitle tooltip must not leak workspace path.
    fireEvent.click(screen.getByRole('radio', { name: 'Sessions' }))
    const sessionCard = await screen.findByTestId('usage-session-card-sess-root-1')
    fireEvent.click(screen.getByTestId('usage-redact-toggle'))

    await waitFor(() => {
      expect(sessionCard.textContent).toContain('[redacted]')
    })
    const subLine = sessionCard.querySelector<HTMLElement>(`.${clippedText}`)!
    expect(subLine).toBeTruthy()

    vi.useFakeTimers()
    try {
      stubClipped(subLine)
      const tip = hoverForTooltip(subLine)
      expect(tip?.textContent).toContain('[redacted]')
      expect(tip?.textContent).not.toContain('leapmux/leapmux')
    }
    finally {
      vi.useRealTimers()
    }
  })

  it('captures and restores usage mode locally without re-emitting onModeChange, and emits onModeChange on pill and limit mini-card clicks', async () => {
    const { store, workers } = setupHarness()
    let handle: import('~/stores/navigationHistory.types').UsageHistoryHandle | undefined
    const departingOnModeChange: Array<{ departing: string | undefined, next: string }> = []
    const onModeChange = vi.fn((next: string) => {
      departingOnModeChange.push({ departing: handle?.capture()?.mode, next })
    })

    render(withPreferences(() => (
      <UsageTabView
        tabId="usage-1"
        visible={true}
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
        onModeChange={onModeChange}
        onRegisterHistoryHandle={(h) => { handle = h }}
      />
    )))

    expect(handle?.capture()).toEqual({ kind: 'usage', mode: 'overview' })

    // Wait for initial overview/quota hydration to settle before clicking a limit mini-card.
    await waitFor(() => {
      expect(screen.getByTestId('usage-hero-value').textContent).toBe('70.0M')
    })

    // Clicking a limit mini-card in overview exercises onJumpToLimits -> onModeChange('limits').
    const miniCards = await screen.findAllByTestId('usage-limit-mini-card')
    fireEvent.click(miniCards[0]!)
    expect(onModeChange).toHaveBeenCalledExactlyOnceWith('limits')
    expect(departingOnModeChange.at(-1)).toEqual({ departing: 'overview', next: 'limits' })
    expect(handle?.capture()).toEqual({ kind: 'usage', mode: 'limits' })

    // Clicking a mode pill also emits onModeChange before mutating mode so departing capture sees the previous mode.
    onModeChange.mockClear()
    fireEvent.click(screen.getByRole('radio', { name: 'Overview' }))
    expect(onModeChange).toHaveBeenCalledExactlyOnceWith('overview')
    expect(departingOnModeChange.at(-1)).toEqual({ departing: 'limits', next: 'overview' })
    expect(handle?.capture()).toEqual({ kind: 'usage', mode: 'overview' })

    onModeChange.mockClear()
    handle?.restore({ kind: 'usage', mode: 'sessions' })
    expect(onModeChange).not.toHaveBeenCalled()
    expect(handle?.capture()).toEqual({ kind: 'usage', mode: 'sessions' })
    expect(screen.getByRole('radio', { name: 'Sessions' })).toHaveAttribute('aria-checked', 'true')
  })
})

describe('UsageQuotaMeter', () => {
  it('renders full and compact variants with pace ticks and stale dimming', () => {
    render(() => (
      <div>
        <UsageQuotaMeter
          variant="full"
          label="5-Hour Window"
          valueText="87%"
          utilization={0.87}
          paceTick={0.62}
          status={UsageQuotaStatus.ALLOWED_WARNING}
          subLeft="Runs out in ~34m"
          subRight="Resets in 1h 52m"
          data-testid="meter-full"
        />
        <UsageQuotaMeter
          variant="compact"
          utilization={0.42}
          stale
          staleTooltip="Cached 20m ago"
          data-testid="meter-stale"
        />
      </div>
    ))

    const full = screen.getByTestId('meter-full')
    expect(full.textContent).toContain('5-Hour Window')
    expect(full.textContent).toContain('87%')
    expect(full.querySelector('[data-testid="usage-pace-tick"]')).toBeTruthy()
    expect(full.querySelector('[role="progressbar"]')?.getAttribute('data-tone')).toBe('danger')

    const stale = screen.getByTestId('meter-stale')
    const staleBar = stale.querySelector('[role="progressbar"]')
    expect(staleBar?.getAttribute('data-tone')).toBe('stale')
    expect(staleBar?.getAttribute('data-stale')).toBe('true')
  })
})
