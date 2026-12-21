import type { JSX } from 'solid-js'
import type {
  ArtifactCatalogEntry,
  ArtifactCatalogWorkerTarget,
  OpenArtifactTabInfo,
} from './artifactCatalog'
import type { LibraryFocus } from './libraryPosition'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import Check from 'lucide-solid/icons/check'
import CornerDownRight from 'lucide-solid/icons/corner-down-right'
import CornerUpLeft from 'lucide-solid/icons/corner-up-left'
import Download from 'lucide-solid/icons/download'
import ExternalLink from 'lucide-solid/icons/external-link'
import Eye from 'lucide-solid/icons/eye'
import EyeOff from 'lucide-solid/icons/eye-off'
import LinkHorizontal from 'lucide-solid/icons/link-horizontal'
import { createMemo, createSelector, createSignal, createUniqueId, For, Show } from 'solid-js'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { RefreshButton } from '~/components/common/RefreshButton'
import { showWarnToast } from '~/components/common/Toast'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { useIsMobileLayout } from '~/hooks/useIsMobileLayout'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { formatBytes } from '~/lib/formatBytes'
import { browserLinkOrigin } from '~/lib/systemInfo'
import { extractUrlHost } from '~/lib/url'
import {
  artifactEntryKey,
  artifactKindLabel,
  catalogEntryHideItem,
  catalogEntryInfo,
  catalogEntryOpenVerb,
  compareIsoTimestamps,
  copyCatalogEntryLink,
  createArtifactCatalogController,
  downloadCatalogArtifact,
  hideCatalogArtifacts,
  openCatalogEntry,
  openCatalogEntryAsChild,
  revealCatalogEntryOrigin,
  unhideCatalogArtifacts,
} from './artifactCatalog'
import { ArtifactCatalogLoadMoreFooter, ArtifactCatalogStatus } from './ArtifactCatalogStates'
import { ArtifactKindFilterMenu, ArtifactWorkerFilterMenu } from './ArtifactKindFilterMenu'
import { artifactActionOutline, artifactTableSortButton } from './artifacts.css'
import * as styles from './artifactsLibrary.css'
import { createLibraryPosition } from './libraryPosition'

type SortColumn = 'title' | 'kind' | 'version' | 'source' | 'worker' | 'updated' | 'size'

const labelCollator = new Intl.Collator(undefined, { sensitivity: 'base' })

export interface ArtifactsLibraryTabViewProps {
  workers: readonly ArtifactCatalogWorkerTarget[]
  workspaceId: string
  workspaceArchived?: boolean | undefined
  visible: boolean
  takeFocus?: () => LibraryFocus | undefined
  openArtifacts?: ReadonlyMap<string, OpenArtifactTabInfo> | undefined
  onOpenArtifact: (workerId: string, address: ArtifactAddress, title?: string) => void
  onOpenArtifactAsChild?: ((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined
  onRevealOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string) => void | Promise<boolean>) | undefined
}

function sourceLabel(entry: ArtifactCatalogEntry): string {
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
  const catalog = createArtifactCatalogController({
    workspaceId: () => props.workspaceId,
    beforeEntriesChange,

    workers: () => props.workers,
    visible,
    loadErrorMessage: 'Could not load artifacts from this Worker.',
    onResetPage: resetPage,
  })

  const linkOrigin = () => browserLinkOrigin()
  const isMobile = useIsMobileLayout()
  const multiWorker = createMemo(() => props.workers.length > 1)

  const entryKey = (entry: ArtifactCatalogEntry) =>
    artifactEntryKey(entry.workerId, entry.summary.latest?.revision?.ref?.artifactId ?? '')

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
    return raw.toSorted((a, b) => {
      const revA = a.summary.latest?.revision
      const revB = b.summary.latest?.revision
      switch (col) {
        case 'title':
          return dir * labelCollator.compare(revA?.title ?? '', revB?.title ?? '')
        case 'kind':
          return dir * labelCollator.compare(
            artifactKindLabel(revA?.kind ?? ArtifactKind.UNSPECIFIED),
            artifactKindLabel(revB?.kind ?? ArtifactKind.UNSPECIFIED),
          )
        case 'version':
          return dir * Number((revA?.ordinal ?? 0n) - (revB?.ordinal ?? 0n))
        case 'worker':
          return dir * labelCollator.compare(a.workerName || a.workerId, b.workerName || b.workerId)
        case 'size':
          return dir * Number((revA?.sourceSize ?? 0n) - (revB?.sourceSize ?? 0n))
        case 'updated':
        default:
          return dir * compareIsoTimestamps(revA?.createdAt ?? '', revB?.createdAt ?? '')
      }
    })
  })

  let body: HTMLDivElement | undefined
  const position = createLibraryPosition({
    body: () => body,
    takeFocus: () => props.takeFocus?.(),
    order: () => sortedEntries().map(entryKey),
    awaitingRows: catalog.awaitingRows,
    mobile: isMobile,
    visible,
  })

  function resetPage() {
    position.reset()
    clearSelection()
  }

  function beforeEntriesChange() {
    position.capture()
    return () => {
      const keys = new Set(catalog.entries().map(entryKey))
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
      .map(entryKey)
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
    return sortedEntries().filter(e => keys.has(entryKey(e)))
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

  async function mutateSelectedByWorker<T>(
    extract: (entry: ArtifactCatalogEntry) => T | undefined,
    apply: (workerId: string, items: T[]) => Promise<void>,
    failureMessage: string,
  ) {
    const byWorker = new Map<string, T[]>()
    for (const entry of selectedEntries()) {
      const item = extract(entry)
      if (item === undefined)
        continue
      const list = byWorker.get(entry.workerId) ?? []
      list.push(item)
      byWorker.set(entry.workerId, list)
    }
    if (byWorker.size === 0)
      return
    await runMutation(async () => {
      const results = await Promise.allSettled([...byWorker].map(([id, items]) => apply(id, items)))
      const failure = results.find(result => result.status === 'rejected')
      if (failure)
        throw failure.reason
      clearSelection()
    }, failureMessage)
  }

  const hideSelected = () => mutateSelectedByWorker(
    entry => entry.summary.hidden
      ? undefined
      : catalogEntryHideItem(entry),
    hideCatalogArtifacts,
    'Could not hide selected artifacts.',
  )

  const restoreSelected = () => mutateSelectedByWorker(
    (entry) => {
      if (!entry.summary.hidden)
        return undefined
      const artifactId = entry.summary.latest?.revision?.ref?.artifactId ?? ''
      return artifactId || undefined
    },
    unhideCatalogArtifacts,
    'Could not restore selected artifacts.',
  )

  const hideOne = (entry: ArtifactCatalogEntry) => {
    const item = catalogEntryHideItem(entry)
    if (!item)
      return Promise.resolve()
    return runMutation(
      () => hideCatalogArtifacts(entry.workerId, [item]),
      'Could not hide artifact.',
    )
  }

  const unhideOne = (entry: ArtifactCatalogEntry) => {
    const id = entry.summary.latest?.revision?.ref?.artifactId
    if (!id)
      return Promise.resolve()
    return runMutation(
      () => unhideCatalogArtifacts(entry.workerId, [id]),
      'Could not restore artifact.',
    )
  }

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

  const renderRowActions = (entry: ArtifactCatalogEntry, status?: JSX.Element) => {
    const info = () => catalogEntryInfo(entry, props.openArtifacts)
    const openTitle = () => {
      const label = info().title
      const verb = catalogEntryOpenVerb(info(), props.workspaceArchived)
      return verb === 'Focus open tab'
        ? `Focus open tab for ${label}`
        : `${verb} ${label}`
    }
    return (
      <div class={styles.libraryRowActions}>
        <IconButton
          icon={ExternalLink}
          data-artifact-row-action="open"
          size="sm"
          title={openTitle()}
          onClick={() => openCatalogEntry(entry, props.onOpenArtifact)}
        />
        <Show when={!props.workspaceArchived && props.onOpenArtifactAsChild}>
          <IconButton
            icon={CornerDownRight}
            data-artifact-row-action="open-child"
            size="sm"
            title="Open as child tab…"
            onClick={() => openCatalogEntryAsChild(entry, info().title, props.onOpenArtifactAsChild)}
          />
        </Show>
        <Show when={info().origin?.agentId && props.onRevealOrigin}>
          <IconButton
            icon={CornerUpLeft}
            data-artifact-row-action="reveal-origin"
            size="sm"
            title="Back to message"
            onClick={() => revealCatalogEntryOrigin(entry, info().origin, props.onRevealOrigin)}
          />
        </Show>
        <Show when={linkOrigin()}>
          <IconButton
            icon={LinkHorizontal}
            data-artifact-row-action="copy-link"
            size="sm"
            title="Copy revision link"
            onClick={() => void copyCatalogEntryLink(entry, props.workspaceId, linkOrigin())}
          />
        </Show>
        <IconButton
          icon={Download}
          data-artifact-row-action="download"
          size="sm"
          title={`Download ${info().title}`}
          onClick={() => void downloadCatalogArtifact(entry.workerId, entry.summary)}
        />
        <Show when={!props.workspaceArchived}>
          <Show
            when={!entry.summary.hidden}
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
        {status}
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
              { key: 'worker', label: 'All on worker' },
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
            title="Refresh artifacts"
            onClick={catalog.triggerRefresh}
          />
        </div>
      </header>

      <Show when={selectedEntries().length > 0}>
        <div class={styles.libraryBatchBar} role="region" aria-label="Selection actions">
          <span>{`${selectedEntries().length} selected`}</span>
          <Show when={!props.workspaceArchived && selectedEntries().some(e => !e.summary.hidden)}>
            <button type="button" class={artifactActionOutline} disabled={mutating()} onClick={() => void hideSelected()}>
              Hide Selected
            </button>
          </Show>
          <Show when={!props.workspaceArchived && selectedEntries().some(e => e.summary.hidden)}>
            <button type="button" class={artifactActionOutline} disabled={mutating()} onClick={() => void restoreSelected()}>
              Restore Selected
            </button>
          </Show>
          <button type="button" class={artifactActionOutline} onClick={clearSelection}>
            Clear
          </button>
        </div>
      </Show>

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
                <For each={sortedEntries()}>
                  {(entry) => {
                    const info = () => catalogEntryInfo(entry, props.openArtifacts)
                    const isSelected = () => isSelectedKey(info().key)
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
                        data-artifact-mobile-row={info().artifactId}
                        data-artifact-worker={entry.workerId}
                      >
                        <div class={styles.libraryMobileCardHeader}>
                          <button
                            type="button"
                            class={styles.libraryTitleButton}
                            data-artifact-row-action="open-title"
                            aria-describedby={isSelected()
                              ? selectionId
                              : undefined}
                            onClick={() => openCatalogEntry(entry, props.onOpenArtifact)}
                          >
                            <span>{info().title}</span>
                          </button>
                          <Show when={info().openBadge}>
                            {badge => <span class={`badge compact ${styles.libraryStatus}`} data-variant="success">{badge()}</span>}
                          </Show>
                        </div>
                        <div class={styles.libraryMobileCardMeta}>
                          <span>{artifactKindLabel(info().rev?.kind ?? ArtifactKind.UNSPECIFIED)}</span>
                          <span>{`v${info().rev?.ordinal ?? 1n}`}</span>
                          <span>{sourceLabel(entry)}</span>
                          <Show when={multiWorker()}>
                            <span class={`badge compact ${styles.libraryWorkerBadge}`} data-variant="secondary">{entry.workerName || entry.workerId}</span>
                          </Show>
                          <span class={styles.libraryNumeric}>
                            <RelativeTime timestamp={info().rev?.createdAt ?? ''} fallback="—" class={styles.libraryTime} />
                          </span>
                          <span class={styles.libraryNumeric}>{formatBytes(info().rev?.sourceSize ?? 0n)}</span>
                          <Show when={entry.summary.hidden}>
                            <span class={`badge compact ${styles.libraryStatus}`} data-variant="secondary">Hidden</span>
                          </Show>
                        </div>
                        {renderRowActions(entry, selectionStatus)}
                      </div>
                    )
                  }}
                </For>
              </div>
            )}
          >
            <table class={styles.libraryTable} aria-label="Artifacts">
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
                <For each={sortedEntries()}>
                  {(entry) => {
                    const info = () => catalogEntryInfo(entry, props.openArtifacts)
                    const isSelected = () => isSelectedKey(info().key)
                    return (
                      <tr
                        class={[
                          styles.libraryRow,
                          isSelected()
                            ? styles.libraryRowSelected
                            : '',
                          info().isActive
                            ? styles.libraryRowActive
                            : '',
                        ].filter(Boolean).join(' ')}
                        data-artifact-row={info().artifactId}
                        data-artifact-worker={entry.workerId}
                        data-active={info().isActive
                          ? 'true'
                          : undefined}
                        onClick={(e) => {
                          if ((e.target as HTMLElement).closest('button, input'))
                            return
                          handleRowSelect(info().key, e)
                        }}
                      >
                        <td class={styles.libraryTd}>
                          <input
                            type="checkbox"
                            aria-label={`Select ${info().title}`}
                            data-artifact-row-action="select"
                            checked={isSelected()}
                            onChange={e => toggleCheckbox(info().key, e.currentTarget.checked)}
                          />
                        </td>
                        <td class={styles.libraryTd}>
                          <button
                            type="button"
                            class={styles.libraryTitleButton}
                            data-artifact-row-action="open-title"
                            onClick={() => openCatalogEntry(entry, props.onOpenArtifact)}
                          >
                            <span>{info().title}</span>
                          </button>
                          <Show when={info().openBadge}>
                            {badge => <span class={`badge compact ${styles.libraryStatus}`} data-variant="success">{badge()}</span>}
                          </Show>
                          <Show when={entry.summary.hidden}>
                            <span class={`badge compact ${styles.libraryStatus}`} data-variant="secondary">Hidden</span>
                          </Show>
                        </td>
                        <td class={styles.libraryTd}>{artifactKindLabel(info().rev?.kind ?? ArtifactKind.UNSPECIFIED)}</td>
                        <td class={styles.libraryTd}>{`v${info().rev?.ordinal ?? 1n}`}</td>
                        <td class={styles.libraryTd}>{sourceLabel(entry)}</td>
                        <Show when={multiWorker()}>
                          <td class={styles.libraryWorkerCell}>
                            <span class={`badge compact ${styles.libraryWorkerBadge}`} data-variant="secondary">
                              <ClippedText text={entry.workerName || entry.workerId} focusWhenClipped class={styles.libraryWorkerLabel} />
                            </span>
                          </td>
                        </Show>
                        <td class={`${styles.libraryTd} ${styles.libraryNumeric}`}>
                          <RelativeTime timestamp={info().rev?.createdAt ?? ''} fallback="—" class={styles.libraryTime} />
                        </td>
                        <td class={`${styles.libraryTd} ${styles.libraryNumeric}`}>{formatBytes(info().rev?.sourceSize ?? 0n)}</td>
                        <td class={styles.libraryTd}>{renderRowActions(entry)}</td>
                      </tr>
                    )
                  }}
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
