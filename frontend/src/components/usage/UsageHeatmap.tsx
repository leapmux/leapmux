import type { JSX } from 'solid-js'
import type { UsagePaceMode } from '~/lib/browserPreferences'
import type { MergedBucketRow } from '~/lib/usageAggregation'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { Tooltip } from '~/components/common/Tooltip'
import { formatLocalYmd, formatShortMonthDay } from '~/lib/usageAggregation'
import { formatCompactTokens } from './UsageQuotaMeter'
import * as styles from './UsageTabView.css'

export type HeatmapCellState = 'active' | 'zero' | 'no-data' | 'future'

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
  weekIndex: number
  dayOfWeekMon0: number
  tokens: bigint
  state: HeatmapCellState
  opacity: number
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

function cellStateClass(state: HeatmapCellState): string {
  if (state === 'active')
    return `${styles.heatmapCell} ${styles.heatmapCellActive}`
  if (state === 'zero')
    return `${styles.heatmapCell} ${styles.heatmapCellZero}`
  if (state === 'no-data')
    return `${styles.heatmapCell} ${styles.heatmapCellNoData}`
  return `${styles.heatmapCell} ${styles.heatmapCellFuture}`
}

/**
 * 8-week local-timezone HTML/CSS Grid activity calendar with keyboard-focusable
 * cells, `<Tooltip>` readouts, and distinct visual states for active days
 * (`--primary` quantized opacity), zero activity (`--secondary`), no-Worker-data
 * days (diagonal slash), and future days (dashed outline).
 */
export function UsageHeatmap(props: UsageHeatmapProps): JSX.Element {
  const [activeCell, setActiveCell] = createSignal<HeatmapCell | null>(null)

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

        let opacity = 1
        if (state === 'active' && bestDayTokens > 0n) {
          const ratio = Number(tok) / Number(bestDayTokens)
          if (ratio < 0.25)
            opacity = 0.3
          else if (ratio < 0.5)
            opacity = 0.55
          else if (ratio < 0.8)
            opacity = 0.78
          else
            opacity = 1
        }

        cells.push({
          dateKey,
          weekIndex: w,
          dayOfWeekMon0: d,
          tokens: tok,
          state,
          opacity,
        })
      }
    }

    const weekdaySharePct = totalTokens > 0n
      ? Math.round((Number(weekdayTokens) / Number(totalTokens)) * 100)
      : null

    return {
      cells,
      bestDayKey,
      bestDayTokens,
      weekdaySharePct,
    }
  })

  const hoveredSummary = () => {
    const cell = activeCell()
    return cell ? cellSummary(cell) : ''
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
              <For each={calendar().cells}>
                {(cell) => {
                  const summary = cellSummary(cell)
                  return (
                    <Tooltip text={summary}>
                      <button
                        type="button"
                        class={cellStateClass(cell.state)}
                        style={cell.state === 'active' ? { opacity: cell.opacity } : undefined}
                        aria-label={summary}
                        data-heatmap-date={cell.dateKey}
                        data-heatmap-state={cell.state}
                        onMouseEnter={() => setActiveCell(cell)}
                        onMouseLeave={() => setActiveCell(prev => (prev?.dateKey === cell.dateKey ? null : prev))}
                        onFocus={() => setActiveCell(cell)}
                        onBlur={() => setActiveCell(prev => (prev?.dateKey === cell.dateKey ? null : prev))}
                      />
                    </Tooltip>
                  )
                }}
              </For>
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
    </div>
  )
}
