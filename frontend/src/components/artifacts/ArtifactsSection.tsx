import type { JSX } from 'solid-js'
import type {
  ArtifactCatalogEntry,
  ArtifactCatalogWorkerTarget,
  OpenArtifactTabInfo,
} from './artifactCatalog'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import Ellipsis from 'lucide-solid/icons/ellipsis'
import { createEffect, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { IconButton } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { showWarnToast } from '~/components/common/Toast'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { formatCompactAge } from '~/lib/dateFormat'
import { browserLinkOrigin } from '~/lib/systemInfo'
import {
  artifactEntryKey,
  artifactKindLabel,
  artifactSummaryAddress,
  createArtifactCatalogController,
  downloadCatalogArtifact,
  hideCatalogArtifacts,
  openArtifactBadgeLabel,
} from './artifactCatalog'
import { ArtifactKindFilterMenu, ArtifactWorkerFilterMenu } from './ArtifactKindFilterMenu'
import { copyArtifactRevisionLink } from './artifactLinks'
import { ArtifactPreviewDialog } from './ArtifactPreviewDialog'
import { artifactActionOutline } from './artifacts.css'
import * as styles from './artifactsLibrary.css'

export interface ArtifactsSectionHandle {
  refresh: () => void
  locateArtifact: (workerId: string, artifactId: string) => void
}

export interface ArtifactsSectionProps {
  workers: readonly ArtifactCatalogWorkerTarget[]
  workspaceId: string
  workspaceArchived?: boolean | undefined
  openArtifacts?: ReadonlyMap<string, OpenArtifactTabInfo> | undefined
  onOpenArtifact?: ((workerId: string, address: ArtifactAddress) => void) | undefined
  onOpenArtifactAsChild?: ((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined
  onRevealOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string) => void) | undefined
  onCountChange?: ((count: number) => void) | undefined
  ref?: ((handle: ArtifactsSectionHandle | undefined) => void) | undefined
}

function formatAge(iso: string): string {
  if (!iso)
    return ''
  const date = new Date(iso)
  if (Number.isNaN(date.getTime()))
    return ''
  return formatCompactAge(date)
}

export function ArtifactsSection(props: ArtifactsSectionProps): JSX.Element {
  let listEl: HTMLDivElement | undefined
  const [pendingLocate, setPendingLocate] = createSignal<{ workerId: string, artifactId: string }>()
  const [locatedKey, setLocatedKey] = createSignal('')
  const [previewTarget, setPreviewTarget] = createSignal<{
    workerId: string
    address: ArtifactAddress
    title: string
  }>()

  const catalog = createArtifactCatalogController({
    workers: () => props.workers,
    loadErrorMessage: 'Could not load artifacts.',
  })

  const linkOrigin = () => browserLinkOrigin()
  const multiWorker = createMemo(() => props.workers.length > 1)

  createEffect(() => {
    props.onCountChange?.(catalog.entries().length)
  })

  let locateTimer: ReturnType<typeof setTimeout> | undefined
  const clearLocateTimer = () => {
    if (locateTimer !== undefined) {
      globalThis.clearTimeout(locateTimer)
      locateTimer = undefined
    }
  }
  onCleanup(clearLocateTimer)

  const highlightKey = (key: string) => {
    clearLocateTimer()
    setLocatedKey(key)
    locateTimer = globalThis.setTimeout(() => {
      locateTimer = undefined
      setLocatedKey('')
    }, 1600)
  }

  const locateArtifact = (workerId: string, artifactId: string) => {
    if (!workerId || !artifactId)
      return
    const key = artifactEntryKey(workerId, artifactId)
    const present = catalog.entries().some(e =>
      e.workerId === workerId && e.summary.latest?.revision?.ref?.artifactId === artifactId)
    setPendingLocate({ workerId, artifactId })
    if (!present) {
      if (catalog.search().trim())
        catalog.setSearch('')
      if (catalog.kindFilter() !== ArtifactKind.UNSPECIFIED)
        catalog.setKindFilter(ArtifactKind.UNSPECIFIED)
      if (catalog.workerFilter() && catalog.workerFilter() !== workerId)
        catalog.setWorkerFilter('')
      if (catalog.scope() !== 'worker')
        catalog.setScope('worker')
    }
    else {
      highlightKey(key)
    }
  }

  createEffect(() => {
    const target = pendingLocate()
    if (!target)
      return
    const found = catalog.entries().some(e =>
      e.workerId === target.workerId && e.summary.latest?.revision?.ref?.artifactId === target.artifactId)
    if (!found)
      return
    const key = artifactEntryKey(target.workerId, target.artifactId)
    setPendingLocate(undefined)
    highlightKey(key)
    queueMicrotask(() => {
      const row = listEl?.querySelector<HTMLElement>(
        `[data-artifact-sidebar-row="${CSS.escape(target.artifactId)}"][data-artifact-worker="${CSS.escape(target.workerId)}"]`,
      )
      row?.scrollIntoView?.({ block: 'nearest' })
    })
  })

  createEffect(() => {
    props.ref?.({
      refresh: catalog.triggerRefresh,
      locateArtifact,
    })
    onCleanup(() => props.ref?.(undefined))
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
      props.onOpenArtifact?.(entry.workerId, addr)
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
    props.onOpenArtifact?.(entry.workerId, addr)
  }

  async function copyLink(entry: ArtifactCatalogEntry) {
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
    if (!id)
      return
    try {
      await hideCatalogArtifacts(entry.workerId, [
        { artifactId: id, title: entry.summary.latest?.revision?.title ?? 'Artifact' },
      ])
    }
    catch (err: unknown) {
      showWarnToast('Could not hide artifact.', err)
    }
  }

  return (
    <div class={styles.sectionRoot} data-testid="artifacts-sidebar-section">
      <div class={styles.sectionFilters}>
        <div class={styles.sectionFilterRow}>
          <input
            type="search"
            class={styles.sectionSearchInput}
            aria-label="Search artifacts"
            placeholder="Search artifacts…"
            value={catalog.search()}
            onInput={e => catalog.setSearch(e.currentTarget.value)}
          />
        </div>
        <div class={styles.sectionFilterRow}>
          <ArtifactKindFilterMenu value={catalog.kindFilter()} onChange={catalog.setKindFilter} />
          <PillGroup
            label="Sidebar artifact scope"
            options={[
              { key: 'workspace', label: 'Workspace' },
              { key: 'worker', label: 'All' },
            ] as const}
            selectedKey={catalog.scope()}
            onSelect={catalog.setScope}
            small
          />
        </div>
        <Show when={multiWorker()}>
          <div class={styles.sectionFilterRow}>
            <ArtifactWorkerFilterMenu
              workers={props.workers}
              value={catalog.workerFilter()}
              onChange={catalog.setWorkerFilter}
            />
          </div>
        </Show>
      </div>

      <div ref={listEl} class={styles.sectionList}>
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

        <Show when={!catalog.error() && catalog.loading() && catalog.entries().length === 0}>
          <p class={styles.libraryEmptyState} role="status">Loading artifacts…</p>
        </Show>

        <Show when={!catalog.error() && !catalog.loading() && catalog.entries().length === 0}>
          <p class={styles.libraryEmptyState}>
            {catalog.search().trim() || catalog.kindFilter() !== ArtifactKind.UNSPECIFIED
              ? 'No matching artifacts.'
              : 'No artifacts yet.'}
          </p>
        </Show>

        <For each={catalog.entries()}>
          {(entry) => {
            const rev = () => entry.summary.latest?.revision
            const origin = () => entry.summary.latest?.origin
            const artifactId = () => rev()?.ref?.artifactId ?? ''
            const revId = () => rev()?.ref?.revisionId ?? ''
            const entryKey = () => artifactEntryKey(entry.workerId, artifactId())
            const openInfo = () => props.openArtifacts?.get(entryKey())
            const isActive = () => Boolean(openInfo()?.activeTab)
            const hasLatestOpen = () => Boolean(revId() && openInfo()?.tabForRevision(revId()))
            const openBadge = () => openArtifactBadgeLabel(openInfo(), revId())
            const age = () => formatAge(rev()?.createdAt ?? '')
            const meta = () => [
              artifactKindLabel(rev()?.kind ?? ArtifactKind.UNSPECIFIED),
              `v${rev()?.ordinal ?? 1n}`,
              ...(age()
                ? [
                    age(),
                  ]
                : []),
            ].join(' · ')
            const primaryActionLabel = () => {
              if (hasLatestOpen())
                return 'Focus open tab'
              if (props.workspaceArchived)
                return 'Preview'
              return 'Open'
            }
            return (
              <div
                class={[
                  styles.sectionRow,
                  isActive()
                    ? styles.sectionRowActive
                    : '',
                  locatedKey() === entryKey()
                    ? styles.sectionRowLocated
                    : '',
                ].filter(Boolean).join(' ')}
                data-artifact-sidebar-row={artifactId()}
                data-artifact-worker={entry.workerId}
                data-active={isActive()
                  ? 'true'
                  : undefined}
              >
                <button
                  type="button"
                  class={styles.sectionRowMain}
                  onClick={() => openEntry(entry)}
                >
                  <span class={styles.sectionRowTitleRow}>
                    <span class={styles.sectionRowTitle}>{rev()?.title || 'Artifact'}</span>
                    <Show when={openBadge()}>
                      {badge => <span class={styles.sectionRowOpenBadge}>{badge()}</span>}
                    </Show>
                    <Show when={multiWorker()}>
                      <span class={styles.sectionRowWorkerBadge}>{entry.workerName || entry.workerId}</span>
                    </Show>
                  </span>
                  <span class={styles.sectionRowMeta}>{meta()}</span>
                </button>
                <DropdownMenu
                  trigger={trigger => (
                    <IconButton
                      {...trigger}
                      icon={Ellipsis}
                      size="sm"
                      title={`Actions for ${rev()?.title || 'Artifact'}`}
                    />
                  )}
                >
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => openEntry(entry)}
                  >
                    {primaryActionLabel()}
                  </button>
                  <Show when={!props.workspaceArchived && props.onOpenArtifactAsChild}>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        const addr = artifactSummaryAddress(entry.summary)
                        if (addr)
                          props.onOpenArtifactAsChild?.(entry.workerId, addr, rev()?.title || 'Artifact')
                      }}
                    >
                      Open as child tab…
                    </button>
                  </Show>
                  <Show when={origin()?.agentId && props.onRevealOrigin}>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        const o = origin()
                        if (o?.agentId)
                          props.onRevealOrigin?.(entry.workerId, o.agentId, o.messageSeq, o.messageId)
                      }}
                    >
                      Back to message
                    </button>
                  </Show>
                  <Show when={linkOrigin()}>
                    <button type="button" role="menuitem" onClick={() => void copyLink(entry)}>
                      Copy revision link
                    </button>
                  </Show>
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => void downloadCatalogArtifact(entry.workerId, entry.summary)}
                  >
                    Download
                  </button>
                  <Show when={!props.workspaceArchived}>
                    <button type="button" role="menuitem" onClick={() => void hideOne(entry)}>
                      Hide
                    </button>
                  </Show>
                </DropdownMenu>
              </div>
            )
          }}
        </For>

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
    </div>
  )
}
