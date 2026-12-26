import type { Component } from 'solid-js'
import type { SettingBinding } from './types'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { UsagePriceOverride } from '~/generated/proto/leapmux/v1/usage_pb'
import type { UsageStore, UsageWorkerTarget } from '~/stores/usage.store'
import { create } from '@bufbuild/protobuf'
import Plus from 'lucide-solid/icons/plus'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show, untrack } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Icon } from '~/components/common/Icon'
import { SelectMenu } from '~/components/common/SelectMenu'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { WorkerIcon } from '~/components/common/WorkerIcon'
import { UsagePriceOverrideDialog } from '~/components/usage/UsagePriceOverrideDialog'
import { useWorkerRegistry } from '~/context/WorkerRegistryContext'
import { PROVIDER_DISPLAY_ORDER } from '~/generated/contracts/providers'
import { UsagePriceOverrideSchema, UsageScanConsent } from '~/generated/proto/leapmux/v1/usage_pb'
import { formatErrorMessage } from '~/lib/errors'
import { listAllWorkers } from '~/lib/listAllWorkers'
import { formatWorkerFanoutSummary, resolveUsageWorkerTargets, usageStore } from '~/stores/usage.store'
import { workerInfoStore } from '~/stores/workerInfo.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './UsageSettingsEditors.css'

export interface UsageSettingsEditorProps {
  binding?: SettingBinding | undefined
  /** Explicit Worker list override (used in unit tests). */
  workers?: readonly UsageWorkerTarget[] | undefined
  /** Explicit UsageStore override (used in unit tests). */
  store?: UsageStore | undefined
}

function useUsageSettingsWorkers(
  explicit: () => readonly UsageWorkerTarget[] | undefined,
  store: () => UsageStore,
): () => UsageWorkerTarget[] {
  const registry = useWorkerRegistry()
  const [fetchedWorkers, setFetchedWorkers] = createSignal<UsageWorkerTarget[]>([])

  createEffect(() => {
    if (explicit() !== undefined || registry !== undefined)
      return
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    void listAllWorkers(controller.signal).then((list) => {
      if (controller.signal.aborted)
        return
      setFetchedWorkers(list.map(w => ({
        id: w.id,
        name: workerInfoStore.getName(w.id) || w.id,
        online: w.online,
      })))
    }).catch(() => {
      // Fall back to cached store workers when Hub lookup is unavailable.
    })
  })

  return createMemo<UsageWorkerTarget[]>(() => {
    const direct = explicit()
    if (direct !== undefined)
      return [...direct]
    if (registry !== undefined) {
      return registry.workers().map(w => ({
        id: w.id,
        name: workerInfoStore.getName(w.id) || w.id,
        online: w.online,
      }))
    }
    const fetched = fetchedWorkers()
    if (fetched.length > 0)
      return fetched
    return resolveUsageWorkerTargets(undefined, store().quotaByWorker)
  })
}

function formatRateSummary(override: UsagePriceOverride): string {
  if (override.aliasTarget)
    return `Alias → ${override.aliasTarget}`
  const fmt = (micros: bigint) => `$${(Number(micros) / 1_000_000).toFixed(2)}`
  return `In ${fmt(override.inputUsdPerMtokMicros)} · CR ${fmt(override.cacheReadUsdPerMtokMicros)} · CW ${fmt(override.cacheWriteUsdPerMtokMicros)} · Out ${fmt(override.outputUsdPerMtokMicros)} · Rsn ${fmt(override.reasoningUsdPerMtokMicros)} / 1M`
}

/**
 * Custom Preferences editor for per-Worker Usage retention days (`0` = unlimited)
 * and per-provider local CLI history scan consent, with a target Worker
 * `<SelectMenu>` and an "Apply to All Online Workers" fan-out action.
 */
export const UsageWorkerConfigEditor: Component<UsageSettingsEditorProps> = (props) => {
  const store = () => props.store ?? usageStore
  const workers = useUsageSettingsWorkers(() => props.workers, store)

  const [selectedWorkerId, setSelectedWorkerId] = createSignal('')
  const [retentionInput, setRetentionInput] = createSignal('365')
  const [consents, setConsents] = createSignal<Record<number, UsageScanConsent>>({})
  const [availableProviders, setAvailableProviders] = createSignal<AgentProvider[]>([...PROVIDER_DISPLAY_ORDER])
  const [loading, setLoading] = createSignal(false)
  const [saving, setSaving] = createSignal(false)
  const [error, setError] = createSignal<string | null>(null)
  const [statusMessage, setStatusMessage] = createSignal<string | null>(null)

  const onlineWorkers = createMemo(() => workers().filter(w => w.online))

  // Keep selectedWorkerId pointing at a valid Worker, preferring the first online Worker.
  createEffect(() => {
    const list = workers()
    if (list.length === 0) {
      setSelectedWorkerId('')
      return
    }
    const current = selectedWorkerId()
    if (current && list.some(w => w.id === current))
      return
    const preferred = list.find(w => w.online) ?? list[0]!
    setSelectedWorkerId(preferred.id)
  })

  const selectedWorker = createMemo(() =>
    workers().find(w => w.id === selectedWorkerId()) ?? null,
  )

  // Fetch target Worker's Usage config only when the target ID or online status changes,
  // so fresh Worker list object references never wipe unsaved edits.
  const selectedWorkerKey = createMemo(() => {
    const target = selectedWorker()
    return target
      ? `${target.id}:${target.online ? '1' : '0'}`
      : ''
  })

  createEffect(on(selectedWorkerKey, () => {
    const target = untrack(() => selectedWorker())
    if (!target || !target.online) {
      setLoading(false)
      return
    }
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    setLoading(true)
    setError(null)
    void untrack(() => store()).getConfig(target.id, controller.signal).then((cfg) => {
      if (controller.signal.aborted)
        return
      setRetentionInput(String(cfg.retentionDays))
      const nextConsents: Record<number, UsageScanConsent> = {}
      const providers: AgentProvider[] = []
      for (const ps of cfg.providerScans) {
        nextConsents[ps.agentProvider] = ps.consent
        providers.push(ps.agentProvider)
      }
      setConsents(nextConsents)
      setAvailableProviders(providers.length > 0
        ? providers
        : [...PROVIDER_DISPLAY_ORDER])
    }).catch((err: unknown) => {
      if (!controller.signal.aborted)
        setError(formatErrorMessage(err, 'Failed to load Worker usage configuration.'))
    }).finally(() => {
      if (!controller.signal.aborted)
        setLoading(false)
    })
  }))

  const workerOptions = createMemo<SelectMenuOption[]>(() =>
    workers().map(w => ({
      value: w.id,
      label: w.name,
      leading: () => <WorkerIcon workerId={w.id} size="xs" />,
      detail: {
        text: () => (w.online ? 'online' : 'offline'),
      },
    })),
  )

  const parseRetentionDays = (): number | null => {
    const trimmed = retentionInput().trim()
    if (!/^\d+$/.test(trimmed)) {
      setError('Retention days must be a non-negative integer (0 for unlimited).')
      return null
    }
    const parsed = Number.parseInt(trimmed, 10)
    if (!Number.isSafeInteger(parsed) || parsed < 0) {
      setError('Retention days must be 0 or greater.')
      return null
    }
    return parsed
  }

  const buildScanConsents = () => {
    const map = consents()
    return availableProviders().map(provider => ({
      agentProvider: provider,
      consent: map[provider] ?? UsageScanConsent.DECLINED,
    }))
  }

  const toggleProviderConsent = (provider: AgentProvider, enabled: boolean) => {
    setConsents(prev => ({
      ...prev,
      [provider]: enabled ? UsageScanConsent.OPTED_IN : UsageScanConsent.DECLINED,
    }))
  }

  const handleSaveTarget = async () => {
    const target = selectedWorker()
    if (!target || !target.online || saving())
      return
    const days = parseRetentionDays()
    if (days === null)
      return
    setError(null)
    setStatusMessage(null)
    setSaving(true)
    try {
      const scanConsents = buildScanConsents()
      const triggerScanNow = scanConsents.some(s => s.consent === UsageScanConsent.OPTED_IN)
      const resp = await store().updateConfig(target.id, {
        retentionDays: days,
        scanConsents,
        triggerScanNow,
      })
      setRetentionInput(String(resp.retentionDays))
      const msg = `Saved usage settings on ${target.name}.`
      setStatusMessage(msg)
      showInfoToast(msg)
    }
    catch (err) {
      setError(formatErrorMessage(err, `Failed to update ${target.name}.`))
    }
    finally {
      setSaving(false)
    }
  }

  const handleApplyAllOnline = async () => {
    if (saving() || loading() || !selectedWorker()?.online || onlineWorkers().length === 0)
      return
    const days = parseRetentionDays()
    if (days === null)
      return
    setError(null)
    setStatusMessage(null)
    setSaving(true)
    try {
      const scanConsents = buildScanConsents()
      const triggerScanNow = scanConsents.some(s => s.consent === UsageScanConsent.OPTED_IN)
      const result = await store().updateConfigAllOnline(
        {
          retentionDays: days,
          scanConsents,
          triggerScanNow,
        },
        workers(),
      )
      const summary = formatWorkerFanoutSummary('Applied', result, {
        workers: workers(),
      })
      if (summary.tone === 'warn')
        setError(summary.message)
      if (result.updatedWorkerIds.length > 0) {
        setStatusMessage(summary.message)
        showInfoToast(summary.message)
      }
    }
    catch (err) {
      setError(formatErrorMessage(err, 'Failed to apply usage configuration across Workers.'))
    }
    finally {
      setSaving(false)
    }
  }

  return (
    <div class={styles.settingsEditorStack} data-testid="usage-worker-config-editor">
      <Show
        when={workers().length > 0}
        fallback={<p class={styles.settingsNote}>No Workers registered yet. Connect a Worker to configure retention and local CLI history scanning.</p>}
      >
        <div class={styles.settingsCard}>
          <div class={styles.settingsRow}>
            <SelectMenu
              variant="field"
              ariaLabel="Target Worker"
              value={selectedWorkerId()}
              options={workerOptions()}
              emptyLabel="No Workers"
              placeholder="Select Worker"
              triggerTestId="usage-settings-worker-trigger"
              optionTestIdPrefix="usage-settings-worker-option"
              onChange={(val) => {
                setSelectedWorkerId(val)
                setStatusMessage(null)
                setError(null)
              }}
            />
            <button
              type="button"
              class="outline"
              disabled={saving() || loading() || !selectedWorker()?.online || onlineWorkers().length === 0}
              onClick={() => void handleApplyAllOnline()}
              data-testid="usage-settings-apply-all-btn"
            >
              Apply to All Online Workers
            </button>
          </div>

          <Show when={selectedWorker() && !selectedWorker()!.online}>
            <p class={styles.settingsNote} data-testid="usage-settings-worker-offline">
              {selectedWorker()!.name}
              {' '}
              is currently offline. Reconnect this Worker or pick an online Worker to edit its settings.
            </p>
          </Show>

          <Show when={selectedWorker()?.online}>
            <div class={styles.settingsRow}>
              <label for="usage-retention-days-input">
                <strong>History retention (days)</strong>
                <span class={styles.settingsNote} style={{ display: 'block' }}>
                  Enter 0 for unlimited history on this Worker.
                </span>
              </label>
              <div class={styles.settingsInlineControls}>
                <input
                  id="usage-retention-days-input"
                  type="text"
                  inputMode="numeric"
                  class={styles.settingsNumberInput}
                  value={retentionInput()}
                  onInput={e => setRetentionInput(e.currentTarget.value)}
                  disabled={loading() || saving()}
                  data-testid="usage-settings-retention-input"
                />
                <button
                  type="button"
                  class="outline"
                  disabled={loading() || saving()}
                  onClick={() => void handleSaveTarget()}
                  data-testid="usage-settings-save-worker-btn"
                >
                  {saving()
                    ? 'Saving…'
                    : 'Save Worker'}
                </button>
              </div>
            </div>

            <div>
              <strong>Local history of each agent</strong>
              <p class={styles.settingsNote}>
                Choose the agents whose own history files LeapMux may read on this Worker. LeapMux never changes these files.
              </p>
              <div class={styles.settingsConsentGrid} data-testid="usage-settings-scan-consents">
                <For each={availableProviders()}>
                  {(provider) => {
                    const checked = () => consents()[provider] === UsageScanConsent.OPTED_IN
                    return (
                      <label class={styles.settingsConsentLabel}>
                        <input
                          type="checkbox"
                          checked={checked()}
                          disabled={loading() || saving()}
                          onChange={e => toggleProviderConsent(provider, e.currentTarget.checked)}
                          data-testid={`usage-settings-consent-${provider}`}
                        />
                        <span>{agentProviderLabel(provider)}</span>
                      </label>
                    )
                  }}
                </For>
              </div>
            </div>
          </Show>

          <Show when={error()}>
            <p class={errorText} role="alert" data-testid="usage-settings-config-error">{error()}</p>
          </Show>
          <Show when={statusMessage()}>
            <p class={styles.settingsNote} data-testid="usage-settings-config-status">{statusMessage()}</p>
          </Show>
        </div>
      </Show>
    </div>
  )
}

/**
 * Custom Preferences editor for multi-Worker model pricing overrides.
 * Lists configured overrides from an online Worker and fans out additions,
 * edits, and removals across all online Workers via `setPriceOverrideAllOnline`.
 */
export const UsagePriceOverridesEditor: Component<UsageSettingsEditorProps> = (props) => {
  const store = () => props.store ?? usageStore
  const workers = useUsageSettingsWorkers(() => props.workers, store)

  const [overrides, setOverrides] = createSignal<UsagePriceOverride[]>([])
  const [loading, setLoading] = createSignal(false)
  const [busy, setBusy] = createSignal(false)
  const [error, setError] = createSignal<string | null>(null)
  const [statusMessage, setStatusMessage] = createSignal<string | null>(null)
  const [refreshTick, setRefreshTick] = createSignal(0)
  const [modalTarget, setModalTarget] = createSignal<{
    pattern: string
    existing?: UsagePriceOverride | undefined
  } | null>(null)

  const onlineWorkers = createMemo(() => workers().filter(w => w.online))
  const offlineWorkers = createMemo(() => workers().filter(w => !w.online))
  const primaryOnlineWorkerId = createMemo(() => onlineWorkers()[0]?.id ?? '')

  createEffect(() => {
    void refreshTick()
    const workerId = primaryOnlineWorkerId()
    if (!workerId) {
      setOverrides([])
      setLoading(false)
      return
    }
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    setLoading(true)
    setError(null)
    void store().listPriceOverrides(workerId, controller.signal).then((resp) => {
      if (!controller.signal.aborted)
        setOverrides([...resp.overrides])
    }).catch((err: unknown) => {
      if (!controller.signal.aborted)
        setError(formatErrorMessage(err, 'Failed to load model pricing overrides.'))
    }).finally(() => {
      if (!controller.signal.aborted)
        setLoading(false)
    })
  })

  const handleDeleteOverride = async (pattern: string) => {
    if (busy() || onlineWorkers().length === 0)
      return
    setBusy(true)
    setError(null)
    setStatusMessage(null)
    try {
      const result = await store().setPriceOverrideAllOnline(
        {
          override: create(UsagePriceOverrideSchema, { modelPattern: pattern }),
          delete: true,
        },
        workers(),
      )
      const summary = formatWorkerFanoutSummary(`Removed "${pattern}"`, result, {
        workers: workers(),
      })
      if (summary.tone === 'warn')
        showWarnToast(summary.message)
      else
        showInfoToast(summary.message)
      if (result.updatedWorkerIds.length > 0)
        setStatusMessage(summary.message)
      setRefreshTick(t => t + 1)
    }
    catch (err) {
      setError(formatErrorMessage(err, 'Failed to remove model pricing override.'))
    }
    finally {
      setBusy(false)
    }
  }

  return (
    <div class={styles.settingsEditorStack} data-testid="usage-price-overrides-editor">
      <div class={styles.settingsCard}>
        <div class={styles.settingsRow}>
          <p class={styles.settingsNote}>
            LeapMux uses these prices on all online Workers, for models whose price it does not know or only estimates.
            <Show when={offlineWorkers().length > 0}>
              {' '}
              (Offline Workers skipped:
              {' '}
              {offlineWorkers().map(w => w.name).join(', ')}
              )
            </Show>
          </p>
          <button
            type="button"
            class="outline"
            disabled={onlineWorkers().length === 0}
            onClick={() => setModalTarget({ pattern: '' })}
            data-testid="usage-settings-add-override-btn"
          >
            <Icon icon={Plus} size="xs" />
            Add Price Override
          </button>
        </div>

        <Show when={error()}>
          <p class={errorText} role="alert" data-testid="usage-settings-overrides-error">{error()}</p>
        </Show>
        <Show when={statusMessage()}>
          <p class={styles.settingsNote} data-testid="usage-settings-overrides-status">{statusMessage()}</p>
        </Show>

        <Show
          when={overrides().length > 0}
          fallback={(
            <p class={styles.settingsNote} data-testid="usage-settings-overrides-empty">
              {loading()
                ? 'Loading model pricing overrides…'
                : onlineWorkers().length === 0
                  ? 'No online Workers available to inspect model pricing overrides.'
                  : 'No custom model pricing overrides configured.'}
            </p>
          )}
        >
          <For each={overrides()}>
            {ov => (
              <div class={styles.settingsOverrideRow} data-testid={`usage-settings-override-row-${ov.modelPattern}`}>
                <div class={styles.settingsOverrideMeta}>
                  <span class={styles.settingsOverridePattern}>{ov.modelPattern}</span>
                  <span class={styles.settingsOverrideRates}>{formatRateSummary(ov)}</span>
                </div>
                <div class={styles.settingsInlineControls}>
                  <button
                    type="button"
                    class="outline small"
                    disabled={busy()}
                    onClick={() => setModalTarget({ pattern: ov.modelPattern, existing: ov })}
                    data-testid={`usage-settings-override-edit-${ov.modelPattern}`}
                  >
                    Edit
                  </button>
                  <ConfirmButton
                    class="outline small"
                    data-variant="danger"
                    confirmLabel="Confirm Remove"
                    disabled={busy()}
                    onClick={() => void handleDeleteOverride(ov.modelPattern)}
                    data-testid={`usage-settings-override-delete-${ov.modelPattern}`}
                  >
                    Remove
                  </ConfirmButton>
                </div>
              </div>
            )}
          </For>
        </Show>
      </div>

      <Show when={modalTarget()}>
        {target => (
          <UsagePriceOverrideDialog
            initialModelPattern={target().pattern}
            existingOverride={target().existing}
            workers={workers()}
            store={store()}
            onSaved={() => setRefreshTick(t => t + 1)}
            onClose={() => setModalTarget(null)}
          />
        )}
      </Show>
    </div>
  )
}
