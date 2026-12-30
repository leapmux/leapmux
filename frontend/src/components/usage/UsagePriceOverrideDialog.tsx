import type { JSX } from 'solid-js'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { SetUsagePriceOverrideResponse, UsagePriceOverride } from '~/generated/proto/leapmux/v1/usage_pb'
import type { PricedModel } from '~/lib/modelCatalog'
import type { LoadedModelCatalog, MultiWorkerFanoutResult, UsageStore, UsageWorkerTarget } from '~/stores/usage.store'
import { create } from '@bufbuild/protobuf'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import { createMemo, createSignal, onMount, Show } from 'solid-js'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Dialog } from '~/components/common/Dialog'
import { Icon } from '~/components/common/Icon'
import { SelectMenu } from '~/components/common/SelectMenu'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { UsagePriceOverrideSchema } from '~/generated/proto/leapmux/v1/usage_pb'
import { formatErrorMessage } from '~/lib/errors'
import { createLogger } from '~/lib/logger'
import { findPricedModel, vendorModels } from '~/lib/modelCatalog'
import { formatWorkerFanoutSummary, usageStore } from '~/stores/usage.store'
import { errorText } from '~/styles/shared.css'
import * as styles from './UsageTabView.css'

export interface UsagePriceOverrideDialogProps {
  initialModelPattern: string
  existingOverride?: UsagePriceOverride | undefined
  workers: readonly UsageWorkerTarget[]
  store?: UsageStore | undefined
  onSaved?: ((result: MultiWorkerFanoutResult<SetUsagePriceOverrideResponse>) => void) | undefined
  /** Called after a Worker downloaded newer prices, because they change the estimated costs. */
  onPricesUpdated?: (() => void) | undefined
  onClose: () => void
}

function microsToUsdInput(micros: bigint | undefined): string {
  if (micros === undefined || micros <= 0n)
    return ''
  const num = Number(micros) / 1_000_000
  return String(num)
}

const MAX_RATE_USD = Math.floor(Number.MAX_SAFE_INTEGER / 1_000_000)

function parseRateMicros(raw: string, fieldName: string): { value: bigint, error?: string } {
  const trimmed = raw.trim()
  if (!trimmed)
    return { value: 0n }
  const parsed = Number(trimmed)
  if (!Number.isFinite(parsed) || parsed < 0)
    return { value: 0n, error: `${fieldName} must be a non-negative number.` }
  if (parsed > MAX_RATE_USD)
    return { value: 0n, error: `${fieldName} exceeds the maximum supported rate.` }
  const micros = Math.round(parsed * 1_000_000)
  if (!Number.isSafeInteger(micros))
    return { value: 0n, error: `${fieldName} exceeds the maximum supported rate.` }
  return {
    value: BigInt(micros),
  }
}

const OWN_PRICES: SelectMenuOption = { value: '', label: 'None: use the prices below' }

const log = createLogger('usage-price-override')

function formatRate(usd: number): string {
  return `$${usd.toLocaleString('en-US', { maximumFractionDigits: 4, minimumFractionDigits: 0 })}`
}

function describePrice({ model, price }: PricedModel): string {
  return `${model.name ?? model.id}: ${formatRate(price.usdPerMtok.input)} input, ${formatRate(price.usdPerMtok.output)} output`
}

function formatDay(timestamp: string): string {
  return new Date(timestamp).toLocaleDateString('en-US', { dateStyle: 'medium' })
}

/**
 * Dialog for creating, updating, or deleting a custom model pricing override
 * across all online Workers via `usageStore.setPriceOverrideAllOnline`.
 */
export function UsagePriceOverrideDialog(props: UsagePriceOverrideDialogProps): JSX.Element {
  const store = () => props.store ?? usageStore
  const existing = () => props.existingOverride

  const [modelPattern, setModelPattern] = createSignal(existing()?.modelPattern || props.initialModelPattern)
  const [aliasTarget, setAliasTarget] = createSignal(existing()?.aliasTarget ?? '')
  const [inputRate, setInputRate] = createSignal(microsToUsdInput(existing()?.inputUsdPerMtokMicros))
  const [cacheReadRate, setCacheReadRate] = createSignal(microsToUsdInput(existing()?.cacheReadUsdPerMtokMicros))
  const [cacheWriteRate, setCacheWriteRate] = createSignal(microsToUsdInput(existing()?.cacheWriteUsdPerMtokMicros))
  const [outputRate, setOutputRate] = createSignal(microsToUsdInput(existing()?.outputUsdPerMtokMicros))
  const [reasoningRate, setReasoningRate] = createSignal(microsToUsdInput(existing()?.reasoningUsdPerMtokMicros))
  const [validationError, setValidationError] = createSignal('')
  const [saving, setSaving] = createSignal(false)
  const [prices, setPrices] = createSignal<LoadedModelCatalog>()
  const [checkingPrices, setCheckingPrices] = createSignal(false)
  const [aliasQuery, setAliasQuery] = createSignal('')

  const priceOf = (name: string) => {
    const loaded = prices()
    return loaded && findPricedModel(loaded.catalog, name, new Date())
  }
  const patternPrice = () => priceOf(modelPattern())
  const aliasPrice = () => priceOf(aliasTarget())
  const listedModels = createMemo<SelectMenuOption[]>(() => {
    const loaded = prices()
    return loaded
      ? vendorModels(loaded.catalog, new Date()).map(({ name, vendor, model, price }) => ({
          value: name,
          label: name,
          group: vendor,
          detail: {
            text: () => `${formatRate(price.usdPerMtok.input)} / ${formatRate(price.usdPerMtok.output)}`,
            mono: true,
          },
          // An ID can have a dash in its version, and a person types the point.
          searchText: [
            model.name,
            vendor,
            name.replace(/(\d)-(?=\d)/g, '$1.'),
          ].filter(Boolean).join(' '),
        }))
      : []
  })
  const isListed = (name: string) => listedModels().some(({ value }) => value === name)
  // A name that the list does not have can still be right: the Worker knows more spellings, the models of the resellers,
  // and the other overrides.
  const aliasOptions = () => {
    const typed = aliasQuery().trim()
    return typed && !isListed(typed.toLowerCase())
      ? [
          OWN_PRICES,
          ...listedModels(),
          {
            value: typed,
            label: `Use “${typed}”`,
            group: 'Other name',
            pinned: true,
          },
        ]
      : [
          OWN_PRICES,
          ...listedModels(),
        ]
  }

  // Every Worker downloads the same list, so the first one stands for all of them.
  const loadPrices = async () => {
    const worker = props.workers.find(({ online }) => online)
    if (worker)
      setPrices(await store().loadModelCatalog(worker.id))
  }

  onMount(() => {
    // The dialog works without the list. It then shows no price and no suggestion.
    loadPrices().catch((err: unknown) => log.warn('failed to load the model prices', err))
  })

  const handleCheckPrices = async () => {
    if (checkingPrices())
      return
    setCheckingPrices(true)
    const before = prices()?.status.version
    try {
      const { responses, errors } = await store().refreshModelCatalogAllOnline(props.workers)
      await loadPrices()
      const failure = Object.values(errors)[0] ?? Object.values(responses).map(({ status }) => status?.lastError).find(Boolean)
      if (failure) {
        showWarnToast(`Could not check for new prices on every Worker. ${formatErrorMessage(failure)}`)
      }
      else {
        showInfoToast(prices()?.status.version === before
          ? 'The prices are up to date.'
          : 'Downloaded new prices.')
      }
      props.onPricesUpdated?.()
    }
    catch (err) {
      showWarnToast('Could not check for new prices', err)
    }
    finally {
      setCheckingPrices(false)
    }
  }

  const reportFanout = (verb: string, result: MultiWorkerFanoutResult<SetUsagePriceOverrideResponse>) => {
    const summary = formatWorkerFanoutSummary(`Price override ${verb}`, result, {
      workers: props.workers,
    })
    if (summary.tone === 'warn')
      showWarnToast(summary.message)
    else
      showInfoToast(summary.message)
  }

  const handleSubmit = async (e: Event) => {
    e.preventDefault()
    if (saving())
      return
    const pattern = modelPattern().trim()
    if (!pattern) {
      setValidationError('Model is required.')
      return
    }
    const alias = aliasTarget().trim()
    const parsedInput = parseRateMicros(inputRate(), 'Input rate')
    const parsedCacheRead = parseRateMicros(cacheReadRate(), 'Cache read rate')
    const parsedCacheWrite = parseRateMicros(cacheWriteRate(), 'Cache write rate')
    const parsedOutput = parseRateMicros(outputRate(), 'Output rate')
    const parsedReasoning = parseRateMicros(reasoningRate(), 'Reasoning rate')

    const firstErr = parsedInput.error
      ?? parsedCacheRead.error
      ?? parsedCacheWrite.error
      ?? parsedOutput.error
      ?? parsedReasoning.error
    if (firstErr) {
      setValidationError(firstErr)
      return
    }
    setValidationError('')
    setSaving(true)
    try {
      const override = create(UsagePriceOverrideSchema, {
        modelPattern: pattern,
        aliasTarget: alias,
        inputUsdPerMtokMicros: parsedInput.value,
        cacheReadUsdPerMtokMicros: parsedCacheRead.value,
        cacheWriteUsdPerMtokMicros: parsedCacheWrite.value,
        outputUsdPerMtokMicros: parsedOutput.value,
        reasoningUsdPerMtokMicros: parsedReasoning.value,
      })
      const result = await store().setPriceOverrideAllOnline(
        { override, delete: false },
        props.workers,
      )
      reportFanout('saved', result)
      props.onSaved?.(result)
      if (result.updatedWorkerIds.length > 0 || Object.keys(result.errors).length === 0)
        props.onClose()
    }
    catch (err) {
      showWarnToast('Failed to save price override', err)
    }
    finally {
      setSaving(false)
    }
  }

  const handleDelete = async () => {
    if (saving())
      return
    const pattern = (existing()?.modelPattern || modelPattern()).trim()
    if (!pattern)
      return
    setSaving(true)
    try {
      const override = create(UsagePriceOverrideSchema, { modelPattern: pattern })
      const result = await store().setPriceOverrideAllOnline(
        { override, delete: true },
        props.workers,
      )
      reportFanout('removed', result)
      props.onSaved?.(result)
      if (result.updatedWorkerIds.length > 0 || Object.keys(result.errors).length === 0)
        props.onClose()
    }
    catch (err) {
      showWarnToast('Failed to remove price override', err)
    }
    finally {
      setSaving(false)
    }
  }

  const offlineCount = () => props.workers.filter(w => !w.online).length

  return (
    <Dialog
      title="Set Model Price Override"
      onClose={props.onClose}
      busy={saving()}
      data-testid="usage-price-override-dialog"
    >
      <form onSubmit={handleSubmit}>
        <section class={styles.dialogForm}>
          <p class={styles.dialogHint}>
            Applies on all online Workers to tokens whose price LeapMux does not know or only estimates. A cost that the agent reports, and use that is paid with credits, do not change.
            <Show when={offlineCount() > 0}>
              {' '}
              (
              {offlineCount()}
              {' '}
              offline Worker
              {offlineCount() === 1
                ? ''
                : 's'}
              {' '}
              will be skipped.)
            </Show>
          </p>

          <div class={styles.dialogField}>
            <label class={styles.dialogLabel} for="usage-override-pattern">Model</label>
            <input
              id="usage-override-pattern"
              type="text"
              class={styles.mono}
              value={modelPattern()}
              onInput={e => setModelPattern(e.currentTarget.value)}
              placeholder="e.g. GLM-5.3-Flash"
              disabled={saving()}
              data-testid="usage-override-pattern-input"
            />
            <Show when={patternPrice()}>
              {found => (
                <span class={styles.dialogHint} data-testid="usage-override-pattern-price">
                  Price list:
                  {' '}
                  {describePrice(found())}
                </span>
              )}
            </Show>
          </div>

          <div class={styles.dialogField}>
            <span class={styles.dialogLabel}>Use the price of this model (optional)</span>
            <SelectMenu
              options={aliasOptions()}
              value={aliasTarget()}
              onChange={setAliasTarget}
              ariaLabel="Use the price of this model"
              emptyLabel="No models"
              filter
              filterPlaceholder="Search models…"
              query={aliasQuery}
              setQuery={setAliasQuery}
              onClose={() => setAliasQuery('')}
              disabled={saving()}
              optionTestIdPrefix="usage-override-alias-option"
              filterTestId="usage-override-alias-filter"
              data-testid="usage-override-alias"
            />
            <Show when={aliasTarget() && prices() && !isListed(aliasTarget())}>
              <span class={styles.dialogHint} data-testid="usage-override-alias-price">
                <Show when={aliasPrice()} fallback="The price list has no model with exactly this name.">
                  {found => <>{describePrice(found())}</>}
                </Show>
              </span>
            </Show>
            <span class={styles.dialogHint}>The list shows the input and the output price in USD per 1 million tokens. Without a model, enter your own prices below.</span>
          </div>

          <div class={styles.dialogGrid}>
            <div class={styles.dialogField}>
              <label class={styles.dialogLabel} for="usage-override-input">Input ($ / 1M)</label>
              <input
                id="usage-override-input"
                type="text"
                inputMode="decimal"
                class={styles.tabular}
                value={inputRate()}
                onInput={e => setInputRate(e.currentTarget.value)}
                placeholder="3.00"
                disabled={saving()}
                data-testid="usage-override-input-rate"
              />
            </div>
            <div class={styles.dialogField}>
              <label class={styles.dialogLabel} for="usage-override-cache-read">Cache read ($ / 1M)</label>
              <input
                id="usage-override-cache-read"
                type="text"
                inputMode="decimal"
                class={styles.tabular}
                value={cacheReadRate()}
                onInput={e => setCacheReadRate(e.currentTarget.value)}
                placeholder="0.30"
                disabled={saving()}
                data-testid="usage-override-cache-read-rate"
              />
            </div>
            <div class={styles.dialogField}>
              <label class={styles.dialogLabel} for="usage-override-cache-write">Cache write ($ / 1M)</label>
              <input
                id="usage-override-cache-write"
                type="text"
                inputMode="decimal"
                class={styles.tabular}
                value={cacheWriteRate()}
                onInput={e => setCacheWriteRate(e.currentTarget.value)}
                placeholder="3.75"
                disabled={saving()}
                data-testid="usage-override-cache-write-rate"
              />
            </div>
            <div class={styles.dialogField}>
              <label class={styles.dialogLabel} for="usage-override-output">Output ($ / 1M)</label>
              <input
                id="usage-override-output"
                type="text"
                inputMode="decimal"
                class={styles.tabular}
                value={outputRate()}
                onInput={e => setOutputRate(e.currentTarget.value)}
                placeholder="15.00"
                disabled={saving()}
                data-testid="usage-override-output-rate"
              />
            </div>
            <div class={styles.dialogField}>
              <label class={styles.dialogLabel} for="usage-override-reasoning">Reasoning ($ / 1M)</label>
              <input
                id="usage-override-reasoning"
                type="text"
                inputMode="decimal"
                class={styles.tabular}
                value={reasoningRate()}
                onInput={e => setReasoningRate(e.currentTarget.value)}
                placeholder="15.00"
                disabled={saving()}
                data-testid="usage-override-reasoning-rate"
              />
            </div>
          </div>

          <Show when={prices()}>
            {loaded => (
              <div class={styles.priceListRow} data-testid="usage-price-list">
                <span class={styles.dialogHint}>
                  Price list of
                  {' '}
                  {formatDay(loaded().status.updatedAt)}
                </span>
                <Show when={loaded().status.refreshEnabled}>
                  <Tooltip text="Download the newest prices on every online Worker. Each Worker also does this once a day.">
                    <button
                      type="button"
                      class={styles.outlineToggle}
                      disabled={checkingPrices() || saving()}
                      onClick={() => void handleCheckPrices()}
                      data-testid="usage-check-prices-btn"
                    >
                      <Icon icon={RefreshCw} size="xs" />
                      {checkingPrices()
                        ? 'Checking…'
                        : 'Check for New Prices'}
                    </button>
                  </Tooltip>
                </Show>
              </div>
            )}
          </Show>

          <Show when={validationError()}>
            <p class={errorText} role="alert">{validationError()}</p>
          </Show>
        </section>
        <footer class={styles.dialogFooter}>
          <Show when={existing() !== undefined}>
            <ConfirmButton
              class="outline"
              data-variant="danger"
              confirmLabel="Confirm Remove"
              disabled={saving()}
              onClick={() => void handleDelete()}
              data-testid="usage-override-delete-btn"
            >
              Remove Override
            </ConfirmButton>
          </Show>
          <div class={styles.dialogFooterRight}>
            <button
              type="button"
              class="outline"
              disabled={saving()}
              onClick={() => props.onClose()}
            >
              Cancel
            </button>
            <button
              type="submit"
              disabled={saving()}
              data-testid="usage-override-save-btn"
            >
              {saving()
                ? 'Saving…'
                : 'Save Override'}
            </button>
          </div>
        </footer>
      </form>
    </Dialog>
  )
}
