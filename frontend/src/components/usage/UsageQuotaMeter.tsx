import type { JSX } from 'solid-js'
import { Show } from 'solid-js'
import { Tooltip } from '~/components/common/Tooltip'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { UsageQuotaStatus } from '~/generated/proto/leapmux/v1/usage_pb'
import { formatEtaDuration } from '~/lib/usagePace'
import * as styles from './UsageTabView.css'

export type UsageQuotaMeterVariant = 'full' | 'compact'
export type UsageQuotaMeterTone = 'normal' | 'warning' | 'danger' | 'stale'

export interface UsageQuotaMeterProps {
  /** Utilization ratio in `[0, 1+]` (e.g. `0.87` for 87%). */
  'utilization'?: number | undefined
  /** Optional pace tick ratio in `[0, 1]` (null or undefined omits the tick). */
  'paceTick'?: number | null | undefined
  /** Tooltip text for the pace tick marker (defaults to `Even pace: X%`). */
  'paceTooltip'?: string | undefined
  /** Explicit visual tone; inferred from `stale`, `status`, and `utilization` when omitted. */
  'tone'?: UsageQuotaMeterTone | undefined
  /** Proto quota status used to infer tone when `tone` is omitted. */
  'status'?: UsageQuotaStatus | undefined
  /** Dims the bar when the quota snapshot is stale (>15m or `DISK_CACHE`). */
  'stale'?: boolean | undefined
  /** Tooltip text explaining why the quota reading is stale. */
  'staleTooltip'?: string | undefined
  /** `'full'` (7px track) or `'compact'` (5px track for sidebar/popover). */
  'variant'?: UsageQuotaMeterVariant | undefined
  /** Optional header label on the left above the meter track. */
  'label'?: JSX.Element | string | undefined
  /** Optional value text on the right above the meter track. */
  'valueText'?: JSX.Element | string | undefined
  /** Optional subtext on the left below the meter track. */
  'subLeft'?: JSX.Element | string | undefined
  /** Optional subtext on the right below the meter track. */
  'subRight'?: JSX.Element | string | undefined
  /** Accessible name for the progressbar element. */
  'ariaLabel'?: string | undefined
  'class'?: string | undefined
  'data-testid'?: string | undefined
}

/** Resolves semantic tone for a quota meter from staleness, status, and utilization. */
export function resolveQuotaMeterTone(opts: {
  tone?: UsageQuotaMeterTone | undefined
  status?: UsageQuotaStatus | undefined
  stale?: boolean | undefined
  utilization?: number | undefined
}): UsageQuotaMeterTone {
  if (opts.tone)
    return opts.tone
  if (opts.stale)
    return 'stale'
  if (opts.status === UsageQuotaStatus.EXCEEDED || (opts.utilization !== undefined && opts.utilization >= 0.85))
    return 'danger'
  if (opts.status === UsageQuotaStatus.ALLOWED_WARNING || (opts.utilization !== undefined && opts.utilization >= 0.7))
    return 'warning'
  return 'normal'
}

/** Compact human-readable token formatter (`0`, `842`, `14.2K`, `142.8M`, `1.2B`). */
export function formatCompactTokens(tokens: bigint | number): string {
  const value = typeof tokens === 'bigint'
    ? Number(tokens)
    : tokens
  if (!Number.isFinite(value) || value <= 0)
    return '0'
  if (value >= 1_000_000_000)
    return `${(value / 1_000_000_000).toFixed(1)}B`
  if (value >= 1_000_000)
    return `${(value / 1_000_000).toFixed(1)}M`
  if (value >= 1_000)
    return `${(value / 1_000).toFixed(1)}K`
  return String(Math.round(value))
}

/** Formats a ratio in `[0, 1]` as a percentage (`86.4%` or `87%`). */
export function formatPercent(ratio: number, decimals = 0): string {
  if (!Number.isFinite(ratio))
    return '0%'
  return `${(ratio * 100).toFixed(decimals)}%`
}

/** Formats a native credit or wallet amount from micro-units (`1_000_000` = 1 unit). */
export function formatNativeAmount(micros: bigint, currency: string): string {
  const value = Number(micros) / 1_000_000
  const sign = value < 0
    ? '-'
    : ''
  const abs = Math.abs(value)
  const upper = currency.trim().toUpperCase()
  if (upper === 'USD' || upper === '$')
    return `${sign}$${abs.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`
  if (upper === 'CNY' || upper === 'RMB' || upper === '¥')
    return `${sign}¥${abs.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })}`
  const formatted = Math.abs(value - Math.round(value)) < 0.005
    ? Math.round(value).toLocaleString('en-US')
    : value.toLocaleString('en-US', { minimumFractionDigits: 1, maximumFractionDigits: 2 })
  return currency
    ? `${formatted} ${currency}`
    : formatted
}

/**
 * Formats a `used / limit` credit or wallet ratio, keeping currency prefixes
 * on both halves (`$12.50/$50.00`) while avoiding repeated suffix units (`145/300 AIC`).
 */
export function formatNativeAmountRatio(
  usedMicros: bigint,
  limitMicros: bigint,
  currency: string,
  separator = ' / ',
): string {
  const upper = currency.trim().toUpperCase()
  const isPrefixCurrency = upper === 'USD' || upper === '$' || upper === 'CNY' || upper === 'RMB' || upper === '¥'
  const used = formatNativeAmount(
    usedMicros,
    isPrefixCurrency
      ? currency
      : '',
  )
  const limit = formatNativeAmount(limitMicros, currency)
  return `${used}${separator}${limit}`
}

/** Formats how long ago an ISO timestamp was observed (`just now`, `28s ago`, `2h ago`). */
export function formatRelativeAge(iso: string | undefined, nowMs = Date.now()): string {
  if (!iso)
    return ''
  const ms = Date.parse(iso)
  if (!Number.isFinite(ms))
    return ''
  const diffMs = Math.max(0, nowMs - ms)
  const secs = Math.floor(diffMs / 1000)
  if (secs < 10)
    return 'just now'
  if (secs < 60)
    return `${secs}s ago`
  return `${formatEtaDuration(diffMs)} ago`
}

/** Formats a quota reset timestamp (`Resets in 1h 52m` or `Resets Jan 1`). */
export function formatQuotaResetLabel(
  resetsAt: string | undefined,
  resetsOn: string | undefined,
  nowMs = Date.now(),
): string {
  if (resetsAt) {
    const ms = Date.parse(resetsAt)
    if (Number.isFinite(ms)) {
      const diff = ms - nowMs
      if (diff <= 0)
        return 'Resets soon'
      if (diff < 24 * 60 * 60 * 1000)
        return `Resets in ${formatEtaDuration(diff)}`
      const d = new Date(ms)
      return `Resets ${d.toLocaleDateString('en-US', {
        weekday: 'short',
        hour: '2-digit',
        minute: '2-digit',
        hour12: false,
      })}`
    }
  }
  if (resetsOn)
    return `Resets ${resetsOn}`
  return ''
}

/** Subtle accent dot color per provider (purely decorative beside provider name). */
export function providerAccentColor(provider: AgentProvider): string {
  switch (provider) {
    case AgentProvider.CLAUDE_CODE:
      return '#c25e32'
    case AgentProvider.CODEX:
      return 'var(--primary)'
    case AgentProvider.ANTIGRAVITY_CLI:
      return '#2563eb'
    case AgentProvider.ZCODE:
      return '#7c3aed'
    case AgentProvider.GITHUB_COPILOT:
      return '#4f46e5'
    case AgentProvider.OPENCODE:
      return '#059669'
    default:
      return 'var(--muted-foreground)'
  }
}

/**
 * Reusable quota progress bar with pace-tick overlay, stale dimming, and
 * accessible `<Tooltip>` hover readouts. Shared by `UsageTabView` and ambient
 * sidebar/popover surfaces.
 */
export function UsageQuotaMeter(props: UsageQuotaMeterProps): JSX.Element {
  const tone = () => resolveQuotaMeterTone({
    tone: props.tone,
    status: props.status,
    stale: props.stale,
    utilization: props.utilization,
  })

  const pct = () => {
    if (props.utilization === undefined || !Number.isFinite(props.utilization))
      return 0
    return Math.max(0, Math.min(100, props.utilization * 100))
  }

  const pacePct = () => {
    if (props.paceTick === undefined || props.paceTick === null || !Number.isFinite(props.paceTick))
      return null
    return Math.max(0, Math.min(100, props.paceTick * 100))
  }

  const paceTip = () => {
    if (props.paceTooltip)
      return props.paceTooltip
    const p = pacePct()
    return p !== null
      ? `Even pace: ${Math.round(p)}%`
      : ''
  }

  const fillClass = () => {
    const t = tone()
    return [
      styles.meterFill,
      t === 'warning'
        ? styles.meterFillWarn
        : undefined,
      t === 'danger'
        ? styles.meterFillDanger
        : undefined,
      t === 'stale'
        ? styles.meterFillStale
        : undefined,
    ].filter(Boolean).join(' ')
  }

  const track = () => (
    <div
      class={props.variant === 'compact'
        ? `${styles.meterTrack} ${styles.meterTrackCompact}`
        : styles.meterTrack}
      role="progressbar"
      aria-label={props.ariaLabel ?? 'Quota utilization'}
      aria-valuemin={0}
      aria-valuemax={100}
      aria-valuenow={Math.round(pct())}
      data-tone={tone()}
      data-stale={props.stale ? 'true' : undefined}
    >
      <div class={fillClass()} style={{ width: `${pct().toFixed(1)}%` }} />
      <Show when={pacePct() !== null}>
        <Tooltip text={paceTip()}>
          <span
            class={styles.paceTickWrap}
            style={{ left: `${(pacePct() ?? 0).toFixed(1)}%` }}
            data-testid="usage-pace-tick"
            aria-hidden="true"
          >
            <span class={styles.paceTickBar} />
          </span>
        </Tooltip>
      </Show>
    </div>
  )

  return (
    <div
      class={props.class
        ? `${styles.meterRoot} ${props.class}`
        : styles.meterRoot}
      data-testid={props['data-testid']}
    >
      <Show when={props.label !== undefined || props.valueText !== undefined}>
        <div class={styles.meterHeader}>
          <span>{props.label}</span>
          <span class={styles.tabular}>{props.valueText}</span>
        </div>
      </Show>
      <Show when={props.stale && props.staleTooltip} fallback={track()}>
        {tip => <Tooltip text={tip()}>{track()}</Tooltip>}
      </Show>
      <Show when={props.subLeft !== undefined || props.subRight !== undefined}>
        <div class={styles.meterSub}>
          <span>{props.subLeft}</span>
          <span>{props.subRight}</span>
        </div>
      </Show>
    </div>
  )
}
