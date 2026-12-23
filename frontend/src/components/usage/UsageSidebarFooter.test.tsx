import type { SidebarSectionDef } from '~/components/shell/CollapsibleSidebar'
import type { UsageStore, UsageStoreDeps, UsageWorkerTarget } from '~/stores/usage.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import ChartColumn from 'lucide-solid/icons/chart-column'
import { createSignal } from 'solid-js'
import { describe, expect, it, vi } from 'vitest'
import { SidebarRail } from '~/components/shell/SidebarRail'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  RefreshUsageQuotasResponseSchema,
  UsageAccountSchema,
  UsageBurningTabSchema,
  UsageLiveActivityLevelSchema,
  UsageQuotaPrimitive,
  UsageQuotaProvenance,
  UsageQuotaSnapshotSchema,
  UsageQuotaStateLevelSchema,
  UsageQuotaStatus,
  UsageScheduledRetrySchema,
} from '~/generated/proto/leapmux/v1/usage_pb'
import { createUsageStore } from '~/stores/usage.store'
import { clippedText } from '~/styles/shared.css'
import { hoverForTooltip, stubClipped, stubFitting } from '~/test-support/clipStub'
import { useTestStorage } from '~/test-support/persistentStorage'
import { withPreferences } from '~/test-support/preferencesProvider'
import { UsageSidebarFooter, UsageSidebarRailTrigger } from './UsageSidebarFooter'

useTestStorage()

const FIXED_NOW = new Date('2026-12-21T12:00:00.000Z')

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

function makeStore(rpc = makeMockRpc()): UsageStore {
  return createUsageStore({
    rpc: rpc as unknown as UsageStoreDeps['rpc'],
    getWorkerName: id => (id === 'w-1'
      ? 'imac'
      : id === 'w-2'
        ? 'devbox'
        : id),
    now: () => FIXED_NOW,
  })
}

function seedQuotas(store: UsageStore, opts?: { claudeUtil?: number, codexUtil?: number, zcodeUtil?: number }) {
  const claudeUtil = opts?.claudeUtil ?? 0.87
  const zcodeUtil = opts?.zcodeUtil ?? 0.79
  const codexUtil = opts?.codexUtil ?? 0.42

  store.applyQuotaState('w-1', create(UsageQuotaStateLevelSchema, {
    accounts: [
      create(UsageAccountSchema, {
        id: 'acct-claude',
        agentProvider: AgentProvider.CLAUDE_CODE,
        identityKey: 'claude-work',
        displayLabel: 'Work',
        planTier: 'Max 20x',
      }),
      create(UsageAccountSchema, {
        id: 'acct-zcode',
        agentProvider: AgentProvider.ZCODE,
        identityKey: 'zcode-pro',
        displayLabel: 'Coding Plan',
        planTier: 'Pro',
      }),
      create(UsageAccountSchema, {
        id: 'acct-codex',
        agentProvider: AgentProvider.CODEX,
        identityKey: 'codex-pro',
        displayLabel: 'Pro',
        planTier: 'ChatGPT Pro',
      }),
      create(UsageAccountSchema, {
        id: 'acct-copilot',
        agentProvider: AgentProvider.GITHUB_COPILOT,
        identityKey: 'copilot-ent',
        displayLabel: 'Enterprise',
      }),
    ],
    snapshots: [
      create(UsageQuotaSnapshotSchema, {
        agentProvider: AgentProvider.CLAUDE_CODE,
        accountId: 'acct-claude',
        bucketKey: 'five_hour',
        primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
        label: '5-Hour Window',
        utilization: claudeUtil,
        status: claudeUtil >= 0.85
          ? UsageQuotaStatus.ALLOWED_WARNING
          : UsageQuotaStatus.ALLOWED,
        resetsAt: '2026-12-21T13:52:00.000Z',
        windowDurationSecs: 18000n,
        observedAt: '2026-12-21T11:59:30.000Z',
        sourceProvenance: UsageQuotaProvenance.PASSIVE_STREAM,
      }),
      create(UsageQuotaSnapshotSchema, {
        agentProvider: AgentProvider.ZCODE,
        accountId: 'acct-zcode',
        bucketKey: 'five_hour',
        primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
        label: '5-Hour Window',
        utilization: zcodeUtil,
        status: UsageQuotaStatus.ALLOWED_WARNING,
        resetsAt: '2026-12-21T13:27:00.000Z',
        windowDurationSecs: 18000n,
        observedAt: '2026-12-21T11:59:00.000Z',
        sourceProvenance: UsageQuotaProvenance.ACTIVE_HTTP,
      }),
      create(UsageQuotaSnapshotSchema, {
        agentProvider: AgentProvider.CODEX,
        accountId: 'acct-codex',
        bucketKey: 'weekly',
        primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
        label: 'Weekly Window',
        utilization: codexUtil,
        status: UsageQuotaStatus.ALLOWED,
        resetsAt: '2026-12-24T09:00:00.000Z',
        windowDurationSecs: 604800n,
        observedAt: '2026-12-21T11:58:00.000Z',
        sourceProvenance: UsageQuotaProvenance.ACTIVE_RPC,
      }),
      create(UsageQuotaSnapshotSchema, {
        agentProvider: AgentProvider.GITHUB_COPILOT,
        accountId: 'acct-copilot',
        bucketKey: 'ai_credits',
        primitiveKind: UsageQuotaPrimitive.CREDIT_BALANCE,
        label: 'AI Credits',
        amountUsedMicros: 740_000_000n,
        amountLimitMicros: 1_500_000_000n,
        amountCurrency: 'AIC',
        status: UsageQuotaStatus.ALLOWED,
        resetsOn: 'Jan 1',
        observedAt: '2026-12-21T11:58:00.000Z',
        sourceProvenance: UsageQuotaProvenance.ACTIVE_RPC,
      }),
    ],
  }))
}

describe('UsageSidebarFooter', () => {
  it('renders tightest-first meters, pace ticks, and urgency hint in expanded footer', () => {
    const store = makeStore()
    seedQuotas(store)
    const workers: UsageWorkerTarget[] = [
      { id: 'w-1', name: 'imac', online: true },
    ]

    const { container } = render(withPreferences(() => (
      <UsageSidebarFooter
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
        onOpenUsageTab={vi.fn()}
      />
    )))

    const rows = container.querySelectorAll('[data-testid^="usage-strip-row-"]')
    expect(rows).toHaveLength(3)
    expect(rows[0]!.textContent).toContain('Claude')
    expect(rows[0]!.textContent).toContain('87%')
    expect(rows[1]!.textContent).toContain('ZCode')
    expect(rows[1]!.textContent).toContain('79%')
    expect(rows[2]!.textContent).toContain('Codex')
    expect(rows[2]!.textContent).toContain('42%')

    expect(container.querySelectorAll('[data-testid="usage-pace-tick"]').length).toBeGreaterThanOrEqual(3)
    expect(screen.getByTestId('usage-strip-urgency').textContent).toContain('Claude Work')
    expect(screen.getByTestId('usage-strip-urgency').textContent).toContain('left')
  })

  it('opens frosted popover, lists live operations and balances, refreshes, and opens Usage tab in limits mode', async () => {
    const rpc = makeMockRpc()
    const store = makeStore(rpc)
    seedQuotas(store)
    rpc.refreshUsageQuotas.mockImplementation(async (workerId: string) => {
      const existing = store.quotaByWorker[workerId]
      return create(RefreshUsageQuotasResponseSchema, {
        snapshots: [
          ...(existing?.snapshots ?? []),
        ],
        accounts: [
          ...(existing?.accounts ?? []),
        ],
        providerStatuses: [],
      })
    })
    store.applyLiveActivity('w-1', create(UsageLiveActivityLevelSchema, {
      burningTabs: [
        create(UsageBurningTabSchema, {
          agentId: 'agent-hot',
          agentProvider: AgentProvider.CLAUDE_CODE,
          title: 'Refactor DB Pool',
          tokensPerMin: 142_000n,
          activeTurn: true,
        }),
      ],
      scheduledRetries: [
        create(UsageScheduledRetrySchema, {
          agentId: 'agent-wait',
          inputId: 'inp-1',
          agentProvider: AgentProvider.ZCODE,
          title: 'Docs Verify',
          scheduledAt: '2026-12-21T13:27:00.000Z',
        }),
      ],
    }))

    const onOpenUsageTab = vi.fn()
    const onFocusTab = vi.fn()
    const workers: UsageWorkerTarget[] = [
      { id: 'w-1', name: 'imac', online: true },
    ]

    render(withPreferences(() => (
      <UsageSidebarFooter
        workers={workers}
        store={store}
        now={() => FIXED_NOW}
        onOpenUsageTab={onOpenUsageTab}
        onFocusTab={onFocusTab}
      />
    )))

    const trigger = screen.getByTestId('usage-sidebar-strip-trigger')
    fireEvent.click(trigger)

    const popover = screen.getByTestId('usage-quick-popover')
    expect(popover.matches(':popover-open')).toBe(true)
    expect(screen.getByTestId('usage-popover-balances').textContent).toContain('740/1,500 AIC')
    expect(screen.getByTestId('usage-popover-burning').textContent).toContain('Refactor DB Pool')
    expect(screen.getByTestId('usage-popover-retries').textContent).toContain('Docs Verify')

    // Opening the popover automatically triggers a cached (force: false) quota refresh.
    await waitFor(() => {
      expect(rpc.refreshUsageQuotas).toHaveBeenCalledTimes(1)
      expect(rpc.refreshUsageQuotas).toHaveBeenCalledWith('w-1', { providers: [], force: false }, undefined)
    })

    // Live reactive quota update while popover is open must NOT close or unmount it.
    seedQuotas(store, { claudeUtil: 0.91 })
    await waitFor(() => {
      expect(popover.textContent).toContain('91%')
    })
    expect(popover.matches(':popover-open')).toBe(true)

    // Manual Refresh button triggers store.refreshQuotas again.
    rpc.refreshUsageQuotas.mockClear()
    fireEvent.click(screen.getByTestId('usage-popover-refresh'))
    await waitFor(() => {
      expect(rpc.refreshUsageQuotas).toHaveBeenCalledTimes(1)
      expect(rpc.refreshUsageQuotas).toHaveBeenCalledWith('w-1', { providers: [], force: false }, undefined)
    })

    // Open Usage Tab invokes callback with 'limits' mode
    const openBtn = screen.getByTestId('usage-popover-open-tab')
    expect(openBtn).not.toBeDisabled()
    fireEvent.click(openBtn)
    expect(onOpenUsageTab).toHaveBeenCalledWith('limits')
  })

  it('keeps popover open across reactive quota and section rebuilds in collapsed SidebarRail mode', async () => {
    const store = makeStore()
    seedQuotas(store, { claudeUtil: 0.87 })
    const [workers, setWorkers] = createSignal<UsageWorkerTarget[]>([
      { id: 'w-1', name: 'imac', online: true },
    ])
    const [tick, setTick] = createSignal(0)
    const onOpenUsageTab = vi.fn()

    const buildSections = (): SidebarSectionDef[] => {
      void tick()
      return [
        {
          id: 'usage',
          title: 'Usage',
          railIcon: ChartColumn,
          defaultOpen: true,
          collapsible: true,
          draggable: true,
          content: () => null,
          railElement: () => (
            <UsageSidebarRailTrigger
              workers={workers()}
              store={store}
              now={() => FIXED_NOW}
              onOpenUsageTab={onOpenUsageTab}
            />
          ),
        },
      ]
    }

    render(withPreferences(() => (
      <SidebarRail
        sections={buildSections()}
        side="left"
        onExpand={vi.fn()}
        onExpandSection={vi.fn()}
      />
    )))

    const railBtn = screen.getByTestId('usage-sidebar-rail-trigger')
    expect(railBtn.textContent).toContain('87%')

    fireEvent.click(railBtn)
    const popover = screen.getByTestId('usage-rail-quick-popover')
    expect(popover.matches(':popover-open')).toBe(true)

    // Mutate BOTH reactive quota state AND rebuild the sections array as LeftSidebar does.
    seedQuotas(store, { claudeUtil: 0.93 })
    setWorkers([
      { id: 'w-1', name: 'imac', online: true },
    ])
    setTick(t => t + 1)

    await waitFor(() => {
      expect(railBtn.textContent).toContain('93%')
      expect(popover.textContent).toContain('93%')
    })
    // Same DOM element stays mounted and popover remains open.
    expect(screen.getByTestId('usage-rail-quick-popover')).toBe(popover)
    expect(popover.matches(':popover-open')).toBe(true)
  })

  it('disables Open Usage Tab when all Workers are offline and no Usage tab exists while showing cached summary', () => {
    const rpc = makeMockRpc()
    const store = makeStore(rpc)
    seedQuotas(store, { claudeUtil: 0.72 })
    store.markWorkerOffline('w-1')

    const onOpenUsageTab = vi.fn()
    const workers: UsageWorkerTarget[] = [
      { id: 'w-1', name: 'imac', online: false },
    ]

    render(withPreferences(() => (
      <UsageSidebarFooter
        workers={workers}
        hasExistingUsageTab={false}
        store={store}
        now={() => FIXED_NOW}
        onOpenUsageTab={onOpenUsageTab}
      />
    )))

    fireEvent.click(screen.getByTestId('usage-sidebar-strip-trigger'))

    const offlineSummary = screen.getByTestId('usage-popover-offline-summary')
    expect(offlineSummary.textContent).toContain('1 Worker offline (imac)')
    expect(offlineSummary.textContent).toContain('cached offline summary')
    expect(rpc.refreshUsageQuotas).not.toHaveBeenCalled()

    const openBtn = screen.getByTestId('usage-popover-open-tab')
    expect(openBtn).toBeDisabled()
    fireEvent.click(openBtn)
    expect(onOpenUsageTab).not.toHaveBeenCalled()
  })

  it('keeps Open Usage Tab enabled when all Workers are offline if a Usage tab is already open', () => {
    const store = makeStore()
    seedQuotas(store)
    store.markWorkerOffline('w-1')

    const onOpenUsageTab = vi.fn()
    const workers: UsageWorkerTarget[] = [
      { id: 'w-1', name: 'imac', online: false },
    ]

    render(withPreferences(() => (
      <UsageSidebarFooter
        workers={workers}
        hasExistingUsageTab
        store={store}
        now={() => FIXED_NOW}
        onOpenUsageTab={onOpenUsageTab}
      />
    )))

    fireEvent.click(screen.getByTestId('usage-sidebar-strip-trigger'))
    const openBtn = screen.getByTestId('usage-popover-open-tab')
    expect(openBtn).not.toBeDisabled()
    fireEvent.click(openBtn)
    expect(onOpenUsageTab).toHaveBeenCalledWith('limits')
  })

  it('shows Overage tag and remaining or unlimited credit balances in the quick popover', () => {
    const store = makeStore()
    store.applyQuotaState('w-1', create(UsageQuotaStateLevelSchema, {
      accounts: [
        create(UsageAccountSchema, {
          id: 'acct-codex',
          agentProvider: AgentProvider.CODEX,
          identityKey: 'codex-pro',
          displayLabel: 'Pro',
          planTier: 'Plus',
        }),
      ],
      snapshots: [
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CODEX,
          accountId: 'acct-codex',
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
          accountId: 'acct-codex',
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
          agentProvider: AgentProvider.CLAUDE_CODE,
          accountId: 'acct-claude',
          bucketKey: 'extra_usage',
          primitiveKind: UsageQuotaPrimitive.CREDIT_BALANCE,
          label: 'Extra usage',
          amountUsedMicros: 12_500_000n,
          amountLimitMicros: 50_000_000n,
          amountCurrency: 'USD',
          status: UsageQuotaStatus.ALLOWED,
          observedAt: '2026-12-21T11:59:00Z',
          sourceProvenance: UsageQuotaProvenance.ACTIVE_RPC,
        }),
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.GITHUB_COPILOT,
          accountId: 'acct-copilot',
          bucketKey: 'ai_credits',
          primitiveKind: UsageQuotaPrimitive.CREDIT_BALANCE,
          label: 'AI Credits',
          amountUsedMicros: 145_000_000n,
          amountLimitMicros: 300_000_000n,
          amountCurrency: 'AIC',
          status: UsageQuotaStatus.ALLOWED,
          observedAt: '2026-12-21T11:59:00Z',
          sourceProvenance: UsageQuotaProvenance.PASSIVE_STREAM,
        }),
      ],
    }))

    render(withPreferences(() => (
      <UsageSidebarFooter
        workers={[
          { id: 'w-1', name: 'imac', online: true },
        ]}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    fireEvent.click(screen.getByTestId('usage-sidebar-strip-trigger'))
    const quotaRow = screen.getByTestId(`usage-popover-quota-${AgentProvider.CODEX}:codex-pro`)
    expect(quotaRow.textContent).toContain('Overage')
    expect(quotaRow.textContent).toContain('Overage active')
    const balances = screen.getByTestId('usage-popover-balances')
    expect(balances.textContent).toContain('Codex $18.50 remaining (overage)')
    expect(balances.textContent).toContain('Claude Code $12.50/$50.00')
    expect(balances.textContent).toContain('GitHub Copilot 145/300 AIC')
  })

  it('shows tooltips on clipped sidebar strip and popover labels via ClippedText', () => {
    const store = makeStore()
    store.applyQuotaState('w-1', create(UsageQuotaStateLevelSchema, {
      accounts: [
        create(UsageAccountSchema, {
          id: 'acct-1',
          agentProvider: AgentProvider.CLAUDE_CODE,
          identityKey: 'claude-long',
          displayLabel: 'enterprise-production-workspace',
          planTier: 'Max 20x',
        }),
      ],
      snapshots: [
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          accountId: 'acct-1',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          label: '5h',
          utilization: 0.92,
          status: UsageQuotaStatus.ALLOWED_WARNING,
          resetsAt: '2026-12-21T14:00:00Z',
          windowDurationSecs: 18000n,
          observedAt: '2026-12-21T11:59:00Z',
          sourceProvenance: UsageQuotaProvenance.PASSIVE_STREAM,
        }),
      ],
    }))

    render(withPreferences(() => (
      <UsageSidebarFooter
        workers={[
          { id: 'w-1', name: 'imac', online: true },
        ]}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    const urgency = screen.getByTestId('usage-strip-urgency')
    expect(urgency.className.split(/\s+/)).toContain(clippedText)
    expect(urgency.textContent).not.toMatch(/^Claude\b/)

    vi.useFakeTimers()
    try {
      stubFitting(urgency)
      expect(hoverForTooltip(urgency)).toBeNull()

      stubClipped(urgency)
      expect(hoverForTooltip(urgency)?.textContent).toContain('enterprise-production-workspace')
    }
    finally {
      vi.useRealTimers()
    }

    fireEvent.click(screen.getByTestId('usage-sidebar-strip-trigger'))
    const quotaRow = screen.getByTestId(`usage-popover-quota-${AgentProvider.CLAUDE_CODE}:claude-long`)
    const quotaNameClipped = quotaRow.querySelector<HTMLElement>(`.${clippedText}`)!
    expect(quotaNameClipped).toBeTruthy()

    vi.useFakeTimers()
    try {
      stubClipped(quotaNameClipped)
      expect(hoverForTooltip(quotaNameClipped)?.textContent).toBe('Claude Code · enterprise-production-workspace')
    }
    finally {
      vi.useRealTimers()
    }
  })
})
