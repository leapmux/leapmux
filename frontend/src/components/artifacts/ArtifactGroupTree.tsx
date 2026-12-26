import type { JSX } from 'solid-js'
import type { ArtifactGroupFolderNode, ArtifactGroupLeafNode } from './artifactGroupData'
import type { ArtifactGroupNode, ArtifactGroupSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import ExternalLink from 'lucide-solid/icons/external-link'
import Folder from 'lucide-solid/icons/folder'
import FolderOpen from 'lucide-solid/icons/folder-open'
import { createEffect, createMemo, createSignal, For, on, onCleanup, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { createContextMenuAnchor, DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { chevron, chevronExpanded, chevronPlaceholder } from '~/components/tree/sharedTree.css'
import { createStableKeys } from '~/lib/keyedRows'
import { groupEntryName, isArtifactGroupFolder, isArtifactGroupLeaf } from './artifactGroupData'
import * as styles from './artifactGroupTab.css'
import { leafArtifactId } from './artifactGroupTreeState'
import { artifactKindIcon } from './artifactKind'
import { artifactGroupFolderIcon } from './artifacts.css'

const INDENT_PX = 16

/** What the right side of a group tab shows. */
export type ArtifactGroupSelection
  // The path leads a refresh to the entry when the Worker shortens the tree.
  = | { kind: 'folder', groupId: string, relativePath: string }
    | { kind: 'leaf', artifactId: string, revisionId: string, relativePath: string }

export interface ArtifactGroupTreeProps {
  /** The group at the top of the tree. */
  group: ArtifactGroupSummary
  nodes: readonly ArtifactGroupNode[]
  selection: ArtifactGroupSelection
  expanded: ReadonlySet<string>
  onExpandedChange: (groupId: string, expanded: boolean) => void
  onSelectFolder: (groupId: string) => void
  onSelectLeaf: (leaf: ArtifactGroupLeafNode) => void
  onOpenGroupInTab?: ((group: ArtifactGroupSummary) => void) | undefined
}

/** One entry that the tree draws or can draw. */
interface TreeEntry {
  key: string
  parentKey: string | undefined
  depth: number
  folder?: ArtifactGroupFolderNode | undefined
  leaf?: ArtifactGroupLeafNode | undefined
}

const folderKey = (groupId: string) => `group:${groupId}`
const leafKey = (artifactId: string) => `artifact:${artifactId}`

function nodeKey(node: ArtifactGroupNode): string {
  if (isArtifactGroupFolder(node))
    return folderKey(node.entry.value.groupId)
  return isArtifactGroupLeaf(node)
    ? leafKey(leafArtifactId(node))
    : ''
}

/**
 * The tree of a group tab: the group itself, its subgroups and its artifacts.
 *
 * One tab stop holds the whole tree, and the arrow keys move inside it. The rows are
 * keyed by ID, so a live change updates the badges and keeps the focus where it is.
 */
export function ArtifactGroupTree(props: ArtifactGroupTreeProps): JSX.Element {
  const rootKey = () => folderKey(props.group.groupId)
  const elements = new Map<string, HTMLElement>()

  /** Every entry of the tree by key, and the keys that are visible, in order. */
  const entries = createMemo(() => {
    const byKey = new Map<string, TreeEntry>()
    const visible: string[] = []
    const add = (nodes: readonly ArtifactGroupNode[], parentKey: string, depth: number, shown: boolean) => {
      for (const node of nodes) {
        const key = nodeKey(node)
        if (!key)
          continue
        const folder = isArtifactGroupFolder(node)
          ? node
          : undefined
        byKey.set(key, {
          key,
          parentKey,
          depth,
          folder,
          leaf: isArtifactGroupLeaf(node)
            ? node
            : undefined,
        })
        if (shown)
          visible.push(key)
        if (folder)
          add(folder.children, key, depth + 1, shown && props.expanded.has(folder.entry.value.groupId))
      }
    }
    byKey.set(rootKey(), { key: rootKey(), parentKey: undefined, depth: 0 })
    visible.push(rootKey())
    add(props.nodes, rootKey(), 1, props.expanded.has(props.group.groupId))
    return { byKey, visible }
  })

  const selectedKey = createMemo(() => props.selection.kind === 'folder'
    ? folderKey(props.selection.groupId)
    : leafKey(props.selection.artifactId))
  const [focusedKey, setFocusedKey] = createSignal<string>()
  /** The one row that the Tab key reaches. */
  const tabStop = createMemo(() => {
    const { visible } = entries()
    return [focusedKey(), selectedKey()].find(key => key !== undefined && visible.includes(key)) ?? rootKey()
  })

  // Another part of the tab can change the selection, such as the next button.
  createEffect(on(selectedKey, (key) => {
    setFocusedKey(undefined)
    elements.get(key)?.firstElementChild?.scrollIntoView?.({ block: 'nearest' })
  }, { defer: true }))

  const groupIdOf = (key: string) => key === rootKey()
    ? props.group.groupId
    : entries().byKey.get(key)?.folder?.entry.value.groupId
  const isExpanded = (key: string) => {
    const groupId = groupIdOf(key)
    return groupId !== undefined && props.expanded.has(groupId)
  }
  const hasContent = (key: string) => {
    const group = key === rootKey()
      ? props.group
      : entries().byKey.get(key)?.folder?.entry.value
    return group !== undefined && (group.itemCount > 0 || group.subgroupCount > 0)
  }

  function setExpanded(key: string, expanded: boolean) {
    const groupId = groupIdOf(key)
    if (groupId !== undefined)
      props.onExpandedChange(groupId, expanded)
  }

  function select(key: string) {
    const groupId = groupIdOf(key)
    if (groupId !== undefined) {
      props.onExpandedChange(groupId, true)
      props.onSelectFolder(groupId)
      return
    }
    const leaf = entries().byKey.get(key)?.leaf
    if (leaf)
      props.onSelectLeaf(leaf)
  }

  function focusKey(key: string | undefined) {
    if (key === undefined)
      return
    setFocusedKey(key)
    elements.get(key)?.focus()
  }

  function onKeyDown(event: KeyboardEvent, key: string) {
    // A button inside a row handles its own keys.
    if (event.target !== event.currentTarget || event.altKey || event.ctrlKey || event.metaKey)
      return
    const { byKey, visible } = entries()
    const index = visible.indexOf(key)
    switch (event.key) {
      case 'ArrowDown':
        focusKey(visible[index + 1])
        break
      case 'ArrowUp':
        focusKey(visible[index - 1])
        break
      case 'Home':
        focusKey(visible[0])
        break
      case 'End':
        focusKey(visible.at(-1))
        break
      case 'ArrowRight':
        if (hasContent(key)) {
          if (isExpanded(key))
            focusKey(visible.slice(index + 1).find(candidate => byKey.get(candidate)?.parentKey === key))
          else
            setExpanded(key, true)
        }
        break
      case 'ArrowLeft':
        if (hasContent(key) && isExpanded(key))
          setExpanded(key, false)
        else
          focusKey(byKey.get(key)?.parentKey)
        break
      case 'Enter':
      case ' ':
        select(key)
        break
      default:
        return
    }
    event.preventDefault()
    event.stopPropagation()
  }

  function Row(row: { key: string }): JSX.Element {
    const entry = () => entries().byKey.get(row.key)
    const isRoot = () => row.key === rootKey()
    const isFolder = () => groupIdOf(row.key) !== undefined
    const expanded = () => isExpanded(row.key)
    const selected = () => selectedKey() === row.key
    const childKeys = createStableKeys(
      () => (isRoot()
        ? props.nodes
        : entry()?.folder?.children ?? []).map(nodeKey).filter(Boolean),
      key => key,
    )
    const revision = () => entry()?.leaf?.entry.value.latest?.revision
    const name = () => {
      const node = entry()?.folder ?? entry()?.leaf
      return isRoot()
        ? 'Overview'
        : groupEntryName(node?.relativePath ?? '')
    }
    /** The title of the artifact or the subgroup, when its name in the tree says something else. */
    const title = () => {
      const text = isRoot()
        ? props.group.title
        : entry()?.folder?.entry.value.title ?? revision()?.title ?? ''
      return text !== name()
        ? text
        : ''
    }
    const icon = () => {
      if (!isFolder())
        return artifactKindIcon(revision()?.kind ?? 0)
      return expanded()
        ? FolderOpen
        : Folder
    }
    const canOpenInTab = () => !isRoot() && isFolder() && props.onOpenGroupInTab !== undefined
    const openInTab = () => {
      const group = entry()?.folder?.entry.value
      if (group)
        props.onOpenGroupInTab?.(group)
    }
    const [menuAnchor, setMenuAnchor] = createContextMenuAnchor()
    return (
      <li
        ref={(element) => {
          const { key } = row
          elements.set(key, element)
          onCleanup(() => elements.delete(key))
        }}
        role="treeitem"
        class={styles.treeItem}
        aria-label={name()}
        aria-level={(entry()?.depth ?? 0) + 1}
        aria-selected={selected()}
        aria-expanded={isFolder() && hasContent(row.key)
          ? expanded()
          : undefined}
        tabIndex={tabStop() === row.key
          ? 0
          : -1}
        onKeyDown={event => onKeyDown(event, row.key)}
        onFocus={(event) => {
          if (event.target === event.currentTarget)
            setFocusedKey(row.key)
        }}
      >
        <div
          ref={setMenuAnchor}
          class={styles.treeRow}
          classList={{ [styles.treeRowSelected]: selected() }}
          style={{ 'padding-left': `calc(var(--space-2) + ${(entry()?.depth ?? 0) * INDENT_PX}px)` }}
          onClick={() => {
            focusKey(row.key)
            select(row.key)
          }}
        >
          <Show
            when={isFolder() && hasContent(row.key)}
            fallback={<span class={chevronPlaceholder} />}
          >
            {/* The keyboard opens a subgroup with the arrow keys, so the chevron serves the pointer only. */}
            <span
              class={styles.treeToggle}
              data-tree-toggle
              onClick={(event) => {
                event.stopPropagation()
                focusKey(row.key)
                setExpanded(row.key, !expanded())
              }}
            >
              <Icon
                icon={ChevronRight}
                size="sm"
                class={expanded()
                  ? `${chevron} ${chevronExpanded}`
                  : chevron}
              />
            </span>
          </Show>
          <Icon
            icon={icon()}
            size="sm"
            class={isFolder()
              ? artifactGroupFolderIcon
              : styles.entryIcon}
          />
          <ClippedText
            text={name()}
            class={styles.treeName}
            {...(title()
              ? { detail: title() }
              : {})}
          />
          <Show
            when={isFolder()}
            fallback={<span class="badge compact" data-variant="secondary">{`v${revision()?.ordinal ?? 0}`}</span>}
          >
            <span class={styles.treeDetail}>
              {isRoot()
                ? props.group.itemCount
                : entry()?.folder?.entry.value.itemCount}
            </span>
          </Show>
          <Show when={canOpenInTab()}>
            <IconButton
              class={styles.treeAction}
              icon={ExternalLink}
              iconSize="xs"
              size="sm"
              title="Open Group in Tab"
              tabIndex={tabStop() === row.key
                ? 0
                : -1}
              onClick={(event: MouseEvent) => {
                event.stopPropagation()
                openInTab()
              }}
            />
          </Show>
        </div>
        <Show when={canOpenInTab()}>
          {/* It stays outside the row, because a click in the menu must not select the row. */}
          <DropdownMenu contextMenuFor={menuAnchor} contextMenuKeyboardTarget={() => elements.get(row.key)}>
            <button type="button" role="menuitem" onClick={openInTab}>Open Group in Tab</button>
          </DropdownMenu>
        </Show>
        <Show when={isFolder() && expanded() && childKeys().length > 0}>
          <ul role="group" class={styles.treeList}>
            <For each={childKeys()}>{key => <Row key={key} />}</For>
          </ul>
        </Show>
      </li>
    )
  }

  return (
    <ul role="tree" class={styles.treeList} aria-label={props.group.title}>
      <Row key={rootKey()} />
    </ul>
  )
}
