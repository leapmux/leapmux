import type { JSX } from 'solid-js'
import type { UsageChartMetric, UsageSeriesKey } from './UsageStackedChart'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { UsagePaceMode } from '~/lib/browserPreferences'
import type {
  DeduplicatedQuotaResult,
  DeduplicatedQuotaSnapshot,
  MergedDimensionRow,
  MergedUsageOverview,
  UsageCostBadge,
} from '~/lib/usageAggregation'
import ArrowUpDown from 'lucide-solid/icons/arrow-up-down'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { PillGroup } from '~/components/common/PillGroup'
import {
  formatCreditQuotaReadout,
  formatUsageCost,
  formatUsdMicros,
  isBalanceOnlyCreditQuota,
  stripRedundantProviderPrefix,
  UNASSIGNED_WORKSPACE_LABEL,
} from '~/lib/usageAggregation'
import { UsageHeatmap } from './UsageHeatmap'
import {
  formatCompactTokens,
  formatNativeAmountRatio,
  formatPercent,
  formatQuotaResetLabel,
  formatRelativeAge,
  providerAccentColor,
  resolveQuotaMeterTone,
  UsageQuotaMeter,
} from './UsageQuotaMeter'
import { UsageStackedChart } from './UsageStackedChart'
import * as styles from './UsageTabView.css'

export type BreakdownDimension = 'model' | 'worker' | 'workspace'
type SortKey = 'label' | 'totalTokens' | 'cost' | 'cacheHit'

export interface UsageOverviewPaneProps {
  overview: MergedUsageOverview | null
  quotas: DeduplicatedQuotaResult
  metric: UsageChartMetric
  granularity: 'day' | 'hour'
  rangeDays: number
  /** Local `YYYY-MM-DD` start date of the queried overview window for Activity Calendar alignment. */
  rangeStartDayKey?: string | undefined
  selectedProviders: readonly AgentProvider[]
  scopeLeapMuxOnly: boolean
  redactPii: boolean
  paceMode: UsagePaceMode
  loading: boolean
  now?: Date | undefined
  hiddenSeries?: ReadonlySet<UsageSeriesKey> | undefined
  onToggleSeries?: ((series: UsageSeriesKey) => void) | undefined
  onSelectProvider: (provider: AgentProvider | null) => void
  onJumpToLimits: () => void
  onOpenPriceOverride: (modelId: string) => void
}

const DIMENSION_OPTIONS = [
  { key: 'model' as const, label: 'Model' },
  { key: 'worker' as const, label: 'Worker' },
  { key: 'workspace' as const, label: 'Workspace' },
] as const

function costBadgeText(badge: UsageCostBadge): string {
  switch (badge) {
    case 'reported':
      return 'Reported'
    case 'server_estimate':
      return 'Server Est.'
    case 'api_estimate':
      return 'API Est.'
    case 'override':
      return 'Override'
    case 'credits':
      return 'Credits'
    case 'mixed':
      return 'Mixed'
    case 'unpriced':
      return 'Plan quota'
  }
}

function limitCardMeta(item: DeduplicatedQuotaSnapshot, nowMs: number): {
  title: string
  value: string
  utilization: number | undefined
  subLeft: string
  subLeftTone: 'danger' | 'warn' | 'ok' | 'muted'
  subRight: string
} {
  const providerName = agentProviderLabel(item.agentProvider)
  const acct = item.account?.displayLabel || item.account?.planTier || ''
  const bucketLabel = stripRedundantProviderPrefix(item.snapshot.label || item.bucketKey, providerName)
  const title = acct
    ? `${providerName} · ${acct} (${bucketLabel})`
    : `${providerName} · ${bucketLabel}`

  const resetText = formatQuotaResetLabel(item.snapshot.resetsAt, item.snapshot.resetsOn, nowMs)

  if (isBalanceOnlyCreditQuota(item.snapshot)) {
    return {
      title,
      value: formatCreditQuotaReadout(item.snapshot),
      utilization: undefined,
      subLeft: item.snapshot.isUsingOverage
        ? 'Overage active'
        : item.workerLabel,
      subLeftTone: item.snapshot.isUsingOverage
        ? 'warn'
        : 'muted',
      subRight: resetText,
    }
  }

  if (item.snapshot.amountLimitMicros > 0n && item.snapshot.utilization === undefined) {
    const used = Number(item.snapshot.amountUsedMicros)
    const limit = Number(item.snapshot.amountLimitMicros)
    const ratio = limit > 0
      ? used / limit
      : 0
    return {
      title,
      value: formatNativeAmountRatio(item.snapshot.amountUsedMicros, item.snapshot.amountLimitMicros, item.snapshot.amountCurrency),
      utilization: ratio,
      subLeft: item.snapshot.isUsingOverage
        ? 'Overage active'
        : `${Math.round(ratio * 100)}% used`,
      subLeftTone: item.snapshot.isUsingOverage
        ? 'warn'
        : ratio >= 0.85
          ? 'danger'
          : ratio >= 0.7
            ? 'warn'
            : 'muted',
      subRight: resetText,
    }
  }

  const util = item.snapshot.utilization
  const value = util !== undefined
    ? `${Math.round(util * 100)}%`
    : '—'
  let subLeft = item.pace.etaLabel ?? ''
  let subLeftTone: 'danger' | 'warn' | 'ok' | 'muted' = 'muted'

  if (item.snapshot.isUsingOverage) {
    subLeft = 'Overage active'
    subLeftTone = 'warn'
  }
  else if (item.pace.runsOutBeforeReset) {
    subLeftTone = 'danger'
  }
  else if (item.pace.paceDelta !== null && item.pace.paceDelta > 0.05) {
    subLeft = subLeft || `Tight (+${Math.round(item.pace.paceDelta * 100)}% pace)`
    subLeftTone = 'warn'
  }
  else if (item.pace.etaLabel === 'Lasts to reset') {
    subLeftTone = 'ok'
  }

  return {
    title,
    value,
    utilization: util,
    subLeft: subLeft || item.workerLabel,
    subLeftTone,
    subRight: resetText,
  }
}

export function UsageOverviewPane(props: UsageOverviewPaneProps): JSX.Element {
  const [dimension, setDimension] = createSignal<BreakdownDimension>('model')
  const [sortKey, setSortKey] = createSignal<SortKey>('totalTokens')
  const [sortAsc, setSortAsc] = createSignal(false)

  const nowMs = () => props.now?.getTime() ?? Date.now()

  const tightestCards = createMemo(() => {
    const rolling = props.quotas.tightestWindows.slice(0, 4)
    if (rolling.length >= 4)
      return rolling
    const creditExtras = props.quotas.creditBalances
      .filter(c => c.snapshot.amountLimitMicros > 0n || isBalanceOnlyCreditQuota(c.snapshot))
      .slice(0, 4 - rolling.length)
    return [
      ...rolling,
      ...creditExtras,
    ]
  })

  const toggleSort = (key: SortKey) => {
    if (sortKey() === key) {
      setSortAsc(v => !v)
    }
    else {
      setSortKey(key)
      setSortAsc(key === 'label')
    }
  }

  const sortedDimensionRows = createMemo((): MergedDimensionRow[] => {
    const ov = props.overview
    if (!ov)
      return []
    const dim = dimension()
    const source = dim === 'model'
      ? ov.byModel
      : dim === 'worker'
        ? ov.byWorker
        : ov.byWorkspace
    const key = sortKey()
    const dir = sortAsc()
      ? 1
      : -1

    return [...source].sort((a, b) => {
      if (key === 'label')
        return a.label.localeCompare(b.label) * dir
      if (key === 'cost') {
        const ac = a.costUsdMicros ?? -1n
        const bc = b.costUsdMicros ?? -1n
        if (ac !== bc) {
          return (ac > bc
            ? 1
            : -1) * dir
        }
      }
      if (key === 'cacheHit') {
        if (a.cacheHitRate !== b.cacheHitRate)
          return (a.cacheHitRate - b.cacheHitRate) * dir
      }
      if (a.totalTokens !== b.totalTokens) {
        return (a.totalTokens > b.totalTokens
          ? 1
          : -1) * dir
      }
      return a.label.localeCompare(b.label)
    })
  })

  const workerStatusMap = createMemo(() => {
    const map = new Map<string, { online: boolean, cachedAt?: string, generatedAt: string }>()
    for (const s of props.overview?.workerStatuses ?? [])
      map.set(s.workerId, s)
    return map
  })

  const retentionDays = createMemo(() => {
    const statuses = props.overview?.workerStatuses ?? []
    if (statuses.length === 0)
      return undefined
    const positives = statuses.map(s => s.retentionDays).filter(d => d > 0)
    if (positives.length === 0)
      return 0
    return Math.min(...positives)
  })

  const heroPrimaryValue = () => {
    const ov = props.overview
    if (!ov)
      return '—'
    if (props.metric === 'cost')
      return formatUsageCost(ov, { unpricedLabel: 'Unpriced' })
    return formatCompactTokens(ov.totalTokens)
  }

  const heroDelta = () => {
    const ov = props.overview
    if (!ov)
      return null
    const pct = props.metric === 'cost'
      ? ov.costDeltaPercent
      : ov.tokensDeltaPercent
    if (pct === null || !Number.isFinite(pct))
      return null
    const rounded = Math.round(pct)
    const sign = rounded > 0
      ? '+'
      : ''
    return { text: `${sign}${rounded}% vs prior period`, isUp: rounded > 0 }
  }

  const outputPlusReasoning = () => {
    const ov = props.overview
    if (!ov)
      return { total: 0n, reasoningSharePct: 0 }
    const total = ov.tokens.nonReasoningOutputTokens + ov.tokens.reasoningTokens
    const share = total > 0n
      ? Math.round((Number(ov.tokens.reasoningTokens) / Number(total)) * 100)
      : 0
    return { total, reasoningSharePct: share }
  }

  const zeroCacheRate = () => {
    const ov = props.overview
    if (!ov || ov.turnCount <= 0n)
      return '0.0%'
    return `${((Number(ov.zeroCacheTurns) / Number(ov.turnCount)) * 100).toFixed(1)}%`
  }

  const avgPerActiveDay = () => {
    const ov = props.overview
    if (!ov || ov.activeDays <= 0)
      return '0'
    return formatCompactTokens(Number(ov.totalTokens) / ov.activeDays)
  }

  return (
    <div data-testid="usage-overview-pane">
      {/* Glanceable Tightest Active Limits Strip */}
      <Show when={tightestCards().length > 0}>
        <div class={styles.sectionHead}>
          <p class={styles.overline}>Tightest active limits · Click to inspect</p>
          <span class={styles.sectionMeta}>The limit that you reach first comes first · Each account counts once</span>
        </div>
        <div class={styles.limitsStrip} data-testid="usage-tightest-limits-strip">
          <For each={tightestCards()}>
            {(item) => {
              const info = () => limitCardMeta(item, nowMs())
              const tone = () => resolveQuotaMeterTone({
                status: item.snapshot.status,
                stale: item.pace.isStale,
                utilization: info().utilization,
              })
              const pctClass = () => [
                styles.limitMiniPct,
                tone() === 'danger'
                  ? styles.toneDangerText
                  : undefined,
                tone() === 'warning'
                  ? styles.toneWarnText
                  : undefined,
              ].filter(Boolean).join(' ')
              const subLeftClass = () => {
                const t = info().subLeftTone
                if (t === 'danger')
                  return styles.toneDangerText
                if (t === 'warn')
                  return styles.toneWarnText
                if (t === 'ok')
                  return styles.toneSuccessText
                return undefined
              }
              return (
                <button
                  type="button"
                  class={styles.limitMini}
                  onClick={() => props.onJumpToLimits()}
                  data-testid="usage-limit-mini-card"
                >
                  <div class={styles.limitMiniTop}>
                    <span class={styles.limitMiniName}>
                      <span
                        class={styles.dot}
                        style={{
                          'background-color': providerAccentColor(item.agentProvider),
                        }}
                      />
                      <ClippedText text={info().title} />
                    </span>
                    <span class={pctClass()}>{info().value}</span>
                  </div>
                  <Show when={!isBalanceOnlyCreditQuota(item.snapshot)}>
                    <UsageQuotaMeter
                      variant="compact"
                      utilization={info().utilization}
                      paceTick={item.pace.paceTick}
                      status={item.snapshot.status}
                      stale={item.pace.isStale}
                      staleTooltip={item.pace.staleReason === 'disk_cache'
                        ? 'Read from the local cache'
                        : 'This number is older than 15 minutes'}
                      ariaLabel={info().title}
                    />
                  </Show>
                  <div class={styles.meterSub}>
                    <span class={subLeftClass()}>{info().subLeft}</span>
                    <span>{info().subRight}</span>
                  </div>
                </button>
              )
            }}
          </For>
        </div>
      </Show>

      {/* Hero Split: Summary Card + Dominant Stacked Chart */}
      <Show
        when={props.overview}
        fallback={(
          <div class={styles.emptyPane}>
            {props.loading ? 'Loading usage overview…' : 'No usage data available yet.'}
          </div>
        )}
      >
        {ov => (
          <>
            <div class={styles.heroGrid}>
              <div class={styles.heroCard} data-testid="usage-hero-card">
                <p class={styles.overline}>
                  {props.metric === 'cost'
                    ? 'Estimated cost at API prices'
                    : 'Processed tokens'}
                </p>
                <p class={styles.heroNumber} data-testid="usage-hero-value">
                  {heroPrimaryValue()}
                </p>
                <div class={styles.heroSub}>
                  <span data-testid="usage-hero-sessions">
                    {ov().distinctSessions.toString()}
                    {' '}
                    sessions ·
                    {' '}
                    {ov().turnCount.toString()}
                    {' '}
                    turns
                    <Show when={props.scopeLeapMuxOnly}> (LeapMux only)</Show>
                  </span>
                  <Show when={heroDelta()}>
                    {delta => (
                      <span class={delta().isUp
                        ? `${styles.deltaPill} ${styles.deltaPillUp}`
                        : styles.deltaPill}
                      >
                        {delta().text}
                      </span>
                    )}
                  </Show>
                </div>

                <div class={styles.honestNote} data-testid="usage-honest-note">
                  API-equivalent estimate:
                  {' '}
                  <strong class={styles.tabular}>
                    {formatUsageCost(ov(), { unpricedLabel: 'Unpriced' })}
                  </strong>
                  {' '}
                  ·
                  {' '}
                  {Math.round(ov().pricedRatio * 100)}
                  % priced · Not your subscription bill.
                </div>

                <Show when={ov().overageTokens > 0n}>
                  <div class={styles.honestNote} data-testid="usage-overview-overage">
                    <span class={`${styles.tag} ${styles.tagWarn}`}>Overage</span>
                    {' '}
                    <strong class={styles.tabular}>{formatCompactTokens(ov().overageTokens)}</strong>
                    {' '}
                    tok (
                    {formatPercent(ov().overageShare, 1)}
                    ) · Tracked on live LeapMux sessions.
                  </div>
                </Show>

                <p class={styles.overline}>
                  {props.selectedProviders.length === 1 ? 'By agent · Click to reset' : 'By agent · Click to filter'}
                </p>
                <div class={styles.providerRank} data-testid="usage-provider-rank">
                  <Show
                    when={ov().byProvider.length > 0}
                    fallback={<span class={styles.sectionMeta}>No agent was active in this period.</span>}
                  >
                    <For each={ov().byProvider}>
                      {(row) => {
                        const sharePct = () => ov().totalTokens > 0n
                          ? Math.round((Number(row.totalTokens) / Number(ov().totalTokens)) * 100)
                          : 0
                        const isSelected = () => row.provider !== undefined && props.selectedProviders.includes(row.provider)
                        const valText = () => props.metric === 'cost'
                          ? formatUsageCost(row, { unpricedLabel: 'Plan' })
                          : formatCompactTokens(row.totalTokens)
                        return (
                          <button
                            type="button"
                            class={isSelected()
                              ? `${styles.rankRow} ${styles.rankRowSelected}`
                              : styles.rankRow}
                            onClick={() => {
                              if (row.provider !== undefined) {
                                props.onSelectProvider(isSelected() && props.selectedProviders.length === 1
                                  ? null
                                  : row.provider)
                              }
                            }}
                            aria-pressed={isSelected()}
                            data-provider-row={row.key}
                          >
                            <span
                              class={styles.dot}
                              style={{
                                'background-color': row.provider !== undefined
                                  ? providerAccentColor(row.provider)
                                  : 'var(--muted-foreground)',
                              }}
                            />
                            <span>
                              <ClippedText text={row.label} class={styles.rankName} />
                              <span class={styles.rankSub}>
                                {row.turnCount.toString()}
                                {' '}
                                turns ·
                                {' '}
                                {sharePct()}
                                %
                                <Show when={row.overageTokens > 0n}>
                                  {' · '}
                                  {formatCompactTokens(row.overageTokens)}
                                  {' '}
                                  overage
                                </Show>
                              </span>
                            </span>
                            <span class={styles.rankVal}>{valText()}</span>
                          </button>
                        )
                      }}
                    </For>
                  </Show>
                </div>
              </div>

              <UsageStackedChart
                timeSeries={ov().timeSeries}
                totals={ov().tokens}
                metric={props.metric}
                granularity={props.granularity}
                hiddenSeries={props.hiddenSeries}
                onToggleSeries={props.onToggleSeries}
              />
            </div>

            {/* 5-Metric Totals Strip */}
            <div class={styles.totalsStrip} data-testid="usage-totals-strip">
              <div>
                <div class={styles.metricCellLabel}>Cache hit rate</div>
                <div class={styles.metricCellVal}>{formatPercent(ov().cacheHitRate, 1)}</div>
                <div class={styles.metricCellSub}>
                  {zeroCacheRate()}
                  {' '}
                  zero-cache turns
                </div>
              </div>
              <div>
                <div class={styles.metricCellLabel}>Est. cache savings</div>
                <div class={styles.metricCellVal}>
                  {ov().cacheSavingsUsdMicros > 0n
                    ? formatUsdMicros(ov().cacheSavingsUsdMicros)
                    : '—'}
                </div>
                <div class={styles.metricCellSub}>
                  On
                  {' '}
                  {Math.round(ov().pricedRatio * 100)}
                  % priced tokens
                </div>
              </div>
              <div>
                <div class={styles.metricCellLabel}>Output + reasoning</div>
                <div class={styles.metricCellVal}>{formatCompactTokens(outputPlusReasoning().total)}</div>
                <div class={styles.metricCellSub}>
                  {outputPlusReasoning().reasoningSharePct}
                  % reasoning share
                </div>
              </div>
              <div>
                <div class={styles.metricCellLabel}>Subagent share</div>
                <div class={styles.metricCellVal}>{formatPercent(ov().subagentShare, 1)}</div>
                <div class={styles.metricCellSub}>
                  {ov().distinctSubagentRuns.toString()}
                  {' '}
                  child runs · counted once
                </div>
              </div>
              <div>
                <div class={styles.metricCellLabel}>Active days</div>
                <div class={styles.metricCellVal}>
                  {ov().activeDays}
                  {' '}
                  /
                  {' '}
                  {props.rangeDays}
                </div>
                <div class={styles.metricCellSub}>
                  Avg
                  {' '}
                  {avgPerActiveDay()}
                  {' '}
                  tok / active day
                </div>
              </div>
            </div>

            {/* Sortable Breakdown Table */}
            <div class={styles.panelCard} data-testid="usage-breakdown-panel">
              <div class={styles.sectionHead}>
                <p class={styles.overline}>Breakdown</p>
                <PillGroup
                  label="Breakdown dimension"
                  options={DIMENSION_OPTIONS}
                  selectedKey={dimension()}
                  onSelect={setDimension}
                  small
                />
              </div>

              <Show
                when={sortedDimensionRows().length > 0}
                fallback={<div class={styles.emptyPane}>Nothing to break down in this selection.</div>}
              >
                <div class={styles.tableWrap}>
                  <table class={styles.dataTable} data-testid={`usage-breakdown-${dimension()}`}>
                    <thead>
                      <tr>
                        <th class={styles.tableTh}>
                          <button type="button" class={styles.tableSortBtn} onClick={() => toggleSort('label')}>
                            {dimension() === 'model'
                              ? 'Model'
                              : dimension() === 'worker'
                                ? 'Worker'
                                : 'Workspace / Project'}
                            <Icon icon={ArrowUpDown} size="xs" />
                          </button>
                        </th>
                        <Show when={dimension() === 'model'}>
                          <th class={styles.tableTh}>Agent</th>
                          <th class={styles.tableThNum}>Uncached in</th>
                          <th class={styles.tableThNum}>Cache read</th>
                          <th class={styles.tableThNum}>Output / rsn</th>
                        </Show>
                        <Show when={dimension() === 'worker'}>
                          <th class={styles.tableThNum}>Turns</th>
                          <th class={styles.tableThNum}>
                            <button type="button" class={styles.tableSortBtn} onClick={() => toggleSort('cacheHit')}>
                              Cache hit
                              <Icon icon={ArrowUpDown} size="xs" />
                            </button>
                          </th>
                        </Show>
                        <Show when={dimension() === 'workspace'}>
                          <th class={styles.tableThNum}>Turns</th>
                        </Show>
                        <th class={styles.tableThNum}>
                          <button type="button" class={styles.tableSortBtn} onClick={() => toggleSort('totalTokens')}>
                            Total
                            <Icon icon={ArrowUpDown} size="xs" />
                          </button>
                        </th>
                        <th class={styles.tableThNum}>
                          <button type="button" class={styles.tableSortBtn} onClick={() => toggleSort('cost')}>
                            Est. cost
                            <Icon icon={ArrowUpDown} size="xs" />
                          </button>
                        </th>
                        <th class={styles.tableTh}>
                          {dimension() === 'worker'
                            ? 'Sync status'
                            : 'Share'}
                        </th>
                      </tr>
                    </thead>
                    <tbody>
                      <For each={sortedDimensionRows()}>
                        {(row) => {
                          const sharePct = () => ov().totalTokens > 0n
                            ? Math.round((Number(row.totalTokens) / Number(ov().totalTokens)) * 100)
                            : 0
                          const workerStatus = () => workerStatusMap().get(row.key)
                          const outRsn = () => row.tokens.nonReasoningOutputTokens + row.tokens.reasoningTokens
                          const displayWorkspace = () => {
                            if (props.redactPii && dimension() === 'workspace' && !row.isUnassigned && row.label !== UNASSIGNED_WORKSPACE_LABEL)
                              return <span class={styles.piiRedacted}>[redacted workspace]</span>
                            return <strong>{row.label}</strong>
                          }
                          return (
                            <tr class={styles.tableRow}>
                              <td class={styles.tableTd}>
                                <Show when={dimension() === 'model'} fallback={displayWorkspace()}>
                                  <strong class={styles.mono}>{row.label}</strong>
                                </Show>
                              </td>

                              <Show when={dimension() === 'model'}>
                                <td class={styles.tableTd}>
                                  {row.provider !== undefined
                                    ? agentProviderLabel(row.provider)
                                    : '—'}
                                </td>
                                <td class={styles.tableTdNum}>{formatCompactTokens(row.tokens.uncachedInputTokens)}</td>
                                <td class={styles.tableTdNum}>{formatCompactTokens(row.tokens.cacheReadTokens)}</td>
                                <td class={styles.tableTdNum}>{formatCompactTokens(outRsn())}</td>
                              </Show>

                              <Show when={dimension() === 'worker'}>
                                <td class={styles.tableTdNum}>{row.turnCount.toString()}</td>
                                <td class={styles.tableTdNum}>{formatPercent(row.cacheHitRate, 1)}</td>
                              </Show>

                              <Show when={dimension() === 'workspace'}>
                                <td class={styles.tableTdNum}>{row.turnCount.toString()}</td>
                              </Show>

                              <td class={styles.tableTdNum}>
                                <strong>{formatCompactTokens(row.totalTokens)}</strong>
                                <Show when={row.overageTokens > 0n}>
                                  {' '}
                                  <span class={`${styles.tag} ${styles.tagWarn}`}>
                                    {formatCompactTokens(row.overageTokens)}
                                    {' '}
                                    overage
                                  </span>
                                </Show>
                              </td>

                              <td class={styles.tableTdNum}>
                                <Show
                                  when={row.costBadge !== 'unpriced'}
                                  fallback={<span class={styles.tag}>Plan quota</span>}
                                >
                                  <span>{formatUsageCost(row)}</span>
                                  {' '}
                                  <span class={styles.tag}>{costBadgeText(row.costBadge)}</span>
                                </Show>
                                <Show when={dimension() === 'model'}>
                                  {' '}
                                  <button
                                    type="button"
                                    class={styles.inlineLinkBtn}
                                    onClick={() => props.onOpenPriceOverride(row.label)}
                                    data-testid={`usage-set-price-${row.label}`}
                                  >
                                    Set Price
                                  </button>
                                </Show>
                              </td>

                              <td class={styles.tableTd}>
                                <Show
                                  when={dimension() === 'worker'}
                                  fallback={(
                                    <>
                                      <span class={styles.shareBarBg}>
                                        <span class={styles.shareBarFill} style={{ width: `${Math.min(100, sharePct())}%` }} />
                                      </span>
                                      {sharePct()}
                                      %
                                    </>
                                  )}
                                >
                                  <Show
                                    when={workerStatus()?.online}
                                    fallback={(
                                      <span class={`${styles.tag} ${styles.tagWarn}`}>
                                        Offline
                                        <Show when={workerStatus()?.cachedAt}>
                                          {ts => ` · cached ${formatRelativeAge(ts(), nowMs())}`}
                                        </Show>
                                      </span>
                                    )}
                                  >
                                    <span class={`${styles.tag} ${styles.tagOk}`}>
                                      Live
                                      <Show when={workerStatus()?.generatedAt}>
                                        {ts => ` · ${formatRelativeAge(ts(), nowMs())}`}
                                      </Show>
                                    </span>
                                  </Show>
                                </Show>
                              </td>
                            </tr>
                          )
                        }}
                      </For>
                    </tbody>
                  </table>
                </div>
              </Show>
            </div>

            {/* 8-Week Activity Heatmap */}
            <UsageHeatmap
              buckets={ov().buckets}
              retentionDays={retentionDays()}
              rangeStartDayKey={props.rangeStartDayKey}
              paceMode={props.paceMode}
              now={props.now}
            />
          </>
        )}
      </Show>
    </div>
  )
}
