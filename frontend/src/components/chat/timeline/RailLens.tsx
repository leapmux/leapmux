import type { RailScrubState } from './railScrub'
import type { LensRow, ScrubTarget } from './scrubModel'
import MapPin from 'lucide-solid/icons/map-pin'
import Undo2 from 'lucide-solid/icons/undo-2'
import { createMemo, Index, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { joinClassNames } from '~/lib/classNames'
import { LANDMARK_PRESENTATION } from './landmarkPresentation'
import { formatLandmarkTime, withDayHeaders } from './landmarkTime'
import * as styles from './RailLens.css'
import { cardLaneFor } from './scrubModel'

export interface RailLensProps {
  state: Pick<RailScrubState, 'phase' | 'level' | 'rows'>
  /** The anchored vertical position of the lens lane in rail pixels, and the rail height. */
  anchorPx: number
  railHeightPx: number
  labelFor: (seq: bigint) => string | undefined
  nowMs: number
  position: { row: number, total: number } | undefined
  onSelectTarget?: (target: ScrubTarget) => void
  onLensEnter?: () => void
  onLensLeave?: () => void
  onLensWheel?: (event: WheelEvent) => void
}

function lensRowTimestampMs(row: LensRow): number {
  return row.target.kind === 'landmark'
    ? row.target.entry.atMs
    : 0
}

function formatPositionLabel(position: { row: number, total: number } | undefined, seq: bigint): string {
  if (position !== undefined) {
    return `Row ${position.row.toLocaleString('en-US')} of ${position.total.toLocaleString('en-US')}`
  }
  return `Row ${seq.toString()}`
}

export function RailLens(props: RailLensProps) {
  const lane = createMemo(() => cardLaneFor(props.anchorPx, props.railHeightPx))

  const decoratedRows = createMemo(() => withDayHeaders(props.state.rows, lensRowTimestampMs))

  const interactive = createMemo(() => props.state.phase === 'hover')

  const hintText = () =>
    props.state.level === 1
      ? 'Fine steps'
      : 'Slide away from the rail for fine steps'

  return (
    <div
      class={joinClassNames(styles.lensLane, lane().edge === 'bottom' && styles.lensLaneAtBottom)}
      style={{
        top: `${lane().topPx}px`,
        height: `${lane().heightPx}px`,
        [styles.LENS_RAIL_HEIGHT_VAR]: `${Math.max(props.railHeightPx, 0)}px`,
      }}
    >
      <div
        class={joinClassNames(styles.lensCard, interactive() && styles.lensCardInteractive)}
        data-testid="chat-rail-lens"
        onPointerEnter={(event: PointerEvent) => {
          if (event.pointerType === 'mouse' && interactive())
            props.onLensEnter?.()
        }}
        onPointerLeave={(event: PointerEvent) => {
          if (event.pointerType === 'mouse' && interactive())
            props.onLensLeave?.()
        }}
        onWheel={(event: WheelEvent) => {
          if (!interactive())
            return
          props.onLensWheel?.(event)
        }}
      >
        <Index each={decoratedRows()}>
          {(entry) => {
            const target = () => entry().item.target
            const isCurrent = () => entry().item.current
            const clickable = () => interactive() && target().kind !== 'origin'

            const roleAttr = () => {
              const t = target()
              if (t.kind === 'landmark')
                return t.entry.role
              return t.kind
            }

            const seqAttr = () => {
              const t = target()
              return t.kind === 'landmark'
                ? t.entry.seq.toString()
                : undefined
            }

            const iconSpec = () => {
              const t = target()
              if (t.kind === 'origin')
                return { icon: Undo2, tone: '--muted-foreground' }
              if (t.kind === 'position')
                return { icon: MapPin, tone: '--muted-foreground' }
              const pres = LANDMARK_PRESENTATION[t.entry.role]
              return { icon: pres.icon, tone: pres.tone }
            }

            const timeText = () => {
              const t = target()
              if (t.kind !== 'landmark')
                return ''
              return formatLandmarkTime(t.entry.atMs, props.nowMs)
            }

            const labelText = () => {
              const t = target()
              if (t.kind === 'origin')
                return 'Stay here'
              if (t.kind === 'position')
                return formatPositionLabel(props.position, t.seq)
              const resolved = props.labelFor(t.entry.seq)
              if (resolved !== undefined && resolved !== '')
                return resolved
              return LANDMARK_PRESENTATION[t.entry.role].label
            }

            return (
              <>
                <Show when={entry().dayHeader}>
                  {header => <div class={styles.dayHeader} data-testid="chat-rail-lens-day">{header()}</div>}
                </Show>
                <div
                  class={joinClassNames(
                    styles.row,
                    target().kind !== 'landmark' && styles.rowMuted,
                    isCurrent() && styles.rowCurrent,
                    clickable() && styles.rowInteractive,
                  )}
                  data-testid="chat-rail-lens-row"
                  data-seq={seqAttr()}
                  data-role={roleAttr()}
                  data-current={isCurrent()
                    ? 'true'
                    : undefined}
                  onClick={() => {
                    if (!clickable())
                      return
                    props.onSelectTarget?.(target())
                  }}
                >
                  <span class={styles.rowIcon} style={{ color: `var(${iconSpec().tone})` }}>
                    <Icon icon={iconSpec().icon} size="xs" />
                  </span>
                  <span class={joinClassNames(styles.rowLabel, isCurrent() && styles.rowLabelCurrent)}>
                    {labelText()}
                  </span>
                  <Show when={timeText()}>
                    {t => <span class={styles.rowTime}>{t()}</span>}
                  </Show>
                </div>
              </>
            )
          }}
        </Index>
        <Show when={props.state.phase === 'press'}>
          <div class={styles.hint} data-testid="chat-rail-lens-hint">
            {hintText()}
          </div>
        </Show>
      </div>
    </div>
  )
}
