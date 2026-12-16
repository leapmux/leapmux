import type { LucideIcon } from 'lucide-solid'
import type { Accessor, Component, JSX } from 'solid-js'
import type { DropdownTriggerProps } from '~/components/common/DropdownMenu'
import type { PopoverAnchor, PopoverPositionOptions } from '~/lib/popoverPosition'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { createEffect, createMemo, createSignal, For, Match, onCleanup, Show, Switch, untrack } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import {
  DropdownMenu,
  DropdownMenuCheckableItem,
  DropdownMenuDivider,
  DropdownMenuEmpty,
  DropdownMenuFooter,
  DropdownMenuHeader,
  DropdownMenuList,
  DropdownMenuSectionHeader,
} from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { RefreshButton } from '~/components/common/RefreshButton'
import { Tooltip } from '~/components/common/Tooltip'
import { pluralize } from '~/lib/plural'
import { menuItemDetail } from '~/styles/shared.css'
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
  /** Extra searchable text matched by the filter input alongside `label` and `detail`. */
  searchText?: string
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

function findNextEnabledIndex(options: readonly SelectMenuOption[], from: number, step: 1 | -1): number {
  const len = options.length
  if (len === 0)
    return -1
  let idx = from + step
  while (idx >= 0 && idx < len) {
    if (!options[idx]!.disabled)
      return idx
    idx += step
  }
  return from >= 0 && from < len && !options[from]!.disabled
    ? from
    : -1
}

export interface SelectMenuPanelProps {
  options: readonly SelectMenuOption[]
  value: string
  onSelect: (value: string) => void
  ariaLabel: string
  loadingLabel?: string
  emptyLabel?: string
  noMatchesLabel?: string
  /** Explicit filter override. Defaults to `options.length > SELECT_MENU_FILTER_THRESHOLD`. */
  filter?: boolean
  filterPlaceholder?: string
  filterAriaLabel?: string
  filterTestId?: string
  /** Prefix for option `data-testid` (`${prefix}-${value}`). Defaults to `loading-menu-option`. */
  optionTestIdPrefix?: string
  /** Optional header title shown when no search input is active. */
  headerTitle?: string
  onRefresh?: () => void
  refreshing?: boolean
  refreshTitle?: string
  refreshTestId?: string
  footer?: JSX.Element | undefined
  disabled?: boolean
  disabledReason?: string
  revealClippedLabel?: boolean
  /** Gate mounting option rows until the popover opens for the first time. */
  rowsMounted?: boolean
  /**
   * Wrap rows in a scrollable `DropdownMenuList` with `role="menu"`.
   * Defaults to true when a header or footer is present (an `as="div"` popover);
   * flat `as="menu"` popovers render rows directly inside `<menu>`.
   */
  wrapList?: boolean
  onEscape?: () => void
  /** Focus the top search input when `resetKey` updates (or on mount if omitted). */
  autoFocus?: boolean
  /** Trigger that resets internal query, re-centers selection highlight, and focuses search. */
  resetKey?: Accessor<unknown>
  /** Controlled filter text (provide both or neither). */
  query?: Accessor<string>
  setQuery?: (value: string) => void
  listClass?: string
}

/**
 * Standalone Warm Precision selection panel: sticky top header (search input
 * and/or title + refresh), scrollable full-bleed radio list with trailing teal
 * checkmark, uppercase overline section headers, and optional footer.
 */
export const SelectMenuPanel: Component<SelectMenuPanelProps> = (props) => {
  const [internalQuery, setInternalQuery] = createSignal('')
  const query = () => (props.query
    ? props.query()
    : internalQuery())
  const setQuery = (value: string) => (props.setQuery ?? setInternalQuery)(value)
  const [highlightedIndex, setHighlightedIndex] = createSignal(0)
  let listRef: HTMLDivElement | undefined
  let inputRef: HTMLInputElement | undefined

  const filtering = () => props.filter ?? props.options.length > SELECT_MENU_FILTER_THRESHOLD
  const showHeader = () => filtering() || Boolean(props.headerTitle) || Boolean(props.onRefresh)
  const wrapList = () => props.wrapList ?? (showHeader() || Boolean(props.footer))
  const isEmpty = () => props.options.length === 0
  const rowsMounted = () => props.rowsMounted ?? true
  const optionPrefix = () => props.optionTestIdPrefix ?? 'loading-menu-option'

  const visible = createMemo(() => {
    const q = query().trim().toLowerCase()
    if (!filtering() || q === '')
      return props.options
    return props.options.filter(o =>
      o.pinned === true
      || o.label.toLowerCase().includes(q)
      || o.value.toLowerCase().includes(q)
      || (o.detail?.text().toLowerCase().includes(q) ?? false)
      || (o.searchText?.toLowerCase().includes(q) ?? false),
    )
  })

  const alwaysDrawn = (option: SelectMenuOption) => option.pinned === true || option.value === props.value

  const drawn = createMemo(() => limitDrawnOptions(
    visible(),
    filtering()
      ? MAX_DRAWN_OPTIONS
      : Number.POSITIVE_INFINITY,
    alwaysDrawn,
  ))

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
      if (props.resetKey !== undefined && !props.resetKey())
        return
      const el = listRef?.querySelectorAll<HTMLElement>('[role="menuitemradio"]')[highlightedIndex()]
      el?.scrollIntoView?.({ block: 'nearest' })
    })
  }

  createEffect(() => {
    const len = drawn().options.length
    setHighlightedIndex(i => (i > len - 1
      ? Math.max(len - 1, 0)
      : i))
  })

  createEffect(() => {
    const key = props.resetKey?.()
    if (focusRafId !== undefined) {
      cancelAnimationFrame(focusRafId)
      focusRafId = undefined
    }
    if (scrollRafId !== undefined) {
      cancelAnimationFrame(scrollRafId)
      scrollRafId = undefined
    }
    untrack(() => {
      if (!props.query)
        setInternalQuery('')
      if (props.resetKey !== undefined && !key)
        return
      const rows = drawn().options
      const selected = rows.findIndex(o => o.value === props.value && !o.disabled)
      const firstEnabled = rows.findIndex(o => !o.disabled)
      const initialIdx = selected >= 0
        ? selected
        : (firstEnabled >= 0
            ? firstEnabled
            : 0)
      setHighlightedIndex(initialIdx)
      if (listRef)
        listRef.scrollTop = 0
      if (selected > 0)
        scrollHighlightedIntoView()
      if (props.autoFocus && filtering()) {
        focusRafId = requestAnimationFrame(() => {
          focusRafId = undefined
          if (props.resetKey !== undefined && !props.resetKey())
            return
          inputRef?.focus()
          inputRef?.select()
        })
      }
    })
  })

  const handleSearchKeyDown = (e: KeyboardEvent) => {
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
        const item = rows[highlightedIndex()]
        if (item && !item.disabled && !props.disabled)
          props.onSelect(item.value)
        break
      }
      case 'Escape':
        if (props.onEscape) {
          e.preventDefault()
          e.stopPropagation()
          props.onEscape()
        }
        break
    }
  }

  const refreshAction = () => (
    <Show when={props.onRefresh}>
      <RefreshButton
        onClick={() => props.onRefresh?.()}
        loading={props.refreshing ?? false}
        title={props.refreshTitle ?? `Refresh ${props.ariaLabel.toLowerCase()}`}
        {...(props.refreshTestId
          ? { 'data-testid': props.refreshTestId }
          : {})}
      />
    </Show>
  )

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
            const detailProps = () => {
              const detail = detailRenderer(option.detail)
              return detail !== undefined
                ? {
                    detail,
                    ...(option.detail?.mono
                      ? { detailMono: true }
                      : {}),
                  }
                : {}
            }
            const rowDisabled = () => Boolean(props.disabled || option.disabled)
            const tip = () => (rowDisabled() && props.disabledReason
              ? props.disabledReason
              : option.tooltip)
            const shouldRevealClipped = () => props.revealClippedLabel !== false && !tip()
            const rowButton = () => (
              <DropdownMenuCheckableItem
                kind="radio"
                label={option.label}
                {...(option.tag !== undefined
                  ? { tag: option.tag }
                  : {})}
                {...(option.leading !== undefined
                  ? {
                      leading: option.leading(),
                    }
                  : {})}
                {...(filtering()
                  ? {
                      highlight: query(),
                    }
                  : {})}
                {...detailProps()}
                checked={option.value === props.value}
                highlighted={filtering() && index() === highlightedIndex()}
                disabled={rowDisabled()}
                revealClippedLabel={shouldRevealClipped()}
                data-testid={`${optionPrefix()}-${option.value}`}
                onMouseEnter={() => {
                  if (filtering())
                    setHighlightedIndex(index())
                }}
                onSelect={() => {
                  if (!rowDisabled())
                    props.onSelect(option.value)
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
                <Show when={tip()} fallback={rowButton()}>
                  {text => <Tooltip text={text()}>{rowButton()}</Tooltip>}
                </Show>
              </>
            )
          }}
        </For>
        <Show when={drawn().hidden > 0}>
          <DropdownMenuEmpty data-testid="loading-menu-more">
            {`${pluralize(drawn().hidden, 'more option')} ${drawn().hidden === 1
              ? 'is'
              : 'are'} not shown. ${query().trim() === ''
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
          {...(filtering()
            ? {
                search: {
                  'value': query(),
                  'placeholder': props.filterPlaceholder ?? 'Filter…',
                  'ariaLabel': props.filterAriaLabel ?? `Filter ${props.ariaLabel}`,
                  'data-testid': props.filterTestId ?? 'loading-menu-filter',
                  'inputRef': (el: HTMLInputElement) => { inputRef = el },
                  'onInput': (val: string) => {
                    setQuery(val)
                    setHighlightedIndex(0)
                  },
                  'onKeyDown': handleSearchKeyDown,
                },
              }
            : {
                title: props.headerTitle ?? props.ariaLabel,
              })}
          actions={refreshAction()}
        />
      </Show>
      <Show when={rowsMounted()}>
        <Show
          when={wrapList()}
          fallback={renderRows()}
        >
          <DropdownMenuList
            role="menu"
            aria-label={props.ariaLabel}
            class={props.listClass
              ? `${styles.list} ${props.listClass}`
              : styles.list}
            listRef={(el) => { listRef = el }}
          >
            {renderRows()}
          </DropdownMenuList>
        </Show>
      </Show>
      <Show when={props.footer}>
        <DropdownMenuFooter>{props.footer}</DropdownMenuFooter>
      </Show>
    </>
  )
}

export interface SelectMenuProps {
  'value': string
  'onChange': (value: string) => void
  'options': readonly SelectMenuOption[]
  'ariaLabel': string
  'loadingLabel'?: string
  'emptyLabel': string
  'noMatchesLabel'?: string
  'disabled'?: boolean
  'disabledReason'?: string
  'ariaInvalid'?: boolean
  'ariaDescribedBy'?: string
  'placeholder'?: string
  'filter'?: boolean
  'filterPlaceholder'?: string
  'filterAriaLabel'?: string
  'filterTestId'?: string
  'optionTestIdPrefix'?: string
  /** Controlled search query (for server-backed search like ArtifactRevisionPicker). */
  'query'?: Accessor<string>
  'setQuery'?: (value: string) => void
  /** Trigger visual style. Defaults to `'field'`. */
  'variant'?: 'field' | 'chip' | 'ghost'
  /** Size for `variant="ghost"` (`'bar'` = 28px Draft Tab, `'compact'` = status bar). */
  'size'?: 'bar' | 'compact'
  /** Optional leading icon on chip/ghost triggers. */
  'icon'?: LucideIcon
  /** Custom label shown on chip/ghost trigger (defaults to resolved option label). */
  'triggerLabel'?: string
  /** Custom rich content rendered inside a chip/ghost trigger before the chevron. */
  'triggerContent'?: () => JSX.Element
  /** Optional tooltip shown on the trigger. */
  'triggerTooltip'?: string
  /** Highlight a chip trigger when a non-default option is active. */
  'customized'?: boolean
  /** Custom trigger render-prop overriding built-in trigger variants. */
  'trigger'?: (props: DropdownTriggerProps) => JSX.Element
  /** Programmatic anchor when no trigger is rendered. */
  'anchorRef'?: Accessor<PopoverAnchor | undefined>
  /** Programmatic open signal when no trigger is rendered. */
  'open'?: Accessor<boolean>
  /** Match popover width to trigger width. Defaults to `true` for `variant="field"`. */
  'matchTriggerWidth'?: boolean
  /** Sticky header title when non-searchable. */
  'headerTitle'?: string
  'onRefresh'?: () => void
  'refreshing'?: boolean
  'refreshTitle'?: string
  'refreshTestId'?: string
  'footer'?: JSX.Element | undefined
  'placement'?: PopoverPositionOptions
  'menuClass'?: string
  'triggerClass'?: string
  'triggerTestId'?: string
  'onOpen'?: () => void
  'onClose'?: () => void
  'data-testid'?: string
}

/**
 * Warm Precision one-of-N selection dropdown for LeapMux: full-bleed rows,
 * trailing teal checkmark on selection, neutral `--muted` hover, uppercase
 * overline group headers, and a sticky top search/refresh header whenever the
 * list is searchable or refreshable.
 */
export const SelectMenu: Component<SelectMenuProps> = (props) => {
  const [everOpened, setEverOpened] = createSignal(false)
  const [openSignal, setOpenSignal] = createSignal(false)
  const [popoverEl, setPopoverEl] = createSignal<HTMLElement>()
  const [internalQuery, setInternalQuery] = createSignal('')
  const query = () => (props.query
    ? props.query()
    : internalQuery())
  const setQuery = (value: string) => (props.setQuery ?? setInternalQuery)(value)

  const testId = createMemo(() => props['data-testid'] ?? 'loading-menu')
  const variant = createMemo(() => props.variant ?? 'field')
  const trigTestId = createMemo(() => props.triggerTestId ?? `${testId()}-trigger`)
  const loading = () => props.loadingLabel !== undefined
  const isEmpty = () => props.options.length === 0
  const matchWidth = createMemo(() => props.matchTriggerWidth ?? (variant() === 'field'))
  const hasPlacement = createMemo(() => props.placement !== undefined)
  const hasAnchorRef = createMemo(() => props.anchorRef !== undefined)
  const hasOpen = createMemo(() => props.open !== undefined)
  const triggerMode = createMemo<'custom' | 'none' | 'builtin'>(() => {
    if (props.trigger)
      return 'custom'
    if (props.anchorRef !== undefined)
      return 'none'
    return 'builtin'
  })

  // For chip triggers with a refresh button, keep the trigger clickable even when
  // empty/loading so the user can still open the popover and click Refresh
  // (e.g. WorkerSelector and ShellSelector).
  const canOpenWhenEmpty = () => variant() === 'chip' && Boolean(props.onRefresh)
  const disabled = () => (props.disabled ?? false) || (!canOpenWhenEmpty() && (loading() || isEmpty()))

  createEffect(() => {
    const popover = popoverEl()
    if (props.disabled && popover?.matches(':popover-open'))
      popover.hidePopover()
  })

  const selected = () => props.options.find(o => o.value === props.value)

  const triggerState = (): { label: string, leading?: () => JSX.Element, detail?: SelectMenuOptionDetail } => {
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
    if (props.value === '')
      return { label: props.placeholder ?? props.emptyLabel }
    return { label: props.value }
  }

  const closePopover = () => {
    const el = popoverEl()
    if (el?.matches(':popover-open'))
      el.hidePopover()
  }

  const handleSelect = (value: string) => {
    if (props.disabled)
      return
    if (!canOpenWhenEmpty() && (loading() || isEmpty()))
      return
    props.onChange(value)
    closePopover()
    if (!props.query)
      setInternalQuery('')
  }

  const renderBuiltInTrigger = (triggerProps: DropdownTriggerProps) => {
    const v = variant()

    if (v === 'chip' || v === 'ghost') {
      const displayLabel = () => props.triggerLabel ?? triggerState().label
      const btn = (
        <button
          {...triggerProps}
          type="button"
          class={[
            v === 'chip'
              ? styles.chipTrigger
              : styles.ghostTrigger,
            props.triggerClass,
          ].filter(Boolean).join(' ')}
          aria-label={props.ariaLabel}
          aria-invalid={props.ariaInvalid ? 'true' : undefined}
          aria-describedby={props.ariaInvalid && props.ariaDescribedBy
            ? props.ariaDescribedBy
            : undefined}
          data-testid={trigTestId()}
          data-value={props.value}
          data-customized={props.customized === undefined
            ? undefined
            : (props.customized ? 'true' : 'false')}
          data-error={props.ariaInvalid ? 'true' : undefined}
          data-size={v === 'ghost'
            ? (props.size ?? 'bar')
            : undefined}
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
                <span class={styles.triggerLabel}>{displayLabel()}</span>
              </>
            )}
          >
            {content => content()()}
          </Show>
          <Icon icon={ChevronDown} size="xs" class={styles.triggerChevron} aria-hidden="true" />
        </button>
      )
      const tip = () => props.triggerTooltip ?? (v === 'chip'
        ? `${props.ariaLabel}: ${displayLabel()}`
        : undefined)
      return (
        <Show when={tip()} fallback={btn}>
          {text => <Tooltip text={text()}>{btn}</Tooltip>}
        </Show>
      )
    }

    return (
      <button
        {...triggerProps}
        type="button"
        class={[styles.fieldTrigger, props.triggerClass].filter(Boolean).join(' ')}
        aria-label={props.ariaLabel}
        aria-invalid={props.ariaInvalid ? 'true' : undefined}
        aria-describedby={props.ariaDescribedBy}
        data-testid={trigTestId()}
        data-value={props.value}
        disabled={disabled()}
      >
        <Show when={triggerState().leading}>
          {leading => <span aria-hidden="true" style={{ display: 'contents' }}>{leading()()}</span>}
        </Show>
        <ClippedText text={props.triggerLabel ?? triggerState().label} class={styles.fieldTriggerLabel} />
        <Show when={triggerState().detail}>
          {detail => <span class={menuItemDetail}>{detailRenderer(detail())?.()}</span>}
        </Show>
        <Icon icon={ChevronDown} size="xs" class={styles.triggerChevron} aria-hidden="true" />
      </button>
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
      {...(hasPlacement()
        ? { placement: props.placement! }
        : {})}
      {...(hasAnchorRef()
        ? { anchorRef: props.anchorRef! }
        : {})}
      {...(hasOpen()
        ? { open: props.open! }
        : {})}
      onBeforeToggle={(opening) => {
        if (opening)
          setEverOpened(true)
      }}
      onToggle={(open) => {
        setOpenSignal(open)
        if (open) {
          props.onOpen?.()
        }
        else {
          if (!props.query)
            setInternalQuery('')
          props.onClose?.()
        }
      }}
      data-testid={testId()}
      {...(triggerMode() === 'none'
        ? {}
        : {
            trigger: (triggerProps: DropdownTriggerProps) =>
              triggerMode() === 'custom'
                ? props.trigger!(triggerProps)
                : renderBuiltInTrigger(triggerProps),
          })}
    >
      <SelectMenuPanel
        options={props.options}
        value={props.value}
        onSelect={handleSelect}
        ariaLabel={props.ariaLabel}
        {...(props.loadingLabel !== undefined
          ? { loadingLabel: props.loadingLabel }
          : {})}
        emptyLabel={props.emptyLabel}
        {...(props.noMatchesLabel !== undefined
          ? { noMatchesLabel: props.noMatchesLabel }
          : {})}
        {...(props.filter !== undefined
          ? { filter: props.filter }
          : {})}
        {...(props.filterPlaceholder !== undefined
          ? { filterPlaceholder: props.filterPlaceholder }
          : {})}
        {...(props.filterAriaLabel !== undefined
          ? { filterAriaLabel: props.filterAriaLabel }
          : {})}
        {...(props.filterTestId !== undefined
          ? { filterTestId: props.filterTestId }
          : {})}
        {...(props.optionTestIdPrefix !== undefined
          ? { optionTestIdPrefix: props.optionTestIdPrefix }
          : {})}
        {...(props.headerTitle !== undefined
          ? { headerTitle: props.headerTitle }
          : {})}
        {...(props.onRefresh !== undefined
          ? { onRefresh: props.onRefresh }
          : {})}
        {...(props.refreshing !== undefined
          ? { refreshing: props.refreshing }
          : {})}
        {...(props.refreshTitle !== undefined
          ? { refreshTitle: props.refreshTitle }
          : {})}
        {...(props.refreshTestId !== undefined
          ? { refreshTestId: props.refreshTestId }
          : {})}
        {...(props.footer !== undefined
          ? { footer: props.footer }
          : {})}
        {...(props.disabled !== undefined
          ? { disabled: props.disabled }
          : {})}
        {...(props.disabledReason !== undefined
          ? { disabledReason: props.disabledReason }
          : {})}
        rowsMounted={everOpened()}
        wrapList
        autoFocus
        resetKey={openSignal}
        onEscape={closePopover}
        query={query}
        setQuery={setQuery}
      />
    </DropdownMenu>
  )
}
