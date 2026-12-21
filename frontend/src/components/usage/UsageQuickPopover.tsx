import type { JSX } from 'solid-js'
import type { DropdownTriggerProps } from '~/components/common/DropdownMenu'
import type { PopoverPositionOptions } from '~/lib/popoverPosition'
import type { DeduplicatedAccountQuota, DeduplicatedQuotaSnapshot } from '~/lib/usageAggregation'
import type { UsageViewMode } from '~/stores/tab.types'
import type { UsageStore, UsageWorkerTarget } from '~/stores/usage.store'
import ArrowRight from 'lucide-solid/icons/arrow-right'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { AgentProviderIcon, agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { ClippedText } from '~/components/common/ClippedText'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { usePreferences } from '~/context/PreferencesContext'
import { formatCreditQuotaReadout, isBalanceOnlyCreditQuota } from '~/lib/usageAggregation'
import { buildWorkerNameMap, resolveUsageWorkerTargets, usageStore } from '~/stores/usage.store'
import {
  formatCompactTokens,
  formatNativeAmount,
  formatNativeAmountRatio,
  formatQuotaResetLabel,
  formatRelativeAge,
  resolveQuotaMeterTone,
  UsageQuotaMeter,
} from './UsageQuotaMeter'
import * as styles from './UsageSidebarFooter.css'

export interface UsageQuickPopoverProps {
  /** Render function receiving DropdownMenu trigger props to attach to the trigger button. */
  'trigger': (triggerProps: DropdownTriggerProps) => JSX.Element
  /** Known Workers (online and offline). Derived from `store.quotaByWorker` when omitted. */
  'workers'?: readonly UsageWorkerTarget[] | undefined
  /** True when the active workspace already has an open Usage tab (keeps Open Usage Tab enabled offline). */
  'hasExistingUsageTab'?: boolean | undefined
  /** Opens or focuses the workspace Usage tab in the requested mode. */
  'onOpenUsageTab'?: ((initialMode?: UsageViewMode) => void) | undefined
  /** Focuses a live burning or waiting agent tab. */
  'onFocusTab'?: ((tabId: string) => void) | undefined
  'placement'?: PopoverPositionOptions | undefined
  'store'?: UsageStore | undefined
  'now'?: (() => Date) | undefined
  'data-testid'?: string | undefined
}

/** Formats a short window badge (`5h`, `wk`, `24h`) for compact summaries. */
export function shortWindowBadge(snap: DeduplicatedQuotaSnapshot): string {
  const secs = Number(snap.snapshot.windowDurationSecs)
  if (secs > 0) {
    if (secs >= 6 * 24 * 3600 && secs <= 8 * 24 * 3600)
      return 'wk'
    if (secs >= 24 * 3600)
      return `${Math.round(secs / (24 * 3600))}d`
    if (secs >= 3600)
      return `${Math.round(secs / 3600)}h`
    return `${Math.max(1, Math.round(secs / 60))}m`
  }
  const raw = (snap.snapshot.label || snap.bucketKey).toLowerCase()
  if (raw.includes('week') || raw.includes('7d'))
    return 'wk'
  if (raw.includes('5h') || raw.includes('five'))
    return '5h'
  if (raw.includes('day') || raw.includes('daily'))
    return '1d'
  return snap.snapshot.label || snap.bucketKey
}

function formatCreditBalanceInline(item: DeduplicatedQuotaSnapshot): string {
  const prov = agentProviderLabel(item.agentProvider)
  const s = item.snapshot
  let base: string
  if (isBalanceOnlyCreditQuota(s)) {
    base = `${prov} ${formatCreditQuotaReadout(s)}`
  }
  else if (s.amountLimitMicros > 0n) {
    base = `${prov} ${formatNativeAmountRatio(s.amountUsedMicros, s.amountLimitMicros, s.amountCurrency, '/')}`
  }
  else {
    base = `${prov} ${formatNativeAmount(s.amountUsedMicros, s.amountCurrency)}`
  }
  return s.isUsingOverage
    ? `${base} (overage)`
    : base
}

function formatAccountWindowSummary(acct: DeduplicatedAccountQuota): string {
  const parts = acct.rollingWindows
    .slice(0, 2)
    .map((w) => {
      const pct = w.snapshot.utilization !== undefined
        ? `${Math.round(w.snapshot.utilization * 100)}%`
        : '—'
      return `${shortWindowBadge(w)} ${pct}`
    })
  return parts.join(' · ')
}

export function UsageQuickPopover(props: UsageQuickPopoverProps): JSX.Element {
  const store = () => props.store ?? usageStore
  const nowFn = () => props.now?.() ?? new Date()
  const prefs = usePreferences()
  const paceMode = () => prefs.usagePaceMode()
  const redactPii = () => prefs.usageRedactPii()

  const [isOpen, setIsOpen] = createSignal(false)
  const [refreshing, setRefreshing] = createSignal(false)
  let popoverEl: HTMLElement | undefined

  const allWorkers = createMemo<UsageWorkerTarget[]>(() =>
    resolveUsageWorkerTargets(props.workers, store().quotaByWorker),
  )

  const onlineWorkers = createMemo(() => allWorkers().filter(w => w.online))
  const offlineWorkers = createMemo(() => allWorkers().filter(w => !w.online))

  const workerNames = createMemo(() => buildWorkerNameMap(allWorkers()))

  const quotas = createMemo(() => {
    if (!isOpen()) {
      return {
        snapshots: [],
        rollingWindows: [],
        creditBalances: [],
        paygSpends: [],
        accounts: [],
        tightestWindows: [],
        pooledProviders: [],
      }
    }
    return store().getDeduplicatedQuotas({
      workerNames: workerNames(),
      paceMode: paceMode(),
      now: nowFn(),
    })
  })

  const rollingAccounts = createMemo(() =>
    quotas().accounts.filter(a => a.rollingWindows.length > 0).slice(0, 6),
  )

  const burningTabs = createMemo(() => (isOpen()
    ? store().burningTabs()
    : []))
  const scheduledRetries = createMemo(() => (isOpen()
    ? store().scheduledRetries()
    : []))

  const latestObservedAt = createMemo(() => {
    let latest = ''
    for (const s of quotas().snapshots) {
      if (s.snapshot.observedAt > latest)
        latest = s.snapshot.observedAt
    }
    return latest
  })

  const cachedOfflineSummary = createMemo(() => {
    const offline = offlineWorkers()
    if (offline.length === 0)
      return null
    let cachedCount = 0
    let latestCachedAt = ''
    let cachedSnapshots = 0
    for (const w of offline) {
      const rec = store().quotaByWorker[w.id]
      if (!rec)
        continue
      if (rec.cachedAt || rec.snapshots.length > 0) {
        cachedCount++
        cachedSnapshots += rec.snapshots.length
        const stamp = rec.cachedAt || rec.updatedAt
        if (stamp && stamp > latestCachedAt)
          latestCachedAt = stamp
      }
    }
    return {
      offlineCount: offline.length,
      offlineNames: offline.map(w => w.name),
      cachedCount,
      cachedSnapshots,
      latestCachedAt,
    }
  })

  const canOpenUsageTab = () =>
    Boolean(props.onOpenUsageTab) && (onlineWorkers().length > 0 || props.hasExistingUsageTab === true)

  const handleRefresh = async () => {
    if (refreshing() || onlineWorkers().length === 0)
      return
    setRefreshing(true)
    try {
      await store().refreshQuotas([], false, {
        workers: allWorkers(),
      })
    }
    catch (err) {
      showWarnToast('Failed to refresh quotas', err)
    }
    finally {
      setRefreshing(false)
    }
  }

  const handleOpenUsage = () => {
    if (!canOpenUsageTab())
      return
    try {
      popoverEl?.hidePopover()
    }
    catch {
      // Popover may already be closed in headless tests.
    }
    props.onOpenUsageTab?.('limits')
  }

  const handleFocusTab = (tabId: string) => {
    try {
      popoverEl?.hidePopover()
    }
    catch {
      // Ignore if already closed.
    }
    props.onFocusTab?.(tabId)
  }

  const openButton = () => (
    <button
      type="button"
      class={styles.openTabBtn}
      disabled={!canOpenUsageTab()}
      onClick={handleOpenUsage}
      data-testid="usage-popover-open-tab"
    >
      <span>Open Usage Tab</span>
      <Icon icon={ArrowRight} size="xs" />
    </button>
  )

  return (
    <DropdownMenu
      as="card"
      class={styles.popoverSurface}
      placement={props.placement ?? { placement: 'above', offset: 6 }}
      popoverRef={(el) => { popoverEl = el }}
      trigger={props.trigger}
      onToggle={(open) => {
        setIsOpen(open)
        if (!open || onlineWorkers().length === 0)
          return
        void store().refreshQuotas([], false, {
          workers: allWorkers(),
        }).catch(() => {
          // Passive and cached quotas remain visible; manual Refresh surfaces errors.
        })
      }}
      data-testid={props['data-testid'] ?? 'usage-quick-popover'}
      aria-label="Usage Limits"
    >
      <Show when={isOpen()}>
        <div class={styles.popoverHead}>
          <div class={styles.popoverTitleGroup}>
            <span class={styles.popoverTitle}>Usage Limits</span>
            <span class={styles.popoverMeta}>
              {allWorkers().length > 0
                ? `${onlineWorkers().length}/${allWorkers().length} Workers · ${quotas().accounts.length} account${quotas().accounts.length === 1
                  ? ''
                  : 's'}`
                : `${quotas().accounts.length} account${quotas().accounts.length === 1
                  ? ''
                  : 's'}`}
            </span>
          </div>
          <div class={styles.popoverHeadRight}>
            <Show when={latestObservedAt()}>
              {iso => (
                <span class={styles.popoverMeta}>
                  Updated
                  {' '}
                  {formatRelativeAge(iso(), nowFn().getTime())}
                </span>
              )}
            </Show>
            <IconButton
              icon={RefreshCw}
              size="sm"
              title={onlineWorkers().length === 0
                ? 'No online Workers to refresh'
                : 'Refresh quotas (5m cache)'}
              state={refreshing()
                ? IconButtonState.Loading
                : onlineWorkers().length === 0
                  ? IconButtonState.Disabled
                  : IconButtonState.Enabled}
              onClick={() => void handleRefresh()}
              data-testid="usage-popover-refresh"
            />
          </div>
        </div>

        <div class={styles.popoverBody}>
          {/* Rolling quota windows sorted by exhaustion risk */}
          <Show
            when={rollingAccounts().length > 0}
            fallback={(
              <div class={styles.popoverMeta} data-testid="usage-popover-empty">
                No active quota snapshots observed yet.
              </div>
            )}
          >
            <div class={styles.popoverQuotaList} data-testid="usage-popover-quotas">
              <For each={rollingAccounts()}>
                {(acct) => {
                  const tightest = () => acct.tightestWindow ?? acct.rollingWindows[0]!
                  const tone = () => resolveQuotaMeterTone({
                    status: tightest().snapshot.status,
                    stale: tightest().pace.isStale,
                    utilization: tightest().snapshot.utilization,
                  })
                  const valueClass = () => [
                    styles.popoverQuotaValue,
                    tone() === 'danger'
                      ? styles.stripPctDanger
                      : undefined,
                    tone() === 'warning'
                      ? styles.stripPctWarn
                      : undefined,
                    tone() === 'stale'
                      ? styles.stripPctStale
                      : undefined,
                  ].filter(Boolean).join(' ')
                  const accountLabel = () => {
                    if (redactPii())
                      return ''
                    return acct.account?.displayLabel || acct.account?.emailRedacted || ''
                  }
                  const resetLabel = () => formatQuotaResetLabel(
                    tightest().snapshot.resetsAt,
                    tightest().snapshot.resetsOn,
                    nowFn().getTime(),
                  )
                  const activeTabsCount = () => burningTabs().filter(
                    b => b.tab.agentProvider === acct.agentProvider,
                  ).length
                  const isUsingOverage = () => acct.rollingWindows.some(w => w.snapshot.isUsingOverage)
                    || acct.creditBalances.some(c => c.snapshot.isUsingOverage)
                  const subLeft = () => {
                    const parts: string[] = []
                    if (isUsingOverage())
                      parts.push('Overage active')
                    else if (tightest().pace.etaLabel)
                      parts.push(tightest().pace.etaLabel!)
                    if (activeTabsCount() > 0) {
                      parts.push(`${activeTabsCount()} active tab${activeTabsCount() === 1
                        ? ''
                        : 's'}`)
                    }
                    if (parts.length === 0 && acct.workerLabel)
                      parts.push(acct.workerLabel)
                    return parts.join(' · ')
                  }
                  const quotaNameText = () => {
                    const prov = agentProviderLabel(acct.agentProvider)
                    const label = accountLabel()
                    return label
                      ? `${prov} · ${label}`
                      : prov
                  }
                  return (
                    <div class={styles.popoverQuotaItem} data-testid={`usage-popover-quota-${acct.key}`}>
                      <div class={styles.popoverQuotaMeta}>
                        <span class={styles.popoverQuotaName}>
                          <AgentProviderIcon provider={acct.agentProvider} size={13} />
                          <ClippedText text={quotaNameText()}>
                            {agentProviderLabel(acct.agentProvider)}
                            <Show when={accountLabel()}>
                              <span class={styles.popoverMeta}>
                                {' · '}
                                {accountLabel()}
                              </span>
                            </Show>
                          </ClippedText>
                          <Show when={acct.account?.planTier}>
                            <span class={styles.popoverTag}>{acct.account!.planTier}</span>
                          </Show>
                          <Show when={isUsingOverage()}>
                            <span class={`${styles.popoverTag} ${styles.popoverTagWarn}`}>Overage</span>
                          </Show>
                        </span>
                        <span class={valueClass()}>
                          {formatAccountWindowSummary(acct)}
                        </span>
                      </div>
                      <UsageQuotaMeter
                        variant="compact"
                        utilization={tightest().snapshot.utilization}
                        paceTick={tightest().pace.paceTick}
                        status={tightest().snapshot.status}
                        stale={tightest().pace.isStale}
                        ariaLabel={`${agentProviderLabel(acct.agentProvider)} ${tightest().snapshot.label || tightest().bucketKey}`}
                      />
                      <div class={styles.popoverQuotaSub}>
                        <span class={tone() === 'danger'
                          ? styles.stripUrgencyDanger
                          : tone() === 'warning'
                            ? styles.stripUrgencyWarn
                            : undefined}
                        >
                          {subLeft()}
                        </span>
                        <span>{resetLabel()}</span>
                      </div>
                    </div>
                  )
                }}
              </For>
            </div>
          </Show>

          {/* Native Credit & Prepaid Balances */}
          <Show when={quotas().creditBalances.length > 0}>
            <div class={styles.popoverBalances} data-testid="usage-popover-balances">
              <strong>Balances:</strong>
              {' '}
              {quotas().creditBalances.map(formatCreditBalanceInline).join(' · ')}
            </div>
          </Show>

          {/* Active Burning Tabs */}
          <Show when={burningTabs().length > 0}>
            <div class={styles.popoverSection} data-testid="usage-popover-burning">
              <p class={styles.popoverSectionTitle}>Burning Now</p>
              <div class={styles.popoverOpList}>
                <For each={burningTabs().slice(0, 3)}>
                  {(item) => {
                    const opSubText = () => `${agentProviderLabel(item.tab.agentProvider)} · ${item.workerName} · ${formatCompactTokens(item.tab.tokensPerMin)} tok/min`
                    return (
                      <div class={styles.popoverOpRow}>
                        <div class={styles.popoverOpInfo}>
                          <ClippedText
                            text={item.tab.title || item.tab.agentId}
                            class={styles.popoverOpTitle}
                          />
                          <ClippedText
                            text={opSubText()}
                            class={styles.popoverOpSub}
                          />
                        </div>
                        <Show when={props.onFocusTab}>
                          <button
                            type="button"
                            class={`outline ${styles.popoverOpFocusBtn}`}
                            onClick={() => handleFocusTab(item.tab.agentId)}
                          >
                            Focus
                          </button>
                        </Show>
                      </div>
                    )
                  }}
                </For>
              </div>
            </div>
          </Show>

          {/* Scheduled Usage-Limit Retries */}
          <Show when={scheduledRetries().length > 0}>
            <div class={styles.popoverSection} data-testid="usage-popover-retries">
              <p class={styles.popoverSectionTitle}>Waiting for Reset</p>
              <div class={styles.popoverOpList}>
                <For each={scheduledRetries().slice(0, 3)}>
                  {(item) => {
                    const resetText = () => formatQuotaResetLabel(item.retry.scheduledAt, undefined, nowFn().getTime()) || item.retry.scheduledAt
                    const retrySubText = () => `Auto-retry ${item.workerName} · ${resetText()}`
                    return (
                      <div class={styles.popoverOpRow}>
                        <div class={styles.popoverOpInfo}>
                          <ClippedText
                            text={item.retry.title || item.retry.agentId}
                            class={styles.popoverOpTitle}
                          />
                          <ClippedText text={retrySubText()} class={styles.popoverOpSub}>
                            <span class={`${styles.popoverTag} ${styles.popoverTagWarn}`}>Auto-retry</span>
                            {' '}
                            {item.workerName}
                            {' · '}
                            {resetText()}
                          </ClippedText>
                        </div>
                        <Show when={props.onFocusTab}>
                          <button
                            type="button"
                            class={`outline ${styles.popoverOpFocusBtn}`}
                            onClick={() => handleFocusTab(item.retry.agentId)}
                          >
                            Focus
                          </button>
                        </Show>
                      </div>
                    )
                  }}
                </For>
              </div>
            </div>
          </Show>

          {/* Offline Worker badge + cached offline summary */}
          <Show when={cachedOfflineSummary()}>
            {summary => (
              <div class={styles.popoverOfflineBox} data-testid="usage-popover-offline-summary">
                <span>
                  <span class={styles.popoverTag}>Offline</span>
                  {' '}
                  {summary().offlineCount}
                  {' '}
                  Worker
                  {summary().offlineCount === 1
                    ? ''
                    : 's'}
                  {' '}
                  offline (
                  {summary().offlineNames.join(', ')}
                  )
                </span>
                <Show when={summary().cachedCount > 0}>
                  <span>
                    Showing cached offline summary
                    {summary().cachedSnapshots > 0
                      ? ` · ${summary().cachedSnapshots} cached quota${summary().cachedSnapshots === 1
                        ? ''
                        : 's'}`
                      : ''}
                    {summary().latestCachedAt
                      ? ` · cached ${formatRelativeAge(summary().latestCachedAt, nowFn().getTime())}`
                      : ''}
                  </span>
                </Show>
              </div>
            )}
          </Show>
        </div>

        <div class={styles.popoverFoot}>
          <span class={styles.popoverMeta} data-testid="usage-popover-worker-status">
            {offlineWorkers().length > 0
              ? `${offlineWorkers().length} Worker${offlineWorkers().length === 1
                ? ''
                : 's'} offline`
              : onlineWorkers().length > 0
                ? `${onlineWorkers().length} Worker${onlineWorkers().length === 1
                  ? ''
                  : 's'} online`
                : 'No Workers connected'}
          </span>
          <Show
            when={!canOpenUsageTab() && onlineWorkers().length === 0 && !props.hasExistingUsageTab}
            fallback={openButton()}
          >
            <Tooltip text="No online Workers available. Reconnect a Worker to open a new Usage tab.">
              {openButton()}
            </Tooltip>
          </Show>
        </div>
      </Show>
    </DropdownMenu>
  )
}
