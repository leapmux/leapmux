import type { EmojiRecord } from '~/generated/unicode/emojiData'
import type { CharacterDataset, EmojiDataset } from '~/lib/completion/unicodeLoader'
import type { PopoverAnchorRect } from '~/lib/popoverPosition'
import type { PickerMode } from '~/lib/shortcuts/commands'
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
import { batch, createEffect, createMemo, createSelector, createSignal, createUniqueId, For, Index, on, onCleanup, onMount, Show } from 'solid-js'
import { createGuardedFetch } from '~/hooks/createGuardedFetch'
import { skinTone } from '~/lib/completion/skinTone'
import { describeCharacter, recentCharacters, recordEntityUsage, searchCharacters } from '~/lib/completion/sources/characterSource'
import { applyEmojiSkinTone, recentEmoji, recordEmojiUsage, searchEmoji } from '~/lib/completion/sources/emojiSource'
import { loadCharacterDataset, loadEmojiDataset } from '~/lib/completion/unicodeLoader'
import { isImeKeyEvent } from '~/lib/imeKeyEvent'
import { calcPopoverPosition, readViewportRect } from '~/lib/popoverPosition'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { subscribeVisualViewport } from '~/lib/visualViewport'
import { ClippedText } from './ClippedText'
import * as styles from './EmojiPickerPopover.css'
import { EmojiSkinToneSelector } from './EmojiSkinToneSelector'
import { FilterTabBar } from './FilterTabBar'
import { Icon } from './Icon'
import { IconButton } from './IconButton'
import { dismissActiveTooltip, Tooltip } from './Tooltip'

const COLUMNS = 8
const arrowSteps = new Map([
  ['ArrowRight', 1],
  ['ArrowLeft', -1],
  ['ArrowDown', COLUMNS],
  ['ArrowUp', -COLUMNS],
])
const emojiCategories = [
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

const unicodeCategories = [
  { group: -1, label: 'Recent', icon: Clock, chars: '' },
  { group: 0, label: 'Common', symbol: '★', chars: '·—–…•°©®™§¶✓✕★☆⌘⌥⇧⌃↵⇥⌫±×÷≠≈≤≥∞→←↑↓€£¥¢†‡‰№' },
  { group: 1, label: 'Arrows', symbol: '→', chars: '→←↑↓↔↕⇒⇐⇔⟶⟹↩↪↗↘↙↖↺↻⇑⇓⇕⟵⟷⟸⟺↦⇢⇠↠↞⇄⇆↤↳↴⇥⇤↯↝' },
  { group: 2, label: 'Math', symbol: '∑', chars: '±×÷≠≈≡≤≥∞∑∏√∂∫∈∉⊂∪∩∀∃¬∧∨∅∴∵∇∝∼≅⊆⊇⊃⊕⊗⊥∥∠∓∗⋅∮≪≫−²³' },
  { group: 3, label: 'Greek', symbol: 'Ω', chars: 'αβγδεζηθικλμνξοπρςστυφχψωΑΒΓΔΕΖΗΘΙΚΛΜΝΞΟΠΡΣΤΥΦΧΨΩ' },
  { group: 4, label: 'Punctuation & Quotes', symbol: '“', chars: '“”‘’«»‹›—–…†‡※‰′″·•‣‽¡¿‧§¶‒‑‥⁂、。〈〉「」『』【】' },
  { group: 5, label: 'Currency', symbol: '€', chars: '€£¥₩₹₿¢¤₣₽₺₫₴₦₱₪₡₲₵₭₸₼₾₮₨฿৳₥' },
  { group: 6, label: 'Shapes & Box', symbol: '◆', chars: '─│┌┐└┘├┤┬┴┼═║╔╗╚╝╠╣╦╩╬■□▪▫●○◆◇▲△▼▽◀▶◁▷◉◎◌◐◑◼◻█▓▒░' },
  { group: 7, label: 'Technical & Keys', symbol: '⌘', chars: '⌘⌥⇧⌃⎋⌫⌦⏎↵⇥␣⌨⌚⏳⚙⚠⚡ℹ⇪⏏⌂⌧⌬⌛⎇⎈⎵⏯⏭⏮☐☑☒✔✘⚑' },
] as const

const modes = [{ key: 'emoji', label: 'Emoji' }, { key: 'unicode', label: 'Unicode' }] as const
const maxResults = 120
type Dataset = { mode: 'emoji', data: EmojiDataset } | { mode: 'unicode', data: CharacterDataset }
type Cell = EmojiRecord | ReturnType<typeof describeCharacter>

interface EmojiPickerPopoverProps {
  mode: PickerMode
  onModeChange: (mode: PickerMode) => void
  anchorRect: () => PopoverAnchorRect
  placement: 'above' | 'below'
  onInsert: (text: string) => boolean
  onClose: (restoreFocus: boolean) => void
}

export function EmojiPickerPopover(props: EmojiPickerPopoverProps) {
  const gridId = createUniqueId()
  const emojiMode = () => props.mode === 'emoji'
  const categories = () => emojiMode() ? emojiCategories : unicodeCategories
  const noun = () => emojiMode() ? 'emoji' : 'characters'
  const [query, setQuery] = createSignal('')
  const [category, setCategory] = createSignal<number>()
  const [active, setActive] = createSignal(0)
  const [dataset, setDataset] = createSignal<Dataset>()
  const [failed, setFailed] = createSignal(false)
  const load = createGuardedFetch<PickerMode, Dataset>({
    fetch: async kind => kind === 'emoji'
      ? { mode: kind, data: await loadEmojiDataset() }
      : { mode: kind, data: await loadCharacterDataset() },
    applySuccess: data => setDataset(data),
    onError: () => setFailed(true),
  })
  function loadData() {
    setFailed(false)
    void load.run(props.mode)
  }
  const [refused, setRefused] = createSignal(false)
  let panel!: HTMLDivElement
  let search!: HTMLInputElement
  let grid!: HTMLDivElement

  const recent = createMemo<Cell[]>(() => {
    const current = dataset()
    if (!current)
      return []
    return current.mode === 'emoji'
      ? recentEmoji(current.data)
      : recentCharacters(current.data).map(text => describeCharacter(current.data, text))
  })
  const currentGroup = () => category() ?? (recent().length ? -1 : 0)
  const term = () => emojiMode() ? query().trim().replace(/^:+|:+$/g, '') : query().trim()
  const records = createMemo<Cell[]>(() => {
    const current = dataset()
    if (!current)
      return []
    const group = currentGroup()
    const text = term()
    if (!text && group === -1)
      return recent()
    if (current.mode === 'emoji') {
      if (text)
        return searchEmoji(current.data, text, maxResults).map(hit => hit.record)
      return current.data.records.filter(record => record.g === group && !/^[\u{1F1E6}-\u{1F1FF}]$/u.test(record.e))
    }
    const characters = text
      ? searchCharacters(current.data, text, maxResults)
      : Array.from(unicodeCategories.find(tab => tab.group === group)!.chars)
    return characters.map(char => describeCharacter(current.data, char))
  })
  const rows = createMemo(() => {
    const items = records()
    const result: Cell[][] = []
    for (let start = 0; start < items.length; start += COLUMNS)
      result.push(items.slice(start, start + COLUMNS))
    return result
  })
  const isActive = createSelector(active)
  const tone = createMemo(skinTone)
  const selected = () => records()[active()]
  const cellId = (index: number) => `${gridId}-cell-${index}`
  const label = (item: Cell) => 'e' in item ? item.l : item.label
  const detail = (item: Cell) => 'e' in item ? `:${item.s[0]}:` : item.detail
  const value = (item: Cell) => 'e' in item ? applyEmojiSkinTone(item, tone()) : item.text
  const invisible = (item: Cell) => 'invisible' in item && item.invisible
  const glyph = (item: Cell) => invisible(item) ? '␣' : value(item)

  createEffect(on(() => props.mode, () => {
    setDataset(undefined)
    setCategory(undefined)
    setQuery('')
    resetSelection()
    loadData()
    // FilterTabBar focuses the newly selected tab before returning.
    queueMicrotask(() => search.focus({ preventScroll: true }))
  }, { defer: true }))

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

  function insert(record: Cell) {
    if (!props.onInsert(value(record))) {
      setRefused(true)
      return
    }
    if ('e' in record)
      recordEmojiUsage(record.s[0]!)
    else
      recordEntityUsage(record.usageKey)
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
      const pos = calcPopoverPosition(props.anchorRect(), panel, { placement: props.placement === 'above' ? 'above' : 'auto', offset: 6 })
      panel.style.left = `${Math.round(Math.min(viewport.right - panel.offsetWidth - 8, Math.max(viewport.left + 8, pos.left)))}px`
      panel.style.top = `${Math.round(pos.top)}px`
    }
    position()
    const observer = createRafResizeObserver(position)
    if (panel.parentElement)
      observer?.observe(panel.parentElement)
    onCleanup(() => observer?.disconnect())
    onCleanup(subscribeVisualViewport(position))
    search.focus({ preventScroll: true })
    const outside = (event: Event) => {
      const target = event.target
      if (target instanceof Node && !panel.contains(target))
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
      aria-label={emojiMode() ? 'Insert Emoji' : 'Insert Unicode Character'}
      popover="manual"
      class={styles.panel}
      data-testid="emoji-picker"
      onKeyDown={onKeyDown}
    >
      <FilterTabBar
        tabs={modes}
        active={props.mode}
        onSelect={props.onModeChange}
        ariaLabel="Character type"
        panelId={gridId}
      />
      <div class={styles.searchBar}>
        <input
          ref={search}
          type="text"
          role="combobox"
          aria-label={emojiMode() ? 'Search emoji' : 'Search Unicode characters'}
          placeholder={emojiMode() ? 'Search emoji…' : 'Search names, U+2192 or &middot;…'}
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
      <div class={styles.categories} role="tablist" aria-label={emojiMode() ? 'Emoji categories' : 'Unicode categories'}>
        <For each={categories()}>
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
                {'icon' in tab ? <Icon icon={tab.icon} size="md" /> : tab.symbol}
              </button>
            </Tooltip>
          )}
        </For>
      </div>
      <div ref={grid} id={gridId} role="grid" aria-label={emojiMode() ? 'Emoji' : 'Unicode characters'} class={styles.grid}>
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
                      aria-label={label(item())}
                      aria-selected={isActive(index)}
                      class={emojiMode() ? styles.emojiCell : styles.unicodeCell}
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
            <Show when={failed()} fallback={load.loading() ? `Loading ${noun()}…` : (term() ? 'No matching ' : 'No recent ') + noun()}>
              {`Could not load ${noun()}.`}
              <button type="button" class="outline small" onClick={loadData}>Retry</button>
            </Show>
          </div>
        </Show>
      </div>
      <div class={styles.previewBar}>
        <Show when={!refused() && selected()} fallback={<span class={styles.prompt}>{refused() ? `Cannot insert ${noun()}` : emojiMode() ? 'Select an emoji' : 'Select a character'}</span>}>
          {item => (
            <>
              <span class={styles.previewGlyph} aria-hidden="true">{glyph(item())}</span>
              <span class={styles.details}>
                <ClippedText text={label(item())} />
                <ClippedText text={detail(item())} class={styles.shortcode} />
              </span>
              <Show when={invisible(item())}><span class="badge compact" data-variant="secondary">Invisible</span></Show>
            </>
          )}
        </Show>
        <Show when={emojiMode()}><EmojiSkinToneSelector /></Show>
      </div>
    </div>
  )
}
