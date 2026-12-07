import type { JSX } from 'solid-js'
import type {
  ArtifactCatalogEntry,
  ArtifactCatalogWorkerTarget,
  OpenArtifactTabInfo,
} from './artifactCatalog'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import CornerDownRight from 'lucide-solid/icons/corner-down-right'
import CornerUpLeft from 'lucide-solid/icons/corner-up-left'
import Download from 'lucide-solid/icons/download'
import ExternalLink from 'lucide-solid/icons/external-link'
import Eye from 'lucide-solid/icons/eye'
import EyeOff from 'lucide-solid/icons/eye-off'
import Link2 from 'lucide-solid/icons/link-2'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import { createMemo, createSignal, For, Show } from 'solid-js'
import { IconButton } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { showWarnToast } from '~/components/common/Toast'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { useIsMobileLayout } from '~/hooks/useIsMobileLayout'
import { formatCompactAge } from '~/lib/dateFormat'
import { formatBytes } from '~/lib/formatBytes'
import { browserLinkOrigin } from '~/lib/systemInfo'
import {
  artifactEntryKey,
  artifactKindLabel,
  artifactSummaryAddress,
  createArtifactCatalogController,
  downloadCatalogArtifact,
  hideCatalogArtifacts,
  openArtifactBadgeLabel,
  unhideCatalogArtifacts,
} from './artifactCatalog'
import { ArtifactKindFilterMenu, ArtifactWorkerFilterMenu } from './ArtifactKindFilterMenu'
import { copyArtifactRevisionLink } from './artifactLinks'
import { ArtifactPreviewDialog } from './ArtifactPreviewDialog'
import { artifactActionOutline, artifactTableSortButton } from './artifacts.css'
import * as styles from './artifactsLibrary.css'

type SortColumn = 'title' | 'kind' | 'version' | 'source' | 'worker' | 'updated' | 'size'

export interface ArtifactsLibraryTabViewProps {
  workers: readonly ArtifactCatalogWorkerTarget[]
  workspaceId: string
  workspaceArchived?: boolean | undefined
  visible: boolean
  openArtifacts?: ReadonlyMap<string, OpenArtifactTabInfo> | undefined
  onOpenArtifact: (workerId: string, address: ArtifactAddress) => void
  onOpenArtifactAsChild?: ((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined
  onRevealOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string) => void) | undefined
}

function sourceLabel(entry: ArtifactCatalogEntry): string {
  const summary = entry.summary
  if (summary.latest?.origin?.messageSeq && summary.latest.origin.messageSeq > 0n)
    return `Chat #${summary.latest.origin.messageSeq}`
  if (summary.sourcePath)
    return summary.sourcePath.split(/[/\\]/u).pop() || summary.sourcePath
  return 'Library'
}

function formatUpdatedAt(iso: string): string {
  if (!iso)
    return '—'
  const date = new Date(iso)
  if (Number.isNaN(date.getTime()))
    return '—'
  return formatCompactAge(date)
}

export function ArtifactsLibraryTabView(props: ArtifactsLibraryTabViewProps): JSX.Element {
  const [sortColumn, setSortColumn] = createSignal<SortColumn>('updated')
  const [sortDirection, setSortDirection] = createSignal<'ascending' | 'descending'>('descending')
  const [selectedKeys, setSelectedKeys] = createSignal<Set<string>>(new Set())
  const [lastClickedKey, setLastClickedKey] = createSignal<string>()
  const [mutating, setMutating] = createSignal(false)
  const [previewTarget, setPreviewTarget] = createSignal<{
    workerId: string
    address: ArtifactAddress
    title: string
  }>()

  const catalog = createArtifactCatalogController({
    workers: () => props.workers,
    visible: () => props.visible,
    loadErrorMessage: 'Could not load artifacts from this Worker.',
    onResetPage: () => setSelectedKeys(new Set<string>()),
  })

  const linkOrigin = () => browserLinkOrigin()
  const isMobile = useIsMobileLayout()
  const multiWorker = createMemo(() => props.workers.length > 1)

  const entryKey = (entry: ArtifactCatalogEntry) =>
    artifactEntryKey(entry.workerId, entry.summary.latest?.revision?.ref?.artifactId ?? '')

  const sortedEntries = createMemo(() => {
    const col = sortColumn()
    const dir = sortDirection() === 'ascending'
      ? 1
      : -1
    return catalog.entries().toSorted((a, b) => {
      const revA = a.summary.latest?.revision
      const revB = b.summary.latest?.revision
      switch (col) {
        case 'title':
          return dir * (revA?.title ?? '').localeCompare(revB?.title ?? '', undefined, { sensitivity: 'base' })
        case 'kind':
          return dir * artifactKindLabel(revA?.kind ?? ArtifactKind.UNSPECIFIED)
            .localeCompare(artifactKindLabel(revB?.kind ?? ArtifactKind.UNSPECIFIED))
        case 'version':
          return dir * Number((revA?.ordinal ?? 0n) - (revB?.ordinal ?? 0n))
        case 'source':
          return dir * sourceLabel(a).localeCompare(sourceLabel(b), undefined, { sensitivity: 'base' })
        case 'worker':
          return dir * (a.workerName || a.workerId).localeCompare(b.workerName || b.workerId, undefined, { sensitivity: 'base' })
        case 'size':
          return dir * Number((revA?.sourceSize ?? 0n) - (revB?.sourceSize ?? 0n))
        case 'updated':
        default:
          return dir * (revA?.createdAt ?? '').localeCompare(revB?.createdAt ?? '')
      }
    })
  })

  function toggleSort(column: SortColumn) {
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

  function openEntry(entry: ArtifactCatalogEntry) {
    const addr = artifactSummaryAddress(entry.summary)
    const rev = entry.summary.latest?.revision
    const artifactId = rev?.ref?.artifactId ?? ''
    const revId = rev?.ref?.revisionId ?? ''
    if (!addr || !artifactId)
      return
    const openInfo = props.openArtifacts?.get(artifactEntryKey(entry.workerId, artifactId))
    if (revId && openInfo?.tabForRevision(revId)) {
      props.onOpenArtifact(entry.workerId, addr)
      return
    }
    if (props.workspaceArchived) {
      setPreviewTarget({
        workerId: entry.workerId,
        address: addr,
        title: rev?.title || 'Artifact',
      })
      return
    }
    props.onOpenArtifact(entry.workerId, addr)
  }

  async function hideSelected() {
    const byWorker = new Map<string, { artifactId: string, title: string }[]>()
    for (const entry of selectedEntries()) {
      if (entry.summary.hidden)
        continue
      const artifactId = entry.summary.latest?.revision?.ref?.artifactId ?? ''
      if (!artifactId)
        continue
      const list = byWorker.get(entry.workerId) ?? []
      list.push({ artifactId, title: entry.summary.latest?.revision?.title ?? 'Artifact' })
      byWorker.set(entry.workerId, list)
    }
    if (byWorker.size === 0 || mutating())
      return
    setMutating(true)
    try {
      await Promise.all([
        ...byWorker.entries(),
      ].map(([wId, targets]) => hideCatalogArtifacts(wId, targets)))
      setSelectedKeys(new Set<string>())
    }
    catch (err: unknown) {
      showWarnToast('Could not hide selected artifacts.', err)
    }
    finally {
      setMutating(false)
    }
  }

  async function restoreSelected() {
    const byWorker = new Map<string, string[]>()
    for (const entry of selectedEntries()) {
      if (!entry.summary.hidden)
        continue
      const artifactId = entry.summary.latest?.revision?.ref?.artifactId ?? ''
      if (!artifactId)
        continue
      const list = byWorker.get(entry.workerId) ?? []
      list.push(artifactId)
      byWorker.set(entry.workerId, list)
    }
    if (byWorker.size === 0 || mutating())
      return
    setMutating(true)
    try {
      await Promise.all([
        ...byWorker.entries(),
      ].map(([wId, ids]) => unhideCatalogArtifacts(wId, ids)))
      setSelectedKeys(new Set<string>())
    }
    catch (err: unknown) {
      showWarnToast('Could not restore selected artifacts.', err)
    }
    finally {
      setMutating(false)
    }
  }

  async function copySummaryLink(entry: ArtifactCatalogEntry) {
    const ref = entry.summary.latest?.revision?.ref
    if (!ref?.artifactId || !ref.revisionId)
      return
    await copyArtifactRevisionLink({
      workspaceId: props.workspaceId,
      workerId: entry.workerId,
      artifactId: ref.artifactId,
      revisionId: ref.revisionId,
      sourceKind: 'library',
      sourceId: '',
    }, linkOrigin())
  }

  async function hideOne(entry: ArtifactCatalogEntry) {
    const id = entry.summary.latest?.revision?.ref?.artifactId
    if (!id || mutating())
      return
    setMutating(true)
    try {
      await hideCatalogArtifacts(entry.workerId, [
        { artifactId: id, title: entry.summary.latest?.revision?.title ?? 'Artifact' },
      ])
    }
    catch (err: unknown) {
      showWarnToast('Could not hide artifact.', err)
    }
    finally {
      setMutating(false)
    }
  }

  async function unhideOne(entry: ArtifactCatalogEntry) {
    const id = entry.summary.latest?.revision?.ref?.artifactId
    if (!id || mutating())
      return
    setMutating(true)
    try {
      await unhideCatalogArtifacts(entry.workerId, [id])
    }
    catch (err: unknown) {
      showWarnToast('Could not restore artifact.', err)
    }
    finally {
      setMutating(false)
    }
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

  const renderRowActions = (entry: ArtifactCatalogEntry) => {
    const rev = () => entry.summary.latest?.revision
    const origin = () => entry.summary.latest?.origin
    const artifactId = () => rev()?.ref?.artifactId ?? ''
    const revId = () => rev()?.ref?.revisionId ?? ''
    const openInfo = () => props.openArtifacts?.get(artifactEntryKey(entry.workerId, artifactId()))
    const hasLatestOpen = () => Boolean(revId() && openInfo()?.tabForRevision(revId()))
    const openTitle = () => {
      const label = rev()?.title || 'Artifact'
      if (hasLatestOpen())
        return `Focus open tab for ${label}`
      if (props.workspaceArchived)
        return `Preview ${label}`
      return `Open ${label}`
    }
    return (
      <div class={styles.libraryRowActions}>
        <IconButton
          icon={ExternalLink}
          size="sm"
          title={openTitle()}
          onClick={() => openEntry(entry)}
        />
        <Show when={!props.workspaceArchived && props.onOpenArtifactAsChild}>
          <IconButton
            icon={CornerDownRight}
            size="sm"
            title="Open as child tab…"
            onClick={() => {
              const addr = artifactSummaryAddress(entry.summary)
              if (addr)
                props.onOpenArtifactAsChild?.(entry.workerId, addr, rev()?.title || 'Artifact')
            }}
          />
        </Show>
        <Show when={origin()?.agentId && props.onRevealOrigin}>
          <IconButton
            icon={CornerUpLeft}
            size="sm"
            title="Back to message"
            onClick={() => {
              const o = origin()
              if (o?.agentId)
                props.onRevealOrigin?.(entry.workerId, o.agentId, o.messageSeq, o.messageId)
            }}
          />
        </Show>
        <Show when={linkOrigin()}>
          <IconButton
            icon={Link2}
            size="sm"
            title="Copy revision link"
            onClick={() => void copySummaryLink(entry)}
          />
        </Show>
        <IconButton
          icon={Download}
          size="sm"
          title={`Download ${rev()?.title || 'Artifact'}`}
          onClick={() => void downloadCatalogArtifact(entry.workerId, entry.summary)}
        />
        <Show when={!props.workspaceArchived}>
          <Show
            when={!entry.summary.hidden}
            fallback={(
              <IconButton
                icon={Eye}
                size="sm"
                title={`Restore ${rev()?.title || 'Artifact'}`}
                onClick={() => void unhideOne(entry)}
              />
            )}
          >
            <IconButton
              icon={EyeOff}
              size="sm"
              title={`Hide ${rev()?.title || 'Artifact'}`}
              onClick={() => void hideOne(entry)}
            />
          </Show>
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
              { key: 'worker', label: 'All on worker' },
            ] as const}
            selectedKey={catalog.scope()}
            onSelect={catalog.setScope}
            small
          />
          <Show when={multiWorker()}>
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
          <IconButton
            icon={RefreshCw}
            size="md"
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
              Hide selected
            </button>
          </Show>
          <Show when={!props.workspaceArchived && selectedEntries().some(e => e.summary.hidden)}>
            <button type="button" class={artifactActionOutline} disabled={mutating()} onClick={() => void restoreSelected()}>
              Restore selected
            </button>
          </Show>
          <button type="button" class={artifactActionOutline} onClick={() => setSelectedKeys(new Set())}>
            Clear
          </button>
        </div>
      </Show>

      <div class={styles.libraryBody}>
        <Show when={catalog.error()}>
          {msg => (
            <div class={styles.libraryEmptyState}>
              <p role="alert">{msg()}</p>
              <button type="button" class={artifactActionOutline} onClick={catalog.triggerRefresh}>
                Retry
              </button>
            </div>
          )}
        </Show>

        <Show when={!catalog.error() && catalog.loading() && sortedEntries().length === 0}>
          <p class={styles.libraryEmptyState} role="status">Loading artifacts…</p>
        </Show>

        <Show when={!catalog.error() && !catalog.loading() && sortedEntries().length === 0}>
          <p class={styles.libraryEmptyState}>
            {catalog.search().trim() || catalog.kindFilter() !== ArtifactKind.UNSPECIFIED
              ? 'No artifacts match the current filter.'
              : 'No artifacts saved yet. Publish via CLI, save a file from File Viewer, or turn a chat visual into an artifact.'}
          </p>
        </Show>

        <Show when={!catalog.error() && sortedEntries().length > 0}>
          <Show
            when={!isMobile()}
            fallback={(
              <div class={styles.libraryMobileList} data-testid="artifacts-library-mobile-list">
                <For each={sortedEntries()}>
                  {(entry) => {
                    const rev = () => entry.summary.latest?.revision
                    const artifactId = () => rev()?.ref?.artifactId ?? ''
                    const revId = () => rev()?.ref?.revisionId ?? ''
                    const key = () => entryKey(entry)
                    const openInfo = () => props.openArtifacts?.get(key())
                    const isActive = () => Boolean(openInfo()?.activeTab)
                    const openBadge = () => openArtifactBadgeLabel(openInfo(), revId())
                    return (
                      <div
                        class={[
                          styles.libraryMobileCard,
                          isActive()
                            ? styles.libraryRowActive
                            : '',
                        ].filter(Boolean).join(' ')}
                        data-artifact-mobile-row={artifactId()}
                        data-artifact-worker={entry.workerId}
                      >
                        <div class={styles.libraryMobileCardHeader}>
                          <button
                            type="button"
                            class={styles.libraryTitleButton}
                            onClick={() => openEntry(entry)}
                          >
                            <span>{rev()?.title || 'Artifact'}</span>
                          </button>
                          <Show when={openBadge()}>
                            {badge => <span class={styles.libraryOpenBadge}>{badge()}</span>}
                          </Show>
                        </div>
                        <div class={styles.libraryMobileCardMeta}>
                          <span>{artifactKindLabel(rev()?.kind ?? ArtifactKind.UNSPECIFIED)}</span>
                          <span>{`v${rev()?.ordinal ?? 1n}`}</span>
                          <span>{sourceLabel(entry)}</span>
                          <Show when={multiWorker()}>
                            <span class={styles.libraryWorkerBadge}>{entry.workerName || entry.workerId}</span>
                          </Show>
                          <span>{formatUpdatedAt(rev()?.createdAt ?? '')}</span>
                          <span>{formatBytes(Number(rev()?.sourceSize ?? 0n))}</span>
                          <Show when={entry.summary.hidden}>
                            <span class={styles.libraryHiddenBadge}>Hidden</span>
                          </Show>
                        </div>
                        {renderRowActions(entry)}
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
                    const rev = () => entry.summary.latest?.revision
                    const artifactId = () => rev()?.ref?.artifactId ?? ''
                    const revId = () => rev()?.ref?.revisionId ?? ''
                    const key = () => entryKey(entry)
                    const isSelected = () => selectedKeys().has(key())
                    const openInfo = () => props.openArtifacts?.get(key())
                    const isActive = () => Boolean(openInfo()?.activeTab)
                    const openBadge = () => openArtifactBadgeLabel(openInfo(), revId())
                    return (
                      <tr
                        class={[
                          styles.libraryRow,
                          isSelected()
                            ? styles.libraryRowSelected
                            : '',
                          isActive()
                            ? styles.libraryRowActive
                            : '',
                        ].filter(Boolean).join(' ')}
                        data-artifact-row={artifactId()}
                        data-artifact-worker={entry.workerId}
                        data-active={isActive()
                          ? 'true'
                          : undefined}
                        onClick={(e) => {
                          if ((e.target as HTMLElement).closest('button, input'))
                            return
                          handleRowSelect(key(), e)
                        }}
                      >
                        <td class={styles.libraryTd}>
                          <input
                            type="checkbox"
                            aria-label={`Select ${rev()?.title || 'Artifact'}`}
                            checked={isSelected()}
                            onChange={e => toggleCheckbox(key(), e.currentTarget.checked)}
                          />
                        </td>
                        <td class={styles.libraryTd}>
                          <button
                            type="button"
                            class={styles.libraryTitleButton}
                            onClick={() => openEntry(entry)}
                          >
                            <span>{rev()?.title || 'Artifact'}</span>
                          </button>
                          <Show when={openBadge()}>
                            {badge => <span class={styles.libraryOpenBadge}>{badge()}</span>}
                          </Show>
                          <Show when={entry.summary.hidden}>
                            <span class={styles.libraryHiddenBadge}>Hidden</span>
                          </Show>
                        </td>
                        <td class={styles.libraryTd}>{artifactKindLabel(rev()?.kind ?? ArtifactKind.UNSPECIFIED)}</td>
                        <td class={styles.libraryTd}>{`v${rev()?.ordinal ?? 1n}`}</td>
                        <td class={styles.libraryTd}>{sourceLabel(entry)}</td>
                        <Show when={multiWorker()}>
                          <td class={styles.libraryTd}>
                            <span class={styles.libraryWorkerBadge}>{entry.workerName || entry.workerId}</span>
                          </td>
                        </Show>
                        <td class={styles.libraryTd}>{formatUpdatedAt(rev()?.createdAt ?? '')}</td>
                        <td class={styles.libraryTd}>{formatBytes(Number(rev()?.sourceSize ?? 0n))}</td>
                        <td class={styles.libraryTd}>{renderRowActions(entry)}</td>
                      </tr>
                    )
                  }}
                </For>
              </tbody>
            </table>
          </Show>

          <Show when={catalog.hasMore()}>
            <div class={styles.libraryFooter}>
              <button
                type="button"
                class={artifactActionOutline}
                disabled={catalog.loadingMore()}
                onClick={() => void catalog.loadMore()}
              >
                {catalog.loadingMore()
                  ? 'Loading…'
                  : 'Load more'}
              </button>
            </div>
          </Show>
        </Show>
      </div>

      <Show when={previewTarget()} keyed>
        {target => (
          <ArtifactPreviewDialog
            workerId={target.workerId}
            workspaceId={props.workspaceId}
            address={target.address}
            initialTitle={target.title}
            onClose={() => setPreviewTarget(undefined)}
            onRevealOrigin={props.onRevealOrigin}
          />
        )}
      </Show>
    </section>
  )
}
