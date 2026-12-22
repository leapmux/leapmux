import type { JSX } from 'solid-js'
import type { UsageBurningTab } from '~/generated/proto/leapmux/v1/usage_pb'
import type { UsagePaceMode } from '~/lib/browserPreferences'
import type { DeduplicatedAccountQuota, DeduplicatedQuotaResult, DeduplicatedQuotaSnapshot } from '~/lib/usageAggregation'
import type { WorkerBurningTabItem, WorkerScheduledRetryItem } from '~/stores/usage.store'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import { createSignal, For, Show } from 'solid-js'
import { workerAgentInput } from '~/api/workerRpc'
import { computePercentage } from '~/components/chat/widgets/ContextUsageGrid'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { ClippedText } from '~/components/common/ClippedText'
import { ConfirmButton } from '~/components/common/ConfirmButton'
import { Icon } from '~/components/common/Icon'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { UsageQuotaProvenance } from '~/generated/proto/leapmux/v1/usage_pb'
import { formatCreditQuotaReadout, isBalanceOnlyCreditQuota, stripRedundantProviderPrefix } from '~/lib/usageAggregation'
import {
  formatCompactTokens,
  formatNativeAmount,
  formatQuotaResetLabel,
  formatRelativeAge,
  resolveQuotaMeterTone,
  UsageQuotaMeter,
} from './UsageQuotaMeter'
import * as styles from './UsageTabView.css'

export interface UsageLimitsPaneProps {
  quotas: DeduplicatedQuotaResult
  burningTabs: readonly WorkerBurningTabItem[]
  scheduledRetries: readonly WorkerScheduledRetryItem[]
  paceMode: UsagePaceMode
  redactPii: boolean
  refreshing: boolean
  refreshNotice?: string | undefined
  now?: Date | undefined
  onTogglePaceMode: () => void
  onRefreshQuotas: () => Promise<void> | void
  onFocusTab?: ((tabId: string) => void) | undefined
  onInterruptAgent?: ((workerId: string, agentId: string) => Promise<void> | void) | undefined
  onCancelRetry?: ((workerId: string, agentId: string, inputId: string) => Promise<void>) | undefined
}

function burningTabContextPercent(tab: UsageBurningTab): number | null {
  const contextTokens = Number(tab.contextTokens)
  const contextWindow = Number(tab.contextWindow)
  const usagePercent = tab.contextPercent
  if (contextTokens <= 0 && usagePercent === undefined)
    return null
  return computePercentage(
    {
      inputTokens: 0,
      cacheCreationInputTokens: 0,
      cacheReadInputTokens: 0,
      ...(contextTokens > 0
        ? { contextTokens }
        : {}),
      ...(contextWindow > 0
        ? { contextWindow }
        : {}),
      ...(usagePercent !== undefined
        ? { usagePercent }
        : {}),
    },
    undefined,
    tab.agentProvider,
  )
}

function provenanceLabel(p: UsageQuotaProvenance): string {
  switch (p) {
    case UsageQuotaProvenance.PASSIVE_STREAM:
      return 'stream'
    case UsageQuotaProvenance.ACTIVE_RPC:
      return 'rpc'
    case UsageQuotaProvenance.ACTIVE_HTTP:
      return 'http'
    case UsageQuotaProvenance.DISK_CACHE:
      return 'disk cache'
    case UsageQuotaProvenance.REACTIVE_ERROR:
      return 'limit error'
    default:
      return ''
  }
}

function formatScheduledTime(iso: string, nowMs: number): string {
  const ms = Date.parse(iso)
  if (!Number.isFinite(ms))
    return iso
  const d = new Date(ms)
  const hhmm = d.toLocaleTimeString('en-US', { hour: '2-digit', minute: '2-digit', hour12: false })
  const reset = formatQuotaResetLabel(iso, undefined, nowMs)
  return reset
    ? `${hhmm} (${reset.replace(/^Resets in /, '')})`
    : hhmm
}

export function UsageLimitsPane(props: UsageLimitsPaneProps): JSX.Element {
  const [cancellingIds, setCancellingIds] = createSignal<Set<string>>(new Set())
  const [interruptingIds, setInterruptingIds] = createSignal<Set<string>>(new Set())

  const nowMs = () => props.now?.getTime() ?? Date.now()

  const rollingAccounts = () => props.quotas.accounts.filter(a => a.rollingWindows.length > 0)
  const multiAccountPools = () => props.quotas.pooledProviders.filter(p => p.segments.length >= 2)

  const handleInterrupt = async (item: WorkerBurningTabItem) => {
    if (!props.onInterruptAgent)
      return
    const key = `${item.workerId}:${item.tab.agentId}`
    setInterruptingIds(prev => new Set(prev).add(key))
    try {
      await props.onInterruptAgent(item.workerId, item.tab.agentId)
      showInfoToast(`Sent interrupt signal to ${item.tab.title || item.tab.agentId}`)
    }
    catch (err) {
      showWarnToast('Failed to interrupt agent', err)
    }
    finally {
      setInterruptingIds((prev) => {
        const next = new Set(prev)
        next.delete(key)
        return next
      })
    }
  }

  const handleCancelRetry = async (item: WorkerScheduledRetryItem) => {
    const key = `${item.workerId}:${item.retry.agentId}:${item.retry.inputId}`
    setCancellingIds(prev => new Set(prev).add(key))
    try {
      if (props.onCancelRetry) {
        await props.onCancelRetry(item.workerId, item.retry.agentId, item.retry.inputId)
      }
      else {
        await workerAgentInput.deleteQueuedAgentInput(item.workerId, {
          agentId: item.retry.agentId,
          inputId: item.retry.inputId,
        })
      }
      showInfoToast(`Cancelled scheduled retry for ${item.retry.title || item.retry.agentId}`)
    }
    catch (err) {
      showWarnToast('Failed to cancel scheduled retry', err)
    }
    finally {
      setCancellingIds((prev) => {
        const next = new Set(prev)
        next.delete(key)
        return next
      })
    }
  }

  const accountSubtitle = (acct: DeduplicatedAccountQuota) => {
    const info = acct.account
    if (!info)
      return ''
    const parts: string[] = []
    if (info.emailRedacted)
      parts.push(props.redactPii ? '[redacted]' : info.emailRedacted)
    if (info.orgName)
      parts.push(props.redactPii ? '[redacted org]' : info.orgName)
    return parts.join(' · ')
  }

  const creditValueText = (item: DeduplicatedQuotaSnapshot): string => {
    const s = item.snapshot
    if (isBalanceOnlyCreditQuota(s))
      return formatCreditQuotaReadout(s)
    if (s.amountLimitMicros > 0n) {
      const usedStr = formatNativeAmount(s.amountUsedMicros, s.amountCurrency)
      const limitStr = formatNativeAmount(s.amountLimitMicros, s.amountCurrency)
      const pct = Math.round((Number(s.amountUsedMicros) / Number(s.amountLimitMicros)) * 100)
      return `${usedStr} / ${limitStr} (${pct}%)`
    }
    return formatNativeAmount(s.amountUsedMicros, s.amountCurrency)
  }

  return (
    <div data-testid="usage-limits-pane">
      {/* 1. Rolling Quota Windows */}
      <div class={styles.sectionHead}>
        <p class={styles.overline}>1. Rolling Quota Windows (Pooled &amp; Deduplicated Across Workers)</p>
        <div class={styles.bannerActions}>
          <button
            type="button"
            class={styles.outlineToggle}
            onClick={() => props.onTogglePaceMode()}
            data-testid="usage-pace-mode-btn"
          >
            Pace:
            {' '}
            {props.paceMode === 'workday'
              ? 'Workday (5d/wk)'
              : 'Continuous (24/7)'}
          </button>
          <Tooltip text="Refresh quotas across online Workers (honors 5m cache and provider retryAt)">
            <button
              type="button"
              class={styles.outlineToggle}
              disabled={props.refreshing}
              onClick={() => void props.onRefreshQuotas()}
              data-testid="usage-refresh-quotas-btn"
            >
              <Icon icon={RefreshCw} size="xs" />
              {props.refreshing ? 'Refreshing…' : 'Refresh (5m cache)'}
            </button>
          </Tooltip>
        </div>
      </div>

      <Show when={props.refreshNotice}>
        <div class={styles.inlineBanner} data-testid="usage-refresh-notice">
          <span>{props.refreshNotice}</span>
        </div>
      </Show>

      {/* Multi-Account Pooled Provider Bars */}
      <Show when={multiAccountPools().length > 0}>
        <div class={styles.limitsGrid} data-testid="usage-pooled-providers">
          <For each={multiAccountPools()}>
            {pool => (
              <div class={styles.quotaCard}>
                <div class={styles.quotaCardHead}>
                  <span class={styles.quotaCardTitle}>
                    <AgentProviderIcon provider={pool.agentProvider} size={14} />
                    <span>{pool.providerLabel}</span>
                    <span class={styles.tag}>
                      {pool.segments.length}
                      {' '}
                      Accounts Pooled
                    </span>
                  </span>
                  <span class={`${styles.sectionMeta} ${styles.tabular}`}>
                    Weighted
                    {' '}
                    {Math.round(pool.weightedUtilization * 100)}
                    % ·
                    {' '}
                    {pool.weightingMode === 'plan_tier'
                      ? 'Plan-weighted'
                      : 'Equal weight'}
                  </span>
                </div>
                <div class={styles.pooledTrack} aria-label={`${pool.providerLabel} pooled utilization`}>
                  <For each={pool.segments}>
                    {(seg) => {
                      const tone = () => resolveQuotaMeterTone({
                        status: seg.tightestWindow.snapshot.status,
                        stale: seg.tightestWindow.pace.isStale,
                        utilization: seg.utilization,
                      })
                      const segFillClass = () => [
                        styles.pooledSegFill,
                        tone() === 'danger'
                          ? styles.pooledSegFillDanger
                          : undefined,
                        tone() === 'warning'
                          ? styles.pooledSegFillWarn
                          : undefined,
                      ].filter(Boolean).join(' ')
                      const segName = () => {
                        const fromAccount = seg.account?.displayLabel || seg.account?.planTier || seg.account?.emailRedacted
                        if (fromAccount)
                          return fromAccount
                        const colonIdx = seg.accountKey.indexOf(':')
                        const rawIdentity = colonIdx >= 0
                          ? seg.accountKey.slice(colonIdx + 1).trim()
                          : seg.accountKey.trim()
                        return rawIdentity || 'Default'
                      }
                      return (
                        <div
                          class={styles.pooledSeg}
                          style={{
                            flex: String(seg.weight),
                          }}
                        >
                          <div class={segFillClass()} style={{ width: `${Math.min(100, Math.round(seg.utilization * 100))}%` }} />
                          <ClippedText
                            text={`${segName()} ${Math.round(seg.utilization * 100)}%`}
                            class={styles.pooledSegLabel}
                          />
                        </div>
                      )
                    }}
                  </For>
                </div>
              </div>
            )}
          </For>
        </div>
      </Show>

      {/* Per-Account Rolling Quota Cards */}
      <Show
        when={rollingAccounts().length > 0}
        fallback={<div class={styles.panelCard}><span class={styles.mutedText}>No rolling subscription quota windows observed yet.</span></div>}
      >
        <div class={styles.limitsGrid} data-testid="usage-rolling-windows-grid">
          <For each={rollingAccounts()}>
            {(acct) => {
              const freshestWindow = () => {
                let best: DeduplicatedQuotaSnapshot | undefined
                for (const w of acct.rollingWindows) {
                  if (!best || w.snapshot.observedAt > best.snapshot.observedAt)
                    best = w
                }
                return best
              }
              const freshestObserved = () => freshestWindow()?.snapshot.observedAt ?? ''
              const freshestProvenance = () => freshestWindow()?.snapshot.sourceProvenance
              return (
                <div class={styles.quotaCard} data-testid={`usage-quota-card-${acct.key}`}>
                  <div class={styles.quotaCardHead}>
                    <span class={styles.quotaCardTitle}>
                      <AgentProviderIcon provider={acct.agentProvider} size={14} />
                      <span>
                        {agentProviderLabel(acct.agentProvider)}
                        <Show when={acct.account?.displayLabel}>
                          {lbl => ` · ${lbl()}`}
                        </Show>
                      </span>
                      <Show when={acct.account?.planTier}>
                        {tier => <span class={styles.tag}>{tier()}</span>}
                      </Show>
                    </span>
                    <span class={`${styles.sectionMeta} ${styles.tabular}`}>
                      <Show when={freshestProvenance() !== undefined}>
                        {provenanceLabel(freshestProvenance()!)}
                        {' · '}
                      </Show>
                      {formatRelativeAge(freshestObserved(), nowMs()) || '—'}
                    </span>
                  </div>

                  <Show when={accountSubtitle(acct)}>
                    <span class={styles.sectionMeta}>
                      <Show when={props.redactPii} fallback={accountSubtitle(acct)}>
                        <span class={styles.piiRedacted}>{accountSubtitle(acct)}</span>
                      </Show>
                    </span>
                  </Show>

                  <For each={acct.rollingWindows}>
                    {(win) => {
                      const util = () => win.snapshot.utilization
                      const tone = () => resolveQuotaMeterTone({
                        status: win.snapshot.status,
                        stale: win.pace.isStale,
                        utilization: util(),
                      })
                      const pctText = () => util() !== undefined
                        ? `${Math.round(util()! * 100)}%`
                        : '—'
                      const valueEl = () => (
                        <span class={tone() === 'danger'
                          ? styles.toneDangerText
                          : tone() === 'warning'
                            ? styles.toneWarnText
                            : undefined}
                        >
                          <strong>{pctText()}</strong>
                          <Show when={win.snapshot.isUsingOverage}>
                            {' '}
                            <span class={`${styles.tag} ${styles.tagWarn}`}>Overage</span>
                          </Show>
                          <Show when={win.snapshot.bankedResets > 0}>
                            {' '}
                            <span class={styles.tag}>
                              {win.snapshot.bankedResets}
                              {' '}
                              banked
                            </span>
                          </Show>
                        </span>
                      )
                      const staleTip = () => win.pace.staleReason === 'disk_cache'
                        ? 'Observed from local disk cache (may be stale)'
                        : 'Observed more than 15 minutes ago'
                      return (
                        <UsageQuotaMeter
                          variant="full"
                          label={(
                            <span>
                              <strong>{win.snapshot.label || win.bucketKey}</strong>
                              <Show when={win.pace.isStale}>
                                {' '}
                                <span class={`${styles.tag} ${styles.tagWarn}`}>Stale</span>
                              </Show>
                            </span>
                          )}
                          valueText={valueEl()}
                          utilization={util()}
                          paceTick={win.pace.paceTick}
                          status={win.snapshot.status}
                          stale={win.pace.isStale}
                          staleTooltip={staleTip()}
                          subLeft={win.snapshot.isUsingOverage
                            ? 'Overage active'
                            : (win.pace.etaLabel ?? (win.hasOnlineWorker ? 'Live' : 'Offline cache'))}
                          subRight={formatQuotaResetLabel(win.snapshot.resetsAt, win.snapshot.resetsOn, nowMs())}
                          ariaLabel={`${agentProviderLabel(acct.agentProvider)} ${win.snapshot.label || win.bucketKey}`}
                        />
                      )
                    }}
                  </For>

                  <Show when={acct.creditBalances.length > 0}>
                    <For each={acct.creditBalances}>
                      {credit => (
                        <div class={styles.meterHeader} data-testid={`usage-account-balance-${credit.bucketKey}`}>
                          <span>
                            <strong>{stripRedundantProviderPrefix(credit.snapshot.label || credit.bucketKey, agentProviderLabel(credit.agentProvider))}</strong>
                            <Show when={credit.snapshot.isUsingOverage}>
                              {' '}
                              <span class={`${styles.tag} ${styles.tagWarn}`}>Overage active</span>
                            </Show>
                          </span>
                          <strong class={styles.tabular}>{creditValueText(credit)}</strong>
                        </div>
                      )}
                    </For>
                  </Show>

                  <div class={styles.quotaFoot}>
                    <span>
                      Workers:
                      {' '}
                      <span class={styles.mono}>{acct.workerLabel}</span>
                    </span>
                    <Show when={acct.rollingWindows.every(w => !w.hasOnlineWorker)}>
                      <span class={`${styles.tag} ${styles.tagWarn}`}>Cached offline</span>
                    </Show>
                  </div>
                </div>
              )
            }}
          </For>
        </div>
      </Show>

      {/* 2. Credit, Budget & Prepaid Balances + 3. PAYG & Routed Providers */}
      <div class={styles.sectionHead}>
        <p class={styles.overline}>2. Credit, Budget &amp; Prepaid Balances (Native Units — Never Fabricated %)</p>
      </div>
      <div class={styles.limitsGrid} data-testid="usage-credits-payg-grid">
        <Show
          when={props.quotas.creditBalances.length > 0}
          fallback={(
            <div class={styles.quotaCard}>
              <div class={styles.quotaCardHead}>
                <span class={styles.quotaCardTitle}>Credit &amp; Prepaid Balances</span>
              </div>
              <span class={styles.sectionMeta}>No credit or prepaid wallet balances reported.</span>
            </div>
          )}
        >
          <For each={props.quotas.creditBalances}>
            {(credit) => {
              const hasLimit = () => credit.snapshot.amountLimitMicros > 0n
              const ratio = () => hasLimit()
                ? Number(credit.snapshot.amountUsedMicros) / Number(credit.snapshot.amountLimitMicros)
                : undefined
              return (
                <div class={styles.quotaCard} data-testid={`usage-credit-card-${credit.bucketKey}`}>
                  <div class={styles.quotaCardHead}>
                    <span class={styles.quotaCardTitle}>
                      <AgentProviderIcon provider={credit.agentProvider} size={14} />
                      <span>{agentProviderLabel(credit.agentProvider)}</span>
                      <Show when={credit.account?.planTier}>
                        {tier => <span class={styles.tag}>{tier()}</span>}
                      </Show>
                    </span>
                    <span class={`${styles.sectionMeta} ${styles.tabular}`}>
                      {formatRelativeAge(credit.snapshot.observedAt, nowMs())}
                    </span>
                  </div>

                  <Show
                    when={hasLimit() && !isBalanceOnlyCreditQuota(credit.snapshot)}
                    fallback={(
                      <>
                        <div class={styles.meterHeader}>
                          <span>
                            {stripRedundantProviderPrefix(credit.snapshot.label || credit.bucketKey, agentProviderLabel(credit.agentProvider))}
                            <Show when={credit.snapshot.isUsingOverage}>
                              {' '}
                              <span class={`${styles.tag} ${styles.tagWarn}`}>Overage active</span>
                            </Show>
                          </span>
                          <strong class={styles.tabular}>{creditValueText(credit)}</strong>
                        </div>
                        <div class={styles.meterSub}>
                          <span>{credit.workerLabel}</span>
                          <span>{formatQuotaResetLabel(credit.snapshot.resetsAt, credit.snapshot.resetsOn, nowMs())}</span>
                        </div>
                      </>
                    )}
                  >
                    <UsageQuotaMeter
                      variant="full"
                      label={(
                        <span>
                          {stripRedundantProviderPrefix(credit.snapshot.label || credit.bucketKey, agentProviderLabel(credit.agentProvider))}
                          <Show when={credit.snapshot.isUsingOverage}>
                            {' '}
                            <span class={`${styles.tag} ${styles.tagWarn}`}>Overage active</span>
                          </Show>
                        </span>
                      )}
                      valueText={<strong>{creditValueText(credit)}</strong>}
                      utilization={ratio()}
                      paceTick={credit.pace.paceTick}
                      status={credit.snapshot.status}
                      stale={credit.pace.isStale}
                      subLeft={credit.snapshot.isUsingOverage ? 'Overage active' : credit.workerLabel}
                      subRight={formatQuotaResetLabel(credit.snapshot.resetsAt, credit.snapshot.resetsOn, nowMs())}
                      ariaLabel={`${agentProviderLabel(credit.agentProvider)} ${credit.snapshot.label || credit.bucketKey}`}
                    />
                  </Show>
                </div>
              )
            }}
          </For>
        </Show>

        {/* 3. Pay-As-You-Go & Routed Providers */}
        <div class={styles.quotaCard} data-testid="usage-payg-card">
          <div class={styles.quotaCardHead}>
            <span class={styles.quotaCardTitle}>3. Pay-As-You-Go &amp; Routed Providers</span>
            <span class={styles.tag}>No plan cap</span>
          </div>
          <Show
            when={props.quotas.paygSpends.length > 0}
            fallback={<span class={styles.sectionMeta}>No pay-as-you-go providers active.</span>}
          >
            <For each={props.quotas.paygSpends}>
              {payg => (
                <div class={styles.meterHeader}>
                  <span>
                    {agentProviderLabel(payg.agentProvider)}
                    <Show when={payg.snapshot.label}>
                      {lbl => ` · ${lbl()}`}
                    </Show>
                  </span>
                  <span class={styles.tabular}>
                    <strong>{formatNativeAmount(payg.snapshot.amountUsedMicros, payg.snapshot.amountCurrency || 'USD')}</strong>
                  </span>
                </div>
              )}
            </For>
          </Show>
        </div>
      </div>

      {/* Operational Panel: Burning Now & Waiting for Reset */}
      <div class={styles.panelCard} data-testid="usage-burning-panel">
        <div class={styles.sectionHead}>
          <p class={styles.overline}>Burning Now &amp; Waiting for Reset · Live Operational Control</p>
          <span class={styles.sectionMeta}>Connected directly to active LeapMux tabs &amp; retry scheduler</span>
        </div>

        <Show
          when={props.burningTabs.length > 0 || props.scheduledRetries.length > 0}
          fallback={<span class={styles.sectionMeta}>No active burning tabs or scheduled usage-limit retries right now.</span>}
        >
          <div class={styles.burnList}>
            <For each={props.burningTabs}>
              {(item, idx) => {
                const isHot = () => idx() === 0 && item.tab.activeTurn && item.tab.tokensPerMin > 0n
                const interruptKey = () => `${item.workerId}:${item.tab.agentId}`
                return (
                  <div
                    class={isHot()
                      ? `${styles.burnRow} ${styles.burnRowHot}`
                      : styles.burnRow}
                    data-testid={`usage-burning-row-${item.tab.agentId}`}
                  >
                    <div class={styles.burnLeft}>
                      <span class={styles.burnTitle}>
                        {item.tab.title || item.tab.agentId}
                        {' · '}
                        <span class={styles.mutedText}>
                          {agentProviderLabel(item.tab.agentProvider)}
                          {' ('}
                          {item.workerName}
                          )
                        </span>
                      </span>
                      <span class={styles.burnMeta}>
                        <strong>
                          {formatCompactTokens(item.tab.tokensPerMin)}
                          {' '}
                          tok/min
                        </strong>
                        <span>
                          · Window
                          {' '}
                          {formatCompactTokens(item.tab.sessionWindowTokens)}
                        </span>
                        <Show when={burningTabContextPercent(item.tab) !== null}>
                          <span>
                            · Context
                            {' '}
                            {Math.round(burningTabContextPercent(item.tab) ?? 0)}
                            %
                          </span>
                        </Show>
                        <span>
                          · Cache hit
                          {' '}
                          {Math.round(item.tab.cacheHitPercent)}
                          %
                        </span>
                        <Show when={item.tab.activeTurn}>
                          <span class={`${styles.tag} ${styles.tagWarn}`}>Active Turn</span>
                        </Show>
                      </span>
                    </div>
                    <div class={styles.burnActions}>
                      <Show when={props.onFocusTab}>
                        <button
                          type="button"
                          class="outline small"
                          onClick={() => props.onFocusTab?.(item.tab.agentId)}
                          data-testid={`usage-focus-tab-${item.tab.agentId}`}
                        >
                          Focus Tab
                        </button>
                      </Show>
                      <Show when={item.tab.activeTurn && props.onInterruptAgent}>
                        <ConfirmButton
                          class="outline small"
                          data-variant="danger"
                          confirmLabel="Confirm Interrupt"
                          disabled={interruptingIds().has(interruptKey())}
                          onClick={() => void handleInterrupt(item)}
                          data-testid={`usage-interrupt-tab-${item.tab.agentId}`}
                        >
                          Interrupt
                        </ConfirmButton>
                      </Show>
                    </div>
                  </div>
                )
              }}
            </For>

            <For each={props.scheduledRetries}>
              {(item) => {
                const cancelKey = () => `${item.workerId}:${item.retry.agentId}:${item.retry.inputId}`
                return (
                  <div class={styles.burnRow} data-testid={`usage-retry-row-${item.retry.inputId}`}>
                    <div class={styles.burnLeft}>
                      <span class={styles.burnTitle}>
                        {item.retry.title || item.retry.agentId}
                        {' · '}
                        <span class={styles.mutedText}>
                          {agentProviderLabel(item.retry.agentProvider)}
                          {' ('}
                          {item.workerName}
                          )
                        </span>
                      </span>
                      <span class={styles.burnMeta}>
                        <span class={`${styles.tag} ${styles.tagWarn}`}>Auto-retry scheduled</span>
                        <span>
                          Resumes at
                          {' '}
                          {formatScheduledTime(item.retry.scheduledAt, nowMs())}
                        </span>
                        <Show when={item.retry.reason}>
                          {reason => (
                            <span>
                              ·
                              {reason()}
                            </span>
                          )}
                        </Show>
                      </span>
                    </div>
                    <div class={styles.burnActions}>
                      <Show when={props.onFocusTab}>
                        <button
                          type="button"
                          class="outline small"
                          onClick={() => props.onFocusTab?.(item.retry.agentId)}
                          data-testid={`usage-focus-retry-${item.retry.inputId}`}
                        >
                          Focus Tab
                        </button>
                      </Show>
                      <button
                        type="button"
                        class="outline small"
                        disabled={cancellingIds().has(cancelKey())}
                        onClick={() => void handleCancelRetry(item)}
                        data-testid={`usage-cancel-retry-${item.retry.inputId}`}
                      >
                        {cancellingIds().has(cancelKey())
                          ? 'Cancelling…'
                          : 'Cancel Retry'}
                      </button>
                    </div>
                  </div>
                )
              }}
            </For>
          </div>
        </Show>
      </div>
    </div>
  )
}
