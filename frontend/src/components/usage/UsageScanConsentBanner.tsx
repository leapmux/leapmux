import type { JSX } from 'solid-js'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { createEffect, createMemo, createSignal, For, Show } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { showWarnToast } from '~/components/common/Toast'
import { UsageScanConsent } from '~/generated/proto/leapmux/v1/usage_pb'
import * as styles from './UsageTabView.css'

export interface WorkerNotAskedProviders {
  workerId: string
  workerName: string
  providers: AgentProvider[]
}

export interface UsageScanConsentBannerProps {
  pendingWorkers: readonly WorkerNotAskedProviders[]
  onApplyConsent: (consents: ReadonlyMap<AgentProvider, UsageScanConsent>, triggerScanNow: boolean) => Promise<void>
}

/**
 * First-open per-provider local CLI history opt-in banner shown whenever any
 * online Worker has providers in `USAGE_SCAN_CONSENT_NOT_ASKED`.
 */
export function UsageScanConsentBanner(props: UsageScanConsentBannerProps): JSX.Element {
  const [showPicker, setShowPicker] = createSignal(false)
  const [selected, setSelected] = createSignal<Set<AgentProvider>>(new Set())
  const [busy, setBusy] = createSignal(false)

  const uniqueProviders = createMemo(() => {
    const seen = new Set<AgentProvider>()
    const ordered: AgentProvider[] = []
    for (const w of props.pendingWorkers) {
      for (const p of w.providers) {
        if (!seen.has(p)) {
          seen.add(p)
          ordered.push(p)
        }
      }
    }
    return ordered
  })

  let knownProviders = new Set<AgentProvider>()
  createEffect(() => {
    const providers = uniqueProviders()
    const currentSet = new Set(providers)
    setSelected((prev) => {
      const next = new Set<AgentProvider>()
      for (const p of providers) {
        if (!knownProviders.has(p) || prev.has(p))
          next.add(p)
      }
      return next
    })
    knownProviders = currentSet
  })

  const workerNamesLabel = createMemo(() =>
    props.pendingWorkers.map(w => w.workerName || w.workerId).join(' & '),
  )

  const toggleProvider = (provider: AgentProvider) => {
    setSelected((prev) => {
      const next = new Set(prev)
      if (next.has(provider))
        next.delete(provider)
      else
        next.add(provider)
      return next
    })
  }

  const runApply = async (consents: Map<AgentProvider, UsageScanConsent>, triggerScanNow: boolean) => {
    if (busy())
      return
    setBusy(true)
    try {
      await props.onApplyConsent(consents, triggerScanNow)
    }
    catch (err) {
      showWarnToast('Failed to update local history scan preferences', err)
    }
    finally {
      setBusy(false)
    }
  }

  const handleEnableAll = () => {
    const map = new Map<AgentProvider, UsageScanConsent>()
    for (const p of uniqueProviders())
      map.set(p, UsageScanConsent.OPTED_IN)
    void runApply(map, true)
  }

  const handleLeapMuxOnly = () => {
    const map = new Map<AgentProvider, UsageScanConsent>()
    for (const p of uniqueProviders())
      map.set(p, UsageScanConsent.DECLINED)
    void runApply(map, false)
  }

  const handleSaveSelection = () => {
    const chosen = selected()
    const map = new Map<AgentProvider, UsageScanConsent>()
    let anyOptedIn = false
    for (const p of uniqueProviders()) {
      const optIn = chosen.has(p)
      if (optIn)
        anyOptedIn = true
      map.set(p, optIn ? UsageScanConsent.OPTED_IN : UsageScanConsent.DECLINED)
    }
    void runApply(map, anyOptedIn)
  }

  return (
    <Show when={props.pendingWorkers.length > 0 && uniqueProviders().length > 0}>
      <section class={styles.inlineBanner} aria-label="Local CLI history scan consent" data-testid="usage-scan-consent-banner">
        <div class={styles.bannerContent}>
          <div class={styles.bannerRow}>
            <strong>Include local CLI history?</strong>
            <span class={styles.mutedText}>
              LeapMux can also count the work of your agents outside LeapMux. It reads their history files on
              {' '}
              <span class={styles.mono}>{workerNamesLabel()}</span>
              {' '}
              and never changes them.
            </span>
          </div>
        </div>

        <div class={styles.bannerActions}>
          <button
            type="button"
            class={`${styles.outlineToggle} ${styles.outlineToggleActive}`}
            disabled={busy()}
            onClick={handleEnableAll}
            data-testid="usage-consent-enable-all"
          >
            Enable All (
            {uniqueProviders().length}
            )
          </button>
          <button
            type="button"
            class={styles.outlineToggle}
            disabled={busy()}
            aria-expanded={showPicker()}
            onClick={() => setShowPicker(v => !v)}
            data-testid="usage-consent-choose"
          >
            Choose Agents…
          </button>
          <button
            type="button"
            class={styles.outlineToggle}
            disabled={busy()}
            onClick={handleLeapMuxOnly}
            data-testid="usage-consent-leapmux-only"
          >
            LeapMux Only
          </button>
        </div>

        <Show when={showPicker()}>
          <div class={styles.consentCheckboxGrid} data-testid="usage-consent-provider-list">
            <For each={uniqueProviders()}>
              {provider => (
                <label class={styles.consentCheckboxLabel}>
                  <input
                    type="checkbox"
                    checked={selected().has(provider)}
                    disabled={busy()}
                    onChange={() => toggleProvider(provider)}
                  />
                  <span>{agentProviderLabel(provider)}</span>
                </label>
              )}
            </For>
          </div>
          <div class={styles.bannerActions}>
            <button
              type="button"
              class={`${styles.outlineToggle} ${styles.outlineToggleActive}`}
              disabled={busy()}
              onClick={handleSaveSelection}
              data-testid="usage-consent-save-selection"
            >
              Save Selection (
              {selected().size}
              {' '}
              enabled)
            </button>
          </div>
        </Show>
      </section>
    </Show>
  )
}
