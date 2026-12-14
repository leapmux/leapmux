import type { OutlineCloseOptions } from './createChatTimeline'
import type { Episode } from './episodes'
import type { OutlineFilter, OutlineRow } from './outlineModel'
import type { ReturnPoint } from './readPosition'
import type { PillOptions } from '~/components/common/pillOptions'
import type { SlidePanelController } from '~/hooks/createSlidePanel'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, For, on, onCleanup, onMount, Show, untrack } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { createSlidePanel } from '~/hooks/createSlidePanel'
import { joinClassNames } from '~/lib/classNames'
import { pluralize } from '~/lib/plural'
import { shallowEqualArrays } from '~/lib/shallowEqual'
import { firstNonEmptyLine, formatDuration } from '../rendererUtils'
import * as styles from './ChatOutline.css'
import { episodeIndexAt } from './episodes'
import {
  EPISODE_STATE_PRESENTATION,
  episodePromptLabel,
  LANDMARK_PRESENTATION,
} from './landmarkPresentation'
import { formatLandmarkTime, formatNewSinceLabel, withDayHeaders } from './landmarkTime'
import { createOutlineDismiss } from './outlineDismiss'
import { countSince, outlineRows } from './outlineModel'

export interface ChatOutlineProps {
  id: string
  /** Whether the outline is open. Defaults to `true` for standalone mounts. */
  open?: boolean
  /**
   * Whether closing animates before unmounting. Defaults to `props.sheet` so
   * mobile drop-down sheets slide up while desktop panels unmount immediately.
   */
  animateExit?: boolean
  episodes: readonly Episode[]
  currentSeq: bigint | undefined
  returnPoint: ReturnPoint | undefined
  nowMs: number
  /** True for the sheet, false for the panel (`outlineIsSheet` of the list width). */
  sheet: boolean
  labelFor: (seq: bigint) => string | undefined
  warmLabels: (seqs: readonly bigint[]) => void
  /** Fetch the label of every prompt that the cache does not hold. */
  warmAllPromptLabels: () => void
  onJump: (seq: bigint) => void
  onClose: (options?: OutlineCloseOptions) => void
}

const FILTER_OPTIONS: PillOptions<OutlineFilter> = [
  { key: 'all', label: 'All' },
  { key: 'attention', label: 'Needs you' },
  { key: 'errors', label: 'Errors' },
  { key: 'reports', label: 'Reports' },
]

interface RenderOutlineRow {
  row: OutlineRow
  dayHeader: string | undefined
}

function rowKey(row: OutlineRow): string {
  if (row.kind === 'episode')
    return `ep:${row.episode.firstSeq}`
  if (row.kind === 'entry')
    return `en:${row.entry.seq}`
  return 'since'
}

function rowTimestampMs(row: OutlineRow, filter: OutlineFilter): number {
  if (row.kind === 'episode')
    return row.episode.startAtMs
  // In the episode tree (`all`), nested entries hang off their parent episode's vertical
  // guide and display their own date/time; skipping day headers on nested entries keeps
  // descending day breaks monotonic even when an episode spans midnight.
  if (row.kind === 'entry' && filter !== 'all')
    return row.entry.atMs
  return 0
}

type EpisodeRow = Extract<OutlineRow, { kind: 'episode' }>
type EntryRow = Extract<OutlineRow, { kind: 'entry' }>
type SinceRow = Extract<OutlineRow, { kind: 'since' }>

interface EpisodeItem {
  row: EpisodeRow
  dayHeader: string | undefined
}

interface EntryItem {
  row: EntryRow
  dayHeader: string | undefined
}

function sameSinceRow(a: SinceRow | undefined, b: SinceRow | undefined): boolean {
  if (a === b)
    return true
  if (!a || !b)
    return false
  return a.atMs === b.atMs && a.turns === b.turns && a.errors === b.errors
}

function sameEpisodeItem(a: EpisodeItem | undefined, b: EpisodeItem | undefined): boolean {
  if (a === b)
    return true
  if (!a || !b)
    return false
  if (a.dayHeader !== b.dayHeader || a.row.index !== b.row.index || a.row.expanded !== b.row.expanded)
    return false
  const epA = a.row.episode
  const epB = b.row.episode
  if (epA === epB)
    return true
  return (
    epA.firstSeq === epB.firstSeq
    && epA.start?.seq === epB.start?.seq
    && epA.startAtMs === epB.startAtMs
    && epA.endAtMs === epB.endAtMs
    && epA.turns === epB.turns
    && epA.reports === epB.reports
    && epA.errors === epB.errors
    && epA.state === epB.state
    && epA.entries.length === epB.entries.length
  )
}

function sameEntryItem(a: EntryItem | undefined, b: EntryItem | undefined): boolean {
  if (a === b)
    return true
  if (!a || !b)
    return false
  return (
    a.dayHeader === b.dayHeader
    && a.row.entry.seq === b.row.entry.seq
    && a.row.entry.role === b.row.entry.role
    && a.row.entry.atMs === b.row.entry.atMs
  )
}

function DayHeaderRow(props: { header: string | undefined }) {
  return (
    <Show when={props.header}>
      {header => (
        <div
          role="listitem"
          class={styles.dayHeader}
          data-testid="chat-outline-day"
        >
          {header()}
        </div>
      )}
    </Show>
  )
}

function episodeMetaText(episode: Episode, nowMs: number): string {
  const parts: string[] = []
  const startTime = formatLandmarkTime(episode.startAtMs, nowMs)
  if (startTime)
    parts.push(startTime)
  if (episode.startAtMs > 0 && episode.endAtMs > episode.startAtMs)
    parts.push(formatDuration(episode.endAtMs - episode.startAtMs))
  if (episode.turns > 0)
    parts.push(pluralize(episode.turns, 'turn'))
  if (episode.reports > 0)
    parts.push(pluralize(episode.reports, 'report'))
  if (episode.errors > 0)
    parts.push(pluralize(episode.errors, 'error'))
  return parts.join(' · ')
}

function sinceText(row: Extract<OutlineRow, { kind: 'since' }>, nowMs: number): string {
  const parts: string[] = [
    formatNewSinceLabel(row.atMs, nowMs),
  ]
  if (row.turns > 0)
    parts.push(pluralize(row.turns, 'turn'))
  if (row.errors > 0)
    parts.push(pluralize(row.errors, 'error'))
  return parts.join(' · ')
}

export function ChatOutline(props: ChatOutlineProps) {
  const open = () => props.open ?? true
  const animateExit = () => props.animateExit ?? props.sheet
  const slide = createSlidePanel({
    open,
    animateExit,
  })

  return (
    <Show when={slide.present()}>
      <ChatOutlineContent
        id={props.id}
        open={open()}
        slide={slide}
        episodes={props.episodes}
        currentSeq={props.currentSeq}
        returnPoint={props.returnPoint}
        nowMs={props.nowMs}
        sheet={props.sheet}
        labelFor={props.labelFor}
        warmLabels={props.warmLabels}
        warmAllPromptLabels={props.warmAllPromptLabels}
        onJump={props.onJump}
        onClose={props.onClose}
      />
    </Show>
  )
}

interface ChatOutlineContentProps extends Omit<ChatOutlineProps, 'open' | 'animateExit'> {
  open: boolean
  slide: SlidePanelController
}

function ChatOutlineContent(props: ChatOutlineContentProps) {
  const [filter, setFilter] = createSignal<OutlineFilter>('all')
  const [query, setQuery] = createSignal('')
  const [expanded, setExpanded] = createSignal<ReadonlySet<bigint>>(new Set())

  let sectionEl: HTMLElement | undefined
  let scrimEl: HTMLDivElement | undefined
  let filterInputEl: HTMLInputElement | undefined
  let listEl: HTMLDivElement | undefined
  let observer: IntersectionObserver | undefined
  const observedSeqs = new WeakMap<Element, bigint>()
  const pendingObserve: Element[] = []

  const observeRow = (el: Element, seq: bigint | undefined) => {
    if (seq === undefined)
      return
    observedSeqs.set(el, seq)
    if (observer)
      observer.observe(el)
    else
      pendingObserve.push(el)
    onCleanup(() => {
      observedSeqs.delete(el)
      observer?.unobserve(el)
    })
  }

  const hasQuery = createMemo(() => query().trim() !== '')
  let warmedEpisodeCount = 0
  createEffect(() => {
    if (!hasQuery()) {
      warmedEpisodeCount = 0
      return
    }
    const count = props.episodes.length
    if (count > warmedEpisodeCount) {
      warmedEpisodeCount = count
      // Client-side filtering warms every prompt label into the 2000-entry cache;
      // server-side prompt search is tracked in https://github.com/leapmux/leapmux/issues/723.
      untrack(() => props.warmAllPromptLabels())
    }
  })

  const currentEpisodeIndex = createMemo(() =>
    props.currentSeq !== undefined
      ? episodeIndexAt(props.episodes, props.currentSeq)
      : -1,
  )

  const sinceCounts = createMemo(() =>
    props.returnPoint !== undefined
      ? countSince(props.episodes, props.returnPoint.seq)
      : undefined,
  )

  const rows = createMemo<OutlineRow[]>(() => {
    const trimmed = query().trim().toLowerCase()
    const labelFor = props.labelFor
    const promptMatches = trimmed.length > 0
      ? (episode: Episode): boolean => {
          if (episode.start === undefined)
            return false
          const label = labelFor(episode.start.seq)
          if (label === undefined || label === '')
            return false
          return label.toLowerCase().includes(trimmed)
        }
      : undefined

    return outlineRows({
      episodes: props.episodes,
      filter: filter(),
      expanded: expanded(),
      promptMatches,
      returnPoint: props.returnPoint,
      ...(sinceCounts() !== undefined
        ? {
            sinceCounts: sinceCounts(),
          }
        : {}),
    })
  })

  const decorated = createMemo(() => {
    const activeFilter = filter()
    const annotated = withDayHeaders(rows(), row => rowTimestampMs(row, activeFilter))
    const keys: string[] = []
    const byKey = new Map<string, RenderOutlineRow>()
    for (const { item, dayHeader } of annotated) {
      const k = rowKey(item)
      keys.push(k)
      byKey.set(k, { row: item, dayHeader })
    }
    return { keys, byKey }
  })

  const rowKeys = createMemo(() => decorated().keys, [], { equals: shallowEqualArrays })

  const toggleEpisode = (firstSeq: bigint) => {
    setExpanded((prev) => {
      const next = new Set(prev)
      if (next.has(firstSeq))
        next.delete(firstSeq)
      else
        next.add(firstSeq)
      return next
    })
  }

  const filterCountLabel = createMemo(() => {
    const activeFilter = filter()
    let count = 0
    for (const row of rows()) {
      if (activeFilter === 'all' && row.kind === 'episode')
        count++
      else if (activeFilter !== 'all' && row.kind === 'entry')
        count++
    }
    return pluralize(
      count,
      activeFilter === 'all'
        ? 'prompt'
        : 'item',
    )
  })

  createEffect(on(() => props.open, (isOpen) => {
    if (!isOpen)
      return
    const isCoarsePointer = typeof window.matchMedia === 'function'
      && window.matchMedia('(pointer: coarse)').matches
    if (props.sheet && isCoarsePointer)
      sectionEl?.focus({ preventScroll: true })
    else
      filterInputEl?.focus()

    const currentEl = listEl?.querySelector<HTMLElement>('[data-current="true"]')
    currentEl?.scrollIntoView?.({ block: 'center' })
  }))

  onMount(() => {
    if (typeof IntersectionObserver !== 'undefined') {
      observer = new IntersectionObserver((entries) => {
        const batch: bigint[] = []
        const seen = new Set<bigint>()
        for (const entry of entries) {
          if (!entry.isIntersecting)
            continue
          const seq = observedSeqs.get(entry.target)
          if (seq !== undefined && !seen.has(seq)) {
            seen.add(seq)
            batch.push(seq)
          }
        }
        if (batch.length > 0)
          props.warmLabels(batch)
      }, { root: listEl ?? null })

      for (const el of pendingObserve) {
        if (observedSeqs.has(el))
          observer.observe(el)
      }
      pendingObserve.length = 0
    }
  })

  onCleanup(() => {
    observer?.disconnect()
    observer = undefined
    pendingObserve.length = 0
  })

  // Instantiate after the focus effect so initial focus (and mid-close reopen
  // focus) runs before document capture listeners attach.
  const dismiss = createOutlineDismiss({
    sectionEl: () => sectionEl,
    scrimEl: () => scrimEl,
    active: () => props.open,
    onClose: (...args) => props.onClose(...args),
  })

  const onFilterInput = (event: InputEvent & { currentTarget: HTMLInputElement }) => {
    setQuery(event.currentTarget.value)
  }

  const episodeLabelText = (episode: Episode): string =>
    episodePromptLabel(
      episode.start !== undefined,
      episode.start !== undefined
        ? props.labelFor(episode.start.seq)
        : undefined,
    )

  const entryLabelText = (row: Extract<OutlineRow, { kind: 'entry' }>): string => {
    const resolved = props.labelFor(row.entry.seq)
    const line = firstNonEmptyLine(resolved)
    if (line !== null)
      return line
    return LANDMARK_PRESENTATION[row.entry.role].label
  }

  return (
    <>
      <Show when={props.sheet}>
        <div
          ref={(el) => {
            scrimEl = el
            onCleanup(() => {
              if (scrimEl === el)
                scrimEl = undefined
            })
          }}
          class={styles.sheetScrim}
          data-testid="chat-outline-scrim"
          data-outline-open={props.slide.isOpen()
            ? 'true'
            : 'false'}
          aria-hidden="true"
          // Native click listener avoids Solid document delegation so WebKit treats
          // the backdrop as directly clickable on the first tap.
          on:click={dismiss.onScrimClick}
        />
      </Show>
      <section
        ref={(el) => {
          sectionEl = el
          props.slide.panelRef(el)
        }}
        id={props.id}
        role="region"
        aria-label="Outline"
        aria-hidden={props.open
          ? undefined
          : 'true'}
        tabIndex={-1}
        class={props.sheet ? styles.sheet : styles.panel}
        data-testid="chat-outline"
        data-chat-outline=""
        data-layout={props.sheet ? 'sheet' : 'panel'}
        data-outline-open={props.slide.isOpen()
          ? 'true'
          : 'false'}
        onTransitionEnd={event => props.slide.onTransitionEnd(event)}
        onKeyDown={dismiss.onKeyDown}
        onFocusOut={dismiss.onFocusOut}
      >
        <div class={styles.header}>
          <div class={styles.headerHeading}>
            <span class={styles.title}>Outline</span>
            <span class={styles.filterCount}>{filterCountLabel()}</span>
          </div>
          <IconButton
            icon={X}
            size={props.sheet ? 'md' : 'sm'}
            title="Close outline"
            data-testid="chat-outline-close"
            onClick={() => props.onClose()}
          />
        </div>

        <div class={styles.controls}>
          <PillGroup
            label="Outline filter"
            small
            options={FILTER_OPTIONS}
            selectedKey={filter()}
            onSelect={setFilter}
          />
          <input
            ref={filterInputEl}
            type="search"
            class={styles.filterInput}
            placeholder="Filter prompts"
            aria-label="Filter prompts"
            data-testid="chat-outline-filter-input"
            value={query()}
            onInput={onFilterInput}
          />
        </div>

        {/* List virtualization for sessions with thousands of episodes is tracked in https://github.com/leapmux/leapmux/issues/723. */}
        <div ref={listEl} role="list" class={styles.list}>
          <Show
            when={rowKeys().length > 0}
            fallback={<div class={styles.emptyState}>No matching landmarks</div>}
          >
            <For each={rowKeys()}>
              {(key) => {
                if (key === 'since') {
                  const sinceRow = createMemo<SinceRow | undefined>(() => {
                    const r = decorated().byKey.get(key)?.row
                    return r?.kind === 'since'
                      ? r
                      : undefined
                  }, undefined, { equals: sameSinceRow })
                  return (
                    <Show when={sinceRow()}>
                      {r => (
                        <div
                          role="listitem"
                          class={styles.sinceRow}
                          data-testid="chat-outline-since"
                        >
                          <span class={styles.sinceLine} />
                          <span>{sinceText(r(), props.nowMs)}</span>
                          <span class={styles.sinceLine} />
                        </div>
                      )}
                    </Show>
                  )
                }

                if (key.startsWith('ep:')) {
                  const epItem = createMemo<EpisodeItem | undefined>(() => {
                    const d = decorated().byKey.get(key)
                    return d?.row.kind === 'episode'
                      ? { row: d.row, dayHeader: d.dayHeader }
                      : undefined
                  }, undefined, { equals: sameEpisodeItem })
                  const isCurrent = createMemo(() => {
                    const r = epItem()?.row
                    return r !== undefined && r.index === currentEpisodeIndex()
                  })
                  const statePres = createMemo(() => {
                    const r = epItem()?.row
                    return EPISODE_STATE_PRESENTATION[r ? r.episode.state : 'done']
                  })
                  const meta = createMemo(() => {
                    const r = epItem()?.row
                    return r
                      ? episodeMetaText(r.episode, props.nowMs)
                      : ''
                  })
                  const labelText = createMemo(() => {
                    const item = epItem()
                    return item
                      ? episodeLabelText(item.row.episode)
                      : ''
                  })
                  return (
                    <>
                      <DayHeaderRow header={epItem()?.dayHeader} />
                      <div
                        ref={el => observeRow(el, untrack(() => epItem()?.row.episode.start?.seq))}
                        role="listitem"
                        class={joinClassNames(styles.episodeRow, isCurrent() && styles.episodeRowCurrent)}
                      >
                        <button
                          type="button"
                          class={styles.episodeToggle}
                          data-testid="chat-outline-episode-toggle"
                          aria-expanded={epItem()?.row.expanded ?? false}
                          aria-label={epItem()?.row.expanded
                            ? 'Collapse episode'
                            : 'Expand episode'}
                          disabled={(epItem()?.row.episode.entries.length ?? 0) === 0}
                          onClick={() => {
                            const firstSeq = epItem()?.row.episode.firstSeq
                            if (firstSeq !== undefined)
                              toggleEpisode(firstSeq)
                          }}
                        >
                          <Icon
                            icon={epItem()?.row.expanded
                              ? ChevronDown
                              : ChevronRight}
                            size="xs"
                          />
                        </button>
                        <button
                          type="button"
                          class={styles.episodeButton}
                          data-testid="chat-outline-episode"
                          data-seq={epItem()?.row.episode.firstSeq.toString()}
                          data-current={isCurrent()
                            ? 'true'
                            : undefined}
                          onClick={() => {
                            const firstSeq = epItem()?.row.episode.firstSeq
                            if (firstSeq !== undefined)
                              props.onJump(firstSeq)
                          }}
                        >
                          <span class={styles.episodeTitleLine}>
                            <span class={styles.rowIcon} style={{ color: `var(${statePres().tone})` }}>
                              <Icon icon={statePres().icon} size="xs" />
                            </span>
                            <ClippedText
                              text={labelText()}
                              class={styles.episodeLabel}
                            />
                          </span>
                          <Show when={meta()}>
                            {m => <span class={styles.episodeMeta}>{m()}</span>}
                          </Show>
                        </button>
                      </div>
                    </>
                  )
                }

                const enItem = createMemo<EntryItem | undefined>(() => {
                  const d = decorated().byKey.get(key)
                  return d?.row.kind === 'entry'
                    ? { row: d.row, dayHeader: d.dayHeader }
                    : undefined
                }, undefined, { equals: sameEntryItem })
                const pres = createMemo(() => {
                  const r = enItem()?.row
                  return LANDMARK_PRESENTATION[r ? r.entry.role : 'prompt']
                })
                const time = createMemo(() => {
                  const r = enItem()?.row
                  return r
                    ? formatLandmarkTime(r.entry.atMs, props.nowMs)
                    : ''
                })
                const labelText = createMemo(() => {
                  const item = enItem()
                  return item
                    ? entryLabelText(item.row)
                    : ''
                })
                return (
                  <>
                    <DayHeaderRow header={enItem()?.dayHeader} />
                    <div
                      ref={el => observeRow(el, untrack(() => enItem()?.row.entry.seq))}
                      role="listitem"
                      class={joinClassNames(styles.entryItem, filter() === 'all' && styles.entryItemNested)}
                    >
                      <button
                        type="button"
                        class={joinClassNames(styles.entryButton, filter() !== 'all' && styles.entryButtonFlat)}
                        data-testid="chat-outline-entry"
                        data-seq={enItem()?.row.entry.seq.toString()}
                        data-role={enItem()?.row.entry.role}
                        onClick={() => {
                          const seq = enItem()?.row.entry.seq
                          if (seq !== undefined)
                            props.onJump(seq)
                        }}
                      >
                        <span class={styles.rowIcon} style={{ color: `var(${pres().tone})` }}>
                          <Icon icon={pres().icon} size="xs" />
                        </span>
                        <ClippedText
                          text={labelText()}
                          class={styles.entryLabel}
                        />
                        <Show when={time()}>
                          {t => <span class={styles.entryTime}>{t()}</span>}
                        </Show>
                      </button>
                    </div>
                  </>
                )
              }}
            </For>
          </Show>
        </div>
      </section>
    </>
  )
}
