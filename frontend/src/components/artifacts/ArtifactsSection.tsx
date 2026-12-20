import type { JSX } from 'solid-js'
import type {
  ArtifactCatalogEntry,
  ArtifactCatalogWorkerTarget,
  OpenArtifactTabInfo,
} from './artifactCatalog'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createEffect, createMemo, createSelector, createSignal, For, onCleanup, onMount, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { createContextMenuAnchor, DropdownMenu } from '~/components/common/DropdownMenu'
import { moreHorizontalTrigger } from '~/components/common/moreHorizontalTrigger'
import { PillGroup } from '~/components/common/PillGroup'
import { showWarnToast } from '~/components/common/Toast'
import { menuTrigger, sidebarActionsTop } from '~/components/tree/sidebarActions.css'
import { ArtifactKind, ArtifactListScope } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createOwnedTimers } from '~/lib/ownedTimers'
import { observeScrollbarWidth } from '~/lib/scrollbarWidth'
import { browserLinkOrigin } from '~/lib/systemInfo'
import {
  artifactEntryKey,
  artifactKindLabel,
  catalogEntryHideItem,
  catalogEntryInfo,
  catalogEntryOpenVerb,
  copyCatalogEntryLink,
  createArtifactCatalogController,
  downloadCatalogArtifact,
  fetchArtifactCatalogPage,
  formatArtifactAge,
  hideCatalogArtifacts,
  openCatalogEntry,
  openCatalogEntryAsChild,
  revealCatalogEntryOrigin,
} from './artifactCatalog'
import { ArtifactCatalogLoadMoreFooter, ArtifactCatalogStatus } from './ArtifactCatalogStates'
import { ArtifactKindFilterMenu, ArtifactWorkerFilterMenu } from './ArtifactKindFilterMenu'
import * as styles from './artifactsLibrary.css'

export interface ArtifactsSectionHandle {
  refresh: () => void
  loading?: () => boolean
  locateArtifact: (workerId: string, artifactId: string) => void
}

export interface ArtifactsSectionProps {
  workers: readonly ArtifactCatalogWorkerTarget[]
  workspaceId: string
  workspaceArchived?: boolean | undefined
  visible?: boolean | undefined
  openArtifacts?: ReadonlyMap<string, OpenArtifactTabInfo> | undefined
  onOpenArtifact?: ((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined
  onOpenArtifactAsChild?: ((workerId: string, address: ArtifactAddress, title?: string) => void) | undefined
  onRevealOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string) => void | Promise<boolean>) | undefined
  onCountChange?: ((count: number) => void) | undefined
  ref?: ((handle: ArtifactsSectionHandle | undefined) => void) | undefined
}

export function ArtifactsSection(props: ArtifactsSectionProps): JSX.Element {
  let listEl: HTMLDivElement | undefined
  const [pendingLocate, setPendingLocate] = createSignal<{
    workerId: string
    artifactId: string
    afterTick: number
    targetedAttempted?: boolean
  }>()
  const [pinnedEntry, setPinnedEntry] = createSignal<ArtifactCatalogEntry>()
  const [locatedKey, setLocatedKey] = createSignal('')
  const isLocated = createSelector(locatedKey)
  const locateTimers = createOwnedTimers()

  const catalog = createArtifactCatalogController({
    workers: () => props.workers,
    visible: () => props.visible !== false,
    loadErrorMessage: 'Could not load artifacts.',
  })

  // Clear any out-of-page pinned locate row when filters, scope, or workspace change.
  createEffect(() => {
    void props.workspaceId
    void catalog.search()
    void catalog.kindFilter()
    void catalog.scope()
    void catalog.workerFilter()
    setPinnedEntry(undefined)
  })

  const displayedEntries = createMemo(() => {
    const list = catalog.entries()
    const pinned = pinnedEntry()
    if (!pinned)
      return list
    const pinnedId = pinned.summary.latest?.revision?.ref?.artifactId ?? ''
    if (!pinnedId || list.some(e => e.workerId === pinned.workerId && e.summary.latest?.revision?.ref?.artifactId === pinnedId))
      return list
    return [pinned, ...list]
  })

  let locateFetchController: AbortController | undefined
  onMount(() => {
    if (listEl)
      onCleanup(observeScrollbarWidth(listEl))
  })
  onCleanup(() => {
    locateFetchController?.abort()
    locateFetchController = undefined
  })

  const linkOrigin = () => browserLinkOrigin()
  const multiWorker = createMemo(() => props.workers.length > 1)

  createEffect(() => {
    props.onCountChange?.(displayedEntries().length)
  })
  onCleanup(() => {
    props.onCountChange?.(0)
  })

  const highlightKey = (key: string) => {
    locateTimers.clear()
    setLocatedKey(key)
    locateTimers.after(1600, () => {
      setLocatedKey('')
    })
  }

  const locateArtifact = (workerId: string, artifactId: string) => {
    if (!workerId || !artifactId)
      return
    locateFetchController?.abort()
    locateFetchController = undefined
    const present = displayedEntries().some(e =>
      e.workerId === workerId && e.summary.latest?.revision?.ref?.artifactId === artifactId)
    if (present) {
      setPendingLocate({ workerId, artifactId, afterTick: -1 })
      return
    }
    const tickBefore = catalog.settledTick()
    setPendingLocate({ workerId, artifactId, afterTick: tickBefore })
    const changed = catalog.resetFilters({ scope: 'worker', keepWorkerId: workerId })
    if (!changed)
      catalog.triggerRefresh()
  }

  createEffect(() => {
    const target = pendingLocate()
    if (!target)
      return
    const found = displayedEntries().some(e =>
      e.workerId === target.workerId && e.summary.latest?.revision?.ref?.artifactId === target.artifactId)
    if (found) {
      const key = artifactEntryKey(target.workerId, target.artifactId)
      setPendingLocate(undefined)
      highlightKey(key)
      queueMicrotask(() => {
        const row = listEl?.querySelector<HTMLElement>(
          `[data-artifact-sidebar-row="${CSS.escape(target.artifactId)}"][data-artifact-worker="${CSS.escape(target.workerId)}"]`,
        )
        row?.scrollIntoView?.({ block: 'nearest' })
      })
      return
    }
    if (target.afterTick >= 0 && catalog.settledTick() > target.afterTick && !catalog.loading()) {
      if (target.targetedAttempted) {
        setPendingLocate(undefined)
        return
      }
      // Artifact was not in page 1 (e.g. older than the newest 50 or hidden);
      // fetch that exact family in one RPC and pin it for highlight/scroll.
      setPendingLocate({ ...target, targetedAttempted: true })
      locateFetchController?.abort()
      const controller = new AbortController()
      locateFetchController = controller
      const workerName = props.workers.find(w => w.workerId === target.workerId)?.workerName
      void fetchArtifactCatalogPage(target.workerId, {
        scope: ArtifactListScope.SCOPED,
        artifactIds: [target.artifactId],
        includeHidden: true,
        limit: 1,
      }, { signal: controller.signal }).then(
        (page) => {
          if (controller.signal.aborted)
            return
          const summary = page.items[0]
          if (summary) {
            setPinnedEntry({
              workerId: target.workerId,
              workerName,
              summary,
            })
          }
          else {
            setPendingLocate(undefined)
          }
        },
        () => {
          if (!controller.signal.aborted)
            setPendingLocate(undefined)
        },
      )
    }
  })

  createEffect(() => {
    props.ref?.({
      refresh: catalog.triggerRefresh,
      loading: catalog.loading,
      locateArtifact,
    })
    onCleanup(() => props.ref?.(undefined))
  })

  async function hideOne(entry: ArtifactCatalogEntry) {
    const item = catalogEntryHideItem(entry)
    if (!item)
      return
    try {
      await hideCatalogArtifacts(entry.workerId, [item])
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
        <ArtifactCatalogStatus
          catalog={catalog}
          hasEntries={displayedEntries().length > 0}
          emptyMessage={catalog.hasActiveFilters()
            ? 'No matching artifacts.'
            : 'No artifacts yet.'}
        />

        <For each={displayedEntries()}>
          {(entry) => {
            const info = () => catalogEntryInfo(entry, props.openArtifacts)
            const age = () => formatArtifactAge(info().rev?.createdAt ?? '')
            const meta = () => [
              artifactKindLabel(info().rev?.kind ?? ArtifactKind.UNSPECIFIED),
              `v${info().rev?.ordinal ?? 1n}`,
              ...(age()
                ? [
                    age(),
                  ]
                : []),
            ].join(' · ')
            const primaryActionLabel = () => catalogEntryOpenVerb(info(), props.workspaceArchived)
            const [rowEl, setRowEl] = createContextMenuAnchor()
            return (
              <div
                ref={setRowEl}
                class={[
                  styles.sectionRow,
                  info().isActive
                    ? styles.sectionRowActive
                    : '',
                  isLocated(info().key)
                    ? styles.sectionRowLocated
                    : '',
                ].filter(Boolean).join(' ')}
                data-artifact-sidebar-row={info().artifactId}
                data-artifact-worker={entry.workerId}
                data-active={info().isActive
                  ? 'true'
                  : undefined}
              >
                <button
                  type="button"
                  class={styles.sectionRowMain}
                  onClick={() => openCatalogEntry(entry, props.onOpenArtifact)}
                >
                  <span class={styles.sectionRowTitleRow}>
                    <ClippedText class={styles.sectionRowTitle} text={info().title} />
                    <Show when={info().openBadge}>
                      {badge => <span class="badge compact" data-variant="success">{badge()}</span>}
                    </Show>
                    <Show when={multiWorker()}>
                      <span class={`badge compact ${styles.sectionRowWorkerBadge}`} data-variant="secondary">
                        <ClippedText text={entry.workerName || entry.workerId} />
                      </span>
                    </Show>
                  </span>
                  <ClippedText class={styles.sectionRowMeta} text={meta()} />
                </button>
                <div class={sidebarActionsTop}>
                  <DropdownMenu
                    contextMenuFor={rowEl}
                    trigger={moreHorizontalTrigger({
                      class: menuTrigger,
                      title: `Actions for ${info().title}`,
                    })}
                  >
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => openCatalogEntry(entry, props.onOpenArtifact)}
                    >
                      {primaryActionLabel()}
                    </button>
                    <Show when={!props.workspaceArchived && props.onOpenArtifactAsChild}>
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => openCatalogEntryAsChild(entry, info().title, props.onOpenArtifactAsChild)}
                      >
                        Open as child tab…
                      </button>
                    </Show>
                    <Show when={info().origin?.agentId && props.onRevealOrigin}>
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => revealCatalogEntryOrigin(entry, info().origin, props.onRevealOrigin)}
                      >
                        Back to message
                      </button>
                    </Show>
                    <Show when={linkOrigin()}>
                      <button type="button" role="menuitem" onClick={() => void copyCatalogEntryLink(entry, props.workspaceId, linkOrigin())}>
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
              </div>
            )
          }}
        </For>

        <ArtifactCatalogLoadMoreFooter catalog={catalog} />
      </div>
    </div>
  )
}
