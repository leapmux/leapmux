import type { Component } from 'solid-js'
import type { ResolvedNavigationHistoryItem, ResolvedNavigationHistoryList } from './useNavigationHistory'
import type { PopoverAnchor } from '~/lib/popoverPosition'
import Clock from 'lucide-solid/icons/clock'
import FilePlus from 'lucide-solid/icons/file-plus'
import GitBranch from 'lucide-solid/icons/git-branch'
import { createMemo, createSignal, For, Show } from 'solid-js'
import {
  DropdownMenu,
  DropdownMenuCheckableItem,
  DropdownMenuDivider,
  DropdownMenuEmpty,
  DropdownMenuHeader,
  DropdownMenuList,
} from '~/components/common/DropdownMenu'
import { TabRefIcons } from '~/components/common/EntityRef'
import { Icon } from '~/components/common/Icon'
import * as styles from './NavigationControls.css'
import { formatHistoryItemDetail } from './useNavigationHistory'

const SEARCH_THRESHOLD = 8

export interface NavigationHistoryPopoverProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  anchor: PopoverAnchor | undefined
  entries: () => ResolvedNavigationHistoryList
  onJumpToVisit: (visitId: string) => void
  holdOpen?: boolean | undefined
}

export function historyFallbackIcon(kind: ResolvedNavigationHistoryItem['kind']) {
  if (kind === 'draft')
    return FilePlus
  if (kind === 'workspace')
    return GitBranch
  return Clock
}

function matchesQuery(item: ResolvedNavigationHistoryItem, needle: string): boolean {
  if (!needle)
    return true
  const haystack = [item.title, item.workspaceName, item.detail].filter(Boolean).join(' ').toLowerCase()
  return haystack.includes(needle)
}

function renderRowIcon(item: ResolvedNavigationHistoryItem) {
  if (item.tab)
    return <TabRefIcons tab={item.tab} size="xs" />
  return <span class={styles.rowIcon}><Icon icon={historyFallbackIcon(item.kind)} size="xs" /></span>
}

const HistoryRow: Component<{
  row: ResolvedNavigationHistoryItem
  checked: boolean
  highlight: string | undefined
  testId: string
  onSelect: () => void
}> = (rowProps) => {
  const detailText = () => formatHistoryItemDetail(rowProps.row)
  return (
    <DropdownMenuCheckableItem
      kind="radio"
      checked={rowProps.checked}
      label={rowProps.row.title}
      leading={renderRowIcon(rowProps.row)}
      detail={detailText() !== undefined ? () => detailText()! : undefined}
      highlight={rowProps.highlight}
      revealClippedLabel
      data-testid={rowProps.testId}
      onSelect={rowProps.onSelect}
    />
  )
}

/**
 * Shared frosted navigation history popover used by desktop titlebar controls
 * and mobile app menu / shortcut triggers.
 */
export const NavigationHistoryPopover: Component<NavigationHistoryPopoverProps> = (props) => {
  const [query, setQuery] = createSignal('')

  const trimmedQuery = createMemo(() => query().trim().toLowerCase())

  const openEntries = createMemo<ResolvedNavigationHistoryList | undefined>(() =>
    props.open ? props.entries() : undefined,
  )

  const totalItems = createMemo(() => {
    const list = openEntries()
    if (!list)
      return 0
    return list.forward.length + (list.current ? 1 : 0) + list.back.length
  })

  const filteredForward = createMemo(() => {
    const list = openEntries()
    if (!list)
      return []
    const needle = trimmedQuery()
    return list.forward.filter(item => matchesQuery(item, needle))
  })

  const filteredCurrent = createMemo(() => {
    const current = openEntries()?.current
    if (!current)
      return undefined
    return matchesQuery(current, trimmedQuery())
      ? current
      : undefined
  })

  const filteredBack = createMemo(() => {
    const list = openEntries()
    if (!list)
      return []
    const needle = trimmedQuery()
    return list.back.filter(item => matchesQuery(item, needle))
  })

  const hasVisibleRows = createMemo(() =>
    filteredForward().length > 0 || filteredCurrent() !== undefined || filteredBack().length > 0,
  )

  const handleToggle = (isOpen: boolean) => {
    if (!isOpen) {
      setQuery('')
      props.onOpenChange(false)
    }
  }

  const handleSelectVisit = (visitId: string) => {
    props.onOpenChange(false)
    props.onJumpToVisit(visitId)
  }

  return (
    <DropdownMenu
      as="div"
      structured
      holdOpen={props.holdOpen}
      open={() => props.open}
      anchorRef={() => props.anchor}
      onToggle={handleToggle}
      data-testid="nav-history-popover"
      class={styles.popover}
    >
      <Show when={props.open}>
        <DropdownMenuHeader
          title="Navigation History"
          search={totalItems() > SEARCH_THRESHOLD
            ? {
                'value': query,
                'onInput': setQuery,
                'ariaLabel': 'Filter navigation history',
                'placeholder': 'Filter history\u2026',
                'data-testid': 'nav-history-filter',
              }
            : undefined}
        />
        <DropdownMenuList role="menu" aria-label="Navigation History">
          <Show
            when={hasVisibleRows()}
            fallback={(
              <DropdownMenuEmpty data-testid="nav-history-empty">
                {totalItems() === 0
                  ? 'No navigation history'
                  : 'No matching history entries'}
              </DropdownMenuEmpty>
            )}
          >
            <For each={filteredForward()}>
              {row => (
                <HistoryRow
                  row={row}
                  checked={false}
                  highlight={trimmedQuery() || undefined}
                  testId="nav-history-item"
                  onSelect={() => handleSelectVisit(row.visitId)}
                />
              )}
            </For>
            <Show when={filteredForward().length > 0 && (filteredCurrent() !== undefined || filteredBack().length > 0)}>
              <DropdownMenuDivider />
            </Show>
            <Show when={filteredCurrent()}>
              {row => (
                <HistoryRow
                  row={row()}
                  checked={true}
                  highlight={trimmedQuery() || undefined}
                  testId="nav-history-item-current"
                  onSelect={() => props.onOpenChange(false)}
                />
              )}
            </Show>
            <For each={filteredBack()}>
              {row => (
                <HistoryRow
                  row={row}
                  checked={false}
                  highlight={trimmedQuery() || undefined}
                  testId="nav-history-item"
                  onSelect={() => handleSelectVisit(row.visitId)}
                />
              )}
            </For>
          </Show>
        </DropdownMenuList>
      </Show>
    </DropdownMenu>
  )
}
