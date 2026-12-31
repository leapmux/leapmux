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

const SEARCH_THRESHOLD = 8

export interface NavigationHistoryPopoverProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  anchor: PopoverAnchor | undefined
  entries: () => ResolvedNavigationHistoryList
  onJumpToVisit: (visitId: string) => void
  holdOpen?: boolean | undefined
}

function formatRowDetail(item: ResolvedNavigationHistoryItem): string | undefined {
  const parts = [item.workspaceName, item.detail].filter((part): part is string => Boolean(part))
  return parts.length > 0
    ? parts.join(' \u00B7 ')
    : undefined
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
  if (item.kind === 'draft')
    return <span class={styles.rowIcon}><Icon icon={FilePlus} size="xs" /></span>
  if (item.kind === 'workspace')
    return <span class={styles.rowIcon}><Icon icon={GitBranch} size="xs" /></span>
  return <span class={styles.rowIcon}><Icon icon={Clock} size="xs" /></span>
}

/**
 * Shared frosted navigation history popover used by desktop titlebar controls
 * and mobile app menu / shortcut triggers.
 */
export const NavigationHistoryPopover: Component<NavigationHistoryPopoverProps> = (props) => {
  const [query, setQuery] = createSignal('')

  const trimmedQuery = createMemo(() => query().trim().toLowerCase())

  const totalItems = createMemo(() => {
    const list = props.entries()
    return list.forward.length + (list.current ? 1 : 0) + list.back.length
  })

  const filteredForward = createMemo(() => {
    const needle = trimmedQuery()
    return props.entries().forward.filter(item => matchesQuery(item, needle))
  })

  const filteredCurrent = createMemo(() => {
    const current = props.entries().current
    if (!current)
      return undefined
    return matchesQuery(current, trimmedQuery())
      ? current
      : undefined
  })

  const filteredBack = createMemo(() => {
    const needle = trimmedQuery()
    return props.entries().back.filter(item => matchesQuery(item, needle))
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
            {(row) => {
              const detailText = () => formatRowDetail(row)
              return (
                <DropdownMenuCheckableItem
                  kind="radio"
                  checked={false}
                  label={row.title}
                  leading={renderRowIcon(row)}
                  detail={detailText() !== undefined ? () => detailText()! : undefined}
                  highlight={trimmedQuery() || undefined}
                  revealClippedLabel
                  data-testid="nav-history-item"
                  onSelect={() => handleSelectVisit(row.visitId)}
                />
              )
            }}
          </For>
          <Show when={filteredForward().length > 0 && (filteredCurrent() !== undefined || filteredBack().length > 0)}>
            <DropdownMenuDivider />
          </Show>
          <Show when={filteredCurrent()}>
            {(row) => {
              const detailText = () => formatRowDetail(row())
              return (
                <DropdownMenuCheckableItem
                  kind="radio"
                  checked={true}
                  label={row().title}
                  leading={renderRowIcon(row())}
                  detail={detailText() !== undefined ? () => detailText()! : undefined}
                  highlight={trimmedQuery() || undefined}
                  revealClippedLabel
                  data-testid="nav-history-item-current"
                  onSelect={() => props.onOpenChange(false)}
                />
              )
            }}
          </Show>
          <For each={filteredBack()}>
            {(row) => {
              const detailText = () => formatRowDetail(row)
              return (
                <DropdownMenuCheckableItem
                  kind="radio"
                  checked={false}
                  label={row.title}
                  leading={renderRowIcon(row)}
                  detail={detailText() !== undefined ? () => detailText()! : undefined}
                  highlight={trimmedQuery() || undefined}
                  revealClippedLabel
                  data-testid="nav-history-item"
                  onSelect={() => handleSelectVisit(row.visitId)}
                />
              )
            }}
          </For>
        </Show>
      </DropdownMenuList>
    </DropdownMenu>
  )
}
