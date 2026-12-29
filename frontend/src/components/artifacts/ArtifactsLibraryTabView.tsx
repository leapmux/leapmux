import type { JSX } from 'solid-js'
import type {
  ArtifactCatalogEntry,
  ArtifactCatalogWorkerTarget,
  CatalogGroupEntry,
  CatalogOpenHandlers,
  OpenArtifactTabInfo,
} from './artifactCatalog'
import type { LibraryRow } from './libraryGroups'
import type { LibraryFocus } from './libraryPosition'
import Check from 'lucide-solid/icons/check'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import CornerDownRight from 'lucide-solid/icons/corner-down-right'
import CornerUpLeft from 'lucide-solid/icons/corner-up-left'
import Download from 'lucide-solid/icons/download'
import ExternalLink from 'lucide-solid/icons/external-link'
import Eye from 'lucide-solid/icons/eye'
import EyeOff from 'lucide-solid/icons/eye-off'
import FolderOpen from 'lucide-solid/icons/folder-open'
import LinkHorizontal from 'lucide-solid/icons/link-horizontal'
import { createMemo, createSelector, createSignal, createUniqueId, For, Show } from 'solid-js'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { RefreshButton } from '~/components/common/RefreshButton'
import { showWarnToast } from '~/components/common/Toast'
import { chevron, chevronExpanded, chevronPlaceholder } from '~/components/tree/sharedTree.css'
import { useIsMobileLayout } from '~/hooks/useIsMobileLayout'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { formatBytes } from '~/lib/formatBytes'
import { browserLinkOrigin } from '~/lib/systemInfo'
import { extractUrlHost } from '~/lib/url'
import { srOnly } from '~/styles/shared.css'
import {
  canOpenCatalogEntryAsChild,
  catalogEntryInfo,
  catalogEntryKey,
  catalogEntryOpenVerb,
  catalogItemDetails,
  compareIsoTimestamps,
  copyCatalogEntryLink,
  createArtifactCatalogController,
  downloadCatalogEntry,
  hideCatalogEntries,
  openCatalogEntry,
  openCatalogEntryAsChild,
  revealCatalogEntryOrigin,
  unhideCatalogEntries,
} from './artifactCatalog'
import { ArtifactCatalogLoadMoreFooter, ArtifactCatalogStatus } from './ArtifactCatalogStates'
import { ArtifactEntryIcons } from './ArtifactEntryIcons'
import { ArtifactKindFilterMenu, ArtifactWorkerFilterMenu } from './ArtifactKindFilterMenu'
import { artifactActionGhost, artifactActionOutline, artifactTableSortButton } from './artifacts.css'
import * as styles from './artifactsLibrary.css'
import { createLibraryGroups } from './libraryGroups'
import { createLibraryPosition } from './libraryPosition'

type SortColumn = 'title' | 'kind' | 'version' | 'source' | 'worker' | 'updated' | 'size'

const labelCollator = new Intl.Collator(undefined, { sensitivity: 'base' })

const INDENT_PX = 16

export interface ArtifactsLibraryTabViewProps extends CatalogOpenHandlers {
  workers: readonly ArtifactCatalogWorkerTarget[]
  workspaceId: string
  workspaceArchived?: boolean | undefined
  visible: boolean
  takeFocus?: () => LibraryFocus | undefined
  openArtifacts?: ReadonlyMap<string, OpenArtifactTabInfo> | undefined
  onRevealOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string) => void | Promise<boolean>) | undefined
}

function sourceLabel(entry: ArtifactCatalogEntry): string {
  if (entry.kind === 'group') {
    return entry.group.origin?.messageSeq
      ? `Chat #${entry.group.origin.messageSeq}`
      : 'Library'
  }
  const summary = entry.summary
  const provenance = summary.latest?.revision?.provenance?.source
  if (provenance?.case === 'browser') {
    const host = extractUrlHost(provenance.value.sanitizedUrl)
    return host
      ? `Browser · ${host}`
      : 'Browser'
  }
  if (summary.latest?.origin?.messageSeq && summary.latest.origin.messageSeq > 0n)
    return `Chat #${summary.latest.origin.messageSeq}`
  if (summary.sourcePath)
    return summary.sourcePath.split(/[/\\]/u).pop() || summary.sourcePath
  return 'Library'
}

/** The kind column. A group also states how many artifacts it holds. */
function kindText(entry: ArtifactCatalogEntry): string {
  const { kindLabel } = catalogItemDetails(entry)
  return entry.kind === 'group'
    ? `${kindLabel} (${entry.group.itemCount})`
    : kindLabel
}

function versionText(entry: ArtifactCatalogEntry): string {
  const { ordinal } = catalogItemDetails(entry)
  return ordinal === undefined
    ? '—'
    : `v${ordinal}`
}

const NOTE_TEXT = {
  loading: 'Loading…',
  failed: 'Could not load this group.',
  incomplete: 'This group has more entries. Open it in a tab, or search for an entry.',
  empty: 'This group is empty.',
} as const satisfies Record<Extract<LibraryRow, { kind: 'note' }>['note'], string>

export function ArtifactsLibraryTabView(props: ArtifactsLibraryTabViewProps): JSX.Element {
  const [sortColumn, setSortColumn] = createSignal<SortColumn>('updated')
  const [sortDirection, setSortDirection] = createSignal<'ascending' | 'descending'>('descending')
  const [selectedKeys, setSelectedKeys] = createSignal<Set<string>>(new Set())
  const [lastClickedKey, setLastClickedKey] = createSignal<string>()
  const [mutating, setMutating] = createSignal(false)

  const isSelectedKey = createSelector(
    selectedKeys,
    (key: string, set: ReadonlySet<string>) => set.has(key),
  )

  const clearSelection = () => {
    setSelectedKeys(new Set<string>())
    setLastClickedKey(undefined)
  }

  const pageVisible = useDocumentVisibility()
  const visible = createMemo(() => pageVisible() && props.visible)
  let reloadGroups: ((workerId: string, presentRootGroupIds: ReadonlySet<string>) => void) | undefined
  const catalog = createArtifactCatalogController({
    workspaceId: () => props.workspaceId,
    beforeEntriesChange,

    workers: () => props.workers,
    visible,
    loadErrorMessage: 'Could not load artifacts from this Worker.',
    onResetPage: resetPage,
    onWorkerRefresh: (workerId) => {
      const presentRootGroupIds = new Set<string>()
      for (const entry of catalog.entries()) {
        if (entry.workerId === workerId && entry.kind === 'group')
          presentRootGroupIds.add(entry.group.rootGroupId || entry.group.groupId)
      }
      reloadGroups?.(workerId, presentRootGroupIds)
    },
  })

  const linkOrigin = () => browserLinkOrigin()
  const isMobile = useIsMobileLayout()
  const multiWorker = createMemo(() => props.workers.length > 1)

  const groups = createLibraryGroups({
    includeHidden: catalog.showHidden,
  })
  reloadGroups = (workerId, presentRootGroupIds) => groups.reload(workerId, presentRootGroupIds)

  const sortedEntries = createMemo(() => {
    const raw = catalog.entries()
    const col = sortColumn()
    const direction = sortDirection()
    if (col === 'updated' && direction === 'descending')
      return raw
    const dir = direction === 'ascending'
      ? 1
      : -1
    if (col === 'source') {
      const labeled = raw.map(entry => ({
        entry,
        label: sourceLabel(entry),
      }))
      labeled.sort((a, b) => dir * labelCollator.compare(a.label, b.label))
      return labeled.map(item => item.entry)
    }
    const keyed = raw.map(entry => ({ entry, details: catalogItemDetails(entry) }))
    keyed.sort((a, b) => {
      switch (col) {
        case 'title':
          return dir * labelCollator.compare(a.details.title, b.details.title)
        case 'kind':
          return dir * labelCollator.compare(a.details.kindLabel, b.details.kindLabel)
        case 'version':
          return dir * Number((a.details.ordinal ?? 0n) - (b.details.ordinal ?? 0n))
        case 'worker':
          return dir * labelCollator.compare(a.entry.workerName || a.entry.workerId, b.entry.workerName || b.entry.workerId)
        case 'size':
          return dir * Number(a.details.size - b.details.size)
        case 'updated':
        default:
          return dir * compareIsoTimestamps(a.details.updatedAt, b.details.updatedAt)
      }
    })
    return keyed.map(item => item.entry)
  })

  const rows = createMemo<LibraryRow[]>(previous => groups.rows(sortedEntries(), previous), [])
  const topLevelRows = createMemo(() => rows().filter(row => row.kind === 'entry' && row.depth === 0) as Extract<LibraryRow, { kind: 'entry' }>[])
  /** The rows below each top-level group, which its card shows on a narrow screen. */
  const rowsBelow = createMemo(() => {
    const below = new Map<string, LibraryRow[]>()
    let current: LibraryRow[] = []
    for (const row of rows()) {
      if (row.depth === 0) {
        current = []
        below.set(row.key, current)
      }
      else {
        current.push(row)
      }
    }
    return below
  })

  let body: HTMLDivElement | undefined
  const position = createLibraryPosition({
    body: () => body,
    takeFocus: () => props.takeFocus?.(),
    order: () => rows().map(row => row.key),
    awaitingRows: catalog.awaitingRows,
    mobile: isMobile,
    visible,
  })

  function resetPage() {
    position.reset()
    groups.reset()
    clearSelection()
  }

  function beforeEntriesChange() {
    position.capture()
    return () => {
      const keys = new Set(catalog.entries().map(catalogEntryKey))
      setSelectedKeys(previous => new Set([...previous].filter(key => keys.has(key))))
      setLastClickedKey(key => key && keys.has(key)
        ? key
        : undefined)
      position.restore()
    }
  }

  function toggleSort(column: SortColumn) {
    position.reset()
    if (sortColumn() === column) {
      setSortDirection(d => d === 'ascending'
        ? 'descending'
        : 'ascending')
    }
    else {
      setSortColumn(column)
      setSortDirection(column === 'updated' || column === 'size' || column === 'version'
        ? 'descending'
        : 'ascending')
    }
  }

  function handleRowSelect(key: string, event: MouseEvent) {
    const ordered = sortedEntries()
      .map(catalogEntryKey)
      .filter(Boolean)
    const next = new Set(selectedKeys())
    if (event.shiftKey && lastClickedKey()) {
      const start = ordered.indexOf(lastClickedKey()!)
      const end = ordered.indexOf(key)
      if (start >= 0 && end >= 0) {
        const [lo, hi] = start <= end
          ? [start, end]
          : [end, start]
        for (let i = lo; i <= hi; i++)
          next.add(ordered[i]!)
      }
      else {
        next.add(key)
      }
    }
    else if (event.metaKey || event.ctrlKey) {
      if (next.has(key))
        next.delete(key)
      else
        next.add(key)
    }
    else {
      if (next.size === 1 && next.has(key)) {
        next.clear()
      }
      else {
        next.clear()
        next.add(key)
      }
    }
    setLastClickedKey(key)
    setSelectedKeys(next)
  }

  function toggleCheckbox(key: string, checked: boolean) {
    const next = new Set(selectedKeys())
    if (checked)
      next.add(key)
    else
      next.delete(key)
    setLastClickedKey(key)
    setSelectedKeys(next)
  }

  const selectedEntries = createMemo(() => {
    const keys = selectedKeys()
    return sortedEntries().filter(e => keys.has(catalogEntryKey(e)))
  })

  async function runMutation(work: () => Promise<void>, failureMessage: string) {
    if (mutating())
      return
    setMutating(true)
    try {
      await work()
    }
    catch (err: unknown) {
      showWarnToast(failureMessage, err)
    }
    finally {
      setMutating(false)
    }
  }

  async function changeSelected(
    accepts: (entry: ArtifactCatalogEntry) => boolean,
    apply: (workerId: string, entries: ArtifactCatalogEntry[]) => Promise<void>,
    failureMessage: string,
  ) {
    const byWorker = new Map<string, ArtifactCatalogEntry[]>()
    for (const entry of selectedEntries().filter(accepts))
      byWorker.set(entry.workerId, [...(byWorker.get(entry.workerId) ?? []), entry])
    if (byWorker.size === 0)
      return
    await runMutation(async () => {
      const results = await Promise.allSettled([...byWorker].map(([id, entries]) => apply(id, entries)))
      const failure = results.find(result => result.status === 'rejected')
      if (failure)
        throw failure.reason
      clearSelection()
    }, failureMessage)
  }

  const isHidden = (entry: ArtifactCatalogEntry) => catalogItemDetails(entry).hidden
  const hideSelected = () => changeSelected(entry => !isHidden(entry), hideCatalogEntries, 'Could not hide the selected entries.')
  const restoreSelected = () => changeSelected(isHidden, unhideCatalogEntries, 'Could not restore the selected entries.')
  const entryNoun = (entry: ArtifactCatalogEntry) => entry.kind === 'group'
    ? 'group'
    : 'artifact'
  const hideOne = (entry: ArtifactCatalogEntry) =>
    runMutation(() => hideCatalogEntries(entry.workerId, [entry]), `Could not hide ${entryNoun(entry)}.`)
  const unhideOne = (entry: ArtifactCatalogEntry) =>
    runMutation(() => unhideCatalogEntries(entry.workerId, [entry]), `Could not restore ${entryNoun(entry)}.`)

  const columns = createMemo<readonly { key: SortColumn, label: string }[]>(() => [
    { key: 'title', label: 'Title' },
    { key: 'kind', label: 'Kind' },
    { key: 'version', label: 'Version' },
    { key: 'source', label: 'Source' },
    ...(multiWorker()
      ? [
          { key: 'worker' as const, label: 'Worker' },
        ]
      : []),
    { key: 'updated', label: 'Updated' },
    { key: 'size', label: 'Size' },
  ])

  /** The actions of a table row, or of a card on a narrow screen. `status` is the last part of a card. */
  const renderRowActions = (
    entry: ArtifactCatalogEntry,
    info: () => ReturnType<typeof catalogEntryInfo>,
    card?: { status: JSX.Element },
  ) => {
    const verb = () => catalogEntryOpenVerb(info(), props.workspaceArchived)
    const openTitle = () => verb() === 'Focus Open Tab'
      ? `Focus Open Tab for ${info().title}`
      : `${verb()} ${info().title}`
    // A touch screen cannot hover over an icon, so the card of a group shows the names of its two main actions.
    const labeled = card !== undefined && entry.kind === 'group'
    return (
      <div class={labeled
        ? styles.libraryCardActions
        : styles.libraryRowActions}
      >
        <Show
          when={labeled}
          fallback={(
            <IconButton
              icon={ExternalLink}
              data-artifact-row-action="open"
              size="sm"
              title={openTitle()}
              onClick={() => openCatalogEntry(entry, props)}
            />
          )}
        >
          <button
            type="button"
            class={artifactActionOutline}
            data-artifact-row-action="open"
            onClick={() => openCatalogEntry(entry, props)}
          >
            {verb() === 'Open'
              ? 'Open in Tab'
              : verb()}
          </button>
          <button
            type="button"
            class={artifactActionOutline}
            data-artifact-row-action="download"
            onClick={() => void downloadCatalogEntry(entry)}
          >
            Download Archive
          </button>
        </Show>
        <Show when={!props.workspaceArchived && canOpenCatalogEntryAsChild(entry, props)}>
          <IconButton
            icon={CornerDownRight}
            data-artifact-row-action="open-child"
            size="sm"
            title="Open as Child Tab…"
            onClick={() => openCatalogEntryAsChild(entry, props)}
          />
        </Show>
        <Show when={info().origin?.agentId && props.onRevealOrigin}>
          <IconButton
            icon={CornerUpLeft}
            data-artifact-row-action="reveal-origin"
            size="sm"
            title="Back to Message"
            onClick={() => revealCatalogEntryOrigin(entry, info().origin, props.onRevealOrigin)}
          />
        </Show>
        <Show when={linkOrigin()}>
          <IconButton
            icon={LinkHorizontal}
            data-artifact-row-action="copy-link"
            size="sm"
            title={entry.kind === 'group'
              ? 'Copy Group Link'
              : 'Copy Version Link'}
            onClick={() => void copyCatalogEntryLink(entry, props.workspaceId, linkOrigin())}
          />
        </Show>
        <Show when={!labeled}>
          <IconButton
            icon={Download}
            data-artifact-row-action="download"
            size="sm"
            title={entry.kind === 'group'
              ? `Download Archive of ${info().title}`
              : `Download ${info().title}`}
            onClick={() => void downloadCatalogEntry(entry)}
          />
        </Show>
        <Show when={!props.workspaceArchived}>
          <Show
            when={!info().hidden}
            fallback={(
              <IconButton
                icon={Eye}
                data-artifact-row-action="restore"
                size="sm"
                title={`Restore ${info().title}`}
                onClick={() => void unhideOne(entry)}
              />
            )}
          >
            <IconButton
              icon={EyeOff}
              data-artifact-row-action="hide"
              size="sm"
              title={`Hide ${info().title}`}
              onClick={() => void hideOne(entry)}
            />
          </Show>
        </Show>
        {card?.status}
      </div>
    )
  }

  /** The row that the Tab key reaches. The arrow keys move it, and never change the selection. */
  const [focusRowKey, setFocusRowKey] = createSignal<string>()
  const entryRows = createMemo(() => rows().filter(row => row.kind === 'entry'))
  const tabStop = createMemo(() => {
    const key = focusRowKey()
    return entryRows().some(row => row.key === key)
      ? key
      : entryRows()[0]?.key
  })
  const focusRow = (row: Extract<LibraryRow, { kind: 'entry' }> | undefined) => {
    if (!row)
      return
    const { id } = catalogEntryInfo(row.entry, undefined)
    setFocusRowKey(row.key)
    body?.querySelector<HTMLElement>(
      `[data-artifact-row="${CSS.escape(id)}"][data-artifact-worker="${CSS.escape(row.entry.workerId)}"]`,
    )?.focus()
  }

  function handleRowKeyDown(row: Extract<LibraryRow, { kind: 'entry' }>, event: KeyboardEvent) {
    // A key on a button or on the checkbox inside the row belongs to that control.
    if (event.target !== event.currentTarget || event.altKey || event.ctrlKey || event.metaKey)
      return
    const list = entryRows()
    const index = list.indexOf(row)
    const group = row.entry.kind === 'group'
      ? row.entry
      : undefined
    switch (event.key) {
      case 'ArrowDown':
        focusRow(list[index + 1])
        break
      case 'ArrowUp':
        focusRow(list[index - 1])
        break
      case 'Home':
        focusRow(list[0])
        break
      case 'End':
        focusRow(list.at(-1))
        break
      case 'ArrowRight':
        if (group && !groups.isExpanded(group))
          groups.toggle(group)
        else if (group && (list[index + 1]?.depth ?? 0) > row.depth)
          focusRow(list[index + 1])
        break
      case 'ArrowLeft':
        if (group && groups.isExpanded(group))
          groups.toggle(group)
        else
          focusRow(list.find(candidate => candidate.key === row.parentKey))
        break
      case 'Enter':
        openCatalogEntry(row.entry, props)
        break
      case ' ':
        if (row.depth > 0)
          return
        toggleCheckbox(row.key, !isSelectedKey(row.key))
        break
      default:
        return
    }
    event.preventDefault()
  }

  const renderBadges = (info: () => ReturnType<typeof catalogEntryInfo>) => (
    <Show when={info().openBadge || info().hidden}>
      <span class={styles.libraryBadges}>
        <Show when={info().openBadge}>
          {badge => <span class="badge compact" data-variant="success">{badge()}</span>}
        </Show>
        <Show when={info().hidden}>
          <span class="badge compact" data-variant="secondary">Hidden</span>
        </Show>
      </span>
    </Show>
  )

  const renderEntryIcons = (entry: ArtifactCatalogEntry) => (
    <ArtifactEntryIcons
      entry={entry}
      showWorker={multiWorker()}
      icon={entry.kind === 'group' && groups.isExpanded(entry)
        ? FolderOpen
        : catalogItemDetails(entry).icon}
    />
  )

  const renderNote = (row: Extract<LibraryRow, { kind: 'note' }>) => (
    <span class={styles.libraryNote}>
      {NOTE_TEXT[row.note]}
      <Show when={row.note === 'failed'}>
        <button type="button" class={artifactActionGhost} onClick={() => groups.retry(row.group)}>Retry</button>
      </Show>
    </span>
  )

  const renderNoteRow = (row: Extract<LibraryRow, { kind: 'note' }>) => (
    <tr class={styles.libraryRow} aria-level={row.depth + 1}>
      <td class={styles.libraryTd} />
      <td class={styles.libraryTd} colSpan={columns().length + 1} style={{ 'padding-left': `calc(${row.depth * INDENT_PX + 28}px + var(--space-2))` }}>
        {renderNote(row)}
      </td>
    </tr>
  )

  const renderEntryRow = (row: Extract<LibraryRow, { kind: 'entry' }>) => {
    const { entry, depth } = row
    const group = entry.kind === 'group'
      ? entry
      : undefined
    const info = createMemo(() => catalogEntryInfo(entry, props.openArtifacts))
    const isSelected = () => depth === 0 && isSelectedKey(row.key)
    return (
      <tr
        class={[
          styles.libraryRow,
          depth > 0
            ? styles.libraryChildRow
            : '',
          isSelected()
            ? styles.libraryRowSelected
            : '',
          info().isActive
            ? styles.libraryRowActive
            : '',
        ].filter(Boolean).join(' ')}
        aria-level={depth + 1}
        aria-expanded={group
          ? groups.isExpanded(group)
          : undefined}
        tabIndex={tabStop() === row.key
          ? 0
          : -1}
        data-artifact-row={info().id}
        data-artifact-worker={entry.workerId}
        data-artifact-row-action="row"
        data-active={info().isActive
          ? 'true'
          : undefined}
        onFocus={() => setFocusRowKey(row.key)}
        onKeyDown={e => handleRowKeyDown(row, e)}
        onClick={(e) => {
          if ((e.target as HTMLElement).closest('button, input'))
            return
          if (depth === 0)
            handleRowSelect(row.key, e)
          else if (group)
            groups.toggle(group)
        }}
      >
        <td class={styles.libraryTd}>
          <Show when={depth === 0}>
            <input
              type="checkbox"
              aria-label={`Select ${info().title}`}
              data-artifact-row-action="select"
              checked={isSelected()}
              onChange={e => toggleCheckbox(row.key, e.currentTarget.checked)}
            />
          </Show>
        </td>
        <td class={styles.libraryTd}>
          <div class={styles.libraryTitleCell} style={{ 'padding-left': `${depth * INDENT_PX}px` }}>
            <Show when={group} fallback={<span class={chevronPlaceholder} />}>
              {current => (
                <IconButton
                  icon={ChevronRight}
                  size="sm"
                  class={groups.isExpanded(current())
                    ? `${chevron} ${chevronExpanded}`
                    : chevron}
                  data-artifact-row-action="toggle"
                  title={groups.isExpanded(current())
                    ? 'Collapse Group'
                    : 'Expand Group'}
                  onClick={() => groups.toggle(current())}
                />
              )}
            </Show>
            <div class={styles.libraryTitle}>
              {renderEntryIcons(entry)}
              <button
                type="button"
                class={styles.libraryTitleButton}
                data-artifact-row-action="open-title"
                onClick={() => openCatalogEntry(entry, props)}
              >
                <span>{info().title}</span>
              </button>
              {renderBadges(info)}
            </div>
          </div>
        </td>
        <td class={styles.libraryTd}>{kindText(entry)}</td>
        <td class={styles.libraryTd}>{versionText(entry)}</td>
        <td class={styles.libraryTd}>{sourceLabel(entry)}</td>
        <Show when={multiWorker()}>
          <td class={styles.libraryWorkerCell}>
            <span class={`badge compact ${styles.libraryWorkerBadge}`} data-variant="secondary">
              <ClippedText text={entry.workerName || entry.workerId} focusWhenClipped class={styles.libraryWorkerLabel} />
            </span>
          </td>
        </Show>
        <td class={`${styles.libraryTd} ${styles.libraryNumeric}`}>
          <RelativeTime timestamp={info().updatedAt} fallback="—" class={styles.libraryTime} />
        </td>
        <td class={`${styles.libraryTd} ${styles.libraryNumeric}`}>{formatBytes(info().size)}</td>
        <td class={styles.libraryTd}>{renderRowActions(entry, info)}</td>
      </tr>
    )
  }

  /** One line inside the card of an open group. */
  const renderMobileChild = (row: LibraryRow) => {
    const indent = { 'padding-left': `calc(${(row.depth - 1) * INDENT_PX}px + var(--space-1))` }
    if (row.kind === 'note')
      return <li class={styles.libraryMobileChild} style={indent}>{renderNote(row)}</li>
    const { entry } = row
    const info = () => catalogEntryInfo(entry, props.openArtifacts)
    return (
      <li class={styles.libraryMobileChild} style={indent}>
        <button
          type="button"
          class={styles.libraryMobileChildMain}
          aria-expanded={entry.kind === 'group'
            ? groups.isExpanded(entry)
            : undefined}
          onClick={() => {
            if (entry.kind === 'group')
              groups.toggle(entry)
            else
              openCatalogEntry(entry, props)
          }}
        >
          {renderEntryIcons(entry)}
          <span class={styles.libraryTitleText}>
            {entry.kind === 'group'
              ? `${info().title} (${entry.group.itemCount})`
              : info().title}
          </span>
        </button>
        <Show
          when={entry.kind === 'group'}
          fallback={<span class="badge compact" data-variant="secondary">{versionText(entry)}</span>}
        >
          <button
            type="button"
            class={artifactActionGhost}
            aria-label={`Open ${info().title}`}
            onClick={() => openCatalogEntry(entry, props)}
          >
            Open
          </button>
        </Show>
      </li>
    )
  }

  const renderMobileCard = (entry: ArtifactCatalogEntry) => {
    const info = createMemo(() => catalogEntryInfo(entry, props.openArtifacts))
    const key = catalogEntryKey(entry)
    const group: CatalogGroupEntry | undefined = entry.kind === 'group'
      ? entry
      : undefined
    const isSelected = () => isSelectedKey(key)
    const selectionId = createUniqueId()
    const selectionStatus = (
      <Show when={isSelected()}>
        <span id={selectionId} class={styles.librarySelection}>
          <Icon icon={Check} size="xs" aria-hidden="true" />
          Selected
        </span>
      </Show>
    )
    return (
      <div
        class={styles.libraryMobileCard}
        classList={{
          [styles.libraryRowSelected]: isSelected(),
          [styles.libraryRowActive]: !isSelected() && info().isActive,
        }}
        data-artifact-mobile-row={info().id}
        data-artifact-worker={entry.workerId}
      >
        <div class={styles.libraryMobileCardHeader}>
          <span class={styles.libraryTitle}>
            {renderEntryIcons(entry)}
            <button
              type="button"
              class={styles.libraryTitleButton}
              data-artifact-row-action="open-title"
              aria-describedby={isSelected()
                ? selectionId
                : undefined}
              onClick={() => openCatalogEntry(entry, props)}
            >
              <span>{info().title}</span>
            </button>
          </span>
          <Show when={group}>
            {current => (
              <button
                type="button"
                class={artifactActionOutline}
                data-artifact-row-action="toggle"
                aria-expanded={groups.isExpanded(current())}
                onClick={() => groups.toggle(current())}
              >
                {groups.isExpanded(current())
                  ? 'Collapse'
                  : 'Expand'}
              </button>
            )}
          </Show>
        </div>
        <div class={styles.libraryMobileCardMeta}>
          <div class={styles.libraryMobileSummary}>
            <span>{kindText(entry)}</span>
            <Show when={!group}><span>{versionText(entry)}</span></Show>
            {renderBadges(info)}
          </div>
          <span>{sourceLabel(entry)}</span>
          <Show when={multiWorker()}>
            <span class={`badge compact ${styles.libraryWorkerBadge}`} data-variant="secondary">{entry.workerName || entry.workerId}</span>
          </Show>
          <span class={styles.libraryNumeric}>
            <RelativeTime timestamp={info().updatedAt} fallback="—" class={styles.libraryTime} />
          </span>
          <span class={styles.libraryNumeric}>{formatBytes(info().size)}</span>
        </div>
        {renderRowActions(entry, info, { status: selectionStatus })}
        <Show when={rowsBelow().get(key)?.length}>
          <ul class={styles.libraryMobileChildren} aria-label={`Contents of ${info().title}`}>
            <For each={rowsBelow().get(key)}>{renderMobileChild}</For>
          </ul>
        </Show>
      </div>
    )
  }

  return (
    <section class={styles.libraryRoot} aria-label="Artifacts Library" data-testid="artifacts-library-tab">
      <header class={styles.libraryHeader}>
        <div class={styles.libraryControls}>
          <input
            type="search"
            class={styles.librarySearchInput}
            aria-label="Search artifacts"
            placeholder="Search artifacts…"
            value={catalog.search()}
            onInput={e => catalog.setSearch(e.currentTarget.value)}
          />
          <ArtifactKindFilterMenu value={catalog.kindFilter()} onChange={catalog.setKindFilter} />
          <PillGroup
            label="Artifact scope"
            options={[
              { key: 'workspace', label: 'This workspace' },
              { key: 'worker', label: 'All on Worker' },
            ] as const}
            selectedKey={catalog.scope()}
            onSelect={catalog.setScope}
            small
          />
          <Show when={multiWorker() || catalog.workerFilter()}>
            <ArtifactWorkerFilterMenu
              workers={props.workers}
              value={catalog.workerFilter()}
              onChange={catalog.setWorkerFilter}
            />
          </Show>
          <label class={styles.libraryCheckboxLabel}>
            <input
              type="checkbox"
              aria-label="Show hidden"
              checked={catalog.showHidden()}
              onChange={e => catalog.setShowHidden(e.currentTarget.checked)}
            />
            <span>Show hidden</span>
          </label>
        </div>
        <div class={styles.libraryControls}>
          <RefreshButton
            size="md"
            loading={catalog.loading()}
            title="Refresh Artifacts"
            onClick={catalog.triggerRefresh}
          />
        </div>
      </header>

      <Show when={selectedEntries().length > 0}>
        <div class={styles.libraryBatchBar} role="region" aria-label="Selection actions">
          <span>{`${selectedEntries().length} selected`}</span>
          <Show when={!props.workspaceArchived && selectedEntries().some(e => !isHidden(e))}>
            <button type="button" class={artifactActionOutline} disabled={mutating()} onClick={() => void hideSelected()}>
              Hide Selected
            </button>
          </Show>
          <Show when={!props.workspaceArchived && selectedEntries().some(isHidden)}>
            <button type="button" class={artifactActionOutline} disabled={mutating()} onClick={() => void restoreSelected()}>
              Restore Selected
            </button>
          </Show>
          <button type="button" class={artifactActionOutline} onClick={clearSelection}>
            Clear
          </button>
        </div>
      </Show>

      <div class={srOnly} role="status" aria-live="polite">{groups.announcement()}</div>
      <div ref={body} class={styles.libraryBody}>
        <ArtifactCatalogStatus
          catalog={catalog}
          emptyMessage={!props.workers.some(worker => !worker.offline)
            ? 'No online Worker is connected to this workspace.'
            : catalog.hasActiveFilters()
              ? 'No artifacts match the current filter.'
              : 'No artifacts saved yet. Publish via CLI, save a file from File Viewer, or turn a chat visual into an artifact.'}
        />

        <Show when={!catalog.error() && sortedEntries().length > 0}>
          <Show
            when={!isMobile()}
            fallback={(
              <div class={styles.libraryMobileList} data-testid="artifacts-library-mobile-list">
                <For each={topLevelRows()}>
                  {({ entry }) => renderMobileCard(entry)}
                </For>
              </div>
            )}
          >
            <table class={styles.libraryTable} role="treegrid" aria-label="Artifacts">
              <thead>
                <tr>
                  <th class={styles.libraryTh} scope="col" aria-label="Select" />
                  <For each={columns()}>
                    {col => (
                      <th
                        class={styles.libraryTh}
                        scope="col"
                        aria-sort={sortColumn() === col.key
                          ? sortDirection()
                          : 'none'}
                      >
                        <button
                          type="button"
                          class={artifactTableSortButton}
                          onClick={() => toggleSort(col.key)}
                        >
                          {col.label}
                        </button>
                      </th>
                    )}
                  </For>
                  <th class={styles.libraryTh} scope="col">Actions</th>
                </tr>
              </thead>
              <tbody>
                <For each={rows()}>
                  {row => row.kind === 'note'
                    ? renderNoteRow(row)
                    : renderEntryRow(row)}
                </For>
              </tbody>
            </table>
          </Show>

          <ArtifactCatalogLoadMoreFooter catalog={catalog} />
        </Show>
      </div>
    </section>
  )
}
