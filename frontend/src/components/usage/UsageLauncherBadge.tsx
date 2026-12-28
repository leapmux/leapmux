import type { JSX } from 'solid-js'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { DeduplicatedQuotaResult, DeduplicatedQuotaSnapshot } from '~/lib/usageAggregation'
import type { UsageStore } from '~/stores/usage.store'
import { createMemo, Show } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { Tooltip } from '~/components/common/Tooltip'
import { usePreferences } from '~/context/PreferencesContext'
import { UsageQuotaStatus } from '~/generated/proto/leapmux/v1/usage_pb'
import { formatCreditQuotaReadout, isBalanceOnlyCreditQuota } from '~/lib/usageAggregation'
import { usageStore } from '~/stores/usage.store'
import * as styles from './UsageLauncherBadge.css'
import { shortWindowBadge } from './UsageQuickPopover'
import { formatNativeAmount, formatQuotaResetLabel, resolveQuotaMeterTone } from './UsageQuotaMeter'

export interface ProviderHeadroomSummary {
  /** Compact inline label, e.g. `87% 5h`, `42% wk`, `740/1,500 AIC`. */
  text: string
  /** Optional ETA fragment for context-bar chip display, e.g. `~34m`. */
  etaShort?: string | undefined
  tone: 'normal' | 'warning' | 'danger' | 'stale'
  /** True when the account is warning, tight, or exceeded (used by `onlyWhenConstrained`). */
  constrained: boolean
  tooltip: string
  snapshot: DeduplicatedQuotaSnapshot
}

export interface UsageLauncherBadgeProps {
  provider: AgentProvider | undefined
  /** Optional Worker ID to scope quota lookup to quotas observed on that Worker. */
  workerId?: string | undefined
  /** When true, renders only when quota is warning, tight, or exceeded. */
  onlyWhenConstrained?: boolean | undefined
  /** `'badge'` (compact inline pill for SelectMenu option detail) or `'chip'` (for LauncherContextBar). */
  variant?: 'badge' | 'chip' | undefined
  /** Pre-computed headroom summary (avoids recomputing deduplicated quotas per row). */
  headroom?: ProviderHeadroomSummary | null | undefined
  store?: UsageStore | undefined
  now?: (() => Date) | undefined
}

/**
 * Resolves the tightest active quota or native credit balance for a provider
 * (optionally filtered to a single Worker) into a compact headroom summary.
 */
export function resolveProviderHeadroom(
  store: UsageStore,
  provider: AgentProvider | undefined,
  opts?: {
    workerId?: string | undefined
    paceMode?: 'workday' | 'continuous' | undefined
    now?: Date | undefined
    deduped?: DeduplicatedQuotaResult | undefined
  },
): ProviderHeadroomSummary | null {
  if (provider === undefined)
    return null

  const now = opts?.now ?? new Date()
  const deduped = opts?.deduped ?? store.getDeduplicatedQuotas({
    paceMode: opts?.paceMode ?? 'workday',
    now,
    ...(opts?.workerId !== undefined
      ? { workerIds: [opts.workerId] }
      : {}),
    providers: [provider],
  })
  const matches = (s: DeduplicatedQuotaSnapshot) =>
    s.agentProvider === provider
    && (!opts?.workerId || s.workerIds.includes(opts.workerId))

  const rolling = deduped.tightestWindows.find(matches)
    ?? deduped.rollingWindows.find(matches)

  if (rolling) {
    const util = rolling.snapshot.utilization
    const win = shortWindowBadge(rolling)
    const pctText = util !== undefined
      ? `${Math.round(util * 100)}%`
      : '—'
    const text = `${pctText} ${win}`.trim()
    const tone = resolveQuotaMeterTone({
      status: rolling.snapshot.status,
      stale: rolling.pace.isStale,
      utilization: util,
    })
    const constrained = tone === 'danger'
      || tone === 'warning'
      || rolling.snapshot.status === UsageQuotaStatus.EXCEEDED
      || rolling.snapshot.status === UsageQuotaStatus.ALLOWED_WARNING
      || rolling.pace.runsOutBeforeReset
    const etaShort = rolling.pace.runsOutBeforeReset && rolling.pace.etaLabel && rolling.pace.etaLabel !== 'Limit reached'
      ? rolling.pace.etaLabel.replace(/^Runs out in /, '')
      : undefined
    const resetLabel = formatQuotaResetLabel(rolling.snapshot.resetsAt, rolling.snapshot.resetsOn, now.getTime())
    const tipParts = [
      `${agentProviderLabel(provider)} ${rolling.snapshot.label || win}: ${pctText}`,
      rolling.pace.etaLabel ?? undefined,
      resetLabel || undefined,
    ].filter(Boolean)
    return {
      text,
      etaShort,
      tone,
      constrained,
      tooltip: tipParts.join(' · '),
      snapshot: rolling,
    }
  }

  const credit = deduped.creditBalances.find(matches)
  if (credit) {
    const s = credit.snapshot
    const balanceOnly = isBalanceOnlyCreditQuota(s)
    const ratio = !balanceOnly && s.amountLimitMicros > 0n
      ? Number(s.amountUsedMicros) / Number(s.amountLimitMicros)
      : undefined
    const text = balanceOnly
      ? formatCreditQuotaReadout(s)
      : s.amountLimitMicros > 0n
        ? `${formatNativeAmount(s.amountUsedMicros, '')}/${formatNativeAmount(s.amountLimitMicros, s.amountCurrency)}`
        : formatNativeAmount(s.amountUsedMicros, s.amountCurrency)
    const tone = resolveQuotaMeterTone({
      status: s.status,
      stale: credit.pace.isStale,
      utilization: ratio,
    })
    const constrained = tone === 'danger'
      || tone === 'warning'
      || s.status === UsageQuotaStatus.EXCEEDED
      || s.status === UsageQuotaStatus.ALLOWED_WARNING
    const resetLabel = formatQuotaResetLabel(s.resetsAt, s.resetsOn, now.getTime())
    const tipParts = [
      `${agentProviderLabel(provider)} ${s.label || 'Credits'}: ${text}`,
      resetLabel || undefined,
    ].filter(Boolean)
    return {
      text,
      tone,
      constrained,
      tooltip: tipParts.join(' · '),
      snapshot: credit,
    }
  }

  return null
}

/**
 * Compact headroom badge displayed in `AgentProviderSelector` rows and the
 * `LauncherContextBar` so users see constrained accounts before launching agents.
 */
export function UsageLauncherBadge(props: UsageLauncherBadgeProps): JSX.Element {
  const store = () => props.store ?? usageStore
  const prefs = usePreferences()
  const paceMode = () => prefs.usagePaceMode()

  const summary = createMemo(() => {
    if (props.headroom !== undefined)
      return props.headroom
    return resolveProviderHeadroom(store(), props.provider, {
      workerId: props.workerId,
      paceMode: paceMode(),
      now: props.now?.(),
    })
  })

  const visibleSummary = createMemo(() => {
    const s = summary()
    if (!s)
      return null
    if (props.onlyWhenConstrained && !s.constrained)
      return null
    return s
  })

  return (
    <Show when={visibleSummary()}>
      {(s) => {
        const isChip = () => props.variant === 'chip'
        const cls = () => {
          const t = s().tone
          if (isChip()) {
            return [
              styles.launcherContextChip,
              t === 'danger'
                ? styles.launcherContextChipDanger
                : undefined,
              t === 'warning'
                ? styles.launcherContextChipWarn
                : undefined,
              t === 'stale'
                ? styles.launcherBadgeStale
                : undefined,
            ].filter(Boolean).join(' ')
          }
          return [
            styles.launcherBadge,
            t === 'danger'
              ? styles.launcherBadgeDanger
              : undefined,
            t === 'warning'
              ? styles.launcherBadgeWarn
              : undefined,
            t === 'stale'
              ? styles.launcherBadgeStale
              : undefined,
          ].filter(Boolean).join(' ')
        }

        const label = () => {
          const item = s()
          if (isChip()) {
            const prov = agentProviderLabel(props.provider)
            return item.etaShort
              ? `${prov} ${item.text} · ${item.etaShort}`
              : `${prov} ${item.text}`
          }
          return item.text
        }

        return (
          <Tooltip text={s().tooltip}>
            <span
              class={cls()}
              data-testid={isChip()
                ? 'usage-launcher-context-chip'
                : `usage-launcher-badge-${props.provider}`}
              data-tone={s().tone}
            >
              {label()}
            </span>
          </Tooltip>
        )
      }}
    </Show>
  )
}
