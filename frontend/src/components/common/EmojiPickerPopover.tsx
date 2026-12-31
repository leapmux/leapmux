import type { EmojiRecord } from '~/generated/unicode/emojiData'
import type { EmojiDataset } from '~/lib/completion/unicodeLoader'
import Apple from 'lucide-solid/icons/apple'
import Car from 'lucide-solid/icons/car'
import Clock from 'lucide-solid/icons/clock'
import Smile from 'lucide-solid/icons/face-slightly-smiling'
import Flag from 'lucide-solid/icons/flag'
import Hash from 'lucide-solid/icons/hash'
import Lightbulb from 'lucide-solid/icons/lightbulb'
import PawPrint from 'lucide-solid/icons/paw-print'
import PersonArmsSpread from 'lucide-solid/icons/person-arms-spread'
import Trophy from 'lucide-solid/icons/trophy'
import X from 'lucide-solid/icons/x'
import { batch, createEffect, createMemo, createSelector, createSignal, createUniqueId, For, Index, onCleanup, onMount, Show } from 'solid-js'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { skinTone } from '~/lib/completion/skinTone'
import { applyEmojiSkinTone, recentEmoji, recordEmojiUsage, searchEmoji } from '~/lib/completion/sources/emojiSource'
import { loadEmojiDataset } from '~/lib/completion/unicodeLoader'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'
import { calcPopoverPosition, readViewportRect } from '~/lib/popoverPosition'
import { subscribeVisualViewport } from '~/lib/visualViewport'
import { ClippedText } from './ClippedText'
import * as styles from './EmojiPickerPopover.css'
import { EmojiSkinToneSelector } from './EmojiSkinToneSelector'
import { Icon } from './Icon'
import { IconButton, IconButtonState } from './IconButton'
import { dismissActiveTooltip, Tooltip } from './Tooltip'

const COLUMNS = 8
const arrowSteps = new Map([
  ['ArrowRight', 1],
  ['ArrowLeft', -1],
  ['ArrowDown', COLUMNS],
  ['ArrowUp', -COLUMNS],
])
const categories = [
  { group: -1, label: 'Recent', icon: Clock },
  { group: 0, label: 'Smileys & Emotion', icon: Smile },
  { group: 1, label: 'People & Body', icon: PersonArmsSpread },
  { group: 3, label: 'Animals & Nature', icon: PawPrint },
  { group: 4, label: 'Food & Drink', icon: Apple },
  { group: 5, label: 'Travel & Places', icon: Car },
  { group: 6, label: 'Activities', icon: Trophy },
  { group: 7, label: 'Objects', icon: Lightbulb },
  { group: 8, label: 'Symbols', icon: Hash },
  { group: 9, label: 'Flags', icon: Flag },
] as const

interface EmojiPickerButtonProps {
  disabled?: boolean | undefined
  onInsert: (text: string) => boolean
  focusEditor: () => void
}

export function EmojiPickerButton(props: EmojiPickerButtonProps) {
  const [open, setOpen] = createSignal(false)
  let trigger!: HTMLButtonElement
  const close = (restore: boolean) => {
    setOpen(false)
    if (restore && !props.disabled)
      props.focusEditor()
  }
  createEffect(() => {
    if (props.disabled)
      setOpen(false)
  })
  return (
    <>
      <IconButton
        ref={trigger}
        icon={Smile}
        iconSize="md"
        size="lg"
        title="Insert Emoji"
        aria-label="Insert Emoji"
        aria-haspopup="dialog"
        aria-expanded={open()}
        state={props.disabled ? IconButtonState.Disabled : open() ? IconButtonState.Active : IconButtonState.Enabled}
        data-testid="emoji-picker-trigger"
        onMouseDown={event => event.preventDefault()}
        onClick={() => {
          if (open())
            close(true)
          else if (!props.disabled)
            setOpen(true)
        }}
      />
      <Show when={open()}>
        <EmojiPickerPopover
          trigger={trigger}
          onInsert={text => !props.disabled && props.onInsert(text)}
          onClose={close}
        />
      </Show>
    </>
  )
}

interface EmojiPickerPopoverProps {
  trigger: HTMLButtonElement
  onInsert: (text: string) => boolean
  onClose: (restoreFocus: boolean) => void
}

export function EmojiPickerPopover(props: EmojiPickerPopoverProps) {
  const gridId = createUniqueId()
  const [query, setQuery] = createSignal('')
  const [category, setCategory] = createSignal<number>()
  const [active, setActive] = createSignal(0)
  const [dataset, setDataset] = createSignal<EmojiDataset>()
  const [failed, setFailed] = createSignal(false)
  const load = createGuardedFetch<void, EmojiDataset>({
    fetch: loadEmojiDataset,
    applySuccess: data => setDataset(data),
    onError: () => setFailed(true),
  })
  function loadData() {
    setFailed(false)
    void load.run()
  }
  const [refused, setRefused] = createSignal(false)
  let panel!: HTMLDivElement
  let search!: HTMLInputElement
  let grid!: HTMLDivElement

  const recent = createMemo(() => {
    const data = dataset()
    return data ? recentEmoji(data) : []
  })
  const currentGroup = () => category() ?? (recent().length ? -1 : 0)
  const term = () => query().trim().replace(/^:+|:+$/g, '')
  const records = createMemo(() => {
    const data = dataset()
    if (!data)
      return []
    if (term())
      return searchEmoji(data, term(), 120).map(hit => hit.record)
    const group = currentGroup()
    if (group === -1)
      return recent()
    return data.records.filter(record => record.g === group && !/^[\u{1F1E6}-\u{1F1FF}]$/u.test(record.e))
  })
  const rows = createMemo(() => {
    const items = records()
    const result: EmojiRecord[][] = []
    for (let start = 0; start < items.length; start += COLUMNS)
      result.push(items.slice(start, start + COLUMNS))
    return result
  })
  const isActive = createSelector(active)
  const tone = createMemo(skinTone)
  const selected = () => records()[active()]
  const cellId = (index: number) => `${gridId}-cell-${index}`
  const glyph = (record: EmojiRecord) => applyEmojiSkinTone(record, tone())

  function resetSelection() {
    setRefused(false)
    setActive(0)
    grid.scrollTop = 0
  }

  function chooseCategory(group: number) {
    batch(() => {
      setQuery('')
      setCategory(group)
      resetSelection()
    })
    search.focus({ preventScroll: true })
  }

  function insert(record: EmojiRecord) {
    if (!props.onInsert(glyph(record))) {
      setRefused(true)
      return
    }
    recordEmojiUsage(record.s[0]!)
    props.onClose(true)
  }

  function onKeyDown(event: KeyboardEvent) {
    if (isImeKeyEvent(event))
      return
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      props.onClose(true)
      return
    }
    if (event.target !== search && !grid.contains(event.target as Node))
      return
    if (event.metaKey || event.ctrlKey || event.altKey || event.shiftKey)
      return
    if (event.key === 'Enter') {
      event.preventDefault()
      event.stopPropagation()
      const item = selected()
      if (item)
        insert(item)
      return
    }
    const delta = arrowSteps.get(event.key)
    if (delta === undefined || !records().length)
      return
    event.preventDefault()
    event.stopPropagation()
    const next = Math.min(records().length - 1, Math.max(0, active() + delta))
    setActive(next)
    document.getElementById(cellId(next))?.scrollIntoView?.({ block: 'nearest' })
  }

  onMount(() => {
    dismissActiveTooltip()
    panel.showPopover()
    loadData()
    const position = () => {
      const viewport = readViewportRect()
      panel.style.maxHeight = `${Math.max(0, Math.min(380, viewport.bottom - viewport.top - 16))}px`
      const pos = calcPopoverPosition(props.trigger, panel, { align: 'end', offset: 6 })
      panel.style.left = `${Math.round(Math.min(viewport.right - panel.offsetWidth - 8, Math.max(viewport.left + 8, pos.left)))}px`
      panel.style.top = `${Math.round(pos.top)}px`
    }
    position()
    onCleanup(subscribeVisualViewport(position))
    search.focus({ preventScroll: true })
    const outside = (event: Event) => {
      const target = event.target
      if (target instanceof Node && !panel.contains(target) && !props.trigger.contains(target))
        props.onClose(false)
    }
    const onToggle = (event: ToggleEvent) => {
      if (event.newState === 'closed')
        props.onClose(false)
    }
    panel.addEventListener('toggle', onToggle)
    document.addEventListener('pointerdown', outside, true)
    document.addEventListener('focusin', outside, true)
    onCleanup(() => {
      document.removeEventListener('pointerdown', outside, true)
      document.removeEventListener('focusin', outside, true)
      panel.removeEventListener('toggle', onToggle)
      if (panel.matches(':popover-open'))
        panel.hidePopover()
    })
  })

  return (
    <div
      ref={panel}
      role="dialog"
      aria-label="Insert Emoji"
      popover="manual"
      class={styles.panel}
      data-testid="emoji-picker"
      onKeyDown={onKeyDown}
    >
      <div class={styles.searchBar}>
        <input
          ref={search}
          type="text"
          role="combobox"
          aria-label="Search emoji"
          placeholder="Search emoji…"
          autocomplete="off"
          aria-expanded="true"
          aria-haspopup="grid"
          aria-controls={gridId}
          aria-activedescendant={selected() ? cellId(active()) : undefined}
          class={styles.search}
          value={query()}
          onInput={(event) => {
            setQuery(event.currentTarget.value)
            resetSelection()
          }}
        />
        <Show when={query()}>
          <IconButton
            icon={X}
            size="md"
            title="Clear Search"
            onClick={() => chooseCategory(currentGroup())}
          />
        </Show>
      </div>
      <div class={styles.categories} role="tablist" aria-label="Emoji categories">
        <For each={categories}>
          {tab => (
            <Tooltip text={tab.label} ariaLabel>
              <button
                type="button"
                role="tab"
                aria-selected={!term() && currentGroup() === tab.group}
                aria-controls={gridId}
                class={styles.category}
                onClick={() => chooseCategory(tab.group)}
              >
                <Icon icon={tab.icon} size="md" />
              </button>
            </Tooltip>
          )}
        </For>
      </div>
      <div ref={grid} id={gridId} role="grid" aria-label="Emoji" class={styles.grid}>
        <Index each={rows()}>
          {(row, rowIndex) => (
            <div role="row" class={styles.gridRow}>
              <Index each={row()}>
                {(item, column) => {
                  const index = rowIndex * COLUMNS + column
                  return (
                    <button
                      type="button"
                      role="gridcell"
                      id={cellId(index)}
                      tabIndex={-1}
                      aria-label={item().l}
                      aria-selected={isActive(index)}
                      class={styles.cell}
                      onPointerMove={() => setActive(index)}
                      onFocus={() => setActive(index)}
                      onMouseDown={event => event.preventDefault()}
                      onClick={() => insert(item())}
                    >
                      {glyph(item())}
                    </button>
                  )
                }}
              </Index>
            </div>
          )}
        </Index>
        <Show when={records().length === 0}>
          <div role="status" class={styles.empty}>
            <Show when={failed()} fallback={load.loading() ? 'Loading emoji…' : term() ? 'No matching emoji' : 'No recent emoji'}>
              Could not load emoji.
              <button type="button" class="outline small" onClick={loadData}>Retry</button>
            </Show>
          </div>
        </Show>
      </div>
      <div class={styles.previewBar}>
        <Show when={!refused() && selected()} fallback={<span class={styles.prompt}>{refused() ? 'Cannot insert emoji' : 'Select an emoji'}</span>}>
          {item => (
            <>
              <span class={styles.previewGlyph} aria-hidden="true">{glyph(item())}</span>
              <span class={styles.details}>
                <ClippedText text={item().l} />
                <ClippedText text={`:${item().s[0]}:`} class={styles.shortcode} />
              </span>
            </>
          )}
        </Show>
        <EmojiSkinToneSelector />
      </div>
    </div>
  )
}
