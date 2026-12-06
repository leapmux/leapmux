import type { JSX } from 'solid-js'
import type { ArtifactAddress, ArtifactSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import CornerUpLeft from 'lucide-solid/icons/corner-up-left'
import ExternalLink from 'lucide-solid/icons/external-link'
import Eye from 'lucide-solid/icons/eye'
import EyeOff from 'lucide-solid/icons/eye-off'
import Link2 from 'lucide-solid/icons/link-2'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import { createEffect, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { IconButton } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatCompactAge } from '~/lib/dateFormat'
import { formatBytes } from '~/lib/formatBytes'
import { browserLinkOrigin } from '~/lib/systemInfo'
import {
  ARTIFACT_FILTER_KINDS,
  artifactKindLabel,
  artifactSummaryAddress,
  fetchArtifactCatalogPage,
  hideCatalogArtifacts,
  unhideCatalogArtifacts,
} from './artifactCatalog'
import { onArtifactHistoryChange } from './artifactHistory'
import { artifactLinkHash } from './artifactLinks'
import { artifactActionOutline, artifactTableSortButton } from './artifacts.css'
import * as styles from './artifactsLibrary.css'

type SortColumn = 'title' | 'kind' | 'version' | 'source' | 'updated' | 'size'
type ScopeMode = 'workspace' | 'worker'

export interface ArtifactsLibraryTabViewProps {
  workerId: string
  workspaceId: string
  workspaceArchived?: boolean | undefined
  workspaceAgentIds?: readonly string[] | undefined
  workspaceWorkingDirs?: readonly string[] | undefined
  visible: boolean
  onOpenArtifact: (address: ArtifactAddress) => void
  onRevealOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string) => void) | undefined
}

function sourceLabel(summary: ArtifactSummary): string {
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
  const [search, setSearch] = createSignal('')
  const [kindFilter, setKindFilter] = createSignal<ArtifactKind>(ArtifactKind.UNSPECIFIED)
  const [scope, setScope] = createSignal<ScopeMode>('workspace')
  const [showHidden, setShowHidden] = createSignal(false)
  const [sortColumn, setSortColumn] = createSignal<SortColumn>('updated')
  const [sortDirection, setSortDirection] = createSignal<'ascending' | 'descending'>('descending')
  const [items, setItems] = createSignal<ArtifactSummary[]>([])
  const [nextCursor, setNextCursor] = createSignal('')
  const [loading, setLoading] = createSignal(false)
  const [loadingMore, setLoadingMore] = createSignal(false)
  const [error, setError] = createSignal('')
  const [selectedIds, setSelectedIds] = createSignal<Set<string>>(new Set())
  const [lastClickedId, setLastClickedId] = createSignal<string>()
  const [mutating, setMutating] = createSignal(false)
  const [refreshTick, setRefreshTick] = createSignal(0)

  const linkOrigin = () => browserLinkOrigin()

  const queryParams = createMemo(() => {
    const kind = kindFilter()
    const inWorkspace = scope() === 'workspace'
    return {
      kinds: kind === ArtifactKind.UNSPECIFIED
        ? undefined
        : [kind],
      query: search().trim() || undefined,
      agentIds: inWorkspace && props.workspaceAgentIds && props.workspaceAgentIds.length > 0
        ? props.workspaceAgentIds
        : undefined,
      workingDirs: inWorkspace && props.workspaceWorkingDirs && props.workspaceWorkingDirs.length > 0
        ? props.workspaceWorkingDirs
        : undefined,
      includeHidden: showHidden(),
      limit: 50,
    }
  })

  let requestController: AbortController | undefined
  onCleanup(() => requestController?.abort())

  async function loadPage(cursor: string, append: boolean) {
    if (!props.workerId) {
      setItems([])
      setNextCursor('')
      setError('')
      return
    }
    requestController?.abort()
    const controller = new AbortController()
    requestController = controller
    if (append)
      setLoadingMore(true)
    else
      setLoading(true)
    setError('')
    try {
      const page = await fetchArtifactCatalogPage(props.workerId, queryParams(), {
        cursor,
        signal: controller.signal,
      })
      if (controller.signal.aborted)
        return
      setItems(page.items)
      setNextCursor(page.nextCursor)
      if (!append)
        setSelectedIds(new Set<string>())
    }
    catch {
      if (!controller.signal.aborted)
        setError('Could not load artifacts from this Worker.')
    }
    finally {
      if (!controller.signal.aborted) {
        setLoading(false)
        setLoadingMore(false)
      }
    }
  }

  createEffect(() => {
    if (!props.visible || !props.workerId)
      return
    void queryParams()
    void refreshTick()
    void loadPage('', false)
  })

  createEffect(() => {
    if (!props.visible || !props.workerId)
      return
    const unsubscribe = onArtifactHistoryChange(props.workerId, undefined, () => {
      setRefreshTick(n => n + 1)
    })
    onCleanup(unsubscribe)
  })

  const sortedItems = createMemo(() => {
    const col = sortColumn()
    const dir = sortDirection() === 'ascending'
      ? 1
      : -1
    return items().toSorted((a, b) => {
      const revA = a.latest?.revision
      const revB = b.latest?.revision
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

  function handleRowSelect(artifactId: string, event: MouseEvent) {
    const ordered = sortedItems()
      .map(s => s.latest?.revision?.ref?.artifactId ?? '')
      .filter(Boolean)
    const next = new Set(selectedIds())
    if (event.shiftKey && lastClickedId()) {
      const start = ordered.indexOf(lastClickedId()!)
      const end = ordered.indexOf(artifactId)
      if (start >= 0 && end >= 0) {
        const [lo, hi] = start <= end
          ? [start, end]
          : [end, start]
        for (let i = lo; i <= hi; i++)
          next.add(ordered[i]!)
      }
      else {
        next.add(artifactId)
      }
    }
    else if (event.metaKey || event.ctrlKey) {
      if (next.has(artifactId))
        next.delete(artifactId)
      else
        next.add(artifactId)
    }
    else {
      if (next.size === 1 && next.has(artifactId)) {
        next.clear()
      }
      else {
        next.clear()
        next.add(artifactId)
      }
    }
    setLastClickedId(artifactId)
    setSelectedIds(next)
  }

  function toggleCheckbox(artifactId: string, checked: boolean) {
    const next = new Set(selectedIds())
    if (checked)
      next.add(artifactId)
    else
      next.delete(artifactId)
    setLastClickedId(artifactId)
    setSelectedIds(next)
  }

  const selectedSummaries = createMemo(() => {
    const ids = selectedIds()
    return sortedItems().filter((s) => {
      const id = s.latest?.revision?.ref?.artifactId
      return Boolean(id) && ids.has(id!)
    })
  })

  async function hideSelected() {
    const targets = selectedSummaries()
      .filter(s => !s.hidden)
      .map(s => ({
        artifactId: s.latest?.revision?.ref?.artifactId ?? '',
        title: s.latest?.revision?.title ?? 'Artifact',
      }))
      .filter(t => t.artifactId !== '')
    if (targets.length === 0 || mutating())
      return
    setMutating(true)
    try {
      await hideCatalogArtifacts(props.workerId, targets)
      setSelectedIds(new Set<string>())
    }
    catch (err: unknown) {
      showWarnToast('Could not hide selected artifacts.', err)
    }
    finally {
      setMutating(false)
    }
  }

  async function restoreSelected() {
    const ids = selectedSummaries()
      .filter(s => s.hidden)
      .map(s => s.latest?.revision?.ref?.artifactId ?? '')
      .filter(Boolean)
    if (ids.length === 0 || mutating())
      return
    setMutating(true)
    try {
      await unhideCatalogArtifacts(props.workerId, ids)
      setSelectedIds(new Set<string>())
    }
    catch (err: unknown) {
      showWarnToast('Could not restore selected artifacts.', err)
    }
    finally {
      setMutating(false)
    }
  }

  async function copySummaryLink(summary: ArtifactSummary) {
    const targetOrigin = linkOrigin()
    const ref = summary.latest?.revision?.ref
    if (!targetOrigin || !ref?.artifactId || !ref.revisionId)
      return
    const hash = artifactLinkHash({
      workspaceId: props.workspaceId,
      workerId: props.workerId,
      artifactId: ref.artifactId,
      revisionId: ref.revisionId,
      sourceKind: 'library',
      sourceId: '',
    })
    const copied = await copyTextToClipboard(new URL(`/${hash}`, targetOrigin).href)
    if (copied)
      showInfoToast('Revision link copied.')
    else
      showWarnToast('Could not copy the revision link.')
  }

  async function hideOne(summary: ArtifactSummary) {
    const id = summary.latest?.revision?.ref?.artifactId
    if (!id || mutating())
      return
    setMutating(true)
    try {
      await hideCatalogArtifacts(props.workerId, [
        { artifactId: id, title: summary.latest?.revision?.title ?? 'Artifact' },
      ])
    }
    catch (err: unknown) {
      showWarnToast('Could not hide artifact.', err)
    }
    finally {
      setMutating(false)
    }
  }

  async function unhideOne(summary: ArtifactSummary) {
    const id = summary.latest?.revision?.ref?.artifactId
    if (!id || mutating())
      return
    setMutating(true)
    try {
      await unhideCatalogArtifacts(props.workerId, [id])
    }
    catch (err: unknown) {
      showWarnToast('Could not restore artifact.', err)
    }
    finally {
      setMutating(false)
    }
  }

  const columns: readonly { key: SortColumn, label: string }[] = [
    { key: 'title', label: 'Title' },
    { key: 'kind', label: 'Kind' },
    { key: 'version', label: 'Version' },
    { key: 'source', label: 'Source' },
    { key: 'updated', label: 'Updated' },
    { key: 'size', label: 'Size' },
  ]

  return (
    <section class={styles.libraryRoot} aria-label="Artifacts Library" data-testid="artifacts-library-tab">
      <header class={styles.libraryHeader}>
        <div class={styles.libraryControls}>
          <input
            type="search"
            class={styles.librarySearchInput}
            aria-label="Search artifacts"
            placeholder="Search artifacts…"
            value={search()}
            onInput={e => setSearch(e.currentTarget.value)}
          />
          <select
            class={styles.librarySelect}
            aria-label="Filter by kind"
            value={String(kindFilter())}
            onChange={e => setKindFilter(Number(e.currentTarget.value) as ArtifactKind)}
          >
            <option value={String(ArtifactKind.UNSPECIFIED)}>All kinds</option>
            <For each={ARTIFACT_FILTER_KINDS}>
              {kind => <option value={String(kind)}>{artifactKindLabel(kind)}</option>}
            </For>
          </select>
          <PillGroup
            label="Artifact scope"
            options={[
              { key: 'workspace', label: 'This workspace' },
              { key: 'worker', label: 'All on worker' },
            ] as const}
            selectedKey={scope()}
            onSelect={setScope}
            small
          />
          <label class={styles.libraryCheckboxLabel}>
            <input
              type="checkbox"
              aria-label="Show hidden"
              checked={showHidden()}
              onChange={e => setShowHidden(e.currentTarget.checked)}
            />
            <span>Show hidden</span>
          </label>
        </div>
        <div class={styles.libraryControls}>
          <IconButton
            icon={RefreshCw}
            size="md"
            title="Refresh artifacts"
            onClick={() => setRefreshTick(n => n + 1)}
          />
        </div>
      </header>

      <Show when={selectedSummaries().length > 0}>
        <div class={styles.libraryBatchBar} role="region" aria-label="Selection actions">
          <span>{`${selectedSummaries().length} selected`}</span>
          <Show when={!props.workspaceArchived && selectedSummaries().some(s => !s.hidden)}>
            <button type="button" class={artifactActionOutline} disabled={mutating()} onClick={() => void hideSelected()}>
              Hide selected
            </button>
          </Show>
          <Show when={!props.workspaceArchived && selectedSummaries().some(s => s.hidden)}>
            <button type="button" class={artifactActionOutline} disabled={mutating()} onClick={() => void restoreSelected()}>
              Restore selected
            </button>
          </Show>
          <button type="button" class={artifactActionOutline} onClick={() => setSelectedIds(new Set())}>
            Clear
          </button>
        </div>
      </Show>

      <div class={styles.libraryBody}>
        <Show when={error()}>
          {msg => (
            <div class={styles.libraryEmptyState}>
              <p role="alert">{msg()}</p>
              <button type="button" class={artifactActionOutline} onClick={() => setRefreshTick(n => n + 1)}>
                Retry
              </button>
            </div>
          )}
        </Show>

        <Show when={!error() && loading() && sortedItems().length === 0}>
          <p class={styles.libraryEmptyState} role="status">Loading artifacts…</p>
        </Show>

        <Show when={!error() && !loading() && sortedItems().length === 0}>
          <p class={styles.libraryEmptyState}>
            {search().trim() || kindFilter() !== ArtifactKind.UNSPECIFIED
              ? 'No artifacts match the current filter.'
              : 'No artifacts saved yet. Publish via CLI, save a file from File Viewer, or turn a chat visual into an artifact.'}
          </p>
        </Show>

        <Show when={!error() && sortedItems().length > 0}>
          <table class={styles.libraryTable} aria-label="Artifacts">
            <thead>
              <tr>
                <th class={styles.libraryTh} scope="col" aria-label="Select" />
                <For each={columns}>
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
              <For each={sortedItems()}>
                {(summary) => {
                  const rev = () => summary.latest?.revision
                  const artifactId = () => rev()?.ref?.artifactId ?? ''
                  const origin = () => summary.latest?.origin
                  const isSelected = () => selectedIds().has(artifactId())
                  return (
                    <tr
                      class={isSelected()
                        ? `${styles.libraryRow} ${styles.libraryRowSelected}`
                        : styles.libraryRow}
                      data-artifact-row={artifactId()}
                      onClick={(e) => {
                        if ((e.target as HTMLElement).closest('button, input'))
                          return
                        handleRowSelect(artifactId(), e)
                      }}
                    >
                      <td class={styles.libraryTd}>
                        <input
                          type="checkbox"
                          aria-label={`Select ${rev()?.title || 'Artifact'}`}
                          checked={isSelected()}
                          onChange={e => toggleCheckbox(artifactId(), e.currentTarget.checked)}
                        />
                      </td>
                      <td class={styles.libraryTd}>
                        <button
                          type="button"
                          class={styles.libraryTitleButton}
                          onClick={() => {
                            const addr = artifactSummaryAddress(summary)
                            if (addr)
                              props.onOpenArtifact(addr)
                          }}
                        >
                          <span>{rev()?.title || 'Artifact'}</span>
                        </button>
                        <Show when={summary.hidden}>
                          <span class={styles.libraryHiddenBadge}>Hidden</span>
                        </Show>
                      </td>
                      <td class={styles.libraryTd}>{artifactKindLabel(rev()?.kind ?? ArtifactKind.UNSPECIFIED)}</td>
                      <td class={styles.libraryTd}>{`v${rev()?.ordinal ?? 1n}`}</td>
                      <td class={styles.libraryTd}>{sourceLabel(summary)}</td>
                      <td class={styles.libraryTd}>{formatUpdatedAt(rev()?.createdAt ?? '')}</td>
                      <td class={styles.libraryTd}>{formatBytes(Number(rev()?.sourceSize ?? 0n))}</td>
                      <td class={styles.libraryTd}>
                        <div class={styles.libraryRowActions}>
                          <IconButton
                            icon={ExternalLink}
                            size="sm"
                            title={`Open ${rev()?.title || 'Artifact'}`}
                            onClick={() => {
                              const addr = artifactSummaryAddress(summary)
                              if (addr)
                                props.onOpenArtifact(addr)
                            }}
                          />
                          <Show when={origin()?.agentId && props.onRevealOrigin}>
                            <IconButton
                              icon={CornerUpLeft}
                              size="sm"
                              title="Back to message"
                              onClick={() => {
                                const o = origin()
                                if (o?.agentId)
                                  props.onRevealOrigin?.(props.workerId, o.agentId, o.messageSeq, o.messageId)
                              }}
                            />
                          </Show>
                          <Show when={linkOrigin()}>
                            <IconButton
                              icon={Link2}
                              size="sm"
                              title="Copy revision link"
                              onClick={() => void copySummaryLink(summary)}
                            />
                          </Show>
                          <Show when={!props.workspaceArchived}>
                            <Show
                              when={!summary.hidden}
                              fallback={(
                                <IconButton
                                  icon={Eye}
                                  size="sm"
                                  title={`Restore ${rev()?.title || 'Artifact'}`}
                                  onClick={() => void unhideOne(summary)}
                                />
                              )}
                            >
                              <IconButton
                                icon={EyeOff}
                                size="sm"
                                title={`Hide ${rev()?.title || 'Artifact'}`}
                                onClick={() => void hideOne(summary)}
                              />
                            </Show>
                          </Show>
                        </div>
                      </td>
                    </tr>
                  )
                }}
              </For>
            </tbody>
          </table>
          <Show when={nextCursor()}>
            <div class={styles.libraryFooter}>
              <button
                type="button"
                class={artifactActionOutline}
                disabled={loadingMore()}
                onClick={() => void loadPage(nextCursor(), true)}
              >
                {loadingMore()
                  ? 'Loading…'
                  : 'Load more'}
              </button>
            </div>
          </Show>
        </Show>
      </div>
    </section>
  )
}
