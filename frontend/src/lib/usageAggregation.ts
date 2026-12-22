import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type {
  QueryUsageOverviewResponse,
  UsageAccount,
  UsageEventDedupDigest,
  UsageHourlyBucket,
  UsageQuotaSnapshot,
  UsageTokenBuckets,
} from '~/generated/proto/leapmux/v1/usage_pb'
import type { UsagePaceMode } from '~/lib/browserPreferences'
import type { UsagePaceMetrics } from '~/lib/usagePace'
import { PROVIDER_DISPLAY_NAME } from '~/generated/contracts/providers'
import {
  UsageCostSource,
  UsageQuotaPrimitive,
  UsageQuotaProvenance,
  UsageQuotaStatus,
  UsageSourceOrigin,
} from '~/generated/proto/leapmux/v1/usage_pb'
import { computeUsagePace } from '~/lib/usagePace'

/**
 * User-confirmed account identity links mapping `"<provider>:<aliasIdentityKey>"`
 * (or raw alias identity key) to its canonical identity key.
 */
export type UsageAccountLinkMap = Readonly<Record<string, string>>

export interface TokenBucketTotals {
  uncachedInputTokens: bigint
  cacheReadTokens: bigint
  cacheWriteTokens: bigint
  nonReasoningOutputTokens: bigint
  reasoningTokens: bigint
}

export interface WorkerOverviewEntry {
  workerId: string
  workerName: string
  online: boolean
  cachedAt?: string
  response: QueryUsageOverviewResponse
}

export interface MergeUsageOverviewsOptions {
  /** Time-series bucket granularity in the client's local timezone. Defaults to `'day'`. */
  granularity?: 'day' | 'hour'
  /** Optional user-confirmed account links to unify account identities across Workers. */
  accountLinks?: UsageAccountLinkMap
}

export type UsageCostBadge
  = | 'reported'
    | 'server_estimate'
    | 'api_estimate'
    | 'override'
    | 'credits'
    | 'unpriced'
    | 'mixed'

export interface UsageCostSummary {
  /** Sum of priced micro-USD, or `null` when zero tokens were priced in USD (never renders as `$0.00`). */
  costUsdMicros: bigint | null
  totalTokens: bigint
  pricedTokens: bigint
  unpricedTokens: bigint
  /** Share of total tokens with USD pricing in `[0, 1]`. */
  pricedRatio: number
  /** True when some tokens have USD pricing and some do not (renders trailing `+`). */
  isPartialCost: boolean
  /** True when any priced portion uses catalog/override/server estimates (renders leading `~`). */
  isEstimatedCost: boolean
  costBadge: UsageCostBadge
  creditsByUnit: Readonly<Record<string, bigint>>
}

export interface LocalTimeBucketInfo {
  /** Local calendar date `YYYY-MM-DD`. */
  localDayKey: string
  /**
   * Local hour key with explicit UTC offset `YYYY-MM-DDTHH:00±HH:MM` so the
   * repeated fall-back hour on DST transition days stays distinct and ordered.
   */
  localHourKey: string
  /** Human-readable hour label (`HH:00`, or `HH:00 UTC-4` when needed). */
  localHourLabel: string
  /** Epoch milliseconds of the UTC hour start. */
  epochMs: number
  /** Local UTC offset in minutes east of UTC (for example `-240` for EDT, `-300` for EST). */
  offsetMinutes: number
}

export interface MergedBucketRow {
  workerId: string
  workerName: string
  utcHourBucket: string
  localDayKey: string
  localHourKey: string
  localHourLabel: string
  epochMs: number
  agentProvider: AgentProvider
  accountId: string
  effectiveAccountKey: string
  modelId: string
  workingDir: string
  workspaceHint: string
  sourceOrigin: UsageSourceOrigin
  tokens: TokenBucketTotals
  totalTokens: bigint
  pricedTokens: bigint
  costUsdMicros: bigint
  costSource: UsageCostSource
  turnCount: bigint
  subagentTokens: bigint
  overageTokens: bigint
  zeroCacheTurns: bigint
  cacheSavingsUsdMicros: bigint
  creditsAmountMicros: bigint
  creditsUnit: string
}

export interface MergedTimeSeriesBucket extends UsageCostSummary {
  /** Local day key (`YYYY-MM-DD`) when `granularity === 'day'`, else local hour key with offset. */
  key: string
  localDayKey: string
  label: string
  epochMs: number
  tokens: TokenBucketTotals
  turnCount: bigint
  subagentTokens: bigint
  overageTokens: bigint
  zeroCacheTurns: bigint
  cacheSavingsUsdMicros: bigint
}

export interface MergedDimensionRow extends UsageCostSummary {
  key: string
  /** Wire value for `UsageFilter` (`modelId`, `workspaceHint`, `workerId`, or provider string); empty when unassigned. */
  filterValue: string
  label: string
  provider?: AgentProvider
  /** True when the row groups events without a workspace hint or working directory. */
  isUnassigned?: boolean
  tokens: TokenBucketTotals
  turnCount: bigint
  subagentTokens: bigint
  overageTokens: bigint
  zeroCacheTurns: bigint
  cacheSavingsUsdMicros: bigint
  cacheHitRate: number
}

export interface MergedUsageAccount {
  agentProvider: AgentProvider
  effectiveIdentityKey: string
  identityKeys: string[]
  accountIds: string[]
  displayLabel: string
  emailRedacted: string
  planTier: string
  authMode: string
  orgName: string
  updatedAt: string
  workerIds: string[]
  workerNames: string[]
}

export interface WorkerOverviewStatus {
  workerId: string
  workerName: string
  online: boolean
  cachedAt?: string
  retentionDays: number
  generatedAt: string
}

export interface MergedUsageOverview extends UsageCostSummary {
  tokens: TokenBucketTotals
  distinctSessions: bigint
  distinctSubagentRuns: bigint
  turnCount: bigint
  subagentTokens: bigint
  overageTokens: bigint
  zeroCacheTurns: bigint
  cacheSavingsUsdMicros: bigint
  cacheHitRate: number
  subagentShare: number
  overageShare: number
  activeDays: number
  priorPeriodTotalTokens: bigint
  priorPeriodCostUsdMicros: bigint | null
  tokensDeltaPercent: number | null
  costDeltaPercent: number | null
  buckets: MergedBucketRow[]
  timeSeries: MergedTimeSeriesBucket[]
  byProvider: MergedDimensionRow[]
  byModel: MergedDimensionRow[]
  byWorker: MergedDimensionRow[]
  byWorkspace: MergedDimensionRow[]
  accounts: MergedUsageAccount[]
  overlappingWorkerIds: string[]
  deduplicatedEventCount: number
  deduplicatedPriorEventCount: number
  workerStatuses: WorkerOverviewStatus[]
}

export interface WorkerQuotaEntry {
  workerId: string
  workerName: string
  online: boolean
  cachedAt?: string
  snapshots: readonly UsageQuotaSnapshot[]
  accounts: readonly UsageAccount[]
}

export interface DeduplicateQuotasOptions {
  accountLinks?: UsageAccountLinkMap
  paceMode?: UsagePaceMode
  now?: Date | number
  /** When set, restricts deduplication and provider pooling to snapshots from this Worker. */
  workerId?: string
  /** When set, restricts deduplication and provider pooling to snapshots for this provider. */
  provider?: AgentProvider
}

export interface DeduplicatedQuotaSnapshot {
  key: string
  agentProvider: AgentProvider
  effectiveIdentityKey: string
  bucketKey: string
  snapshot: UsageQuotaSnapshot
  account: MergedUsageAccount | null
  pace: UsagePaceMetrics
  workerIds: string[]
  workerNames: string[]
  /** Contributing Worker names joined with `' + '` (for example `'imac + devbox'`). */
  workerLabel: string
  /** True when at least one contributing Worker for this quota is currently online. */
  hasOnlineWorker: boolean
  /** Most recent offline cache timestamp when all contributing Workers are offline. */
  cachedAt?: string
}

export interface DeduplicatedAccountQuota {
  key: string
  agentProvider: AgentProvider
  effectiveIdentityKey: string
  account: MergedUsageAccount | null
  rollingWindows: DeduplicatedQuotaSnapshot[]
  creditBalances: DeduplicatedQuotaSnapshot[]
  paygSpends: DeduplicatedQuotaSnapshot[]
  /** Most urgent rolling window for this account, or null when the account has no rolling windows. */
  tightestWindow: DeduplicatedQuotaSnapshot | null
  workerIds: string[]
  workerNames: string[]
  workerLabel: string
}

export interface PooledQuotaSegment {
  accountKey: string
  account: MergedUsageAccount | null
  tightestWindow: DeduplicatedQuotaSnapshot
  weight: number
  /** Normalized share of the pooled bar in `(0, 1]`. */
  share: number
  utilization: number
}

export interface PooledProviderQuota {
  agentProvider: AgentProvider
  providerLabel: string
  weightingMode: 'plan_tier' | 'equal'
  segments: PooledQuotaSegment[]
  /** Weighted utilization across segments in `[0, 1+]` (never summed past 100% by adding Workers). */
  weightedUtilization: number
  tightestWindow: DeduplicatedQuotaSnapshot
}

export interface DeduplicatedQuotaResult {
  /** All deduplicated snapshots sorted by urgency. */
  snapshots: DeduplicatedQuotaSnapshot[]
  /** Rolling-window snapshots sorted globally by exhaustion risk. */
  rollingWindows: DeduplicatedQuotaSnapshot[]
  /** Credit/prepaid balance snapshots in native units. */
  creditBalances: DeduplicatedQuotaSnapshot[]
  /** Pay-as-you-go / routed spend snapshots. */
  paygSpends: DeduplicatedQuotaSnapshot[]
  /** Per-account grouped quotas with each account's `tightestWindow`, sorted by urgency. */
  accounts: DeduplicatedAccountQuota[]
  /** Tightest window per account (global list sorted by exhaustion risk). */
  tightestWindows: DeduplicatedQuotaSnapshot[]
  /** Multi-account pooled bars grouped by provider. */
  pooledProviders: PooledProviderQuota[]
}

export const UNASSIGNED_WORKSPACE_LABEL = 'Unassigned'

const SHORT_MONTH_NAMES = [
  'Jan',
  'Feb',
  'Mar',
  'Apr',
  'May',
  'Jun',
  'Jul',
  'Aug',
  'Sep',
  'Oct',
  'Nov',
  'Dec',
] as const

const ZERO_TOKENS: TokenBucketTotals = {
  uncachedInputTokens: 0n,
  cacheReadTokens: 0n,
  cacheWriteTokens: 0n,
  nonReasoningOutputTokens: 0n,
  reasoningTokens: 0n,
}

function pad2(n: number): string {
  return String(n).padStart(2, '0')
}

/** Formats a local `Date` as `YYYY-MM-DD`. */
export function formatLocalYmd(date: Date): string {
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())}`
}

/** Formats a `YYYY-MM-DD` date string concisely as `Mon D` (for example `Dec 21`). */
export function formatShortMonthDay(ymd: string): string {
  const parts = ymd.split('-')
  if (parts.length !== 3)
    return ymd
  const monthIdx = Number(parts[1]) - 1
  const day = Number(parts[2])
  const month = SHORT_MONTH_NAMES[monthIdx]
  if (!month || !Number.isFinite(day))
    return ymd
  return `${month} ${day}`
}

function clampNonNegative(v: bigint): bigint {
  return v < 0n
    ? 0n
    : v
}

function readTokens(tb: UsageTokenBuckets | undefined): TokenBucketTotals {
  if (!tb)
    return { ...ZERO_TOKENS }
  return {
    uncachedInputTokens: clampNonNegative(tb.uncachedInputTokens),
    cacheReadTokens: clampNonNegative(tb.cacheReadTokens),
    cacheWriteTokens: clampNonNegative(tb.cacheWriteTokens),
    nonReasoningOutputTokens: clampNonNegative(tb.nonReasoningOutputTokens),
    reasoningTokens: clampNonNegative(tb.reasoningTokens),
  }
}

export function sumTokenBuckets(t: TokenBucketTotals): bigint {
  return t.uncachedInputTokens
    + t.cacheReadTokens
    + t.cacheWriteTokens
    + t.nonReasoningOutputTokens
    + t.reasoningTokens
}

function addTokens(target: TokenBucketTotals, delta: TokenBucketTotals): void {
  target.uncachedInputTokens += delta.uncachedInputTokens
  target.cacheReadTokens += delta.cacheReadTokens
  target.cacheWriteTokens += delta.cacheWriteTokens
  target.nonReasoningOutputTokens += delta.nonReasoningOutputTokens
  target.reasoningTokens += delta.reasoningTokens
}

function computeCacheHitRate(t: TokenBucketTotals): number {
  const denom = t.cacheReadTokens + t.uncachedInputTokens + t.cacheWriteTokens
  if (denom <= 0n)
    return 0
  return Number(t.cacheReadTokens) / Number(denom)
}

/** Builds a stable composite key for `(agentProvider, identityKey)`. */
export function accountCompositeKey(provider: AgentProvider, identityKey: string): string {
  return `${provider}:${identityKey}`
}

/**
 * Resolves user-confirmed account links (`KEY_USAGE_ACCOUNT_LINKS`) with cycle
 * protection, returning the canonical identity key for `(provider, identityKey)`.
 */
export function resolveEffectiveIdentityKey(
  provider: AgentProvider,
  identityKey: string,
  links?: UsageAccountLinkMap,
): string {
  const trimmed = identityKey.trim()
  if (!trimmed || !links)
    return trimmed

  const prefix = `${provider}:`
  let current = trimmed
  const visited = new Set<string>([current])

  for (let hop = 0; hop < 16; hop++) {
    const composite = `${prefix}${current}`
    let next: string | undefined
    if (Object.hasOwn(links, composite))
      next = links[composite]
    else if (Object.hasOwn(links, current))
      next = links[current]

    if (!next)
      break
    const normalized = next.startsWith(prefix)
      ? next.slice(prefix.length).trim()
      : next.trim()
    if (!normalized || visited.has(normalized))
      break
    visited.add(normalized)
    current = normalized
  }
  return current
}

/**
 * Converts a UTC hour bucket RFC 3339 string (`YYYY-MM-DDTHH:00:00Z`) into the
 * client's local calendar day and hour safely across DST transitions.
 */
export function utcHourBucketToLocal(utcHourBucket: string): LocalTimeBucketInfo {
  const parsedMs = Date.parse(utcHourBucket)
  if (!Number.isFinite(parsedMs)) {
    const fallbackDay = utcHourBucket.slice(0, 10) || '1970-01-01'
    return {
      localDayKey: fallbackDay,
      localHourKey: `${fallbackDay}T00:00+00:00`,
      localHourLabel: '00:00',
      epochMs: 0,
      offsetMinutes: 0,
    }
  }
  const date = new Date(parsedMs)
  const year = String(date.getFullYear()).padStart(4, '0')
  const month = pad2(date.getMonth() + 1)
  const day = pad2(date.getDate())
  const hour = pad2(date.getHours())
  // JS getTimezoneOffset() returns minutes WEST of UTC; negate for ISO offset.
  const offsetMinutes = -date.getTimezoneOffset()
  const sign = offsetMinutes >= 0
    ? '+'
    : '-'
  const absOffset = Math.abs(offsetMinutes)
  const offHours = pad2(Math.floor(absOffset / 60))
  const offMins = pad2(absOffset % 60)
  const localDayKey = `${year}-${month}-${day}`
  const localHourKey = `${localDayKey}T${hour}:00${sign}${offHours}:${offMins}`
  const localHourLabel = `${hour}:00`
  return {
    localDayKey,
    localHourKey,
    localHourLabel,
    epochMs: parsedMs,
    offsetMinutes,
  }
}

/**
 * Fast-path shared-filesystem overlap detector.
 * Inspects `sessionKeys` across all Worker responses (covering both the current
 * window and prior period when `include_prior_period = true`) and returns the
 * set of `workerId`s that share at least one session key with another Worker.
 */
export function detectOverlappingWorkers(responses: readonly WorkerOverviewEntry[]): Set<string> {
  const sessionToWorkers = new Map<string, Set<string>>()
  for (const entry of responses) {
    const seenOnWorker = new Set<string>()
    for (const rawKey of entry.response.sessionKeys) {
      const key = rawKey.trim()
      if (!key || seenOnWorker.has(key))
        continue
      seenOnWorker.add(key)
      let workers = sessionToWorkers.get(key)
      if (!workers) {
        workers = new Set<string>()
        sessionToWorkers.set(key, workers)
      }
      workers.add(entry.workerId)
    }
  }

  const overlapping = new Set<string>()
  for (const workers of sessionToWorkers.values()) {
    if (workers.size > 1) {
      for (const id of workers)
        overlapping.add(id)
    }
  }
  return overlapping
}

interface CostAccumulator {
  totalTokens: bigint
  pricedTokens: bigint
  costUsdMicros: bigint
  creditsByUnit: Record<string, bigint>
  sources: Set<UsageCostSource>
}

function createCostAccumulator(): CostAccumulator {
  return {
    totalTokens: 0n,
    pricedTokens: 0n,
    costUsdMicros: 0n,
    creditsByUnit: {},
    sources: new Set(),
  }
}

function isPricedUsdSource(source: UsageCostSource): boolean {
  return source === UsageCostSource.PROVIDER_REPORTED
    || source === UsageCostSource.SERVER_ESTIMATE
    || source === UsageCostSource.CATALOG_ESTIMATE
    || source === UsageCostSource.USER_OVERRIDE
}

function isEstimatedSource(source: UsageCostSource): boolean {
  return source === UsageCostSource.SERVER_ESTIMATE
    || source === UsageCostSource.CATALOG_ESTIMATE
    || source === UsageCostSource.USER_OVERRIDE
}

function addCostToAccumulator(
  acc: CostAccumulator,
  totalTokens: bigint,
  pricedTokens: bigint,
  costUsdMicros: bigint,
  costSource: UsageCostSource,
  creditsAmountMicros: bigint,
  creditsUnit: string,
): void {
  acc.totalTokens += totalTokens
  acc.pricedTokens += pricedTokens
  acc.costUsdMicros += costUsdMicros
  if (totalTokens > 0n || costUsdMicros > 0n || creditsAmountMicros > 0n) {
    if (costSource !== UsageCostSource.UNSPECIFIED)
      acc.sources.add(costSource)
  }
  if (creditsAmountMicros > 0n && creditsUnit)
    acc.creditsByUnit[creditsUnit] = (acc.creditsByUnit[creditsUnit] ?? 0n) + creditsAmountMicros
}

function finalizeCostSummary(acc: CostAccumulator): UsageCostSummary {
  const totalTokens = clampNonNegative(acc.totalTokens)
  const pricedTokens = acc.pricedTokens > totalTokens
    ? totalTokens
    : clampNonNegative(acc.pricedTokens)
  const unpricedTokens = clampNonNegative(totalTokens - pricedTokens)
  const pricedRatio = totalTokens > 0n
    ? Number(pricedTokens) / Number(totalTokens)
    : 0

  const hasUsdPricing = pricedTokens > 0n || acc.costUsdMicros > 0n
  const costUsdMicros = hasUsdPricing
    ? clampNonNegative(acc.costUsdMicros)
    : null
  const isPartialCost = pricedTokens > 0n && pricedTokens < totalTokens

  let isEstimatedCost = false
  for (const source of acc.sources) {
    if (isEstimatedSource(source)) {
      isEstimatedCost = true
      break
    }
  }

  let costBadge: UsageCostBadge
  if (!hasUsdPricing) {
    costBadge = Object.keys(acc.creditsByUnit).length > 0 || acc.sources.has(UsageCostSource.CREDITS_ONLY)
      ? 'credits'
      : 'unpriced'
  }
  else {
    const pricedSources = [...acc.sources].filter(isPricedUsdSource)
    if (pricedSources.length === 1) {
      switch (pricedSources[0]) {
        case UsageCostSource.PROVIDER_REPORTED:
          costBadge = 'reported'
          break
        case UsageCostSource.SERVER_ESTIMATE:
          costBadge = 'server_estimate'
          break
        case UsageCostSource.CATALOG_ESTIMATE:
          costBadge = 'api_estimate'
          break
        case UsageCostSource.USER_OVERRIDE:
          costBadge = 'override'
          break
        default:
          costBadge = 'mixed'
      }
    }
    else {
      costBadge = 'mixed'
    }
  }

  return {
    costUsdMicros,
    totalTokens,
    pricedTokens,
    unpricedTokens,
    pricedRatio,
    isPartialCost,
    isEstimatedCost,
    costBadge,
    creditsByUnit: acc.creditsByUnit,
  }
}

/** Formats micro-USD (1 USD = 1_000_000 micros) as a comma-grouped currency string. */
export function formatUsdMicros(micros: bigint): string {
  const usd = Number(micros) / 1_000_000
  const sign = usd < 0
    ? '-'
    : ''
  const abs = Math.abs(usd)
  if (abs > 0 && abs < 0.01)
    return `${sign}$${abs.toFixed(4)}`
  return `${sign}$${abs.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`
}

/** Formats a quota amount in micro-units using USD formatting or the provider's native unit. */
export function formatQuotaAmountMicros(micros: bigint, currency: string): string {
  const cur = currency.trim()
  if (!cur || cur.toUpperCase() === 'USD')
    return formatUsdMicros(micros)
  const val = Number(micros) / 1_000_000
  return `${val.toFixed(val > 0 && val < 1
    ? 2
    : 1)} ${cur}`
}

/**
 * Reports whether a `CREDIT_BALANCE` snapshot exposes only a remaining wallet
 * balance or unlimited entitlement without a finite allocation bar (so UI must
 * render a balance/unlimited readout rather than a fabricated progress bar).
 */
export function isBalanceOnlyCreditQuota(snapshot: UsageQuotaSnapshot): boolean {
  return snapshot.primitiveKind === UsageQuotaPrimitive.CREDIT_BALANCE
    && (snapshot.isUnlimited
      || (snapshot.amountLimitMicros <= 0n && snapshot.amountRemainingMicros !== undefined))
}

/**
 * Formats a `CREDIT_BALANCE` snapshot cleanly for display:
 * - Unlimited (`isUnlimited === true`): `"Unlimited"`.
 * - Balance-only (`amountLimitMicros <= 0 && amountRemainingMicros !== undefined`):
 *   `"$18.50 remaining"` (plus `"· $1.50 used"` when `amountUsedMicros > 0`).
 * - Limit-backed (`amountLimitMicros > 0`): `"$1.50 / $20.00"`.
 */
export function formatCreditQuotaReadout(snapshot: UsageQuotaSnapshot): string {
  if (snapshot.isUnlimited)
    return 'Unlimited'
  const cur = snapshot.amountCurrency || 'USD'
  if (isBalanceOnlyCreditQuota(snapshot)) {
    const remainingText = `${formatQuotaAmountMicros(snapshot.amountRemainingMicros!, cur)} remaining`
    if (snapshot.amountUsedMicros > 0n)
      return `${remainingText} · ${formatQuotaAmountMicros(snapshot.amountUsedMicros, cur)} used`
    return remainingText
  }
  if (snapshot.amountLimitMicros > 0n) {
    return `${formatQuotaAmountMicros(snapshot.amountUsedMicros, cur)} / ${formatQuotaAmountMicros(snapshot.amountLimitMicros, cur)}`
  }
  if (snapshot.amountUsedMicros > 0n)
    return `${formatQuotaAmountMicros(snapshot.amountUsedMicros, cur)} used`
  return 'Balance unavailable'
}

/**
 * Formats a {@link UsageCostSummary} honestly with `~` (estimated) and `+`
 * (partial pricing) markers. Returns `unpricedLabel` (never `'$0.00'`) when
 * `costUsdMicros` is `null` and no credits were recorded.
 */
export function formatUsageCost(
  summary: Pick<UsageCostSummary, 'costUsdMicros' | 'isPartialCost' | 'isEstimatedCost' | 'creditsByUnit'>,
  opts?: { unpricedLabel?: string },
): string {
  if (summary.costUsdMicros !== null) {
    const prefix = summary.isEstimatedCost
      ? '~'
      : ''
    const suffix = summary.isPartialCost
      ? '+'
      : ''
    return `${prefix}${formatUsdMicros(summary.costUsdMicros)}${suffix}`
  }
  const creditEntries = Object.entries(summary.creditsByUnit).filter(([, amount]) => amount > 0n)
  if (creditEntries.length > 0) {
    return creditEntries
      .map(([unit, micros]) => {
        const value = Number(micros) / 1_000_000
        return `${value.toFixed(value < 1
          ? 2
          : 1)} ${unit}`
      })
      .join(' · ')
  }
  return opts?.unpricedLabel ?? 'Unpriced'
}

function parseTimestampMs(iso: string | undefined): number {
  if (!iso)
    return 0
  const ms = Date.parse(iso)
  return Number.isFinite(ms)
    ? ms
    : 0
}

function mergeAccountInfo(
  accountsByKey: Map<string, MergedUsageAccount>,
  account: UsageAccount,
  workerId: string,
  workerName: string,
  accountLinks?: UsageAccountLinkMap,
): MergedUsageAccount {
  const effectiveIdentityKey = resolveEffectiveIdentityKey(
    account.agentProvider,
    account.identityKey || account.id,
    accountLinks,
  )
  const compositeKey = accountCompositeKey(account.agentProvider, effectiveIdentityKey)
  const existing = accountsByKey.get(compositeKey)
  if (!existing) {
    const created: MergedUsageAccount = {
      agentProvider: account.agentProvider,
      effectiveIdentityKey,
      identityKeys: account.identityKey
        ? [account.identityKey]
        : [],
      accountIds: account.id
        ? [account.id]
        : [],
      displayLabel: account.displayLabel,
      emailRedacted: account.emailRedacted,
      planTier: account.planTier,
      authMode: account.authMode,
      orgName: account.orgName,
      updatedAt: account.updatedAt,
      workerIds: [workerId],
      workerNames: [workerName],
    }
    accountsByKey.set(compositeKey, created)
    return created
  }

  if (account.identityKey && !existing.identityKeys.includes(account.identityKey))
    existing.identityKeys.push(account.identityKey)
  if (account.id && !existing.accountIds.includes(account.id))
    existing.accountIds.push(account.id)
  if (!existing.workerIds.includes(workerId)) {
    existing.workerIds.push(workerId)
    existing.workerNames.push(workerName)
  }

  const incomingNewer = parseTimestampMs(account.updatedAt) >= parseTimestampMs(existing.updatedAt)
  if (incomingNewer) {
    if (account.displayLabel)
      existing.displayLabel = account.displayLabel
    if (account.emailRedacted)
      existing.emailRedacted = account.emailRedacted
    if (account.planTier)
      existing.planTier = account.planTier
    if (account.authMode)
      existing.authMode = account.authMode
    if (account.orgName)
      existing.orgName = account.orgName
    if (account.updatedAt)
      existing.updatedAt = account.updatedAt
  }
  else {
    if (!existing.displayLabel && account.displayLabel)
      existing.displayLabel = account.displayLabel
    if (!existing.emailRedacted && account.emailRedacted)
      existing.emailRedacted = account.emailRedacted
    if (!existing.planTier && account.planTier)
      existing.planTier = account.planTier
    if (!existing.authMode && account.authMode)
      existing.authMode = account.authMode
    if (!existing.orgName && account.orgName)
      existing.orgName = account.orgName
  }
  return existing
}

function digestOriginPriority(origin: UsageSourceOrigin): number {
  if (origin === UsageSourceOrigin.LEAPMUX_LIVE)
    return 0
  if (origin === UsageSourceOrigin.NATIVE_SCAN)
    return 1
  return 2
}

interface IndexedDigest {
  workerIndex: number
  workerId: string
  workerName: string
  accountById: ReadonlyMap<string, UsageAccount>
  digest: UsageEventDedupDigest
}

interface IndexedPriorDigest {
  workerIndex: number
  agentProvider: AgentProvider
  dedupKey: string
  sourceOrigin: UsageSourceOrigin
  totalTokens: bigint
  costUsdMicros: bigint
}

function digestToMergedBucketRow(
  item: IndexedDigest,
  accountLinks?: UsageAccountLinkMap,
): MergedBucketRow {
  const { workerId, workerName, accountById, digest } = item
  const local = utcHourBucketToLocal(digest.utcHourBucket)
  const tokens = readTokens(digest.tokens)
  const totalTokens = sumTokenBuckets(tokens)
  const account = digest.accountId
    ? accountById.get(digest.accountId)
    : undefined
  const rawIdentity = account?.identityKey || digest.accountId
  const effectiveAccountKey = rawIdentity
    ? accountCompositeKey(
        digest.agentProvider,
        resolveEffectiveIdentityKey(digest.agentProvider, rawIdentity, accountLinks),
      )
    : ''
  const pricedTokens = clampNonNegative(digest.pricedTokens)

  return {
    workerId,
    workerName,
    utcHourBucket: digest.utcHourBucket,
    localDayKey: local.localDayKey,
    localHourKey: local.localHourKey,
    localHourLabel: local.localHourLabel,
    epochMs: local.epochMs,
    agentProvider: digest.agentProvider,
    accountId: digest.accountId,
    effectiveAccountKey,
    modelId: digest.modelId,
    workingDir: digest.workingDir,
    workspaceHint: digest.workspaceHint,
    sourceOrigin: digest.sourceOrigin,
    tokens,
    totalTokens,
    pricedTokens: pricedTokens > totalTokens
      ? totalTokens
      : pricedTokens,
    costUsdMicros: clampNonNegative(digest.costUsdMicros),
    costSource: digest.costSource,
    turnCount: 1n,
    subagentTokens: digest.isSubagent
      ? totalTokens
      : 0n,
    overageTokens: digest.isOverage
      ? totalTokens
      : 0n,
    zeroCacheTurns: digest.zeroCacheTurn
      ? 1n
      : 0n,
    cacheSavingsUsdMicros: clampNonNegative(digest.cacheSavingsUsdMicros),
    creditsAmountMicros: clampNonNegative(digest.creditsAmountMicros),
    creditsUnit: digest.creditsUnit,
  }
}

function digestBucketGroupKey(workerId: string, d: UsageEventDedupDigest): string {
  return [
    workerId,
    d.utcHourBucket,
    String(d.agentProvider),
    d.accountId,
    d.modelId,
    d.workingDir,
    d.workspaceHint,
    String(d.sourceOrigin),
    String(d.costSource),
    d.creditsUnit,
  ].join('\0')
}

function toMergedBucketRow(
  bucket: UsageHourlyBucket,
  workerId: string,
  workerName: string,
  accountById: ReadonlyMap<string, UsageAccount>,
  accountLinks?: UsageAccountLinkMap,
): MergedBucketRow {
  const local = utcHourBucketToLocal(bucket.utcHourBucket)
  const tokens = readTokens(bucket.tokens)
  const computedTotal = sumTokenBuckets(tokens)
  const totalTokens = bucket.totalTokens > 0n
    ? bucket.totalTokens
    : computedTotal
  const account = bucket.accountId
    ? accountById.get(bucket.accountId)
    : undefined
  const rawIdentity = account?.identityKey || bucket.accountId
  const effectiveAccountKey = rawIdentity
    ? accountCompositeKey(
        bucket.agentProvider,
        resolveEffectiveIdentityKey(bucket.agentProvider, rawIdentity, accountLinks),
      )
    : ''

  return {
    workerId,
    workerName,
    utcHourBucket: bucket.utcHourBucket,
    localDayKey: local.localDayKey,
    localHourKey: local.localHourKey,
    localHourLabel: local.localHourLabel,
    epochMs: local.epochMs,
    agentProvider: bucket.agentProvider,
    accountId: bucket.accountId,
    effectiveAccountKey,
    modelId: bucket.modelId,
    workingDir: bucket.workingDir,
    workspaceHint: bucket.workspaceHint,
    sourceOrigin: bucket.sourceOrigin,
    tokens,
    totalTokens: clampNonNegative(totalTokens),
    pricedTokens: clampNonNegative(bucket.pricedTokens),
    costUsdMicros: clampNonNegative(bucket.costUsdMicros),
    costSource: bucket.costSource,
    turnCount: clampNonNegative(bucket.turnCount),
    subagentTokens: clampNonNegative(bucket.subagentTokens),
    overageTokens: clampNonNegative(bucket.overageTokens),
    zeroCacheTurns: clampNonNegative(bucket.zeroCacheTurns),
    cacheSavingsUsdMicros: clampNonNegative(bucket.cacheSavingsUsdMicros),
    creditsAmountMicros: clampNonNegative(bucket.creditsAmountMicros),
    creditsUnit: bucket.creditsUnit,
  }
}

function computeDeltaPercent(current: bigint, prior: bigint): number | null {
  if (prior <= 0n)
    return null
  return ((Number(current) - Number(prior)) / Number(prior)) * 100
}

/**
 * Merges `QueryUsageOverviewResponse` payloads across multiple Workers.
 *
 * - Converts `utcHourBucket` into client-local day or hourly buckets safely across DST.
 * - Subtracts duplicate `dedupDigests` cleanly from buckets, `distinctSessions`,
 *   `distinctSubagentRuns`, `turnCount`, `subagentTokens`, `zeroCacheTurns`,
 *   and `cacheSavingsUsdMicros` without negative drift (preferring `LEAPMUX_LIVE`
 *   over `NATIVE_SCAN` when both appear for the same `(agentProvider, dedupKey)`).
 * - Subtracts duplicate `priorPeriodDedupDigests` from `priorPeriodTotalTokens`
 *   and `priorPeriodCostUsdMicros` without negative drift.
 */
export function mergeUsageOverviews(
  responses: readonly WorkerOverviewEntry[],
  opts?: MergeUsageOverviewsOptions,
): MergedUsageOverview {
  const granularity = opts?.granularity ?? 'day'
  const accountLinks = opts?.accountLinks
  const overlappingWorkerIds = [
    ...detectOverlappingWorkers(responses),
  ].sort()

  const accountsByKey = new Map<string, MergedUsageAccount>()
  const rawBuckets: MergedBucketRow[] = []
  const workerStatuses: WorkerOverviewStatus[] = []

  let distinctSessions = 0n
  let distinctSubagentRuns = 0n
  let priorPeriodTotalTokens = 0n
  let priorPeriodCostUsdMicros = 0n
  let hasPriorCost = false

  const indexedDigests: IndexedDigest[] = []
  const indexedPriorDigests: IndexedPriorDigest[] = []

  for (let workerIndex = 0; workerIndex < responses.length; workerIndex++) {
    const entry = responses[workerIndex]!
    const { workerId, workerName, online, cachedAt, response } = entry
    workerStatuses.push({
      workerId,
      workerName,
      online,
      ...(cachedAt !== undefined
        ? { cachedAt }
        : {}),
      retentionDays: response.retentionDays,
      generatedAt: response.generatedAt,
    })

    const accountById = new Map<string, UsageAccount>()
    for (const account of response.accounts) {
      accountById.set(account.id, account)
      mergeAccountInfo(accountsByKey, account, workerId, workerName, accountLinks)
    }

    priorPeriodTotalTokens += clampNonNegative(response.priorPeriodTotalTokens)
    if (response.priorPeriodCostUsdMicros > 0n) {
      priorPeriodCostUsdMicros += response.priorPeriodCostUsdMicros
      hasPriorCost = true
    }
    for (const prior of response.priorPeriodDedupDigests) {
      indexedPriorDigests.push({
        workerIndex,
        agentProvider: prior.agentProvider,
        dedupKey: prior.dedupKey,
        sourceOrigin: prior.sourceOrigin,
        totalTokens: clampNonNegative(prior.totalTokens),
        costUsdMicros: clampNonNegative(prior.costUsdMicros),
      })
    }

    // Workers that supplied event-level `dedupDigests` are aggregated directly
    // from their deduplicated digests in O(D), eliminating fuzzy reverse subtraction.
    if (response.dedupDigests.length > 0) {
      for (const digest of response.dedupDigests) {
        indexedDigests.push({
          workerIndex,
          workerId,
          workerName,
          accountById,
          digest,
        })
      }
      continue
    }

    for (const bucket of response.buckets)
      rawBuckets.push(toMergedBucketRow(bucket, workerId, workerName, accountById, accountLinks))

    distinctSessions += clampNonNegative(response.distinctSessions)
    distinctSubagentRuns += clampNonNegative(response.distinctSubagentRuns)
  }

  // Sort digests so `LEAPMUX_LIVE` wins over `NATIVE_SCAN`, then input order.
  indexedDigests.sort((a, b) => {
    const originDiff = digestOriginPriority(a.digest.sourceOrigin) - digestOriginPriority(b.digest.sourceOrigin)
    if (originDiff !== 0)
      return originDiff
    return a.workerIndex - b.workerIndex
  })

  const seenEventKeys = new Set<string>()
  const digestBuckets = new Map<string, MergedBucketRow>()
  const digestRootSessions = new Set<string>()
  const digestSubagentRuns = new Set<string>()
  let deduplicatedEventCount = 0

  for (const item of indexedDigests) {
    const { digest } = item
    const eventKey = `${digest.agentProvider}:${digest.dedupKey}`
    if (seenEventKeys.has(eventKey)) {
      deduplicatedEventCount++
      continue
    }
    seenEventKeys.add(eventKey)

    const row = digestToMergedBucketRow(item, accountLinks)
    const groupKey = digestBucketGroupKey(item.workerId, digest)
    const existing = digestBuckets.get(groupKey)
    if (!existing) {
      digestBuckets.set(groupKey, row)
    }
    else {
      addTokens(existing.tokens, row.tokens)
      existing.totalTokens += row.totalTokens
      existing.pricedTokens += row.pricedTokens
      existing.costUsdMicros += row.costUsdMicros
      existing.turnCount += row.turnCount
      existing.subagentTokens += row.subagentTokens
      existing.overageTokens += row.overageTokens
      existing.zeroCacheTurns += row.zeroCacheTurns
      existing.cacheSavingsUsdMicros += row.cacheSavingsUsdMicros
      existing.creditsAmountMicros += row.creditsAmountMicros
    }

    if (digest.parentSessionId) {
      digestRootSessions.add(`${digest.agentProvider}:${digest.parentSessionId}`)
    }
    else if (!digest.isSubagent) {
      if (digest.agentSessionId)
        digestRootSessions.add(`${digest.agentProvider}:${digest.agentSessionId}`)
      else
        digestRootSessions.add(`evt:${eventKey}`)
    }

    if (digest.isSubagent || digest.parentSessionId) {
      if (digest.agentSessionId)
        digestSubagentRuns.add(`${digest.agentProvider}:${digest.agentSessionId}`)
      else
        digestSubagentRuns.add(`sub:${eventKey}`)
    }
  }

  for (const row of digestBuckets.values())
    rawBuckets.push(row)
  distinctSessions += BigInt(digestRootSessions.size)
  distinctSubagentRuns += BigInt(digestSubagentRuns.size)

  // Deduplicate prior-period events across Workers, preferring `LEAPMUX_LIVE` over `NATIVE_SCAN`.
  indexedPriorDigests.sort((a, b) => {
    const originDiff = digestOriginPriority(a.sourceOrigin) - digestOriginPriority(b.sourceOrigin)
    if (originDiff !== 0)
      return originDiff
    return a.workerIndex - b.workerIndex
  })
  const seenPriorKeys = new Set<string>()
  let deduplicatedPriorEventCount = 0
  for (const prior of indexedPriorDigests) {
    const priorKey = `${prior.agentProvider}:${prior.dedupKey}`
    if (!seenPriorKeys.has(priorKey)) {
      seenPriorKeys.add(priorKey)
      continue
    }
    deduplicatedPriorEventCount++
    priorPeriodTotalTokens = clampNonNegative(priorPeriodTotalTokens - prior.totalTokens)
    priorPeriodCostUsdMicros = clampNonNegative(priorPeriodCostUsdMicros - prior.costUsdMicros)
  }

  const buckets = rawBuckets.filter(
    b => b.totalTokens > 0n || b.turnCount > 0n || b.costUsdMicros > 0n || b.creditsAmountMicros > 0n,
  )

  const totalTokensBucket: TokenBucketTotals = { ...ZERO_TOKENS }
  const totalCostAcc = createCostAccumulator()
  let turnCount = 0n
  let subagentTokens = 0n
  let overageTokens = 0n
  let zeroCacheTurns = 0n
  let cacheSavingsUsdMicros = 0n
  const activeDaySet = new Set<string>()

  interface TimeSeriesBuilder {
    key: string
    localDayKey: string
    label: string
    epochMs: number
    tokens: TokenBucketTotals
    costAcc: CostAccumulator
    turnCount: bigint
    subagentTokens: bigint
    overageTokens: bigint
    zeroCacheTurns: bigint
    cacheSavingsUsdMicros: bigint
  }
  interface DimensionBuilder {
    key: string
    filterValue: string
    label: string
    provider?: AgentProvider
    isUnassigned?: boolean
    tokens: TokenBucketTotals
    costAcc: CostAccumulator
    turnCount: bigint
    subagentTokens: bigint
    overageTokens: bigint
    zeroCacheTurns: bigint
    cacheSavingsUsdMicros: bigint
  }

  const timeSeriesMap = new Map<string, TimeSeriesBuilder>()
  const providerMap = new Map<string, DimensionBuilder>()
  const modelMap = new Map<string, DimensionBuilder>()
  const workerMap = new Map<string, DimensionBuilder>()
  const workspaceMap = new Map<string, DimensionBuilder>()

  function upsertDimension(
    map: Map<string, DimensionBuilder>,
    key: string,
    filterValue: string,
    label: string,
    bucket: MergedBucketRow,
    provider?: AgentProvider,
    isUnassigned?: boolean,
  ): void {
    let row = map.get(key)
    if (!row) {
      row = {
        key,
        filterValue,
        label,
        ...(provider !== undefined
          ? { provider }
          : {}),
        ...(isUnassigned
          ? { isUnassigned: true }
          : {}),
        tokens: { ...ZERO_TOKENS },
        costAcc: createCostAccumulator(),
        turnCount: 0n,
        subagentTokens: 0n,
        overageTokens: 0n,
        zeroCacheTurns: 0n,
        cacheSavingsUsdMicros: 0n,
      }
      map.set(key, row)
    }
    addTokens(row.tokens, bucket.tokens)
    addCostToAccumulator(
      row.costAcc,
      bucket.totalTokens,
      bucket.pricedTokens,
      bucket.costUsdMicros,
      bucket.costSource,
      bucket.creditsAmountMicros,
      bucket.creditsUnit,
    )
    row.turnCount += bucket.turnCount
    row.subagentTokens += bucket.subagentTokens
    row.overageTokens += bucket.overageTokens
    row.zeroCacheTurns += bucket.zeroCacheTurns
    row.cacheSavingsUsdMicros += bucket.cacheSavingsUsdMicros
  }

  for (const bucket of buckets) {
    addTokens(totalTokensBucket, bucket.tokens)
    addCostToAccumulator(
      totalCostAcc,
      bucket.totalTokens,
      bucket.pricedTokens,
      bucket.costUsdMicros,
      bucket.costSource,
      bucket.creditsAmountMicros,
      bucket.creditsUnit,
    )
    turnCount += bucket.turnCount
    subagentTokens += bucket.subagentTokens
    overageTokens += bucket.overageTokens
    zeroCacheTurns += bucket.zeroCacheTurns
    cacheSavingsUsdMicros += bucket.cacheSavingsUsdMicros
    if (bucket.totalTokens > 0n)
      activeDaySet.add(bucket.localDayKey)

    const tsKey = granularity === 'hour'
      ? bucket.localHourKey
      : bucket.localDayKey
    const tsLabel = granularity === 'hour'
      ? bucket.localHourLabel
      : bucket.localDayKey
    let ts = timeSeriesMap.get(tsKey)
    if (!ts) {
      ts = {
        key: tsKey,
        localDayKey: bucket.localDayKey,
        label: tsLabel,
        epochMs: bucket.epochMs,
        tokens: { ...ZERO_TOKENS },
        costAcc: createCostAccumulator(),
        turnCount: 0n,
        subagentTokens: 0n,
        overageTokens: 0n,
        zeroCacheTurns: 0n,
        cacheSavingsUsdMicros: 0n,
      }
      timeSeriesMap.set(tsKey, ts)
    }
    else if (bucket.epochMs < ts.epochMs) {
      ts.epochMs = bucket.epochMs
    }
    addTokens(ts.tokens, bucket.tokens)
    addCostToAccumulator(
      ts.costAcc,
      bucket.totalTokens,
      bucket.pricedTokens,
      bucket.costUsdMicros,
      bucket.costSource,
      bucket.creditsAmountMicros,
      bucket.creditsUnit,
    )
    ts.turnCount += bucket.turnCount
    ts.subagentTokens += bucket.subagentTokens
    ts.overageTokens += bucket.overageTokens
    ts.zeroCacheTurns += bucket.zeroCacheTurns
    ts.cacheSavingsUsdMicros += bucket.cacheSavingsUsdMicros

    const providerLabel = PROVIDER_DISPLAY_NAME[bucket.agentProvider] ?? `Provider ${bucket.agentProvider}`
    const providerKey = String(bucket.agentProvider)
    upsertDimension(providerMap, providerKey, providerKey, providerLabel, bucket, bucket.agentProvider)

    const modelKey = `${bucket.agentProvider}:${bucket.modelId || 'unknown'}`
    upsertDimension(modelMap, modelKey, bucket.modelId, bucket.modelId || 'Unknown model', bucket, bucket.agentProvider)

    upsertDimension(workerMap, bucket.workerId, bucket.workerId, bucket.workerName || bucket.workerId, bucket)

    const workspaceIsUnassigned = !bucket.workspaceHint && !bucket.workingDir
    const workspaceLabel = bucket.workspaceHint || bucket.workingDir || UNASSIGNED_WORKSPACE_LABEL
    upsertDimension(
      workspaceMap,
      workspaceLabel,
      bucket.workspaceHint || bucket.workingDir,
      workspaceLabel,
      bucket,
      undefined,
      workspaceIsUnassigned,
    )
  }

  const finalizeDimensions = (map: Map<string, DimensionBuilder>): MergedDimensionRow[] =>
    [
      ...map.values(),
    ]
      .map(row => ({
        key: row.key,
        filterValue: row.filterValue,
        label: row.label,
        ...(row.provider !== undefined
          ? { provider: row.provider }
          : {}),
        ...(row.isUnassigned
          ? { isUnassigned: true }
          : {}),
        tokens: row.tokens,
        ...finalizeCostSummary(row.costAcc),
        turnCount: row.turnCount,
        subagentTokens: row.subagentTokens,
        overageTokens: row.overageTokens,
        zeroCacheTurns: row.zeroCacheTurns,
        cacheSavingsUsdMicros: row.cacheSavingsUsdMicros,
        cacheHitRate: computeCacheHitRate(row.tokens),
      }))
      .sort((a, b) => {
        if (b.totalTokens !== a.totalTokens) {
          return b.totalTokens > a.totalTokens
            ? 1
            : -1
        }
        return a.label.localeCompare(b.label)
      })

  const timeSeries: MergedTimeSeriesBucket[] = [
    ...timeSeriesMap.values(),
  ]
    .sort((a, b) => a.epochMs - b.epochMs || a.key.localeCompare(b.key))
    .map(ts => ({
      key: ts.key,
      localDayKey: ts.localDayKey,
      label: ts.label,
      epochMs: ts.epochMs,
      tokens: ts.tokens,
      ...finalizeCostSummary(ts.costAcc),
      turnCount: ts.turnCount,
      subagentTokens: ts.subagentTokens,
      overageTokens: ts.overageTokens,
      zeroCacheTurns: ts.zeroCacheTurns,
      cacheSavingsUsdMicros: ts.cacheSavingsUsdMicros,
    }))

  const totalCost = finalizeCostSummary(totalCostAcc)
  const resolvedPriorCost = hasPriorCost && priorPeriodCostUsdMicros > 0n
    ? priorPeriodCostUsdMicros
    : null
  const tokensDeltaPercent = computeDeltaPercent(totalCost.totalTokens, priorPeriodTotalTokens)
  const costDeltaPercent = totalCost.costUsdMicros !== null && resolvedPriorCost !== null
    ? computeDeltaPercent(totalCost.costUsdMicros, resolvedPriorCost)
    : null

  return {
    ...totalCost,
    tokens: totalTokensBucket,
    distinctSessions,
    distinctSubagentRuns,
    turnCount,
    subagentTokens,
    overageTokens,
    zeroCacheTurns,
    cacheSavingsUsdMicros,
    cacheHitRate: computeCacheHitRate(totalTokensBucket),
    subagentShare: totalCost.totalTokens > 0n
      ? Number(subagentTokens) / Number(totalCost.totalTokens)
      : 0,
    overageShare: totalCost.totalTokens > 0n
      ? Number(overageTokens) / Number(totalCost.totalTokens)
      : 0,
    activeDays: activeDaySet.size,
    priorPeriodTotalTokens,
    priorPeriodCostUsdMicros: resolvedPriorCost,
    tokensDeltaPercent,
    costDeltaPercent,
    buckets,
    timeSeries,
    byProvider: finalizeDimensions(providerMap),
    byModel: finalizeDimensions(modelMap),
    byWorker: finalizeDimensions(workerMap),
    byWorkspace: finalizeDimensions(workspaceMap),
    accounts: [
      ...accountsByKey.values(),
    ].sort((a, b) =>
      a.agentProvider - b.agentProvider || a.effectiveIdentityKey.localeCompare(b.effectiveIdentityKey),
    ),
    overlappingWorkerIds,
    deduplicatedEventCount,
    deduplicatedPriorEventCount,
    workerStatuses,
  }
}

/**
 * Exhaustion-risk tier for global urgency sorting:
 *   0: `EXCEEDED` (or utilization >= 100%)
 *   1: projected to run out before reset
 *   2: `ALLOWED_WARNING` or utilization >= 80%
 *   3: `ALLOWED` (with known utilization or active status)
 *   4: `UNKNOWN` / `UNSPECIFIED` with no utilization
 */
export function quotaUrgencyTier(item: Pick<DeduplicatedQuotaSnapshot, 'snapshot' | 'pace'>): number {
  const { status, utilization } = item.snapshot
  if (status === UsageQuotaStatus.EXCEEDED || (typeof utilization === 'number' && utilization >= 1))
    return 0
  if (item.pace.runsOutBeforeReset)
    return 1
  if (status === UsageQuotaStatus.ALLOWED_WARNING || (typeof utilization === 'number' && utilization >= 0.8))
    return 2
  if (status === UsageQuotaStatus.ALLOWED || typeof utilization === 'number')
    return 3
  return 4
}

/**
 * Compares two deduplicated quota snapshots by exhaustion risk:
 * `EXCEEDED` -> `runsOutBeforeReset` -> `ALLOWED_WARNING >= 80%` -> `ALLOWED`,
 * tie-breaking by highest utilization descending, then soonest reset ascending.
 */
export function compareQuotaUrgency(a: DeduplicatedQuotaSnapshot, b: DeduplicatedQuotaSnapshot): number {
  const tierDiff = quotaUrgencyTier(a) - quotaUrgencyTier(b)
  if (tierDiff !== 0)
    return tierDiff

  const utilA = typeof a.snapshot.utilization === 'number' && Number.isFinite(a.snapshot.utilization)
    ? a.snapshot.utilization
    : -1
  const utilB = typeof b.snapshot.utilization === 'number' && Number.isFinite(b.snapshot.utilization)
    ? b.snapshot.utilization
    : -1
  if (utilB !== utilA)
    return utilB - utilA

  const resetA = a.snapshot.resetsAt
    ? Date.parse(a.snapshot.resetsAt)
    : Number.POSITIVE_INFINITY
  const resetB = b.snapshot.resetsAt
    ? Date.parse(b.snapshot.resetsAt)
    : Number.POSITIVE_INFINITY
  const normResetA = Number.isFinite(resetA)
    ? resetA
    : Number.POSITIVE_INFINITY
  const normResetB = Number.isFinite(resetB)
    ? resetB
    : Number.POSITIVE_INFINITY
  if (normResetA !== normResetB)
    return normResetA - normResetB

  if (a.agentProvider !== b.agentProvider)
    return a.agentProvider - b.agentProvider
  return a.key.localeCompare(b.key)
}

/** Returns a new array of quota snapshots sorted by global exhaustion risk. */
export function sortQuotasByUrgency(
  quotas: readonly DeduplicatedQuotaSnapshot[],
): DeduplicatedQuotaSnapshot[] {
  return [...quotas].sort(compareQuotaUrgency)
}

/**
 * Returns a relative capacity weight for a known subscription plan tier, or
 * `null` when the tier has no known multiplier (triggering equal-segment fallback).
 */
export function planWeightForTier(planTier: string | undefined): number | null {
  if (!planTier)
    return null
  const normalized = planTier.trim().toLowerCase().replace(/[\s_-]+/g, ' ')
  if (!normalized)
    return null

  // Explicit multiplier tokens such as "max 20x", "max 5x", "pro 2x".
  const multMatch = /\b(\d+)x\b/.exec(normalized)
  if (multMatch?.[1]) {
    const multiplier = Number(multMatch[1])
    if (Number.isFinite(multiplier) && multiplier > 0)
      return multiplier
  }
  if (normalized.includes('ultra'))
    return 5
  if (normalized.includes('max'))
    return 5
  if (normalized.includes('pro') || normalized.includes('plus') || normalized.includes('team') || normalized.includes('enterprise'))
    return 1
  if (normalized.includes('free'))
    return 0.5
  return null
}

/**
 * Pools multi-account rolling-window bars per provider.
 * Uses plan-tier weights when every account in a provider group has a known
 * weight; falls back to equal segment weights when any account's weight is unknown.
 */
export function poolProviderQuotas(
  accounts: readonly DeduplicatedAccountQuota[],
): PooledProviderQuota[] {
  const byProvider = new Map<AgentProvider, DeduplicatedAccountQuota[]>()
  for (const acct of accounts) {
    if (!acct.tightestWindow)
      continue
    let list = byProvider.get(acct.agentProvider)
    if (!list) {
      list = []
      byProvider.set(acct.agentProvider, list)
    }
    list.push(acct)
  }

  const pooled: PooledProviderQuota[] = []
  for (const [provider, group] of byProvider.entries()) {
    const rawWeights = group.map(item => planWeightForTier(item.account?.planTier))
    const allKnown = rawWeights.every((w): w is number => w !== null && w > 0)
    const weightingMode: 'plan_tier' | 'equal' = allKnown
      ? 'plan_tier'
      : 'equal'
    const weights = allKnown
      ? rawWeights
      : group.map(() => 1)
    const totalWeight = weights.reduce((sum, w) => sum + w, 0) || 1

    const segments: PooledQuotaSegment[] = group.map((item, idx) => {
      const weight = weights[idx]!
      const share = weight / totalWeight
      const rawUtil = item.tightestWindow!.snapshot.utilization
      const util = typeof rawUtil === 'number' && Number.isFinite(rawUtil)
        ? rawUtil
        : item.tightestWindow!.snapshot.status === UsageQuotaStatus.EXCEEDED
          ? 1
          : 0
      return {
        accountKey: item.key,
        account: item.account,
        tightestWindow: item.tightestWindow!,
        weight,
        share,
        utilization: util,
      }
    })

    const weightedUtilization = segments.reduce((sum, seg) => sum + seg.utilization * seg.share, 0)
    const sortedWindows = sortQuotasByUrgency(group.map(item => item.tightestWindow!))
    pooled.push({
      agentProvider: provider,
      providerLabel: PROVIDER_DISPLAY_NAME[provider] ?? `Provider ${provider}`,
      weightingMode,
      segments,
      weightedUtilization,
      tightestWindow: sortedWindows[0]!,
    })
  }

  return pooled.sort((a, b) => compareQuotaUrgency(a.tightestWindow, b.tightestWindow))
}

function isSnapshotFresher(
  incoming: { snapshot: UsageQuotaSnapshot, online: boolean, workerId: string },
  current: { snapshot: UsageQuotaSnapshot, online: boolean, workerId: string },
): boolean {
  const inObserved = parseTimestampMs(incoming.snapshot.observedAt)
  const curObserved = parseTimestampMs(current.snapshot.observedAt)
  if (inObserved !== curObserved)
    return inObserved > curObserved

  if (incoming.online !== current.online)
    return incoming.online

  const inDisk = incoming.snapshot.sourceProvenance === UsageQuotaProvenance.DISK_CACHE
  const curDisk = current.snapshot.sourceProvenance === UsageQuotaProvenance.DISK_CACHE
  if (inDisk !== curDisk)
    return !inDisk

  return incoming.workerId.localeCompare(current.workerId) < 0
}

/**
 * Deduplicates `UsageQuotaSnapshot` records across Workers by
 * `(agentProvider, effectiveIdentityKey, bucketKey)`, resolving each
 * snapshot's `UsageAccount` via `accountId` and applying user-confirmed
 * account links. Keeps the freshest `observedAt`, records contributing Worker
 * names (`imac + devbox`), never sums or averages quota utilization across
 * Workers, selects `tightestWindow` per account, sorts globally by exhaustion
 * risk, and builds pooled multi-account provider bars.
 */
export function deduplicateQuotas(
  entries: readonly WorkerQuotaEntry[],
  opts?: DeduplicateQuotasOptions,
): DeduplicatedQuotaResult {
  const accountLinks = opts?.accountLinks
  const paceMode = opts?.paceMode ?? 'workday'
  const now = opts?.now
  const filterWorkerId = opts?.workerId
  const filterProvider = opts?.provider

  const mergedAccounts = new Map<string, MergedUsageAccount>()
  interface DedupCandidate {
    agentProvider: AgentProvider
    effectiveIdentityKey: string
    bucketKey: string
    winner: {
      snapshot: UsageQuotaSnapshot
      online: boolean
      workerId: string
      cachedAt?: string
    }
    workerIds: string[]
    workerNames: string[]
    hasOnlineWorker: boolean
    latestCachedAt?: string
  }

  const candidates = new Map<string, DedupCandidate>()

  for (const entry of entries) {
    if (filterWorkerId !== undefined && entry.workerId !== filterWorkerId)
      continue
    const accountById = new Map<string, UsageAccount>()
    for (const account of entry.accounts) {
      if (filterProvider !== undefined && account.agentProvider !== filterProvider)
        continue
      accountById.set(account.id, account)
      mergeAccountInfo(mergedAccounts, account, entry.workerId, entry.workerName, accountLinks)
    }

    for (const snapshot of entry.snapshots) {
      if (filterProvider !== undefined && snapshot.agentProvider !== filterProvider)
        continue
      const account = snapshot.accountId
        ? accountById.get(snapshot.accountId)
        : undefined
      const rawIdentity = account?.identityKey || snapshot.accountId || ''
      const effectiveIdentityKey = rawIdentity
        ? resolveEffectiveIdentityKey(snapshot.agentProvider, rawIdentity, accountLinks)
        : ''
      const dedupKey = `${snapshot.agentProvider}:${effectiveIdentityKey}:${snapshot.bucketKey}`
      const existing = candidates.get(dedupKey)
      if (!existing) {
        candidates.set(dedupKey, {
          agentProvider: snapshot.agentProvider,
          effectiveIdentityKey,
          bucketKey: snapshot.bucketKey,
          winner: {
            snapshot,
            online: entry.online,
            workerId: entry.workerId,
            ...(entry.cachedAt !== undefined
              ? { cachedAt: entry.cachedAt }
              : {}),
          },
          workerIds: [entry.workerId],
          workerNames: [entry.workerName || entry.workerId],
          hasOnlineWorker: entry.online,
          ...(entry.cachedAt !== undefined
            ? { latestCachedAt: entry.cachedAt }
            : {}),
        })
        continue
      }

      if (!existing.workerIds.includes(entry.workerId)) {
        existing.workerIds.push(entry.workerId)
        existing.workerNames.push(entry.workerName || entry.workerId)
      }
      if (entry.online)
        existing.hasOnlineWorker = true
      if (entry.cachedAt && parseTimestampMs(entry.cachedAt) > parseTimestampMs(existing.latestCachedAt))
        existing.latestCachedAt = entry.cachedAt

      const incoming = {
        snapshot,
        online: entry.online,
        workerId: entry.workerId,
        ...(entry.cachedAt !== undefined
          ? { cachedAt: entry.cachedAt }
          : {}),
      }
      if (isSnapshotFresher(incoming, existing.winner))
        existing.winner = incoming
    }
  }

  const allSnapshots: DeduplicatedQuotaSnapshot[] = []
  for (const [key, candidate] of candidates.entries()) {
    const accountKey = accountCompositeKey(candidate.agentProvider, candidate.effectiveIdentityKey)
    const account = mergedAccounts.get(accountKey) ?? null
    const snap = candidate.winner.snapshot
    const pace = computeUsagePace({
      utilization: snap.utilization,
      windowDurationSecs: Number(snap.windowDurationSecs),
      resetsAt: snap.resetsAt,
      observedAt: snap.observedAt,
      sourceProvenance: snap.sourceProvenance,
      paceMode,
      ...(now !== undefined
        ? { now }
        : {}),
    })
    allSnapshots.push({
      key,
      agentProvider: candidate.agentProvider,
      effectiveIdentityKey: candidate.effectiveIdentityKey,
      bucketKey: candidate.bucketKey,
      snapshot: snap,
      account,
      pace,
      workerIds: candidate.workerIds,
      workerNames: candidate.workerNames,
      workerLabel: candidate.workerNames.join(' + '),
      hasOnlineWorker: candidate.hasOnlineWorker,
      ...(!candidate.hasOnlineWorker && candidate.latestCachedAt !== undefined
        ? { cachedAt: candidate.latestCachedAt }
        : {}),
    })
  }

  const sortedAll = sortQuotasByUrgency(allSnapshots)
  const rollingWindows = sortedAll.filter(
    item => item.snapshot.primitiveKind === UsageQuotaPrimitive.ROLLING_WINDOW
      || item.snapshot.primitiveKind === UsageQuotaPrimitive.UNSPECIFIED,
  )
  const creditBalances = sortedAll.filter(
    item => item.snapshot.primitiveKind === UsageQuotaPrimitive.CREDIT_BALANCE,
  )
  const paygSpends = sortedAll.filter(
    item => item.snapshot.primitiveKind === UsageQuotaPrimitive.PAYG_SPEND,
  )

  const accountGroupMap = new Map<string, DeduplicatedAccountQuota>()
  for (const item of sortedAll) {
    const acctKey = accountCompositeKey(item.agentProvider, item.effectiveIdentityKey)
    let group = accountGroupMap.get(acctKey)
    if (!group) {
      group = {
        key: acctKey,
        agentProvider: item.agentProvider,
        effectiveIdentityKey: item.effectiveIdentityKey,
        account: item.account,
        rollingWindows: [],
        creditBalances: [],
        paygSpends: [],
        tightestWindow: null,
        workerIds: [],
        workerNames: [],
        workerLabel: '',
      }
      accountGroupMap.set(acctKey, group)
    }
    for (let i = 0; i < item.workerIds.length; i++) {
      const wid = item.workerIds[i]!
      if (!group.workerIds.includes(wid)) {
        group.workerIds.push(wid)
        group.workerNames.push(item.workerNames[i] ?? wid)
      }
    }
    if (item.snapshot.primitiveKind === UsageQuotaPrimitive.CREDIT_BALANCE)
      group.creditBalances.push(item)
    else if (item.snapshot.primitiveKind === UsageQuotaPrimitive.PAYG_SPEND)
      group.paygSpends.push(item)
    else
      group.rollingWindows.push(item)
  }

  const accounts: DeduplicatedAccountQuota[] = []
  for (const group of accountGroupMap.values()) {
    group.rollingWindows = sortQuotasByUrgency(group.rollingWindows)
    group.tightestWindow = group.rollingWindows[0] ?? null
    group.workerLabel = group.workerNames.join(' + ')
    accounts.push(group)
  }

  accounts.sort((a, b) => {
    if (a.tightestWindow && b.tightestWindow)
      return compareQuotaUrgency(a.tightestWindow, b.tightestWindow)
    if (a.tightestWindow)
      return -1
    if (b.tightestWindow)
      return 1
    if (a.agentProvider !== b.agentProvider)
      return a.agentProvider - b.agentProvider
    return a.key.localeCompare(b.key)
  })

  const tightestWindows = sortQuotasByUrgency(
    accounts
      .map(acct => acct.tightestWindow)
      .filter((w): w is DeduplicatedQuotaSnapshot => w !== null),
  )

  const pooledProviders = poolProviderQuotas(accounts)

  return {
    snapshots: sortedAll,
    rollingWindows,
    creditBalances,
    paygSpends,
    accounts,
    tightestWindows,
    pooledProviders,
  }
}

/**
 * Strip a redundant leading provider name (e.g. `"Codex Credits"` under a
 * `"Codex"` header -> `"Credits"`) when the provider is already displayed.
 */
export function stripRedundantProviderPrefix(label: string, providerName: string): string {
  const trimmed = label.trim()
  const prov = providerName.trim()
  if (!trimmed || !prov)
    return trimmed
  const lower = trimmed.toLowerCase()
  const lowerProv = prov.toLowerCase()
  if (lower.startsWith(lowerProv)) {
    const rest = trimmed.slice(prov.length).replace(/^[\s·:\-—]+/, '').trim()
    if (rest)
      return rest
  }
  return trimmed
}
