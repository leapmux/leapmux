import type { JSX } from 'solid-js'
import type { DeduplicatedQuotaSnapshot } from '~/lib/usageAggregation'
import type { UsageViewMode } from '~/stores/tab.types'
import type { UsageStore, UsageWorkerTarget } from '~/stores/usage.store'
import ChartColumn from 'lucide-solid/icons/chart-column'
import { createMemo, For, Show } from 'solid-js'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { Tooltip } from '~/components/common/Tooltip'
import { usePreferences } from '~/context/PreferencesContext'
import { buildWorkerNameMap, resolveUsageWorkerTargets, usageStore } from '~/stores/usage.store'
import { shortWindowBadge, UsageQuickPopover } from './UsageQuickPopover'
import { resolveQuotaMeterTone, UsageQuotaMeter } from './UsageQuotaMeter'
import * as styles from './UsageSidebarFooter.css'

export interface UsageSidebarFooterProps {
  /** Known Workers (online and offline). Derived from `store.quotaByWorker` when omitted. */
  workers?: readonly UsageWorkerTarget[] | undefined
  /** True when the active workspace already has an open Usage tab. */
  hasExistingUsageTab?: boolean | undefined
  /** Opens or focuses the workspace Usage tab in the requested mode. */
  onOpenUsageTab?: ((initialMode?: UsageViewMode) => void) | undefined
  /** Focuses a live burning or waiting agent tab. */
  onFocusTab?: ((tabId: string) => void) | undefined
  store?: UsageStore | undefined
  now?: (() => Date) | undefined
  /** True when rendered inside the collapsible Usage sidebar section (omits redundant "Usage" heading). */
  inSection?: boolean | undefined
}

function compactProviderName(snap: DeduplicatedQuotaSnapshot): string {
  const full = agentProviderLabel(snap.agentProvider)
  return full.replace(/\s+(Code|CLI|Harness|Build)$/i, '')
}

function urgencyHint(
  snap: DeduplicatedQuotaSnapshot,
  redactPii: boolean,
  omitProvider: boolean,
): { text: string, tone: 'danger' | 'warn' | 'muted' } | null {
  const prov = omitProvider
    ? ''
    : compactProviderName(snap)
  const acct = !redactPii && snap.account?.displayLabel
    ? snap.account.displayLabel
    : ''
  const prefix = [prov, acct].filter(Boolean).join(' ')
  const withPrefix = (suffix: string) => prefix
    ? `${prefix} ${suffix}`
    : suffix
  if (snap.pace.etaLabel === 'Limit reached') {
    return {
      text: withPrefix('limit reached'),
      tone: 'danger',
    }
  }
  if (snap.pace.runsOutBeforeReset && snap.pace.etaLabel) {
    const suffix = snap.pace.etaLabel.replace(/^Runs out in /, '')
    return {
      text: withPrefix(`${suffix} left`),
      tone: 'danger',
    }
  }
  if (snap.pace.paceDelta !== null && snap.pace.paceDelta > 0.08) {
    return {
      text: withPrefix(`+${Math.round(snap.pace.paceDelta * 100)}% above pace`),
      tone: 'warn',
    }
  }
  return null
}

/**
 * Ambient Usage quota strip pinned to the bottom of the expanded left sidebar.
 * Displays the top 2–3 tightest deduplicated quota meters with pace ticks,
 * adaptive width compression, and an exhaustion urgency hint. Clicking opens
 * the frosted `UsageQuickPopover`.
 */
export function UsageSidebarFooter(props: UsageSidebarFooterProps): JSX.Element {
  const store = () => props.store ?? usageStore
  const nowFn = () => props.now?.() ?? new Date()
  const prefs = usePreferences()
  const paceMode = () => prefs.usagePaceMode()
  const redactPii = () => prefs.usageRedactPii()

  const workerNames = createMemo(() =>
    buildWorkerNameMap(resolveUsageWorkerTargets(props.workers, store().quotaByWorker)),
  )

  const quotas = createMemo(() =>
    store().getDeduplicatedQuotas({
      workerNames: workerNames(),
      paceMode: paceMode(),
      now: nowFn(),
    }),
  )

  const visibleMeters = createMemo(() => quotas().tightestWindows.slice(0, 3))
  const overflowCount = createMemo(() => Math.max(0, quotas().tightestWindows.length - visibleMeters().length))
  const topUrgency = createMemo(() => {
    const meters = visibleMeters()
    const first = meters[0]
    return first
      ? urgencyHint(first, redactPii(), meters.length === 1)
      : null
  })

  return (
    <div
      class={props.inSection ? styles.footerRootSection : styles.footerRoot}
      data-testid="usage-sidebar-footer"
    >
      <UsageQuickPopover
        workers={props.workers}
        hasExistingUsageTab={props.hasExistingUsageTab}
        onOpenUsageTab={props.onOpenUsageTab}
        onFocusTab={props.onFocusTab}
        store={props.store}
        now={props.now}
        placement={{
          placement: props.inSection
            ? 'auto'
            : 'above',
          offset: 6,
        }}
        data-testid="usage-quick-popover"
        trigger={triggerProps => (
          <button
            type="button"
            {...triggerProps}
            class={props.inSection ? styles.stripButtonSection : styles.stripButton}
            aria-label="Usage Limits Summary"
            data-testid="usage-sidebar-strip-trigger"
          >
            <div class={styles.stripHeader}>
              <Show
                when={!props.inSection}
                fallback={<span class={styles.stripHeaderMeta}>Tightest first ›</span>}
              >
                <span class={styles.stripHeading}>Usage</span>
              </Show>
              <span class={styles.stripHeaderMeta}>
                <Show
                  when={overflowCount() > 0}
                  fallback={props.inSection ? null : 'Tightest first ›'}
                >
                  <span class={styles.stripMoreCount}>
                    +
                    {overflowCount()}
                  </span>
                </Show>
              </span>
            </div>

            <Show
              when={visibleMeters().length > 0}
              fallback={<span class={styles.stripEmpty}>No active limits yet</span>}
            >
              <div class={styles.stripLines}>
                <For each={visibleMeters()}>
                  {(item, index) => {
                    const tone = () => resolveQuotaMeterTone({
                      status: item.snapshot.status,
                      stale: item.pace.isStale,
                      utilization: item.snapshot.utilization,
                    })
                    const pctText = () => item.snapshot.utilization !== undefined
                      ? `${Math.round(item.snapshot.utilization * 100)}%`
                      : '—'
                    const pctClass = () => [
                      styles.stripPct,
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
                    return (
                      <div
                        class={index() >= 2
                          ? `${styles.stripLine} ${styles.stripLineExtraNarrow}`
                          : styles.stripLine}
                        data-testid={`usage-strip-row-${item.key}`}
                      >
                        <ClippedText text={compactProviderName(item)} class={styles.stripProvider} />
                        <span class={styles.stripWindow}>{shortWindowBadge(item)}</span>
                        <UsageQuotaMeter
                          variant="compact"
                          utilization={item.snapshot.utilization}
                          paceTick={item.pace.paceTick}
                          status={item.snapshot.status}
                          stale={item.pace.isStale}
                          ariaLabel={`${agentProviderLabel(item.agentProvider)} ${shortWindowBadge(item)} quota`}
                        />
                        <span class={pctClass()}>{pctText()}</span>
                      </div>
                    )
                  }}
                </For>
              </div>
            </Show>

            <Show when={topUrgency()}>
              {hint => (
                <ClippedText
                  text={hint().text}
                  class={[
                    styles.stripUrgency,
                    hint().tone === 'danger'
                      ? styles.stripUrgencyDanger
                      : undefined,
                    hint().tone === 'warn'
                      ? styles.stripUrgencyWarn
                      : undefined,
                  ].filter(Boolean).join(' ')}
                  testId="usage-strip-urgency"
                />
              )}
            </Show>
          </button>
        )}
      />
    </div>
  )
}

/**
 * Compact tightest-percentage pill icon button for the 45px collapsed left
 * sidebar rail. Mounted once via `SidebarSectionDef.railElement` factory so
 * reactive quota updates never close an open `UsageQuickPopover`.
 */
export function UsageSidebarRailTrigger(props: UsageSidebarFooterProps): JSX.Element {
  const store = () => props.store ?? usageStore
  const nowFn = () => props.now?.() ?? new Date()
  const prefs = usePreferences()
  const paceMode = () => prefs.usagePaceMode()

  const workerNames = createMemo(() =>
    buildWorkerNameMap(resolveUsageWorkerTargets(props.workers, store().quotaByWorker)),
  )

  const tightest = createMemo(() =>
    store().getDeduplicatedQuotas({
      workerNames: workerNames(),
      paceMode: paceMode(),
      now: nowFn(),
    }).tightestWindows[0] ?? null,
  )

  const tone = () => {
    const item = tightest()
    if (!item)
      return 'normal'
    return resolveQuotaMeterTone({
      status: item.snapshot.status,
      stale: item.pace.isStale,
      utilization: item.snapshot.utilization,
    })
  }

  const pctLabel = () => {
    const util = tightest()?.snapshot.utilization
    return util !== undefined
      ? `${Math.round(util * 100)}%`
      : ''
  }

  const tooltipText = () => {
    const item = tightest()
    if (!item)
      return 'Usage Limits'
    const pct = item.snapshot.utilization !== undefined
      ? `${Math.round(item.snapshot.utilization * 100)}%`
      : ''
    const win = shortWindowBadge(item)
    return `Usage Limits · ${agentProviderLabel(item.agentProvider)} ${pct} ${win}`.trim()
  }

  const triggerClass = () => [
    styles.railTrigger,
    tone() === 'danger'
      ? styles.railTriggerDanger
      : undefined,
    tone() === 'warning'
      ? styles.railTriggerWarn
      : undefined,
  ].filter(Boolean).join(' ')

  return (
    <UsageQuickPopover
      workers={props.workers}
      hasExistingUsageTab={props.hasExistingUsageTab}
      onOpenUsageTab={props.onOpenUsageTab}
      onFocusTab={props.onFocusTab}
      store={props.store}
      now={props.now}
      placement={{ placement: 'above', offset: 6 }}
      data-testid="usage-rail-quick-popover"
      trigger={triggerProps => (
        <Tooltip text={tooltipText()}>
          <button
            type="button"
            {...triggerProps}
            class={triggerClass()}
            aria-label={tooltipText()}
            data-testid="usage-sidebar-rail-trigger"
          >
            <Icon icon={ChartColumn} size="sm" />
            <Show when={pctLabel()}>
              <span class={styles.railTriggerPct}>{pctLabel()}</span>
            </Show>
          </button>
        </Tooltip>
      )}
    />
  )
}
