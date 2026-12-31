import type { JSX } from 'solid-js'
import { createMemo, For, Show } from 'solid-js'
import { createKeyedElementRefs } from '~/lib/keyedElementRefs'
import { nextRovingValue } from '~/lib/rovingFocus'
import * as styles from './FilterTabBar.css'

/** One tab: the value it selects, the text it shows, and an optional live count. */
export interface FilterTab<K extends string> {
  key: K
  label: string
  count?: number | undefined
}

export interface FilterTabBarProps<K extends string> {
  /** The tabs, in render order. */
  tabs: readonly FilterTab<K>[]
  /** The selected tab's key. */
  active: K
  /** Invoked with the newly selected key. */
  onSelect: (key: K) => void
  /** Accessible name for the tab list, e.g. "Filter files". */
  ariaLabel: string
  /** id of the region the tabs swap, for aria-controls. */
  panelId: string
  /** data-testid on the tab list. */
  testId?: string
  /** data-testid for one tab. Called per key. */
  tabTestId?: (key: K) => string
}

/**
 * A row of filter tabs over one region.
 *
 * A real TAB SET, not a row of toggle buttons: picking a tab swaps the content
 * of the region below it, which is what role=tab describes. A toggle button
 * announces "pressed", promises it can be un-pressed (clicking the active
 * filter does nothing), and carries no group name and no "2 of 4". role=tab
 * announces "Changed, tab, selected, 2 of 4" inside a named tab list.
 *
 * Roving tabindex + arrow keys come with the role -- APG requires Tab to reach
 * the SET and the arrows to move within it, so only the selected tab is in the
 * tab order and focus follows the selection.
 */
export function FilterTabBar<K extends string>(props: FilterTabBarProps<K>): JSX.Element {
  // Focus has to follow selection for the roving tabindex to work, hence the
  // element refs: the tab that leaves the tab order must hand focus over.
  const tabEls = createKeyedElementRefs<K, HTMLButtonElement>()

  // Key `<For>` by primitive tab keys so count/label refreshes update text in place
  // without remounting `<button role="tab">` or dropping keyboard focus.
  const tabKeys = createMemo<K[]>((prev) => {
    const next = props.tabs.map(t => t.key)
    if (prev && prev.length === next.length && prev.every((k, i) => k === next[i]))
      return prev
    return next
  })

  const tabByKey = createMemo(() => {
    const map = new Map<K, FilterTab<K>>()
    for (const tab of props.tabs)
      map.set(tab.key, tab)
    return map
  })

  const selectTab = (key: K) => {
    props.onSelect(key)
    tabEls.get(key)?.focus()
  }

  const onKeyDown = (e: KeyboardEvent) => {
    const next = nextRovingValue(tabKeys(), props.active, e)
    if (next === undefined)
      return
    e.preventDefault()
    selectTab(next.value)
  }

  return (
    <div
      class={styles.tabBar}
      role="tablist"
      aria-label={props.ariaLabel}
      data-testid={props.testId}
      onKeyDown={onKeyDown}
    >
      <For each={tabKeys()}>
        {(key) => {
          const tab = () => tabByKey().get(key)
          return (
            <Show when={tab()}>
              {current => (
                <button
                  type="button"
                  class={styles.tabButton}
                  classList={{ [styles.tabButtonActive]: props.active === key }}
                  role="tab"
                  aria-selected={props.active === key}
                  aria-controls={props.panelId}
                  tabIndex={props.active === key
                    ? 0
                    : -1}
                  ref={el => tabEls.register(key, el)}
                  // `selectTab`, not `props.onSelect` alone: the roving tabindex moves
                  // to this tab, so focus has to move with it. WebKit does not focus a
                  // button on click, which would otherwise leave `tabIndex={0}` here
                  // while focus sits on `<body>` -- and the arrow keys, which the
                  // tablist handles, would then reach nothing after a mouse selection.
                  onClick={() => selectTab(key)}
                  data-testid={props.tabTestId?.(key)}
                >
                  <span>{current().label}</span>
                  <Show when={current().count !== undefined}>
                    <span class={styles.tabCount} data-testid={props.tabTestId ? `${props.tabTestId(key)}-count` : undefined}>
                      {current().count}
                    </span>
                  </Show>
                </button>
              )}
            </Show>
          )
        }}
      </For>
    </div>
  )
}
