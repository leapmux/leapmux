import type { JSX } from 'solid-js'
import type { UsagePaceMode } from '~/lib/browserPreferences'
import type { MergedBucketRow } from '~/lib/usageAggregation'
import { createMemo, createSignal, For, Index, Show } from 'solid-js'
import { createAnchoredTooltip } from '~/components/common/Tooltip'
import { formatLocalYmd, formatShortMonthDay } from '~/lib/usageAggregation'
import { formatCompactTokens } from './UsageQuotaMeter'
import * as styles from './UsageTabView.css'

export type HeatmapCellState = 'active' | 'zero' | 'no-data' | 'future'
type HeatmapActiveTier = 1 | 2 | 3 | 4

export interface UsageHeatmapProps {
  buckets: readonly MergedBucketRow[]
  /** Retention days stored in Worker SQLite (`0` means unlimited). */
  retentionDays?: number | undefined
  /** Local `YYYY-MM-DD` start date of the queried range; earlier zero-token cells show as `no-data`. */
  rangeStartDayKey?: string | undefined
  /** Explicit YYYY-MM-DD local dates where no Worker data is available. */
  noDataDates?: ReadonlySet<string> | undefined
  paceMode?: UsagePaceMode | undefined
  /** Reference local "today" for deterministic tests. */
  now?: Date | undefined
}

interface HeatmapCell {
  dateKey: string
  tokens: bigint
  state: HeatmapCellState
  tier?: HeatmapActiveTier | undefined
}

const WEEKS = 8

/** The weekdays that carry a label, each with its 1-based CSS Grid row. */
const LABELED_WEEKDAYS = [
  { name: 'Mon', gridRow: 1 },
  { name: 'Wed', gridRow: 3 },
  { name: 'Fri', gridRow: 5 },
] as const

function cellSummary(cell: HeatmapCell): string {
  if (cell.state === 'future')
    return `${formatShortMonthDay(cell.dateKey)}: Future`
  if (cell.state === 'no-data')
    return `${formatShortMonthDay(cell.dateKey)}: No Worker data`
  if (cell.state === 'zero')
    return `${formatShortMonthDay(cell.dateKey)}: 0 tokens`
  return `${formatShortMonthDay(cell.dateKey)}: ${formatCompactTokens(cell.tokens)} tokens`
}

function activeTierForRatio(ratio: number): HeatmapActiveTier {
  if (ratio < 0.25)
    return 1
  if (ratio < 0.5)
    return 2
  if (ratio < 0.8)
    return 3
  return 4
}

/**
 * 8-week local-timezone HTML/CSS Grid activity calendar with keyboard-focusable
 * cells, a single delegated anchored tooltip, and distinct visual states for
 * active days (quantized `--primary` background-color alpha tiers keeping
 * focus rings at full contrast), zero activity (`--secondary`), no-Worker-data
 * days (diagonal slash), and future days (dashed outline).
 */
export function UsageHeatmap(props: UsageHeatmapProps): JSX.Element {
  const [activeDateKey, setActiveDateKey] = createSignal<string | null>(null)
  const tooltip = createAnchoredTooltip()

  const calendar = createMemo(() => {
    const today = props.now
      ? new Date(props.now.getTime())
      : new Date()
    const todayStart = new Date(today.getFullYear(), today.getMonth(), today.getDate())
    const todayKey = formatLocalYmd(todayStart)

    // Find Monday of the current week (Mon = 0 .. Sun = 6).
    const todayDowMon0 = (todayStart.getDay() + 6) % 7
    const currentWeekMonday = new Date(todayStart)
    currentWeekMonday.setDate(todayStart.getDate() - todayDowMon0)

    // Start 7 weeks before currentWeekMonday -> 8 full Mon..Sun columns.
    const gridStart = new Date(currentWeekMonday)
    gridStart.setDate(currentWeekMonday.getDate() - (WEEKS - 1) * 7)

    const tokensByDay = new Map<string, bigint>()
    let weekdayTokens = 0n
    let totalTokens = 0n
    for (const b of props.buckets) {
      const prev = tokensByDay.get(b.localDayKey) ?? 0n
      tokensByDay.set(b.localDayKey, prev + b.totalTokens)
    }

    // Compute peak day strictly over the visible 8-week grid up to today.
    const gridStartKey = formatLocalYmd(gridStart)
    let bestDayKey = ''
    let bestDayTokens = 0n
    for (const [k, tok] of tokensByDay.entries()) {
      if (k < gridStartKey || k > todayKey)
        continue
      if (tok > bestDayTokens) {
        bestDayTokens = tok
        bestDayKey = k
      }
    }

    const retentionCutoff = props.retentionDays && props.retentionDays > 0
      ? new Date(todayStart.getFullYear(), todayStart.getMonth(), todayStart.getDate() - props.retentionDays + 1)
      : null
    const rangeStartDayKey = props.rangeStartDayKey

    const cells: HeatmapCell[] = []
    const cellsByDate = new Map<string, HeatmapCell>()
    for (let w = 0; w < WEEKS; w++) {
      for (let d = 0; d < 7; d++) {
        const cellDate = new Date(gridStart)
        cellDate.setDate(gridStart.getDate() + w * 7 + d)
        const dateKey = formatLocalYmd(cellDate)
        const tok = tokensByDay.get(dateKey) ?? 0n

        let state: HeatmapCellState
        if (dateKey > todayKey) {
          state = 'future'
        }
        else if (
          props.noDataDates?.has(dateKey)
          || (retentionCutoff !== null && cellDate < retentionCutoff && tok === 0n)
          || (rangeStartDayKey !== undefined && dateKey < rangeStartDayKey && tok === 0n)
        ) {
          state = 'no-data'
        }
        else if (tok > 0n) {
          state = 'active'
          totalTokens += tok
          if (d < 5)
            weekdayTokens += tok
        }
        else {
          state = 'zero'
        }

        const tier: HeatmapActiveTier | undefined = state === 'active'
          ? (bestDayTokens > 0n ? activeTierForRatio(Number(tok) / Number(bestDayTokens)) : 4)
          : undefined

        const cell: HeatmapCell = {
          dateKey,
          tokens: tok,
          state,
          tier,
        }
        cells.push(cell)
        cellsByDate.set(dateKey, cell)
      }
    }

    const weekdaySharePct = totalTokens > 0n
      ? Math.round((Number(weekdayTokens) / Number(totalTokens)) * 100)
      : null

    return {
      cells,
      cellsByDate,
      bestDayKey,
      bestDayTokens,
      weekdaySharePct,
    }
  })

  const hoveredSummary = createMemo(() => {
    const key = activeDateKey()
    if (!key)
      return ''
    const cell = calendar().cellsByDate.get(key)
    return cell ? cellSummary(cell) : ''
  })

  const activateCell = (el: HTMLButtonElement, dateKey: string) => {
    setActiveDateKey(dateKey)
    tooltip.show(el, hoveredSummary)
  }

  const deactivateCell = (dateKey: string) => {
    setActiveDateKey(prev => (prev === dateKey ? null : prev))
    tooltip.hide()
  }

  return (
    <div class={styles.panelCard} data-testid="usage-heatmap">
      <div class={styles.sectionHead}>
        <p class={styles.overline}>Activity calendar (8 weeks · local timezone)</p>
        <span class={`${styles.sectionMeta} ${styles.tabular}`}>
          <Show when={calendar().bestDayKey} fallback="Slashed cell = no Worker data">
            Best day:
            {' '}
            {formatShortMonthDay(calendar().bestDayKey)}
            {' '}
            (
            {formatCompactTokens(calendar().bestDayTokens)}
            ) · Slashed cell = no Worker data
          </Show>
        </span>
      </div>

      <div class={styles.heatmapWrap}>
        <div class={styles.heatmapGridRow}>
          <div class={styles.heatmapLayout}>
            <div class={styles.heatmapWeekdays} aria-hidden="true">
              <For each={LABELED_WEEKDAYS}>
                {({ name, gridRow }) => (
                  <span style={{ 'grid-row': gridRow }}>{name}</span>
                )}
              </For>
            </div>
            <div
              class={styles.heatmapGrid}
              role="group"
              aria-label="8-week local activity heatmap"
            >
              <Index each={calendar().cells}>
                {(cell) => {
                  const summary = () => cellSummary(cell())
                  const cellClass = () => {
                    const current = cell()
                    return current.state === 'active' && current.tier !== undefined
                      ? `${styles.heatmapCellByState.active} ${styles.heatmapActiveTier[current.tier]}`
                      : styles.heatmapCellByState[current.state]
                  }
                  return (
                    <button
                      type="button"
                      class={cellClass()}
                      aria-label={summary()}
                      data-heatmap-date={cell().dateKey}
                      data-heatmap-state={cell().state}
                      data-heatmap-tier={cell().tier}
                      onMouseEnter={e => activateCell(e.currentTarget, cell().dateKey)}
                      onMouseLeave={() => deactivateCell(cell().dateKey)}
                      onFocus={e => activateCell(e.currentTarget, cell().dateKey)}
                      onBlur={() => deactivateCell(cell().dateKey)}
                    />
                  )
                }}
              </Index>
            </div>
          </div>

          <div class={`${styles.heatmapStats} ${styles.tabular}`}>
            <Show when={calendar().weekdaySharePct !== null}>
              <span>
                {calendar().weekdaySharePct! >= 70
                  ? 'Weekday-heavy'
                  : 'Balanced'}
                {' '}
                pattern (
                {calendar().weekdaySharePct}
                % Mon–Fri)
              </span>
            </Show>
            <span>
              {props.paceMode === 'continuous'
                ? 'Continuous pace enabled (24/7 schedule)'
                : 'Workday-aware pace enabled (5d/wk schedule)'}
            </span>
            <Show when={props.retentionDays !== undefined}>
              <span>
                Retention:
                {' '}
                {props.retentionDays === 0
                  ? 'Kept on the Worker without a limit'
                  : `${props.retentionDays} days`}
              </span>
            </Show>
            <Show when={hoveredSummary()}>
              <span data-testid="usage-heatmap-hover">{hoveredSummary()}</span>
            </Show>
          </div>
        </div>
      </div>
      <tooltip.Popover />
    </div>
  )
}
