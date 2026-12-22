import type { UsageStore } from '~/stores/usage.store'
import { create } from '@bufbuild/protobuf'
import { render, screen } from '@solidjs/testing-library'
import { describe, expect, it } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  UsageAccountSchema,
  UsageQuotaPrimitive,
  UsageQuotaProvenance,
  UsageQuotaSnapshotSchema,
  UsageQuotaStateLevelSchema,
  UsageQuotaStatus,
} from '~/generated/proto/leapmux/v1/usage_pb'
import { createUsageStore } from '~/stores/usage.store'
import { useTestStorage } from '~/test-support/persistentStorage'
import { withPreferences } from '~/test-support/preferencesProvider'
import { UsageLauncherBadge } from './UsageLauncherBadge'

useTestStorage()

const FIXED_NOW = new Date('2026-12-21T12:00:00.000Z')

function makeStore(): UsageStore {
  return createUsageStore({
    now: () => FIXED_NOW,
  })
}

describe('UsageLauncherBadge', () => {
  it('renders nothing when no quota exists for the provider', () => {
    const store = makeStore()
    const { container } = render(withPreferences(() => (
      <UsageLauncherBadge
        provider={AgentProvider.CLAUDE_CODE}
        store={store}
        now={() => FIXED_NOW}
      />
    )))
    expect(container.textContent).toBe('')
  })

  it('renders normal ALLOWED headroom badge and hides it when onlyWhenConstrained is true', () => {
    const store = makeStore()
    store.applyQuotaState('w-1', create(UsageQuotaStateLevelSchema, {
      accounts: [
        create(UsageAccountSchema, {
          id: 'acct-codex',
          agentProvider: AgentProvider.CODEX,
          identityKey: 'codex-pro',
        }),
      ],
      snapshots: [
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CODEX,
          accountId: 'acct-codex',
          bucketKey: 'weekly',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          label: 'Weekly Window',
          utilization: 0.42,
          status: UsageQuotaStatus.ALLOWED,
          resetsAt: '2026-12-24T09:00:00.000Z',
          windowDurationSecs: 604800n,
          observedAt: '2026-12-21T11:59:00.000Z',
          sourceProvenance: UsageQuotaProvenance.ACTIVE_RPC,
        }),
      ],
    }))

    render(withPreferences(() => (
      <>
        <UsageLauncherBadge
          provider={AgentProvider.CODEX}
          store={store}
          now={() => FIXED_NOW}
        />
        <UsageLauncherBadge
          provider={AgentProvider.CODEX}
          onlyWhenConstrained
          variant="chip"
          store={store}
          now={() => FIXED_NOW}
        />
      </>
    )))

    const badge = screen.getByTestId(`usage-launcher-badge-${AgentProvider.CODEX}`)
    expect(badge.textContent).toBe('42% wk')
    expect(badge.getAttribute('data-tone')).toBe('normal')
    expect(screen.queryByTestId('usage-launcher-context-chip')).toBeNull()
  })

  it('renders warning tone for ALLOWED_WARNING and shows chip when onlyWhenConstrained is true', () => {
    const store = makeStore()
    store.applyQuotaState('w-1', create(UsageQuotaStateLevelSchema, {
      accounts: [
        create(UsageAccountSchema, {
          id: 'acct-zcode',
          agentProvider: AgentProvider.ZCODE,
          identityKey: 'zcode-pro',
        }),
      ],
      snapshots: [
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.ZCODE,
          accountId: 'acct-zcode',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          label: '5-Hour Window',
          utilization: 0.79,
          status: UsageQuotaStatus.ALLOWED_WARNING,
          resetsAt: '2026-12-21T13:27:00.000Z',
          windowDurationSecs: 18000n,
          observedAt: '2026-12-21T11:59:00.000Z',
          sourceProvenance: UsageQuotaProvenance.ACTIVE_HTTP,
        }),
      ],
    }))

    render(withPreferences(() => (
      <>
        <UsageLauncherBadge
          provider={AgentProvider.ZCODE}
          store={store}
          now={() => FIXED_NOW}
        />
        <UsageLauncherBadge
          provider={AgentProvider.ZCODE}
          onlyWhenConstrained
          variant="chip"
          store={store}
          now={() => FIXED_NOW}
        />
      </>
    )))

    const badge = screen.getByTestId(`usage-launcher-badge-${AgentProvider.ZCODE}`)
    expect(badge.textContent).toBe('79% 5h')
    expect(badge.getAttribute('data-tone')).toBe('warning')

    const chip = screen.getByTestId('usage-launcher-context-chip')
    expect(chip.textContent).toContain('ZCode')
    expect(chip.textContent).toContain('79% 5h')
    expect(chip.getAttribute('data-tone')).toBe('warning')
  })

  it('renders danger tone for EXCEEDED status and scopes cleanly by workerId', () => {
    const store = makeStore()
    store.applyQuotaState('w-1', create(UsageQuotaStateLevelSchema, {
      accounts: [
        create(UsageAccountSchema, {
          id: 'acct-claude',
          agentProvider: AgentProvider.CLAUDE_CODE,
          identityKey: 'claude-work',
        }),
      ],
      snapshots: [
        create(UsageQuotaSnapshotSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          accountId: 'acct-claude',
          bucketKey: 'five_hour',
          primitiveKind: UsageQuotaPrimitive.ROLLING_WINDOW,
          label: '5-Hour Window',
          utilization: 1,
          status: UsageQuotaStatus.EXCEEDED,
          resetsAt: '2026-12-21T13:00:00.000Z',
          windowDurationSecs: 18000n,
          observedAt: '2026-12-21T11:59:00.000Z',
          sourceProvenance: UsageQuotaProvenance.PASSIVE_STREAM,
        }),
      ],
    }))

    render(withPreferences(() => (
      <>
        <UsageLauncherBadge
          provider={AgentProvider.CLAUDE_CODE}
          workerId="w-1"
          store={store}
          now={() => FIXED_NOW}
        />
        <UsageLauncherBadge
          provider={AgentProvider.CLAUDE_CODE}
          workerId="w-other"
          onlyWhenConstrained
          variant="chip"
          store={store}
          now={() => FIXED_NOW}
        />
      </>
    )))

    const badge = screen.getByTestId(`usage-launcher-badge-${AgentProvider.CLAUDE_CODE}`)
    expect(badge.textContent).toBe('100% 5h')
    expect(badge.getAttribute('data-tone')).toBe('danger')
    expect(screen.queryByTestId('usage-launcher-context-chip')).toBeNull()
  })

  it('renders native credit balance when provider has CREDIT_BALANCE without rolling windows', () => {
    const store = makeStore()
    store.applyQuotaState('w-1', create(UsageQuotaStateLevelSchema, {
      accounts: [
        create(UsageAccountSchema, {
          id: 'acct-copilot',
          agentProvider: AgentProvider.GITHUB_COPILOT,
          identityKey: 'copilot-ent',
        }),
      ],
      snapshots: [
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
          observedAt: '2026-12-21T11:59:00.000Z',
          sourceProvenance: UsageQuotaProvenance.ACTIVE_RPC,
        }),
      ],
    }))

    render(withPreferences(() => (
      <UsageLauncherBadge
        provider={AgentProvider.GITHUB_COPILOT}
        store={store}
        now={() => FIXED_NOW}
      />
    )))

    const badge = screen.getByTestId(`usage-launcher-badge-${AgentProvider.GITHUB_COPILOT}`)
    expect(badge.textContent).toBe('740/1,500 AIC')
    expect(badge.getAttribute('data-tone')).toBe('normal')
  })

  it('throws when rendered outside PreferencesProvider', () => {
    const store = makeStore()
    expect(() => render(() => (
      <UsageLauncherBadge
        provider={AgentProvider.CLAUDE_CODE}
        store={store}
        now={() => FIXED_NOW}
      />
    ))).toThrow('usePreferences must be used within PreferencesProvider')
  })
})
