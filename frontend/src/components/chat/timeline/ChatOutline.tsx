import type { Episode } from './episodes'
import type { OutlineCloseOptions, OutlineFilter, OutlineRow } from './outlineModel'
import type { ReturnPoint } from './readPosition'
import type { PillOptions } from '~/components/common/pillOptions'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show, untrack } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { joinClassNames } from '~/lib/classNames'
import { pluralize } from '~/lib/plural'
import { firstNonEmptyLine, formatDuration } from '../rendererUtils'
import * as styles from './ChatOutline.css'
import { episodeIndexAt } from './episodes'
import {
  EPISODE_STATE_PRESENTATION,
  episodePromptLabel,
  LANDMARK_PRESENTATION,
} from './landmarkPresentation'
import { formatLandmarkTime, formatNewSinceLabel, withDayHeaders } from './landmarkTime'
import { countSince, outlineRows } from './outlineModel'

export interface ChatOutlineProps {
  id: string
  episodes: readonly Episode[]
  currentSeq: bigint | undefined
  returnPoint: ReturnPoint | undefined
  nowMs: number
  /** True for the sheet, false for the panel (`outlineIsSheet` of the list width). */
  sheet: boolean
  /** Element that toggles the outline, so a primary click on it closes via its own handler instead of dismissing and reopening. */
  triggerEl?: () => HTMLElement | undefined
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

function sameStringArray(a: readonly string[], b: readonly string[]): boolean {
  if (a.length !== b.length)
    return false
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i])
      return false
  }
  return true
}

function isEventInside(container: Element | undefined, event: Event): boolean {
  if (!container)
    return false
  if (typeof event.composedPath === 'function' && event.composedPath().includes(container))
    return true
  return event.target instanceof Node && container.contains(event.target)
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
  let pointerDownOnTrigger = false
  let detachTriggerPress: (() => void) | undefined
  let pendingTab = false
  let clearPendingTabTimer: ReturnType<typeof setTimeout> | undefined

  const dismissOutside = () => {
    props.onClose({ restoreFocus: false })
  }

  const clearPendingTab = () => {
    pendingTab = false
    if (clearPendingTabTimer !== undefined) {
      clearTimeout(clearPendingTabTimer)
      clearPendingTabTimer = undefined
    }
  }

  const dismissIfFocusOutside = () => {
    const active = document.activeElement
    if (
      active instanceof Node
      && active !== document.body
      && active !== document.documentElement
      && !sectionEl?.contains(active)
    ) {
      dismissOutside()
    }
  }

  const trackTriggerPress = (pointerId: number) => {
    detachTriggerPress?.()
    pointerDownOnTrigger = true
    const controller = new AbortController()
    let resetTimer: ReturnType<typeof setTimeout> | undefined

    const cleanup = () => {
      pointerDownOnTrigger = false
      controller.abort()
      if (resetTimer !== undefined) {
        clearTimeout(resetTimer)
        resetTimer = undefined
      }
      if (detachTriggerPress === cleanup)
        detachTriggerPress = undefined
    }

    window.addEventListener('pointerup', (event: PointerEvent) => {
      if (event.pointerId !== pointerId)
        return
      controller.abort()
      if (!isEventInside(props.triggerEl?.(), event)) {
        // The pointer left the trigger before release, so no click fires on it.
        cleanup()
        dismissOutside()
        return
      }
      // Release stayed on the trigger; its click handler closes the outline.
      // Clear the suppression on the next task in case the browser suppresses
      // the click (for example, after pointer drift inside the button).
      resetTimer = setTimeout(() => {
        cleanup()
        dismissIfFocusOutside()
      }, 0)
    }, { capture: true, signal: controller.signal })

    window.addEventListener('pointercancel', (event: PointerEvent) => {
      if (event.pointerId !== pointerId)
        return
      cleanup()
      dismissIfFocusOutside()
    }, { capture: true, signal: controller.signal })

    detachTriggerPress = cleanup
  }

  const onDocumentPointerDown = (event: PointerEvent) => {
    clearPendingTab()
    if (isEventInside(sectionEl, event) || isEventInside(scrimEl, event))
      return
    // A primary press on the toggle lets its own click handler close the outline
    // instead of closing on pointerdown and immediately reopening on click.
    if (event.button === 0 && !event.ctrlKey && isEventInside(props.triggerEl?.(), event)) {
      trackTriggerPress(event.pointerId)
      return
    }
    dismissOutside()
  }

  const onDocumentFocusIn = (event: FocusEvent) => {
    clearPendingTab()
    if (isEventInside(sectionEl, event))
      return
    if (pointerDownOnTrigger && isEventInside(props.triggerEl?.(), event))
      return
    dismissOutside()
  }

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

  const rowKeys = createMemo(() => decorated().keys, [], { equals: sameStringArray })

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

  onMount(() => {
    const isCoarsePointer = typeof window.matchMedia === 'function'
      && window.matchMedia('(pointer: coarse)').matches
    if (props.sheet && isCoarsePointer)
      sectionEl?.focus({ preventScroll: true })
    else
      filterInputEl?.focus()

    const currentEl = listEl?.querySelector<HTMLElement>('[data-current="true"]')
    currentEl?.scrollIntoView?.({ block: 'center' })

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

    // Capture phase ensures an outside handler that calls stopPropagation cannot hide a dismiss gesture.
    document.addEventListener('pointerdown', onDocumentPointerDown, true)
    document.addEventListener('focusin', onDocumentFocusIn, true)
  })

  onCleanup(() => {
    document.removeEventListener('pointerdown', onDocumentPointerDown, true)
    document.removeEventListener('focusin', onDocumentFocusIn, true)
    detachTriggerPress?.()
    clearPendingTab()
    observer?.disconnect()
    observer = undefined
    pendingObserve.length = 0
  })

  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key === 'Escape') {
      event.stopPropagation()
      event.preventDefault()
      props.onClose()
      return
    }
    if (event.key === 'Tab' && !event.ctrlKey && !event.altKey && !event.metaKey && !event.defaultPrevented) {
      clearPendingTab()
      pendingTab = true
      clearPendingTabTimer = setTimeout(() => {
        pendingTab = false
        clearPendingTabTimer = undefined
      }, 0)
    }
  }

  const onFocusOut = (event: FocusEvent) => {
    if (!pendingTab)
      return
    clearPendingTab()
    if (event.relatedTarget instanceof Node)
      return
    // Focus left the document on Tab (for example, past the last item in a read-only tab).
    dismissOutside()
  }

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
          aria-hidden="true"
          onClick={() => props.onClose()}
        />
      </Show>
      <section
        ref={sectionEl}
        id={props.id}
        role="region"
        aria-label="Outline"
        tabIndex={-1}
        class={props.sheet ? styles.sheet : styles.panel}
        data-testid="chat-outline"
        data-layout={props.sheet ? 'sheet' : 'panel'}
        onKeyDown={onKeyDown}
        onFocusOut={onFocusOut}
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
                  const sinceRow = () => {
                    const r = decorated().byKey.get(key)?.row
                    return r?.kind === 'since'
                      ? r
                      : undefined
                  }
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
                  const epItem = () => {
                    const d = decorated().byKey.get(key)
                    return d?.row.kind === 'episode'
                      ? { row: d.row, dayHeader: d.dayHeader }
                      : undefined
                  }
                  const isCurrent = () => {
                    const r = epItem()?.row
                    return r !== undefined && r.index === currentEpisodeIndex()
                  }
                  const statePres = () => {
                    const r = epItem()?.row
                    return EPISODE_STATE_PRESENTATION[r ? r.episode.state : 'done']
                  }
                  const meta = () => {
                    const r = epItem()?.row
                    return r
                      ? episodeMetaText(r.episode, props.nowMs)
                      : ''
                  }
                  return (
                    <>
                      <Show when={epItem()?.dayHeader}>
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
                              text={epItem()
                                ? episodeLabelText(epItem()!.row.episode)
                                : ''}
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

                const enItem = () => {
                  const d = decorated().byKey.get(key)
                  return d?.row.kind === 'entry'
                    ? { row: d.row, dayHeader: d.dayHeader }
                    : undefined
                }
                const pres = () => {
                  const r = enItem()?.row
                  return LANDMARK_PRESENTATION[r ? r.entry.role : 'prompt']
                }
                const time = () => {
                  const r = enItem()?.row
                  return r
                    ? formatLandmarkTime(r.entry.atMs, props.nowMs)
                    : ''
                }
                return (
                  <>
                    <Show when={enItem()?.dayHeader}>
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
                          text={enItem()
                            ? entryLabelText(enItem()!.row)
                            : ''}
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
