import type { UsageSessionSummary } from '~/generated/proto/leapmux/v1/usage_pb'
import type { MergedUsageOverview } from '~/lib/usageAggregation'
import { PROVIDER_DISPLAY_NAME } from '~/generated/contracts/providers'
import { UsageCostSource, UsageSourceOrigin } from '~/generated/proto/leapmux/v1/usage_pb'

export type CsvCellValue = string | number | bigint | boolean | null | undefined

export interface UsageExportOptions {
  /** When true, masks account identifiers and working directories in exported files. */
  redactPii?: boolean
}

export interface UsageSessionExportRow {
  workerId: string
  workerName: string
  session: UsageSessionSummary
}

const FORMULA_PREFIX_PATTERN = /^[\t\r\n ]*[=+\-@]|^[\t\r]/

/**
 * Neutralizes spreadsheet formula injection (CSV/Excel/Calc) by prefixing any
 * string cell starting with optional whitespace followed by `=`, `+`, `-`, or `@`,
 * or starting with a tab or carriage return, with a leading single quote.
 */
export function neutralizeCsvFormula(text: string): string {
  if (FORMULA_PREFIX_PATTERN.test(text))
    return `'${text}`
  return text
}

/**
 * Formats one cell according to RFC 4180 with spreadsheet formula-injection
 * neutralization for string inputs.
 */
export function formatCsvCell(value: CsvCellValue): string {
  if (value === null || value === undefined)
    return ''
  let text: string
  if (typeof value === 'string') {
    text = neutralizeCsvFormula(value)
  }
  else {
    text = String(value)
  }
  if (/[",\r\n]/.test(text))
    return `"${text.replace(/"/g, '""')}"`
  return text
}

/** Builds an RFC 4180 CSV document with CRLF line endings. */
export function formatCsv(
  headers: readonly string[],
  rows: readonly (readonly CsvCellValue[])[],
): string {
  const lines = [
    headers.map(h => formatCsvCell(h)).join(','),
    ...rows.map(row => row.map(cell => formatCsvCell(cell)).join(',')),
  ]
  return `${lines.join('\r\n')}\r\n`
}

function sourceOriginLabel(origin: UsageSourceOrigin): string {
  switch (origin) {
    case UsageSourceOrigin.LEAPMUX_LIVE:
      return 'leapmux_live'
    case UsageSourceOrigin.NATIVE_SCAN:
      return 'native_scan'
    default:
      return 'unspecified'
  }
}

function costSourceLabel(source: UsageCostSource): string {
  switch (source) {
    case UsageCostSource.PROVIDER_REPORTED:
      return 'provider_reported'
    case UsageCostSource.SERVER_ESTIMATE:
      return 'server_estimate'
    case UsageCostSource.CATALOG_ESTIMATE:
      return 'catalog_estimate'
    case UsageCostSource.USER_OVERRIDE:
      return 'user_override'
    case UsageCostSource.UNPRICED:
      return 'unpriced'
    case UsageCostSource.CREDITS_ONLY:
      return 'credits_only'
    default:
      return 'unspecified'
  }
}

function formatMicrosDecimal(micros: bigint): string {
  return (Number(micros) / 1_000_000).toFixed(6)
}

/** Exports merged multi-Worker usage overview buckets to RFC 4180 CSV. */
export function exportUsageOverviewToCsv(
  overview: MergedUsageOverview,
  opts?: UsageExportOptions,
): string {
  const redact = Boolean(opts?.redactPii)
  const headers = [
    'local_date',
    'utc_hour_bucket',
    'worker',
    'provider',
    'account',
    'model',
    'workspace',
    'source_origin',
    'uncached_input_tokens',
    'cache_read_tokens',
    'cache_write_tokens',
    'non_reasoning_output_tokens',
    'reasoning_tokens',
    'total_tokens',
    'priced_tokens',
    'cost_usd',
    'cost_source',
    'cache_savings_usd',
    'credits_amount',
    'credits_unit',
    'turn_count',
    'subagent_tokens',
    'overage_tokens',
    'zero_cache_turns',
  ]

  const rows: CsvCellValue[][] = overview.buckets.map((bucket) => {
    const hasUsd = bucket.pricedTokens > 0n || bucket.costUsdMicros > 0n
    return [
      bucket.localDayKey,
      bucket.utcHourBucket,
      bucket.workerName || bucket.workerId,
      PROVIDER_DISPLAY_NAME[bucket.agentProvider] ?? String(bucket.agentProvider),
      redact
        ? (bucket.effectiveAccountKey ? '[redacted]' : '')
        : bucket.effectiveAccountKey,
      bucket.modelId,
      redact
        ? (bucket.workspaceHint ? '[redacted]' : '')
        : bucket.workspaceHint,
      sourceOriginLabel(bucket.sourceOrigin),
      bucket.tokens.uncachedInputTokens,
      bucket.tokens.cacheReadTokens,
      bucket.tokens.cacheWriteTokens,
      bucket.tokens.nonReasoningOutputTokens,
      bucket.tokens.reasoningTokens,
      bucket.totalTokens,
      bucket.pricedTokens,
      hasUsd
        ? formatMicrosDecimal(bucket.costUsdMicros)
        : '',
      costSourceLabel(bucket.costSource),
      bucket.cacheSavingsUsdMicros > 0n
        ? formatMicrosDecimal(bucket.cacheSavingsUsdMicros)
        : '',
      bucket.creditsAmountMicros > 0n
        ? formatMicrosDecimal(bucket.creditsAmountMicros)
        : '',
      bucket.creditsUnit,
      bucket.turnCount,
      bucket.subagentTokens,
      bucket.overageTokens,
      bucket.zeroCacheTurns,
    ]
  })

  return formatCsv(headers, rows)
}

/** Exports filtered usage sessions to RFC 4180 CSV. */
export function exportUsageSessionsToCsv(
  sessions: readonly UsageSessionExportRow[],
  opts?: UsageExportOptions,
): string {
  const redact = Boolean(opts?.redactPii)
  const headers = [
    'worker',
    'provider',
    'session_id',
    'title',
    'model',
    'efforts',
    'workspace',
    'source_origin',
    'is_live_tab',
    'turn_count',
    'subagent_count',
    'uncached_input_tokens',
    'cache_read_tokens',
    'cache_write_tokens',
    'non_reasoning_output_tokens',
    'reasoning_tokens',
    'overage_tokens',
    'cost_usd',
    'cost_source',
    'credits_amount',
    'credits_unit',
    'first_occurred_at',
    'last_occurred_at',
  ]

  const rows: CsvCellValue[][] = sessions.map(({ workerId, workerName, session }) => {
    const tokens = session.tokens
    const isPriced = session.costSource !== UsageCostSource.UNPRICED
      && session.costSource !== UsageCostSource.CREDITS_ONLY
      && session.costSource !== UsageCostSource.UNSPECIFIED
    return [
      workerName || workerId,
      PROVIDER_DISPLAY_NAME[session.agentProvider] ?? String(session.agentProvider),
      session.agentSessionId,
      session.title,
      session.primaryModelId,
      session.primaryModelEfforts.join(', '),
      redact
        ? (session.workspaceHint ? '[redacted]' : '')
        : session.workspaceHint,
      sourceOriginLabel(session.sourceOrigin),
      session.isLiveTab,
      session.turnCount,
      session.subagentCount,
      tokens?.uncachedInputTokens ?? 0n,
      tokens?.cacheReadTokens ?? 0n,
      tokens?.cacheWriteTokens ?? 0n,
      tokens?.nonReasoningOutputTokens ?? 0n,
      tokens?.reasoningTokens ?? 0n,
      session.overageTokens,
      isPriced || session.costUsdMicros > 0n
        ? formatMicrosDecimal(session.costUsdMicros)
        : '',
      costSourceLabel(session.costSource),
      session.creditsAmountMicros > 0n
        ? formatMicrosDecimal(session.creditsAmountMicros)
        : '',
      session.creditsUnit,
      session.firstOccurredAt,
      session.lastOccurredAt,
    ]
  })

  return formatCsv(headers, rows)
}

const REDACTED_VALUE = '[redacted]'
const REDACTED_WORKSPACE = '[redacted workspace]'

const PII_STRING_KEYS = new Set([
  'workspaceHint',
  'workingDir',
  'effectiveAccountKey',
  'effectiveIdentityKey',
  'identityKey',
  'displayLabel',
  'emailRedacted',
  'orgName',
  'accountId',
  'title',
  'agentSessionId',
  'parentSessionId',
])

const PII_STRING_ARRAY_KEYS = new Set([
  'identityKeys',
  'accountIds',
])

function redactUsageJsonValue(value: unknown, parentKey?: string): unknown {
  if (value === null || value === undefined || typeof value !== 'object')
    return value
  if (Array.isArray(value)) {
    if (parentKey && PII_STRING_ARRAY_KEYS.has(parentKey)) {
      return value.map(item => (typeof item === 'string' && item !== ''
        ? REDACTED_VALUE
        : item))
    }
    if (parentKey === 'byWorkspace') {
      return value.map((item) => {
        if (!item || typeof item !== 'object' || Array.isArray(item))
          return item
        const row = redactUsageJsonValue(item) as Record<string, unknown>
        const unassigned = row.isUnassigned === true
          || row.label === 'Unassigned'
          || row.key === '(unassigned)'
          || row.filterValue === ''
        if (!unassigned) {
          row.key = REDACTED_WORKSPACE
          row.label = REDACTED_WORKSPACE
          if (typeof row.filterValue === 'string' && row.filterValue !== '')
            row.filterValue = REDACTED_WORKSPACE
        }
        return row
      })
    }
    return value.map(item => redactUsageJsonValue(item))
  }
  const out: Record<string, unknown> = {}
  for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
    if (PII_STRING_KEYS.has(k) && typeof v === 'string') {
      out[k] = v !== ''
        ? REDACTED_VALUE
        : ''
    }
    else {
      out[k] = redactUsageJsonValue(v, k)
    }
  }
  return out
}

function bigIntJsonReplacer(_key: string, value: unknown): unknown {
  if (typeof value === 'bigint') {
    if (value >= BigInt(Number.MIN_SAFE_INTEGER) && value <= BigInt(Number.MAX_SAFE_INTEGER))
      return Number(value)
    return value.toString()
  }
  return value
}

/**
 * Serializes filtered usage data to pretty-printed JSON, converting `bigint`
 * values cleanly and redacting workspace, account, and session PII when requested.
 */
export function exportUsageToJson(data: unknown, opts?: UsageExportOptions): string {
  const payload = opts?.redactPii
    ? redactUsageJsonValue(data)
    : data
  return `${JSON.stringify(payload, bigIntJsonReplacer, 2)}\n`
}

/** Triggers a client-side file download via a temporary `Blob` object URL. */
export function downloadUsageBlob(content: string, filename: string, mimeType: string): void {
  if (typeof document === 'undefined' || typeof Blob === 'undefined' || typeof URL === 'undefined')
    return
  const blob = new Blob([content], { type: mimeType })
  const url = URL.createObjectURL(blob)
  try {
    const anchor = document.createElement('a')
    anchor.href = url
    anchor.download = filename
    anchor.rel = 'noopener'
    anchor.style.display = 'none'
    document.body.appendChild(anchor)
    anchor.click()
    document.body.removeChild(anchor)
  }
  finally {
    URL.revokeObjectURL(url)
  }
}
