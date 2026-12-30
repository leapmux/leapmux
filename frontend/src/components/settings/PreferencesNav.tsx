import type { Component, JSX } from 'solid-js'
import type { NavGroup } from './navGroups'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import { createMemo, For, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { DropdownMenu, DropdownMenuCheckableItem, DropdownMenuItemContent } from '~/components/common/DropdownMenu'
import * as listStyles from '~/components/common/ListWithDetails.css'
import { createKeyedElementRefs } from '~/lib/keyedElementRefs'
import { nextRovingValue } from '~/lib/rovingFocus'
import { fieldTriggerChevron, menuSectionHeader } from '~/styles/shared.css'
import { DEVTOOLS_ATTENTION_DESCRIPTION, DevtoolsAttentionDot } from './devtools/DevtoolsAttentionDot'
import * as styles from './PreferencesDialog.css'

export interface PreferencesNavProps {
  groups: readonly NavGroup[]
  /**
   * The RESOLVED active group, not its id. The dialog already resolves the
   * deep-link id against the visible groups (an id whose group is hidden
   * falls back to the first one), so taking the id here made the nav
   * re-derive the same rule over the same list — two statements of one
   * fallback, either of which could change alone.
   */
  active: NavGroup
  onSelect: (id: string) => void
  /** Marker data: nav ids whose group holds at least one restart setting. */
  restartGroups: () => ReadonlySet<string>
  /**
   * Below `sm`: collapse the sidebar tab list into an oat-styled dropdown.
   * A swipeable horizontal tab bar is not usable on a phone with this many
   * sections; a native `<select>` would open the OS picker and ignore the
   * theme, so we use the same DropdownMenu pattern as AgentProviderSelector.
   */
  compact: boolean
  devtoolsAttention?: boolean
  /**
   * When set, the ADMINISTRATION section ends with an "Unlock
   * administration..." entry. The dialog passes it when an administrator
   * has no current elevation window and no catalogue request is pending.
   */
  onUnlockAdmin?: (() => void) | undefined
}

/** Option label: append the same warning mark the sidebar tabs show. */
function optionLabel(group: NavGroup, restart: boolean): string {
  return restart
    ? `${group.title} \u26A0`
    : group.title
}

/**
 * The dialog's category navigation.
 *
 * Desktop: a real tab list (role=tablist, roving tabindex, arrow keys via
 * `nextRovingValue`), with labelled PREFERENCES and ADMINISTRATION dividers.
 *
 * Compact (phone): an oat-styled DropdownMenu with matching section headers —
 * one tap opens an in-app menu instead of the OS native picker.
 */
export const PreferencesNav: Component<PreferencesNavProps> = (props) => {
  const attention = (group: NavGroup) => group.id === 'devtools' && props.devtoolsAttention
  const ids = () => props.groups.map(g => g.id)
  const userGroups = createMemo(() => props.groups.filter(g => !g.admin))
  const adminGroups = createMemo(() => props.groups.filter(g => g.admin))

  const sectionItems = (groups: readonly NavGroup[]): JSX.Element => (
    <For each={groups}>
      {group => (
        <DropdownMenuCheckableItem
          kind="radio"
          detail={() => <Show when={attention(group)}><DevtoolsAttentionDot /></Show>}
          aria-description={attention(group)
            ? DEVTOOLS_ATTENTION_DESCRIPTION
            : undefined}
          label={optionLabel(group, props.restartGroups().has(group.id))}
          checked={props.active.id === group.id}
          data-testid={`preferences-nav-${group.id}`}
          onSelect={() => props.onSelect(group.id)}
        />
      )}
    </For>
  )

  const compactSelect = (): JSX.Element => (
    <DropdownMenu
      class={listStyles.compactMenu}
      aria-label="Preferences Sections"
      data-testid="preferences-nav-menu"
      trigger={triggerProps => (
        <button
          type="button"
          class={listStyles.compactTrigger}
          aria-label="Preferences Sections"
          aria-description={attention(props.active)
            ? DEVTOOLS_ATTENTION_DESCRIPTION
            : undefined}
          aria-expanded={triggerProps['aria-expanded']}
          data-testid="preferences-nav"
          ref={triggerProps.ref}
          onPointerDown={triggerProps.onPointerDown}
          onClick={triggerProps.onClick}
        >
          <ClippedText text={optionLabel(props.active, props.restartGroups().has(props.active.id))} />
          <Show when={attention(props.active)}><DevtoolsAttentionDot /></Show>
          <ChevronDown size={16} class={fieldTriggerChevron} aria-hidden="true" />
        </button>
      )}
    >
      <Show when={userGroups().length > 0}>
        <li class={menuSectionHeader}>Preferences</li>
        {sectionItems(userGroups())}
      </Show>
      <Show when={adminGroups().length > 0 || props.onUnlockAdmin}>
        <li class={menuSectionHeader}>Administration</li>
        {sectionItems(adminGroups())}
        <Show when={props.onUnlockAdmin}>
          <button
            type="button"
            role="menuitem"
            data-testid="preferences-nav-unlock-admin"
            onClick={() => props.onUnlockAdmin?.()}
          >
            <DropdownMenuItemContent label="Unlock Administration…" />
          </button>
        </Show>
      </Show>
    </DropdownMenu>
  )

  const tabEls = createKeyedElementRefs<string, HTMLButtonElement>()
  const select = (id: string) => {
    props.onSelect(id)
    tabEls.get(id)?.focus()
  }
  const onKeyDown = (e: KeyboardEvent) => {
    const next = nextRovingValue(ids(), props.active.id, e)
    if (next === undefined)
      return
    e.preventDefault()
    select(next.value)
  }

  return (
    <Show when={!props.compact} fallback={compactSelect()}>
      <>
        <nav role="tablist" aria-label="Preferences Sections" class={listStyles.list} onKeyDown={onKeyDown}>
          <Show when={userGroups().length > 0}>
            <div class={styles.navDivider} role="separator" aria-label="Preferences">Preferences</div>
          </Show>
          <For each={props.groups}>
            {(group, i) => (
              <>
                <Show when={group.admin && !props.groups[i() - 1]?.admin}>
                  {/* The rule divides the two halves, so it needs both of them.
                  With no user categories ADMINISTRATION leads the list, and a
                  rule above it would hang under the search box dividing
                  nothing. It is decorative either way: the header below is
                  already the labelled separator, and a bare <hr> would
                  announce a second, unlabelled one inside the tab list. */}
                  <Show when={userGroups().length > 0}>
                    <hr class={styles.navSeparator} aria-hidden="true" />
                  </Show>
                  <div class={styles.navDivider} role="separator" aria-label="Administration">Administration</div>
                </Show>
                <button
                  type="button"
                  role="tab"
                  class={listStyles.row}
                  classList={{ [listStyles.rowActive]: props.active.id === group.id }}
                  aria-description={attention(group)
                    ? DEVTOOLS_ATTENTION_DESCRIPTION
                    : undefined}
                  aria-selected={props.active.id === group.id}
                  aria-controls="preferences-panel"
                  tabIndex={props.active.id === group.id
                    ? 0
                    : -1}
                  data-testid={`preferences-nav-${group.id}`}
                  ref={el => tabEls.register(group.id, el)}
                  onClick={() => select(group.id)}
                >
                  {group.title}
                  <Show when={attention(group)}><DevtoolsAttentionDot /></Show>
                  <Show when={props.restartGroups().has(group.id)}>
                    {/* Decorative marker; each row's Requires restart badge carries the
                    accessible statement. */}
                    <span aria-hidden="true">&#x26A0;</span>
                  </Show>
                </button>
              </>
            )}
          </For>
        </nav>
        <Show when={props.onUnlockAdmin}>
          {/* The entry ends the ADMINISTRATION section. With no admin group
            above it, the section header (and its rule) renders here instead. */}
          <Show when={adminGroups().length === 0}>
            <Show when={userGroups().length > 0}>
              <hr class={styles.navSeparator} aria-hidden="true" />
            </Show>
            <div class={styles.navDivider} role="separator" aria-label="Administration">Administration</div>
          </Show>
          <button
            type="button"
            class={listStyles.row}
            data-testid="preferences-nav-unlock-admin"
            onClick={() => props.onUnlockAdmin?.()}
          >
            Unlock Administration…
          </button>
        </Show>
      </>
    </Show>
  )
}
