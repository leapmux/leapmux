import type { LucideIcon } from 'lucide-solid'
import type { Accessor, Component, JSX } from 'solid-js'
import type { DropdownTriggerProps } from '~/components/common/DropdownMenu'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import {
  children,
  createEffect,
  createMemo,
  createSelector,
  createSignal,
  createUniqueId,
  For,
  Match,
  onCleanup,
  Show,
  Switch,
  untrack,
  useContext,
} from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import {
  DropdownMenu,
  DropdownMenuCheckableItem,
  DropdownMenuClose,
  DropdownMenuDivider,
  DropdownMenuEmpty,
  DropdownMenuFooter,
  DropdownMenuHeader,
  DropdownMenuList,
  DropdownMenuOpen,
  DropdownMenuSectionHeader,
} from '~/components/common/DropdownMenu'
import { itemDetailMono } from '~/components/common/DropdownMenu.css'
import { Icon } from '~/components/common/Icon'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Tooltip } from '~/components/common/Tooltip'
import { pluralize } from '~/lib/plural'
import { matchesWords, searchWords } from '~/lib/wordSearch'
import { clippedText, menuItemDetail } from '~/styles/shared.css'
import * as styles from './SelectMenu.css'

/**
 * The option count above which a `SelectMenu` automatically shows a top search
 * input. Shared across option groups and pickers (> 7 options = 8+).
 */
export const SELECT_MENU_FILTER_THRESHOLD = 7

/**
 * Maximum non-exempt rows mounted for one filtered query. Exempt rows (pinned
 * escape hatches and the currently selected value) always render.
 */
export const MAX_DRAWN_OPTIONS = 200

/**
 * Right-aligned trailing note on an option row (session age, SSH badge,
 * language ID). Stays visible while the primary label clips with an ellipsis.
 */
export interface SelectMenuOptionDetail {
  /** Plain text read during filtering and rendered when `render` is omitted. */
  text: () => string
  /** Optional custom renderer (e.g. live `RelativeTimeAgo`). */
  render?: () => JSX.Element
  /** Render the trailing note in monospace (e.g. `SSH`, language identifiers). */
  mono?: boolean
}

/** One choice in a `SelectMenu` or `SelectMenuPanel`. */
export interface SelectMenuOption {
  value: string
  label: string
  group?: string
  /** Inline muted monospace tag shown right after the label (e.g. `default`). */
  tag?: string
  /** Decorative leading element (icon, provider mark, color swatch). */
  leading?: () => JSX.Element
  detail?: SelectMenuOptionDetail
  /** Optional hover tooltip explaining this option. */
  tooltip?: string
  disabled?: boolean
  /** Survives any filter query and exceeds `MAX_DRAWN_OPTIONS` (escape hatches). */
  pinned?: boolean
  /** A line stands above the option, without a header as a group has one. */
  dividerBefore?: boolean
  /** Extra searchable text. The filter finds an option when each word of the query is in `label`, `detail`, or this text. */
  searchText?: string
  /** Optional explicit `data-testid` overriding `${optionTestIdPrefix}-${value}`. */
  testId?: string
}

/**
 * Keep every `exempt` option plus the first `limit` non-exempt options in order.
 * Returns the remaining `hidden` count.
 */
export function limitDrawnOptions<T>(
  options: readonly T[],
  limit: number,
  exempt: (option: T) => boolean,
): { options: readonly T[], hidden: number } {
  if (options.length <= limit)
    return { options, hidden: 0 }
  const drawn: T[] = []
  let limited = 0
  for (const option of options) {
    if (exempt(option)) {
      drawn.push(option)
    }
    else if (limited < limit) {
      drawn.push(option)
      limited++
    }
  }
  return { options: drawn, hidden: options.length - drawn.length }
}

function detailRenderer(detail: SelectMenuOptionDetail | undefined): (() => JSX.Element) | undefined {
  if (detail === undefined)
    return undefined
  return () => (detail.render
    ? detail.render()
    : detail.text())
}

function findFirstEnabledIndex(options: readonly SelectMenuOption[]): number {
  return options.findIndex(o => !o.disabled)
}

function findNextEnabledIndex(options: readonly SelectMenuOption[], from: number, step: 1 | -1): number {
  const len = options.length
  if (len === 0)
    return -1
  const start = from >= 0 && from < len
    ? from
    : (step === 1
        ? -1
        : 0)
  for (let offset = 1; offset <= len; offset++) {
    const idx = (((start + step * offset) % len) + len) % len
    if (!options[idx]!.disabled)
      return idx
  }
  return -1
}

function sameOptionList(a: readonly SelectMenuOption[], b: readonly SelectMenuOption[]): boolean {
  if (a === b)
    return true
  if (a.length !== b.length)
    return false
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i])
      return false
  }
  return true
}

export interface SelectMenuPanelProps {
  options: readonly SelectMenuOption[]
  /** An array enables independent checkboxes. The caller toggles the chosen value. */
  value: string | readonly string[]
  onSelect: (value: string) => void
  ariaLabel: string
  loadingLabel?: string | undefined
  emptyLabel?: string | undefined
  noMatchesLabel?: string | undefined
  /** Explicit filter override. Defaults to `options.length > SELECT_MENU_FILTER_THRESHOLD`. */
  filter?: boolean | undefined
  filterPlaceholder?: string | undefined
  filterAriaLabel?: string | undefined
  filterTestId?: string | undefined
  /** Prefix for option `data-testid` (`${prefix}-${value}`). Defaults to `loading-menu-option`. */
  optionTestIdPrefix?: string | undefined
  /** Optional header title shown when no search input is active. */
  headerTitle?: string | undefined
  /** Optional marks around the search input, such as a search icon and the key that closes the panel. */
  headerLeading?: JSX.Element | undefined
  headerTrailing?: JSX.Element | undefined
  onRefresh?: (() => void) | undefined
  refreshing?: boolean | undefined
  refreshTitle?: string | undefined
  refreshTestId?: string | undefined
  footer?: JSX.Element | undefined
  disabled?: boolean | undefined
  disabledReason?: string | undefined
  revealClippedLabel?: boolean | undefined
  /** Defer mounting option rows until the popover opens for the first time. */
  rowsMounted?: boolean | undefined
  onEscape?: (() => void) | undefined
  /** Focus the top search input when the panel opens or `resetKey` updates. */
  autoFocus?: boolean | undefined
  /** Get the top search input. A dialog needs it to focus the input in the frame that opens it. */
  filterRef?: ((el: HTMLInputElement) => void) | undefined
  /** Explicit open state for panels mounted outside `DropdownMenu`. */
  open?: Accessor<boolean> | undefined
  /** Trigger that resets internal query, re-centers selection highlight, and focuses search. */
  resetKey?: Accessor<unknown> | undefined
  /**
   * Which options the highlight can start on while the filter is empty. The arrow keys and the
   * pointer reach every option. Without such an option nothing is highlighted, and Enter does
   * nothing. The highlight can start on every option by default.
   */
  canStartOn?: ((option: SelectMenuOption) => boolean) | undefined
  /** Controlled filter text (provide both or neither). */
  query?: Accessor<string> | undefined
  setQuery?: ((value: string) => void) | undefined
  /** Optional text to highlight inside matching rows (defaults to trimmed `query`). */
  highlightQuery?: Accessor<string> | undefined
  /**
   * Optional relevance ranker used when filtering is active and query is non-empty.
   * Return a numeric score (higher ranks earlier within each group) or `null` to exclude.
   */
  rank?: ((option: SelectMenuOption, query: string) => number | null) | undefined
  /** Optional secondary action invoked on `Mod+Enter` for the highlighted enabled option. */
  onSecondaryAction?: ((value: string) => void) | undefined
  /** Notifies host when the highlighted option changes (e.g., footer preview card). */
  onHighlightChange?: ((option: SelectMenuOption | undefined) => void) | undefined
  /** Optional content rendered between the sticky search header and the scrollable list. */
  headerExtra?: JSX.Element | undefined
}

/**
 * Standalone Warm Precision selection panel: sticky top header (search input
 * and/or title + refresh), scrollable full-bleed radio list with trailing teal
 * checkmark, uppercase overline section headers, and optional footer.
 */
export const SelectMenuPanel: Component<SelectMenuPanelProps> = (props) => {
  const menuOpen = useContext(DropdownMenuOpen)
  const menuClose = useContext(DropdownMenuClose)
  const listId = createUniqueId()
  const [internalQuery, setInternalQuery] = createSignal('')
  const query = () => (props.query
    ? props.query()
    : internalQuery())
  const setQuery = (value: string) => (props.setQuery ?? setInternalQuery)(value)
  const [highlightedIndex, setHighlightedIndex] = createSignal(-1)
  const [latchedListHeight, setLatchedListHeight] = createSignal<number | undefined>(undefined)
  let listRef: HTMLDivElement | undefined
  let inputRef: HTMLInputElement | undefined

  const openAccessor = () => props.open ?? menuOpen
  const isPanelOpen = () => openAccessor()?.() ?? true
  const filtering = () => props.filter ?? props.options.length > SELECT_MENU_FILTER_THRESHOLD
  const showHeader = () => filtering() || Boolean(props.headerTitle) || Boolean(props.onRefresh)
  const isEmpty = () => props.options.length === 0
  const rowsMounted = () => props.rowsMounted ?? true
  const optionPrefix = () => props.optionTestIdPrefix ?? 'loading-menu-option'
  const moreTestId = () => (optionPrefix() === 'loading-menu-option'
    ? 'loading-menu-more'
    : `${optionPrefix()}-more`)
  const resolvedFooter = children(() => props.footer)

  const trimmedQuery = createMemo(() => query().trim())

  const visible = createMemo<readonly SelectMenuOption[]>((prev) => {
    if (!rowsMounted())
      return prev ?? []
    if (!filtering())
      return props.options
    if (props.rank) {
      const q = trimmedQuery()
      if (q === '')
        return props.options
      const rankFn = props.rank
      // Group matching items by section while preserving first-seen section order,
      // then sort within each section by relevance score descending.
      const groups: { key: string | undefined, items: { option: SelectMenuOption, score: number, idx: number }[] }[] = []
      const groupMap = new Map<string | undefined, { option: SelectMenuOption, score: number, idx: number }[]>()
      for (let i = 0; i < props.options.length; i++) {
        const option = props.options[i]!
        const score = option.pinned === true ? Number.POSITIVE_INFINITY : rankFn(option, q)
        if (score === null)
          continue
        let bucket = groupMap.get(option.group)
        if (!bucket) {
          bucket = []
          groupMap.set(option.group, bucket)
          groups.push({ key: option.group, items: bucket })
        }
        bucket.push({ option, score, idx: i })
      }
      const out: SelectMenuOption[] = []
      for (const group of groups) {
        group.items.sort((a, b) => (b.score - a.score) || (a.idx - b.idx))
        for (const entry of group.items)
          out.push(entry.option)
      }
      return out
    }
    const words = searchWords(query())
    if (words.length === 0)
      return props.options
    return props.options.filter(o => o.pinned === true || matchesWords(words, o.label, o.detail?.text(), o.searchText))
  })

  const isSelected = createSelector<string | readonly string[], string>(
    () => props.value,
    (key, value) => typeof value === 'string' ? value === key : value.includes(key),
  )
  const alwaysDrawn = (option: SelectMenuOption) => option.pinned === true || isSelected(option.value)

  const drawn = createMemo<{ options: readonly SelectMenuOption[], hidden: number }>(
    () => {
      if (!rowsMounted())
        return { options: [], hidden: 0 }
      return limitDrawnOptions(
        visible(),
        filtering()
          ? MAX_DRAWN_OPTIONS
          : Number.POSITIVE_INFINITY,
        alwaysDrawn,
      )
    },
    { options: [], hidden: 0 },
    {
      equals: (a, b) => a.hidden === b.hidden && sameOptionList(a.options, b.options),
    },
  )

  const isHighlighted = createSelector<number>(highlightedIndex)

  const rowDomId = (index: number) => `${listId}-opt-${index}`
  const activeDescendantId = () => {
    if (!filtering())
      return undefined
    const idx = highlightedIndex()
    const row = drawn().options[idx]
    return row && !row.disabled && !props.disabled
      ? rowDomId(idx)
      : undefined
  }

  let focusRafId: number | undefined
  let scrollRafId: number | undefined
  onCleanup(() => {
    if (focusRafId !== undefined)
      cancelAnimationFrame(focusRafId)
    if (scrollRafId !== undefined)
      cancelAnimationFrame(scrollRafId)
  })

  const scrollHighlightedIntoView = () => {
    if (scrollRafId !== undefined)
      cancelAnimationFrame(scrollRafId)
    scrollRafId = requestAnimationFrame(() => {
      scrollRafId = undefined
      if (!isPanelOpen())
        return
      const idx = highlightedIndex()
      if (idx < 0)
        return
      const el = document.getElementById(rowDomId(idx))
      if (el && listRef?.contains(el))
        el.scrollIntoView?.({ block: 'nearest' })
    })
  }

  /** Where the highlight starts when no option of the present list has it. */
  const startIndex = (rows: readonly SelectMenuOption[]): number => {
    const { canStartOn } = props
    return canStartOn && trimmedQuery() === ''
      ? rows.findIndex(option => !option.disabled && canStartOn(option))
      : findFirstEnabledIndex(rows)
  }

  createEffect(() => {
    if (!rowsMounted())
      return
    const rows = drawn().options
    const len = rows.length
    setHighlightedIndex((current) => {
      if (len === 0)
        return -1
      if (current < 0)
        return untrack(() => startIndex(rows))
      if (current >= 0 && current < len && !rows[current]!.disabled)
        return current
      const clamped = Math.min(Math.max(current, 0), len - 1)
      for (let i = clamped; i >= 0; i--) {
        if (!rows[i]!.disabled)
          return i
      }
      return findFirstEnabledIndex(rows)
    })
  })

  createEffect(() => {
    if (!props.onHighlightChange)
      return
    const idx = highlightedIndex()
    const row = idx >= 0 ? drawn().options[idx] : undefined
    props.onHighlightChange(row)
  })

  let wasOpen = false
  let needsResetOnOpen = false
  let prevResetKey: unknown
  let hasPrevResetKey = false
  createEffect(() => {
    const open = openAccessor()?.()
    const hasResetKey = props.resetKey !== undefined
    const resetKeyVal = props.resetKey?.()
    const resetKeyChanged = hasResetKey && hasPrevResetKey && !Object.is(resetKeyVal, prevResetKey)
    if (hasResetKey) {
      prevResetKey = resetKeyVal
      hasPrevResetKey = true
    }
    if (focusRafId !== undefined) {
      cancelAnimationFrame(focusRafId)
      focusRafId = undefined
    }
    if (scrollRafId !== undefined) {
      cancelAnimationFrame(scrollRafId)
      scrollRafId = undefined
    }
    if (open === false) {
      if (wasOpen)
        needsResetOnOpen = true
      wasOpen = false
      setLatchedListHeight(undefined)
      return
    }
    wasOpen = true
    untrack(() => {
      if (needsResetOnOpen || resetKeyChanged) {
        setLatchedListHeight(undefined)
        if (!props.query)
          setInternalQuery('')
        needsResetOnOpen = false
      }
      const rows = drawn().options
      const selected = rows.findIndex(o => isSelected(o.value) && !o.disabled)
      const initialIdx = selected >= 0
        ? selected
        : startIndex(rows)
      setHighlightedIndex(initialIdx)
      if (listRef)
        listRef.scrollTop = 0
      if (selected > 0)
        scrollHighlightedIntoView()
      if (props.autoFocus && filtering()) {
        focusRafId = requestAnimationFrame(() => {
          focusRafId = undefined
          if (!isPanelOpen())
            return
          inputRef?.focus()
          inputRef?.select()
        })
      }
    })
  })

  createEffect(() => {
    if (trimmedQuery() === '')
      setLatchedListHeight(undefined)
  })

  const handleSearchKeyDown = (e: KeyboardEvent) => {
    // Ignore keys once the enclosing popover is closed: during Oat's 250ms
    // `display allow-discrete` transition, focus can remain on the search input
    // inside a closed nested submenu, so swallowing Escape would block the
    // still-open parent menu and Enter could select on a closed menu.
    const hostPopover = (e.currentTarget as HTMLElement | null)?.closest<HTMLElement>('[popover]')
    if ((hostPopover && !hostPopover.matches(':popover-open')) || !isPanelOpen())
      return
    const rows = drawn().options
    switch (e.key) {
      case 'ArrowDown': {
        e.preventDefault()
        e.stopPropagation()
        const next = findNextEnabledIndex(rows, highlightedIndex(), 1)
        if (next >= 0) {
          setHighlightedIndex(next)
          scrollHighlightedIntoView()
        }
        break
      }
      case 'ArrowUp': {
        e.preventDefault()
        e.stopPropagation()
        const prev = findNextEnabledIndex(rows, highlightedIndex(), -1)
        if (prev >= 0) {
          setHighlightedIndex(prev)
          scrollHighlightedIntoView()
        }
        break
      }
      case 'Enter': {
        e.preventDefault()
        e.stopPropagation()
        if (props.loadingLabel !== undefined || props.disabled)
          return
        const item = rows[highlightedIndex()]
        if (item && !item.disabled) {
          if ((e.metaKey || e.ctrlKey) && props.onSecondaryAction) {
            props.onSecondaryAction(item.value)
          }
          else {
            props.onSelect(item.value)
          }
          if (!props.query)
            setInternalQuery('')
        }
        break
      }
      case 'Escape': {
        const dismiss = props.onEscape ?? menuClose
        if (dismiss) {
          e.preventDefault()
          e.stopPropagation()
          dismiss()
        }
        break
      }
    }
  }

  const refreshAction = () => (
    <Show when={props.onRefresh}>
      <RefreshButton
        onClick={() => props.onRefresh?.()}
        loading={props.refreshing ?? false}
        title={props.refreshTitle ?? `Refresh ${props.ariaLabel.toLowerCase()}`}
        data-testid={props.refreshTestId}
      />
    </Show>
  )

  const searchConfig = createMemo(() => {
    if (!filtering())
      return undefined
    return {
      'value': query,
      'role': 'combobox' as const,
      'aria-controls': listId,
      'aria-activedescendant': activeDescendantId,
      'aria-autocomplete': 'list' as const,
      'aria-expanded': isPanelOpen(),
      'placeholder': props.filterPlaceholder ?? 'Filter…',
      'ariaLabel': props.filterAriaLabel ?? `Filter ${props.ariaLabel}`,
      'data-testid': props.filterTestId ?? 'loading-menu-filter',
      'inputRef': (el: HTMLInputElement) => {
        inputRef = el
        props.filterRef?.(el)
      },
      'onInput': (val: string) => {
        if (latchedListHeight() === undefined && val.trim() !== '' && listRef) {
          const openHeight = listRef.offsetHeight
          if (openHeight > 0)
            setLatchedListHeight(openHeight)
        }
        else if (val.trim() === '') {
          setLatchedListHeight(undefined)
        }
        setQuery(val)
        setHighlightedIndex(startIndex(drawn().options))
      },
      'onKeyDown': handleSearchKeyDown,
    }
  })

  const renderRows = () => (
    <Switch>
      <Match when={props.loadingLabel !== undefined}>
        <DropdownMenuEmpty>{props.loadingLabel}</DropdownMenuEmpty>
      </Match>
      <Match when={isEmpty()}>
        <DropdownMenuEmpty>{props.emptyLabel ?? 'No options'}</DropdownMenuEmpty>
      </Match>
      <Match when={visible().length === 0}>
        <DropdownMenuEmpty>{props.noMatchesLabel ?? 'No matches'}</DropdownMenuEmpty>
      </Match>
      <Match when={visible().length > 0}>
        <For each={drawn().options}>
          {(option, index) => {
            const detail = detailRenderer(option.detail)
            const detailMono = option.detail?.mono
            const rowDisabled = () => Boolean(props.disabled || option.disabled)
            const tip = () => (rowDisabled()
              ? (props.disabledReason || option.tooltip)
              : option.tooltip)
            const shouldRevealClipped = () => props.revealClippedLabel !== false && !tip()
            const rowButton = () => (
              <DropdownMenuCheckableItem
                kind={typeof props.value === 'string' ? 'radio' : 'checkbox'}
                id={rowDomId(index())}
                label={option.label}
                tag={option.tag}
                leading={option.leading?.()}
                highlight={filtering()
                  ? (props.highlightQuery?.() ?? trimmedQuery())
                  : undefined}
                detail={detail}
                detailMono={detailMono}
                checked={isSelected(option.value)}
                highlighted={filtering() && !rowDisabled() && isHighlighted(index())}
                disabled={rowDisabled()}
                revealClippedLabel={shouldRevealClipped()}
                data-testid={option.testId ?? `${optionPrefix()}-${option.value}`}
                // Not `mouseenter`, which comes also when the list appears or changes below a pointer that rests.
                onMouseMove={() => {
                  if (filtering() && !rowDisabled())
                    setHighlightedIndex(index())
                }}
                onFocus={() => {
                  if (filtering() && !rowDisabled())
                    setHighlightedIndex(index())
                }}
                onSelect={() => {
                  if (!rowDisabled()) {
                    props.onSelect(option.value)
                    if (!props.query)
                      setInternalQuery('')
                  }
                }}
              />
            )
            return (
              <>
                <Show when={option.group && option.group !== drawn().options[index() - 1]?.group}>
                  <Show when={index() > 0}>
                    <DropdownMenuDivider />
                  </Show>
                  <DropdownMenuSectionHeader>{option.group}</DropdownMenuSectionHeader>
                </Show>
                <Show when={option.dividerBefore && index() > 0}>
                  <DropdownMenuDivider />
                </Show>
                <Show when={tip()} fallback={rowButton()}>
                  {text => <Tooltip text={text()}>{rowButton()}</Tooltip>}
                </Show>
              </>
            )
          }}
        </For>
        <Show when={drawn().hidden > 0}>
          <DropdownMenuEmpty data-testid={moreTestId()}>
            {`${pluralize(drawn().hidden, 'more option')} ${drawn().hidden === 1
              ? 'is'
              : 'are'} not shown. ${trimmedQuery() === ''
              ? 'Type to filter the list.'
              : 'Type more to narrow the list.'}`}
          </DropdownMenuEmpty>
        </Show>
      </Match>
    </Switch>
  )

  return (
    <>
      <Show when={showHeader()}>
        <DropdownMenuHeader
          search={searchConfig()}
          title={filtering()
            ? undefined
            : (props.headerTitle ?? props.ariaLabel)}
          leading={props.headerLeading}
          actions={(
            <>
              {refreshAction()}
              {props.headerTrailing}
            </>
          )}
        />
      </Show>
      {props.headerExtra}
      <Show when={rowsMounted()}>
        <DropdownMenuList
          id={listId}
          role="menu"
          aria-label={props.ariaLabel}
          class={styles.list}
          style={latchedListHeight() !== undefined
            ? { height: `${latchedListHeight()}px` }
            : undefined}
          listRef={(el) => { listRef = el }}
        >
          {renderRows()}
        </DropdownMenuList>
      </Show>
      <Show when={resolvedFooter()}>
        {node => <DropdownMenuFooter>{node()}</DropdownMenuFooter>}
      </Show>
    </>
  )
}

type SharedPanelProps = Omit<
  SelectMenuPanelProps,
  'onSelect' | 'emptyLabel' | 'rowsMounted' | 'onEscape' | 'autoFocus' | 'open' | 'resetKey'
>

interface SelectMenuBaseProps extends SharedPanelProps {
  'onChange': (value: string) => void
  'emptyLabel': string
  /** Trigger visual style. Defaults to `'field'`. */
  'variant'?: 'field' | 'chip' | undefined
  /** Match popover width to trigger width. Defaults to `true` for `variant="field"`. */
  'matchTriggerWidth'?: boolean | undefined
  'menuClass'?: string | undefined
  'onOpen'?: (() => void) | undefined
  'onClose'?: (() => void) | undefined
  'data-testid'?: string | undefined
}

export interface SelectMenuBuiltInTriggerProps extends SelectMenuBaseProps {
  trigger?: undefined
  ariaInvalid?: boolean | undefined
  ariaDescribedBy?: string | undefined
  placeholder?: string | undefined
  /** Optional leading icon on chip triggers. */
  icon?: LucideIcon | undefined
  /** Custom label shown on built-in field or chip trigger (defaults to resolved option label). */
  triggerLabel?: string | undefined
  /** Custom rich content rendered inside a chip trigger before the chevron. */
  triggerContent?: (() => JSX.Element) | undefined
  /** Optional tooltip shown on the trigger. */
  triggerTooltip?: string | undefined
  /** Highlight a chip trigger when a non-default option is active. */
  customized?: boolean | undefined
  triggerClass?: string | undefined
  triggerTestId?: string | undefined
}

export interface SelectMenuCustomTriggerProps extends SelectMenuBaseProps {
  /** Custom trigger render-prop overriding built-in trigger variants. */
  trigger: (props: DropdownTriggerProps) => JSX.Element
  ariaInvalid?: undefined
  ariaDescribedBy?: undefined
  placeholder?: undefined
  icon?: undefined
  triggerLabel?: undefined
  triggerContent?: undefined
  triggerTooltip?: undefined
  customized?: undefined
  triggerClass?: undefined
  triggerTestId?: undefined
}

export type SelectMenuProps = SelectMenuBuiltInTriggerProps | SelectMenuCustomTriggerProps

/**
 * Warm Precision selection dropdown with radio or checkbox rows,
 * trailing teal checkmark on selection, neutral `--muted` hover, uppercase
 * overline group headers, and a sticky top search/refresh header whenever the
 * list is searchable or refreshable.
 */
export const SelectMenu: Component<SelectMenuProps> = (props) => {
  const [everOpened, setEverOpened] = createSignal(false)
  const [openSignal, setOpenSignal] = createSignal(false)
  const [popoverEl, setPopoverEl] = createSignal<HTMLElement>()

  const testId = createMemo(() => props['data-testid'] ?? 'loading-menu')
  const variant = createMemo(() => props.variant ?? 'field')
  const trigTestId = createMemo(() => props.triggerTestId ?? `${testId()}-trigger`)
  const loading = () => props.loadingLabel !== undefined
  const isEmpty = () => props.options.length === 0
  const matchWidth = createMemo(() => props.matchTriggerWidth ?? (variant() === 'field'))
  const hasCustomTrigger = createMemo(() => props.trigger !== undefined)

  // Keep refreshable triggers clickable even when empty/loading so the user
  // can still open the popover and click Refresh (e.g. WorkerSelector, ShellSelector).
  const canOpenWhenEmpty = () => Boolean(props.onRefresh)
  const disabled = () => (props.disabled ?? false) || (!canOpenWhenEmpty() && (loading() || isEmpty()))

  createEffect(() => {
    const popover = popoverEl()
    openSignal()
    if (props.disabled && popover?.matches(':popover-open'))
      popover.hidePopover()
  })

  const firstValue = () => typeof props.value === 'string' ? props.value : props.value[0] ?? ''
  const selected = createMemo(() => props.options.find(o => o.value === firstValue()))

  const triggerState = createMemo<{ label: string, leading?: () => JSX.Element, detail?: SelectMenuOptionDetail }>(() => {
    const loadingLabel = props.loadingLabel
    if (loadingLabel !== undefined)
      return { label: loadingLabel }
    if (isEmpty())
      return { label: props.emptyLabel }
    const match = selected()
    if (match) {
      return {
        label: match.label,
        ...(match.leading !== undefined
          ? { leading: match.leading }
          : {}),
        ...(match.detail !== undefined
          ? { detail: match.detail }
          : {}),
      }
    }
    if (firstValue() === '')
      return { label: props.placeholder ?? props.emptyLabel }
    return { label: firstValue() }
  })

  const closePopover = () => {
    const el = popoverEl()
    if (el?.matches(':popover-open'))
      el.hidePopover()
  }

  const handleSelect = (value: string) => {
    if (props.disabled || loading() || isEmpty())
      return
    props.onChange(value)
    if (typeof props.value === 'string')
      closePopover()
  }

  const renderBuiltInTrigger = (triggerProps: DropdownTriggerProps) => {
    const v = variant()

    if (v === 'chip') {
      const displayLabel = () => props.triggerLabel ?? triggerState().label
      const renderChipBtn = () => (
        <button
          {...triggerProps}
          type="button"
          class={[styles.chipTrigger, props.triggerClass].filter(Boolean).join(' ')}
          aria-label={props.ariaLabel}
          aria-invalid={props.ariaInvalid ? 'true' : undefined}
          aria-describedby={props.ariaDescribedBy}
          data-testid={trigTestId()}
          data-value={firstValue()}
          data-customized={props.customized === undefined
            ? undefined
            : (props.customized ? 'true' : 'false')}
          data-error={props.ariaInvalid ? 'true' : undefined}
          disabled={disabled()}
        >
          <Show
            when={props.triggerContent}
            fallback={(
              <>
                <Show when={props.icon}>
                  {icon => <Icon icon={icon()} size="xs" class={styles.triggerIcon} />}
                </Show>
                <Show when={!props.icon && triggerState().leading}>
                  {leading => <span aria-hidden="true" style={{ display: 'contents' }}>{leading()()}</span>}
                </Show>
                <span class={clippedText}>{displayLabel()}</span>
              </>
            )}
          >
            {content => content()()}
          </Show>
          <Icon icon={ChevronDown} size="xs" class={styles.triggerChevron} aria-hidden="true" />
        </button>
      )
      const tip = () => (props.disabled && props.disabledReason
        ? props.disabledReason
        : (props.triggerTooltip ?? `${props.ariaLabel}: ${displayLabel()}`))
      return <Tooltip text={tip()}>{renderChipBtn()}</Tooltip>
    }

    const renderFieldBtn = () => (
      <button
        {...triggerProps}
        type="button"
        class={[styles.fieldTrigger, props.triggerClass].filter(Boolean).join(' ')}
        aria-label={props.ariaLabel}
        aria-invalid={props.ariaInvalid ? 'true' : undefined}
        aria-describedby={props.ariaDescribedBy}
        data-testid={trigTestId()}
        data-value={firstValue()}
        disabled={disabled()}
      >
        <Show when={triggerState().leading}>
          {leading => <span aria-hidden="true" style={{ display: 'contents' }}>{leading()()}</span>}
        </Show>
        <ClippedText text={props.triggerLabel ?? triggerState().label} class={styles.fieldTriggerLabel} />
        <Show when={triggerState().detail}>
          {detail => (
            <span class={detail().mono
              ? itemDetailMono
              : menuItemDetail}
            >
              {detailRenderer(detail())?.()}
            </span>
          )}
        </Show>
        <Icon icon={ChevronDown} size="xs" class={styles.triggerChevron} aria-hidden="true" />
      </button>
    )
    const fieldTip = () => (props.disabled && props.disabledReason
      ? props.disabledReason
      : props.triggerTooltip)
    return (
      <Show when={fieldTip()} fallback={renderFieldBtn()}>
        {text => <Tooltip text={text()}>{renderFieldBtn()}</Tooltip>}
      </Show>
    )
  }

  const popoverClassName = () => [
    matchWidth()
      ? undefined
      : styles.menu,
    props.menuClass,
  ].filter(Boolean).join(' ')

  return (
    <DropdownMenu
      aria-label={props.ariaLabel}
      as="div"
      structured
      matchTriggerWidth={matchWidth()}
      popoverRef={setPopoverEl}
      class={popoverClassName()}
      onBeforeToggle={(opening) => {
        if (opening)
          setEverOpened(true)
      }}
      onToggle={(open) => {
        setOpenSignal(open)
        if (open) {
          if (props.disabled) {
            closePopover()
            return
          }
          props.onOpen?.()
        }
        else {
          props.onClose?.()
        }
      }}
      data-testid={testId()}
      trigger={(triggerProps: DropdownTriggerProps) =>
        hasCustomTrigger()
          ? props.trigger!(triggerProps)
          : renderBuiltInTrigger(triggerProps)}
    >
      <SelectMenuPanel
        options={props.options}
        value={props.value}
        onSelect={handleSelect}
        ariaLabel={props.ariaLabel}
        loadingLabel={props.loadingLabel}
        emptyLabel={props.emptyLabel}
        noMatchesLabel={props.noMatchesLabel}
        filter={props.filter}
        filterPlaceholder={props.filterPlaceholder}
        filterAriaLabel={props.filterAriaLabel}
        filterTestId={props.filterTestId}
        optionTestIdPrefix={props.optionTestIdPrefix}
        headerTitle={props.headerTitle}
        onRefresh={props.onRefresh}
        refreshing={props.refreshing}
        refreshTitle={props.refreshTitle}
        refreshTestId={props.refreshTestId}
        footer={props.footer}
        disabled={props.disabled}
        disabledReason={props.disabledReason}
        rowsMounted={everOpened()}
        autoFocus
        open={openSignal}
        query={props.query}
        setQuery={props.setQuery}
      />
    </DropdownMenu>
  )
}
