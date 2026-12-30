import type { SidebarSortKey, SidebarSortOrder } from '~/lib/sidebarSort'
import ChevronLeft from 'lucide-solid/icons/chevron-left'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import { For, Show } from 'solid-js'
import { DropdownMenuCheckableItem, DropdownMenuItemContent } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { SubMenu } from '~/components/common/SubMenu'
import {
  groupsByRepository,
  locationSortOrder,
  setGroupsByRepository,
  setLocationSortOrder,
  setTabSortOrder,
  setWorkspaceSortOrder,
  tabSortOrder,
  workspaceSortOrder,
} from '~/components/workspace/workspaceListState'
import { LOCATION_SORT_KEYS, sidebarDirectionLabel, sidebarSortLabel, TAB_SORT_KEYS } from '~/lib/sidebarSort'
import { WORKSPACE_SORT_DIRECTIONS, WORKSPACE_SORT_KEYS } from '~/lib/workspaceSort'
import { menuSectionHeader, menuSubTrigger, menuSubTriggerLabel } from '~/styles/shared.css'
import * as styles from '../workspace/workspaceList.css'

const levels = {
  workspace: { label: 'Workspaces', order: workspaceSortOrder },
  location: { label: 'Checkouts and Folders', order: locationSortOrder },
  tab: { label: 'Tabs', order: tabSortOrder },
}

export type SortLevel = keyof typeof levels

export function SidebarSortMenu(props: {
  archived: boolean
  level: SortLevel
  openPanel?: ((level: SortLevel) => void) | undefined
  back?: (() => void) | undefined
}) {
  const level = () => levels[props.level]
  const order = () => level().order()
  function choices<K extends SidebarSortKey>(keys: readonly K[], read: () => SidebarSortOrder<K>, save: (next: SidebarSortOrder<K>) => void) {
    return (
      <>
        <div role="group" aria-label="Sort By">
          <div class={menuSectionHeader}>
            Sort
            {' '}
            {level().label}
          </div>
          <For each={keys}>
            {key => (
              <DropdownMenuCheckableItem
                kind="radio"
                label={sidebarSortLabel(key)}
                checked={read().key === key}
                data-testid={`${props.level}-sort-key-${key}`}
                onSelect={() => {
                  if (key !== read().key)
                    save({ ...read(), key, direction: key === 'recent' ? 'desc' : 'asc' })
                }}
              />
            )}
          </For>
        </div>
        <Show when={read().key !== 'manual'}>
          <hr />
          <div role="group" aria-label="Order">
            <div class={menuSectionHeader}>Order</div>
            <For each={WORKSPACE_SORT_DIRECTIONS}>
              {direction => (
                <DropdownMenuCheckableItem
                  kind="radio"
                  label={sidebarDirectionLabel(read().key, direction)}
                  checked={read().direction === direction}
                  data-testid={`${props.level}-sort-direction-${direction}`}
                  onSelect={() => save({ ...read(), direction })}
                />
              )}
            </For>
          </div>
        </Show>
      </>
    )
  }
  const panel = () => (
    <div role="menu" aria-label={`Sort ${level().label}`} data-testid={`sidebar-sort-${props.level}-panel`}>
      <Show when={props.back}>
        <button
          type="button"
          role="menuitem"
          onClick={(event) => {
            event.stopPropagation()
            props.back?.()
          }}
          ref={el => queueMicrotask(() => el.focus())}
        >
          <Icon icon={ChevronLeft} size="xs" />
          {' '}
          Back
        </button>
      </Show>
      {props.level === 'workspace'
        ? choices(WORKSPACE_SORT_KEYS, workspaceSortOrder, setWorkspaceSortOrder)
        : props.level === 'location'
          ? choices(LOCATION_SORT_KEYS, locationSortOrder, setLocationSortOrder)
          : choices(TAB_SORT_KEYS, tabSortOrder, setTabSortOrder)}
      <Show when={props.level === 'workspace' && !props.archived}>
        <hr />
        <DropdownMenuCheckableItem
          kind="checkbox"
          label="Group by Repository"
          checked={groupsByRepository()}
          data-testid="workspace-group-by-repository"
          onSelect={() => setGroupsByRepository(!groupsByRepository())}
        />
      </Show>
      <Show when={props.level !== 'workspace'}>
        <hr />
        <div class={styles.sortHint}>
          {order().key !== 'manual'
            ? 'Choose Manual to reorder these rows.'
            : props.level === 'location'
              ? 'Drag a checkout or folder to move all its tab rows together.'
              : 'Drag tab rows in the sidebar to set their order.'}
        </div>
      </Show>
    </div>
  )
  const label = () => <DropdownMenuItemContent label={level().label} detail={sidebarSortLabel(order().key)} />
  const id = () => `sidebar-sort-${props.level}`
  return (
    <Show when={!props.back} fallback={panel()}>
      <Show
        when={props.openPanel}
        fallback={(
          <SubMenu label={label()} placement={{ placement: 'beside', offset: 8 }} as="div" data-testid={id()} popoverTestId={`${id()}-popover`}>
            {panel()}
          </SubMenu>
        )}
      >
        <button
          type="button"
          role="menuitem"
          class={menuSubTrigger}
          data-testid={id()}
          onClick={(event) => {
            event.stopPropagation()
            props.openPanel?.(props.level)
          }}
        >
          <span class={menuSubTriggerLabel}>{label()}</span>
          <Icon icon={ChevronRight} size="xs" />
        </button>
      </Show>
    </Show>
  )
}
