import type { Component } from 'solid-js'
import type { GitFileStatusEntry } from '~/generated/proto/leapmux/v1/common_pb'
import type { PathFlavor } from '~/lib/paths'
import FileIcon from 'lucide-solid/icons/file'
import { createMemo, createSelector, createSignal, onCleanup, onMount, Show } from 'solid-js'
import { createContextMenuAnchor } from '~/components/common/DropdownMenu'
import { FileActionsMenu } from '~/components/common/FileActionsMenu'
import { Icon } from '~/components/common/Icon'
import { createKeyedRows, KeyedFor } from '~/lib/keyedRows'
import { formatMentionMarkdown, MENTION_DRAG_MIME } from '~/lib/mentions/mentionUri'
import { join } from '~/lib/paths'
import { observeScrollbarWidth } from '~/lib/scrollbarWidth'
import { fileEntryToDiffStats } from '~/stores/repoGit.store'
import { HighlightedFileText } from './FilesSearchInput'
import * as styles from './FilesSection.css'
import { getGitFileIconClass, RowLabelWithStats, ViewedBadge, ViewedIcon } from './gitStatusUtils'
import { flatEntryOpenTarget } from './gitVisibility'
import { nodeSelected } from './sharedTree.css'
import { menuTrigger, sidebarActions } from './sidebarActions.css'

export interface FlatFileListHandle {
  focusFirstRow: () => void
}

export interface FlatFileListProps {
  entries: readonly GitFileStatusEntry[]
  /** The working tree that each path of `entries` starts at. */
  root: string
  flavor: PathFlavor
  workerId: string
  homeDir?: string | undefined
  /** The file that the active tab shows. */
  activeFilePath?: string | undefined
  /** Optional search query whose literal occurrences are highlighted in row labels. */
  highlightQuery?: string | undefined
  /** Optional accessible label overriding `"Changed files"`. */
  ariaLabel?: string | undefined
  isViewed: (path: string) => boolean
  onOpen: (path: string) => void
  onOpenAsChild?: ((path: string) => void) | undefined
  onOpenTerminal?: ((dirPath: string) => void) | undefined
  allowMention?: boolean | undefined
  ref?: ((handle: FlatFileListHandle) => void) | undefined
}

/**
 * The changed files as one list, without their folders. It has the keys of `DirectoryTree`: the list is
 * one stop for `Tab`, the arrow keys, `Home`, and `End` move in it, `Enter` and `Space` do what a click
 * does, and the menu key opens the menu of the row.
 */
export const FlatFileList: Component<FlatFileListProps> = (props) => {
  let listEl!: HTMLDivElement
  onMount(() => {
    props.ref?.({
      focusFirstRow: () => {
        const first = listEl?.querySelector<HTMLElement>('[role="treeitem"]')
        first?.focus()
      },
    })
    onCleanup(observeScrollbarWidth(listEl))
  })

  // By path, because each change of a file makes new entries, and a new row would lose the focus.
  const { keys, byKey } = createKeyedRows(() => props.entries, entry => entry.path)
  const [focused, setFocused] = createSignal('')
  const openTarget = (entry: GitFileStatusEntry) => flatEntryOpenTarget(entry, props.root, props.flavor)
  const activeKey = createMemo(() => {
    const active = props.activeFilePath
    return active === undefined
      ? undefined
      : props.entries.find(entry => openTarget(entry) === active)?.path
  })
  const tabStop = createMemo(() => byKey().has(focused())
    ? focused()
    : activeKey() ?? keys()[0])
  const isTabStop = createSelector(tabStop)
  const isActive = createSelector(activeKey)

  function onKeyDown(event: KeyboardEvent & { currentTarget: HTMLElement }) {
    const row = event.target
    // The menu of a row stands inside the row, and it has keys of its own.
    if (!(row instanceof HTMLElement) || row.parentElement !== event.currentTarget)
      return
    const { currentTarget: list } = event
    const target = {
      ArrowDown: row.nextElementSibling,
      ArrowUp: row.previousElementSibling,
      Home: list.firstElementChild,
      End: list.lastElementChild,
    }[event.key]
    if (target instanceof HTMLElement) {
      event.preventDefault()
      target.focus()
    }
    else if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault()
      row.click()
    }
  }

  return (
    <div ref={listEl} class={styles.flatList} role="tree" aria-label={props.ariaLabel ?? 'Changed files'} data-testid="files-flat-list" onKeyDown={onKeyDown}>
      <KeyedFor each={keys()} lookup={key => byKey().get(key)}>
        {(entry, key) => {
          const [row, setRow] = createContextMenuAnchor()
          const gitIcon = createMemo(() => getGitFileIconClass(entry()))
          const path = () => openTarget(entry())
          return (
            <div
              ref={setRow}
              class={styles.flatListItem}
              classList={{ [nodeSelected]: isActive(key) }}
              // The shared rules of the row actions read this marker.
              data-active={isActive(key)
                ? 'true'
                : 'false'}
              data-testid="files-flat-list-item"
              role="treeitem"
              aria-selected={isActive(key)}
              tabIndex={isTabStop(key)
                ? 0
                : -1}
              draggable={true}
              onDragStart={(e) => {
                const uriPath = key.replace(/\\/g, '/')
                const md = formatMentionMarkdown(
                  path() === undefined ? 'dir' : 'file',
                  uriPath,
                  key,
                  {
                    ...(props.workerId ? { worker: props.workerId } : {}),
                    ...(props.root ? { dir: props.root.replace(/\\/g, '/') } : {}),
                  },
                )
                e.dataTransfer?.setData(MENTION_DRAG_MIME, md)
                e.dataTransfer?.setData('text/plain', md)
              }}
              onFocus={() => setFocused(key)}
              onClick={() => {
                const target = path()
                if (target !== undefined)
                  props.onOpen(target)
              }}
            >
              <Show
                when={props.isViewed(key)}
                fallback={(
                  <>
                    <Icon icon={FileIcon} size="sm" class={gitIcon().class} data-testid={gitIcon().testId} />
                    <RowLabelWithStats
                      label={props.highlightQuery
                        ? <HighlightedFileText text={key} query={props.highlightQuery} />
                        : key}
                      tooltipLabel={key}
                      stats={fileEntryToDiffStats(entry())}
                    />
                  </>
                )}
              >
                <ViewedIcon />
                <RowLabelWithStats
                  label={(
                    <span class={styles.viewedLabel}>
                      <HighlightedFileText text={key} query={props.highlightQuery} />
                    </span>
                  )}
                  tooltipLabel={key}
                  stats={undefined}
                />
                <ViewedBadge />
              </Show>
              <div class={sidebarActions}>
                <FileActionsMenu
                  contextMenuFor={row}
                  workerId={props.workerId}
                  path={path() ?? join([props.root, key], props.flavor)}
                  flavor={props.flavor}
                  isDir={path() === undefined}
                  rootPath={props.root}
                  {...(props.homeDir !== undefined
                    ? { homeDir: props.homeDir }
                    : {})}
                  {...(entry().size !== undefined
                    ? { size: Number(entry().size) }
                    : {})}
                  {...(entry().modTime !== undefined
                    ? { modTime: entry().modTime! }
                    : {})}
                  allowMention={props.allowMention}
                  onOpenAsChild={props.onOpenAsChild}
                  {...(props.onOpenTerminal !== undefined
                    ? { onOpenTerminal: props.onOpenTerminal }
                    : {})}
                  triggerClass={menuTrigger}
                  triggerTestId="files-flat-list-menu"
                  itemTestIdPrefix="files-flat-list"
                />
              </div>
            </div>
          )
        }}
      </KeyedFor>
    </div>
  )
}
