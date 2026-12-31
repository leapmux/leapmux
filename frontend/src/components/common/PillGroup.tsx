import type { LucideIcon } from 'lucide-solid'
import type { Component } from 'solid-js'
import type { PillOptions, PillOptionSpec } from './pillOptions'
import { createEffect, createMemo, createSignal, createUniqueId, For, onCleanup, onMount, Show } from 'solid-js'
import { createKeyedElementRefs } from '~/lib/keyedElementRefs'
import { createRafResizeObserver } from '~/lib/resizeObserver'
import { nextRovingValue } from '~/lib/rovingFocus'
import { sameValueZero, shallowEqualMapKeyArrays } from '~/lib/shallowEqual'
import { srOnly } from '~/styles/shared.css'
import { Icon } from './Icon'
import * as styles from './PillGroup.css'
import { PILL_OPTION_LIMIT } from './pillOptions'
import { Tooltip } from './Tooltip'

/** The icon size an option draws at. One line of `--text-8` is 18px tall. */
const OPTION_ICON_SIZE = 'xs'

type PillOptionState
  = | { kind: 'enabled' }
    | { kind: 'option-refused', reason: string }
    | { kind: 'group-refused' }

const ENABLED: PillOptionState = { kind: 'enabled' }
const GROUP_REFUSED: PillOptionState = { kind: 'group-refused' }

interface SelectionMetrics {
  left: number
  right: number
}

function isIconOnlyPill(icon: LucideIcon | undefined, showLabel: boolean | undefined): boolean {
  return icon !== undefined && showLabel !== true
}

/** The content shared by a radio and its selection-overlay copy. */
const PillOptionContent: Component<{ label: string, icon?: LucideIcon | undefined, showLabel?: boolean | undefined }> = props => (
  <Show when={props.icon} fallback={props.label}>
    {icon => (
      <>
        <Icon icon={icon()} size={OPTION_ICON_SIZE} />
        <Show when={props.showLabel}>{props.label}</Show>
      </>
    )}
  </Show>
)

/** One radio in the group. */
function PillOption(props: {
  selected: boolean
  selectionOverlayReady: boolean
  selectionSettled: boolean
  tabStop: boolean
  state: PillOptionState
  separated: boolean
  small: boolean
  xs: boolean
  label: string
  icon?: LucideIcon | undefined
  showLabel?: boolean | undefined
  onClick: () => void
  onFocus: () => void
  ref: (element: HTMLButtonElement) => void
}) {
  const optionRefused = () => props.state.kind === 'option-refused'
  const groupRefused = () => props.state.kind === 'group-refused'
  const iconOnly = () => isIconOnlyPill(props.icon, props.showLabel)
  /**
   * What the tooltip says: the reason this option refuses selection, else the
   * option's own name.
   */
  const tooltipText = () => (props.state.kind === 'option-refused'
    ? props.state.reason
    : props.label)
  /**
   * Show the tooltip on every hover for an icon-only option or a refused option.
   * Their labels or refusal reasons are not otherwise visible.
   * A labeled option shows the tooltip only when the group clips it.
   * The group uses overflow:hidden, so a narrow row can hide its last labels.
   * Those labels can include the host or command that distinguishes an option.
   */
  const tooltipShowWhen = (): 'always' | 'clipped' =>
    (props.state.kind === 'option-refused' || iconOnly()
      ? 'always'
      : 'clipped')
  /**
   * Pass an icon-only option's label as its accessible name.
   * Keep that name when the tooltip also reports a refusal reason.
   * Tooltip exposes the different refusal text as a description.
   *
   * A labeled option uses its visible text as its accessible name.
   * Do not repeat it through aria-label.
   * A repeated aria-label creates another by-label match, which can collide with a form field such as Password.
   */
  const tooltipName = () => (iconOnly()
    ? props.label
    : undefined)
  const pill = () => (
    <button
      type="button"
      class={styles.pillOption}
      classList={{
        [styles.pillOptionActive]: props.selected && !props.selectionOverlayReady,
        [styles.pillOptionSelectedTarget]: props.selected
          && props.selectionOverlayReady
          && props.selectionSettled,
        [styles.pillOptionDimmed]: optionRefused() && !props.selected,
        [styles.pillOptionSeparated]: props.separated,
        [styles.pillOptionSmall]: props.small && !props.xs,
        [styles.pillOptionSmallIcon]: props.small && !props.xs && iconOnly(),
        [styles.pillOptionXs]: props.xs,
        [styles.pillOptionXsIcon]: props.xs && iconOnly(),
        [styles.pillOptionUnavailable]: optionRefused(),
      }}
      role="radio"
      aria-checked={props.selected}
      aria-disabled={optionRefused()
        ? 'true'
        : undefined}
      disabled={groupRefused()}
      tabIndex={props.tabStop && !groupRefused()
        ? 0
        : -1}
      ref={props.ref}
      onClick={props.onClick}
      onFocus={props.onFocus}
    >
      <PillOptionContent
        label={props.label}
        icon={props.icon}
        showLabel={props.showLabel}
      />
    </button>
  )

  return (
    <Show when={tooltipText()} fallback={pill()}>
      {/* `''` for the absent name: `Tooltip` decides by truthiness, so an empty
          label is the same "no name" as no key while the read stays reactive. */}
      {text => <Tooltip text={text()} ariaLabel={tooltipName() ?? ''} showWhen={tooltipShowWhen()}>{pill()}</Tooltip>}
    </Show>
  )
}

function optionMap<K>(label: string, options: readonly PillOptionSpec<K>[]): Map<K, PillOptionSpec<K>> {
  if (options.length < 1 || options.length > PILL_OPTION_LIMIT)
    throw new RangeError(`PillGroup "${label}" requires one through four options.`)
  const byKey = new Map<K, PillOptionSpec<K>>()
  for (const option of options) {
    if (byKey.has(option.key))
      throw new TypeError(`PillGroup "${label}" requires unique option keys.`)
    if (option.disabledReason !== undefined && option.disabledReason.trim() === '')
      throw new TypeError(`PillGroup "${label}" requires a non-empty disabled reason.`)
    byKey.set(option.key, option)
  }
  return byKey
}

/** A segmented one-of-N control with radio semantics. */
export function PillGroup<K>(props: {
  label: string
  options: PillOptions<K>
  selectedKey: K
  onSelect: (key: K) => void
  /** Show the current selection and refuse all changes. */
  disabled?: boolean
  /** Draw the group at the shared compact-control metrics. */
  small?: boolean
  /** Draw the group at extra-compact metrics for tight headers (24px total height). */
  xs?: boolean
  /** Use a quiet neutral selection fill instead of the primary accent fill. */
  subtle?: boolean
  /** Explanation that assistive technology associates with the radio group. */
  description?: string
}) {
  const descriptionId = createUniqueId()
  const optionsByKey = createMemo(() => optionMap(props.label, props.options))
  const optionKeys = createMemo(
    () => [
      ...optionsByKey().keys(),
    ],
    [],
    { equals: shallowEqualMapKeyArrays },
  )
  const optionEls = createKeyedElementRefs<K, HTMLButtonElement>()
  const [focusedKey, setFocusedKey] = createSignal<{ value: K }>()
  const [selectionMetrics, setSelectionMetrics] = createSignal<SelectionMetrics>()
  const [selectionMoves, setSelectionMoves] = createSignal(false)
  const [selectionSettled, setSelectionSettled] = createSignal(true)
  let groupEl: HTMLDivElement | undefined
  let selectionFillEl: HTMLSpanElement | undefined
  let resizeObserver: ReturnType<typeof createRafResizeObserver>
  let geometryObserver: MutationObserver | undefined
  let hasSelectionMetrics = false
  let selectionMotionGeneration = 0

  const settleSelectionAfterMotion = () => {
    const generation = ++selectionMotionGeneration
    requestAnimationFrame(() => {
      if (generation !== selectionMotionGeneration)
        return
      const animations = selectionFillEl?.getAnimations?.() ?? []
      if (animations.length === 0) {
        setSelectionSettled(true)
        return
      }
      void Promise.allSettled(animations.map(animation => animation.finished)).then(() => {
        if (generation === selectionMotionGeneration)
          setSelectionSettled(true)
      })
    })
  }

  const stateFor = (option: PillOptionSpec<K>): PillOptionState => {
    if (props.disabled === true)
      return GROUP_REFUSED
    if (option.disabledReason !== undefined)
      return { kind: 'option-refused', reason: option.disabledReason }
    return ENABLED
  }

  const focusableOptions = () => [
    ...optionsByKey().values(),
  ]
    .filter(option => stateFor(option).kind !== 'group-refused')

  const measureSelection = (move: boolean) => {
    const selected = optionsByKey().get(props.selectedKey)
    const selectedEl = selected === undefined
      ? undefined
      : optionEls.get(selected.key)
    if (!groupEl || !selectedEl?.isConnected || groupEl.clientWidth <= 0) {
      selectionMotionGeneration++
      hasSelectionMetrics = false
      setSelectionMoves(false)
      setSelectionSettled(true)
      setSelectionMetrics(undefined)
      return
    }

    const groupRect = groupEl.getBoundingClientRect()
    const selectedRect = selectedEl.getBoundingClientRect()
    const layoutWidth = Number.parseFloat(getComputedStyle(groupEl).width)
    const validViewportGeometry = groupRect.width > 0
      && selectedRect.width > 0
      && Number.isFinite(layoutWidth)
      && layoutWidth > 0
    const scaleX = validViewportGeometry
      ? groupRect.width / layoutWidth
      : 1
    const rawLeft = validViewportGeometry
      ? (selectedRect.left - groupRect.left) / scaleX - groupEl.clientLeft + groupEl.scrollLeft
      : selectedEl.offsetLeft
    const rawWidth = validViewportGeometry
      ? selectedRect.width / scaleX
      : selectedEl.offsetWidth
    const left = Math.max(0, rawLeft)
    const availableWidth = Math.max(0, groupEl.clientWidth - left)
    const width = Math.min(Math.max(0, rawWidth), availableWidth)
    const right = Math.max(0, groupEl.clientWidth - left - width)

    const selectionChanged = move && hasSelectionMetrics
    const startsMotion = selectionChanged
      && (typeof matchMedia !== 'function' || !matchMedia('(prefers-reduced-motion: reduce)').matches)
    if (selectionChanged)
      setSelectionMoves(true)
    if (startsMotion) {
      setSelectionSettled(false)
    }
    else if (selectionChanged) {
      setSelectionSettled(true)
    }
    else if (!hasSelectionMetrics) {
      setSelectionMoves(false)
      setSelectionSettled(true)
    }
    hasSelectionMetrics = true
    setSelectionMetrics({ left, right })
    if (startsMotion || !selectionSettled())
      settleSelectionAfterMotion()
  }

  const tabOwner = createMemo<{ value: K } | undefined>(() => {
    const focused = focusedKey()
    if (focused !== undefined) {
      const option = optionsByKey().get(focused.value)
      if (option !== undefined && stateFor(option).kind !== 'group-refused')
        return focused
    }

    const selected = optionsByKey().get(props.selectedKey)
    if (selected !== undefined && stateFor(selected).kind !== 'group-refused')
      return { value: selected.key }

    const first = focusableOptions()[0]
    return first === undefined
      ? undefined
      : { value: first.key }
  })

  const focus = (key: K) => {
    optionEls.get(key)?.focus()
  }

  const ownsTabStop = (key: K) => {
    const owner = tabOwner()
    return owner !== undefined && sameValueZero(key, owner.value)
  }

  const select = (key: K) => {
    const option = optionsByKey().get(key)
    if (option === undefined)
      return
    focus(key)
    if (stateFor(option).kind !== 'enabled' || sameValueZero(key, props.selectedKey))
      return
    props.onSelect(key)
  }

  const onKeyDown = (event: KeyboardEvent) => {
    const focusable = focusableOptions()
    const owner = tabOwner()
    if (owner === undefined)
      return
    const next = nextRovingValue(focusable.map(option => option.key), owner.value, event)
    if (next === undefined)
      return
    event.preventDefault()
    select(next.value)
  }

  const onFocusOut = (event: FocusEvent) => {
    const destination = event.relatedTarget
    if (!(destination instanceof Node) || !groupEl?.contains(destination))
      setFocusedKey(undefined)
  }

  const restoreFocusAfterRemoval = (element: HTMLButtonElement) => {
    onCleanup(() => {
      if (document.activeElement !== element)
        return
      setFocusedKey(undefined)
      queueMicrotask(() => {
        if (!groupEl?.isConnected)
          return
        const active = document.activeElement
        if (active !== document.body && active !== document.documentElement)
          return
        const owner = tabOwner()
        if (owner !== undefined)
          focus(owner.value)
      })
    })
  }

  let previousSelection: { value: K } | undefined
  createEffect(() => {
    const selected = optionsByKey().get(props.selectedKey)
    const current = selected === undefined
      ? undefined
      : { value: selected.key }
    const move = previousSelection !== undefined
      && current !== undefined
      && !sameValueZero(previousSelection.value, current.value)
    previousSelection = current
    measureSelection(move)
  })

  onMount(() => {
    resizeObserver = createRafResizeObserver(() => measureSelection(false))
    if (groupEl)
      resizeObserver?.observe(groupEl)
    for (const key of optionKeys()) {
      const element = optionEls.get(key)
      if (element)
        resizeObserver?.observe(element)
    }

    if (groupEl && typeof MutationObserver !== 'undefined') {
      geometryObserver = new MutationObserver(() => measureSelection(false))
      for (let element: HTMLElement | null = groupEl; element; element = element.parentElement) {
        geometryObserver.observe(element, { attributes: true })
      }
    }
    measureSelection(false)
  })

  onCleanup(() => {
    selectionMotionGeneration++
    resizeObserver?.disconnect()
    geometryObserver?.disconnect()
  })

  const selectionStyle = (metrics: SelectionMetrics) => ({
    '--pill-selection-left': `${metrics.left}px`,
    '--pill-selection-right': `${metrics.right}px`,
  })

  return (
    <div
      ref={(element) => {
        groupEl = element
        onCleanup(() => {
          if (groupEl === element)
            groupEl = undefined
        })
      }}
      class={styles.pillGroup}
      classList={{
        [styles.pillGroupDisabled]: props.disabled === true,
        [styles.pillGroupSubtle]: props.subtle === true,
      }}
      role="radiogroup"
      aria-label={props.label}
      aria-describedby={props.description ? descriptionId : undefined}
      onKeyDown={onKeyDown}
      onFocusOut={onFocusOut}
    >
      <Show when={selectionMetrics()}>
        {metrics => (
          <>
            <span
              data-pill-selection-fill
              ref={(element) => {
                selectionFillEl = element
                onCleanup(() => {
                  if (selectionFillEl === element)
                    selectionFillEl = undefined
                })
              }}
              class={styles.selectionFill}
              classList={{
                [styles.selectionWindowMoves]: selectionMoves(),
              }}
              aria-hidden="true"
              style={selectionStyle(metrics())}
            />
            <div
              data-pill-selection-labels
              class={styles.selectionLabels}
              classList={{
                [styles.selectionWindowMoves]: selectionMoves(),
              }}
              aria-hidden="true"
              style={selectionStyle(metrics())}
            >
              <For each={optionKeys()}>
                {(key, index) => (
                  <Show when={optionsByKey().get(key)}>
                    {option => (
                      <span
                        class={styles.selectionLabel}
                        classList={{
                          [styles.pillOptionSeparated]: index() > 0,
                          [styles.pillOptionSmall]: props.small === true && props.xs !== true,
                          [styles.pillOptionSmallIcon]: props.small === true && props.xs !== true && isIconOnlyPill(option().icon, option().showLabel),
                          [styles.pillOptionXs]: props.xs === true,
                          [styles.pillOptionXsIcon]: props.xs === true && isIconOnlyPill(option().icon, option().showLabel),
                        }}
                        data-label={option().label}
                      >
                        <PillOptionContent
                          label={option().label}
                          icon={option().icon}
                          showLabel={option().showLabel}
                        />
                      </span>
                    )}
                  </Show>
                )}
              </For>
            </div>
          </>
        )}
      </Show>
      <For each={optionKeys()}>
        {(key, index) => (
          <Show when={optionsByKey().get(key)}>
            {option => (
              <PillOption
                selected={sameValueZero(key, props.selectedKey)}
                selectionOverlayReady={selectionMetrics() !== undefined}
                selectionSettled={selectionSettled()}
                tabStop={ownsTabStop(key)}
                state={stateFor(option())}
                separated={index() > 0}
                small={props.small === true}
                xs={props.xs === true}
                label={option().label}
                icon={option().icon}
                showLabel={option().showLabel}
                onClick={() => select(key)}
                onFocus={() => setFocusedKey({ value: key })}
                ref={(element) => {
                  optionEls.register(key, element)
                  resizeObserver?.observe(element)
                  onCleanup(() => resizeObserver?.unobserve(element))
                  restoreFocusAfterRemoval(element)
                }}
              />
            )}
          </Show>
        )}
      </For>
      <Show when={props.description}>
        {description => <span id={descriptionId} class={srOnly}>{description()}</span>}
      </Show>
    </div>
  )
}
