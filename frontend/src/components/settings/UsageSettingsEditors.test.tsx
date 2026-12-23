import type { UsageStore, UsageStoreDeps, UsageWorkerTarget } from '~/stores/usage.store'
import { create } from '@bufbuild/protobuf'
import { fireEvent, render, screen, waitFor } from '@solidjs/testing-library'
import { createSignal } from 'solid-js'
import { beforeAll, describe, expect, it, vi } from 'vitest'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import {
  GetUsageConfigResponseSchema,
  ListUsagePriceOverridesResponseSchema,
  SetUsagePriceOverrideResponseSchema,
  UpdateUsageConfigResponseSchema,
  UsagePriceOverrideSchema,
  UsageProviderScanStatusSchema,
  UsageScanConsent,
} from '~/generated/proto/leapmux/v1/usage_pb'
import { createUsageStore } from '~/stores/usage.store'
import { useTestStorage } from '~/test-support/persistentStorage'
import { UsagePriceOverridesEditor, UsageWorkerConfigEditor } from './UsageSettingsEditors'

useTestStorage()

beforeAll(() => {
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
  })
}

const WORKERS: UsageWorkerTarget[] = [
  { id: 'w-1', name: 'imac', online: true },
  { id: 'w-2', name: 'devbox', online: true },
  { id: 'w-3', name: 'macbook-air', online: false },
]

describe('UsageWorkerConfigEditor', () => {
  it('switches target Worker, saves retention days and per-provider scan consent, and applies to all online Workers', async () => {
    const rpc = makeMockRpc()
    rpc.getUsageConfig.mockImplementation(async (workerId: string) =>
      create(GetUsageConfigResponseSchema, {
        retentionDays: workerId === 'w-1'
          ? 365
          : 90,
        providerScans: [
          create(UsageProviderScanStatusSchema, {
            agentProvider: AgentProvider.CLAUDE_CODE,
            consent: workerId === 'w-1'
              ? UsageScanConsent.OPTED_IN
              : UsageScanConsent.DECLINED,
          }),
          create(UsageProviderScanStatusSchema, {
            agentProvider: AgentProvider.CODEX,
            consent: UsageScanConsent.NOT_ASKED,
          }),
        ],
      }),
    )
    rpc.updateUsageConfig.mockImplementation(async (_workerId: string, req: { retentionDays?: number }) =>
      create(UpdateUsageConfigResponseSchema, {
        retentionDays: req.retentionDays ?? 0,
        providerScans: [],
      }),
    )

    const store = makeStore(rpc)
    render(() => <UsageWorkerConfigEditor workers={WORKERS} store={store} />)

    const retentionInput = await screen.findByTestId<HTMLInputElement>('usage-settings-retention-input')
    await waitFor(() => {
      expect(retentionInput.value).toBe('365')
    })

    // Switch target Worker to devbox (w-2) via SelectMenu
    fireEvent.click(screen.getByTestId('usage-settings-worker-trigger'))
    fireEvent.click(await screen.findByTestId('usage-settings-worker-option-w-2'))
    await waitFor(() => {
      expect(rpc.getUsageConfig).toHaveBeenCalledWith('w-2', {}, expect.anything())
      expect(retentionInput.value).toBe('90')
    })

    // Update retention to 0 (unlimited) and opt in Codex scan consent, then save target Worker
    fireEvent.input(retentionInput, {
      target: { value: '0' },
    })
    const codexCheckbox = screen.getByTestId<HTMLInputElement>(`usage-settings-consent-${AgentProvider.CODEX}`)
    fireEvent.change(codexCheckbox, {
      target: { checked: true },
    })
    fireEvent.click(screen.getByTestId('usage-settings-save-worker-btn'))

    await waitFor(() => {
      expect(rpc.updateUsageConfig).toHaveBeenCalledWith(
        'w-2',
        expect.objectContaining({
          retentionDays: 0,
          triggerScanNow: true,
          scanConsents: [
            { agentProvider: AgentProvider.CLAUDE_CODE, consent: UsageScanConsent.DECLINED },
            { agentProvider: AgentProvider.CODEX, consent: UsageScanConsent.OPTED_IN },
          ],
        }),
        undefined,
      )
      expect(screen.getByTestId('usage-settings-config-status').textContent).toContain('Saved usage settings on devbox.')
    })

    // Apply to all online Workers fans out to w-1 and w-2 and skips offline w-3
    rpc.updateUsageConfig.mockClear()
    fireEvent.click(screen.getByTestId('usage-settings-apply-all-btn'))

    await waitFor(() => {
      expect(rpc.updateUsageConfig).toHaveBeenCalledTimes(2)
      const calledWorkers = rpc.updateUsageConfig.mock.calls.map(c => c[0]).sort()
      expect(calledWorkers).toEqual(['w-1', 'w-2'])
      expect(screen.getByTestId('usage-settings-config-status').textContent).toContain('Skipped offline: macbook-air')
    })
  })

  it('rejects invalid retention days without calling updateUsageConfig and warns when an offline Worker is selected', async () => {
    const rpc = makeMockRpc()
    rpc.getUsageConfig.mockResolvedValue(create(GetUsageConfigResponseSchema, {
      retentionDays: 90,
      providerScans: [],
    }))

    const store = makeStore(rpc)
    render(() => <UsageWorkerConfigEditor workers={WORKERS} store={store} />)

    const retentionInput = await screen.findByTestId<HTMLInputElement>('usage-settings-retention-input')
    await waitFor(() => expect(retentionInput.value).toBe('90'))

    fireEvent.input(retentionInput, {
      target: { value: '-5' },
    })
    fireEvent.click(screen.getByTestId('usage-settings-save-worker-btn'))

    expect(screen.getByTestId('usage-settings-config-error').textContent).toContain('non-negative integer')
    expect(rpc.updateUsageConfig).not.toHaveBeenCalled()

    // Select offline Worker w-3 and confirm offline notice replaces the editable controls.
    fireEvent.click(screen.getByTestId('usage-settings-worker-trigger'))
    fireEvent.click(screen.getByTestId('usage-settings-worker-option-w-3'))

    await waitFor(() => {
      expect(screen.getByTestId('usage-settings-worker-offline').textContent).toContain('macbook-air')
      expect(screen.queryByTestId('usage-settings-retention-input')).toBeNull()
    })
  })
})

describe('UsagePriceOverridesEditor', () => {
  it('lists overrides, adds a new override across all online Workers, and removes an override with confirmation', async () => {
    const rpc = makeMockRpc()
    let currentOverrides = [
      create(UsagePriceOverrideSchema, {
        modelPattern: 'GLM-5.3-Flash',
        inputUsdPerMtokMicros: 500_000n,
        outputUsdPerMtokMicros: 2_000_000n,
      }),
    ]
    rpc.listUsagePriceOverrides.mockImplementation(async () =>
      create(ListUsagePriceOverridesResponseSchema, { overrides: currentOverrides }),
    )
    rpc.setUsagePriceOverride.mockImplementation(async (_workerId: string, req: { override?: { modelPattern: string }, delete?: boolean }) => {
      if (req.delete && req.override) {
        currentOverrides = currentOverrides.filter(o => o.modelPattern !== req.override!.modelPattern)
      }
      else if (req.override) {
        currentOverrides = [
          ...currentOverrides.filter(o => o.modelPattern !== req.override!.modelPattern),
          create(UsagePriceOverrideSchema, { modelPattern: req.override.modelPattern }),
        ]
      }
      return create(SetUsagePriceOverrideResponseSchema, { overrides: currentOverrides })
    })

    const store = makeStore(rpc)
    render(() => <UsagePriceOverridesEditor workers={WORKERS} store={store} />)

    await screen.findByTestId('usage-settings-override-row-GLM-5.3-Flash')

    // Add a new model pricing override via dialog
    fireEvent.click(screen.getByTestId('usage-settings-add-override-btn'))
    const patternInput = await screen.findByTestId<HTMLInputElement>('usage-override-pattern-input')
    fireEvent.input(patternInput, {
      target: { value: 'custom-model-1' },
    })
    fireEvent.input(screen.getByTestId('usage-override-input-rate'), {
      target: { value: '1.5' },
    })
    fireEvent.click(screen.getByTestId('usage-override-save-btn'))

    await waitFor(() => {
      expect(rpc.setUsagePriceOverride).toHaveBeenCalledTimes(2)
      const calledWorkers = rpc.setUsagePriceOverride.mock.calls.map(c => c[0]).sort()
      expect(calledWorkers).toEqual(['w-1', 'w-2'])
      expect(screen.queryByTestId('usage-price-override-dialog')).toBeNull()
    })

    // Remove existing override via two-click ConfirmButton
    rpc.setUsagePriceOverride.mockClear()
    const removeBtn = await screen.findByTestId('usage-settings-override-delete-GLM-5.3-Flash')
    fireEvent.click(removeBtn)
    expect(rpc.setUsagePriceOverride).not.toHaveBeenCalled()
    fireEvent.click(removeBtn)

    await waitFor(() => {
      expect(rpc.setUsagePriceOverride).toHaveBeenCalledTimes(2)
      expect(rpc.setUsagePriceOverride).toHaveBeenCalledWith(
        'w-1',
        expect.objectContaining({ delete: true }),
        undefined,
      )
      expect(screen.getByTestId('usage-settings-overrides-status').textContent).toContain('Skipped offline: macbook-air')
    })
  })

  it('disables Apply to All Online Workers when an offline Worker is selected and preserves unsaved edits across worker list updates', async () => {
    const rpc = makeMockRpc()
    rpc.getUsageConfig.mockResolvedValue(create(GetUsageConfigResponseSchema, {
      retentionDays: 90,
      providerScans: [
        create(UsageProviderScanStatusSchema, {
          agentProvider: AgentProvider.CLAUDE_CODE,
          consent: UsageScanConsent.OPTED_IN,
        }),
      ],
    }))
    const store = makeStore(rpc)
    const [workers, setWorkers] = createSignal<UsageWorkerTarget[]>([
      { id: 'w-1', name: 'imac', online: true },
      { id: 'w-off', name: 'macbook-air', online: false },
    ])

    render(() => <UsageWorkerConfigEditor workers={workers()} store={store} />)

    const retentionInput = await screen.findByTestId<HTMLInputElement>('usage-settings-retention-input')
    await waitFor(() => {
      expect(retentionInput.value).toBe('90')
    })

    // TRAPS-3: User edits retention days, then receives a fresh Worker array reference.
    fireEvent.input(retentionInput, {
      target: { value: '180' },
    })
    setWorkers([
      { id: 'w-1', name: 'imac', online: true },
      { id: 'w-off', name: 'macbook-air', online: false },
    ])
    await waitFor(() => {
      expect(retentionInput.value).toBe('180')
    })
    expect(rpc.getUsageConfig).toHaveBeenCalledTimes(1)

    // SCAN-34: Switching to offline Worker disables Apply to All Online Workers.
    fireEvent.click(screen.getByTestId('usage-settings-worker-trigger'))
    fireEvent.click(await screen.findByTestId('usage-settings-worker-option-w-off'))
    await waitFor(() => {
      const applyAllBtn = screen.getByTestId<HTMLButtonElement>('usage-settings-apply-all-btn')
      expect(applyAllBtn.disabled).toBe(true)
    })
  })
})
