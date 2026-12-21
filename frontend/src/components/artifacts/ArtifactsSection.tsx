import type { JSX } from 'solid-js'
import type {
  ArtifactCatalogEntry,
  ArtifactCatalogWorkerTarget,
  OpenArtifactTabInfo,
} from './artifactCatalog'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import { batch, createEffect, createMemo, createSelector, createSignal, For, onCleanup, onMount, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { createContextMenuAnchor, DropdownMenu } from '~/components/common/DropdownMenu'
import { moreHorizontalTrigger } from '~/components/common/moreHorizontalTrigger'
import { PillGroup } from '~/components/common/PillGroup'
import { showWarnToast } from '~/components/common/Toast'
import { menuTrigger, sidebarActionsTop } from '~/components/tree/sidebarActions.css'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { useDocumentVisibility } from '~/lib/documentVisibility'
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
    ready: boolean
    targetedAttempted?: boolean
  }>()
  const [pinnedEntry, setPinnedEntry] = createSignal<ArtifactCatalogEntry>()
  const [locatedKey, setLocatedKey] = createSignal('')
  const isLocated = createSelector(locatedKey)
  const locateTimers = createOwnedTimers()

  const pageVisible = useDocumentVisibility()
  const visible = createMemo(() => props.visible !== false && pageVisible())
  const catalog = createArtifactCatalogController({
    workspaceId: () => props.workspaceId,
    workers: () => props.workers,
    visible,
    loadErrorMessage: 'Could not load artifacts.',
    onWorkerRefresh: refreshPin,
  })

  let locateGeneration = 0
  let locateFetchController: AbortController | undefined
  let locatedWorker = ''
  const eligible = (id: string) => !catalog.workerFilter() || catalog.workerFilter() === id
  const online = (id: string) => props.workers.some(worker => worker.workerId === id && !worker.offline)

  function cancelLocate() {
    locateGeneration++
    locateFetchController?.abort()
    locateFetchController = undefined
    locateTimers.clear()
    locatedWorker = ''
    setPendingLocate(undefined)
    setPinnedEntry(undefined)
    setLocatedKey('')
  }

  const filters = createMemo(() => JSON.stringify([
    props.workspaceId,
    catalog.search(),
    catalog.kindFilter(),
    catalog.scope(),
    catalog.workerFilter(),
  ]))
  let locateFilters = ''
  createEffect(() => {
    const pending = pendingLocate()
    const worker = pending?.workerId ?? pinnedEntry()?.workerId ?? locatedWorker
    if (!visible() || (worker && (filters() !== locateFilters || !online(worker) || !eligible(worker)
      || ((!pending || pending.targetedAttempted) && !catalog.canLocateWorker(worker))))) {
      cancelLocate()
    }
  })
  onCleanup(onStorageAccountChange(cancelLocate))
  onCleanup(cancelLocate)

  const displayedEntries = createMemo(() => {
    const list = catalog.entries()
    const pinned = pinnedEntry()
    if (!pinned || !catalog.canLocateWorker(pinned.workerId) || !eligible(pinned.workerId))
      return list
    const pinnedId = pinned.summary.latest?.revision?.ref?.artifactId ?? ''
    if (!pinnedId || list.some(e => e.workerId === pinned.workerId && e.summary.latest?.revision?.ref?.artifactId === pinnedId))
      return list
    return [pinned, ...list]
  })

  onMount(() => {
    if (listEl)
      onCleanup(observeScrollbarWidth(listEl))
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
    if (!workerId || !artifactId || !visible() || !online(workerId))
      return
    const present = batch(() => {
      cancelLocate()
      const found = displayedEntries().some(e =>
        e.workerId === workerId && e.summary.latest?.revision?.ref?.artifactId === artifactId)
      if (!found)
        catalog.resetFilters({ scope: 'worker', keepWorkerId: workerId })
      locateFilters = filters()
      setPendingLocate({ workerId, artifactId, ready: false })
      return found
    })
    if (present)
      return
    const generation = locateGeneration
    void catalog.refreshWorker(workerId).then((ready) => {
      if (generation !== locateGeneration || !pendingLocate())
        return
      if (ready)
        setPendingLocate({ workerId, artifactId, ready })
      else
        cancelLocate()
    })
  }

  createEffect(() => {
    const target = pendingLocate()
    if (!target || !visible())
      return
    const { workerId, artifactId } = target
    const generation = locateGeneration
    const valid = () => generation === locateGeneration && visible() && eligible(workerId)
      && locateFilters === filters() && catalog.canLocateWorker(workerId)
    const found = displayedEntries().some(e =>
      e.workerId === workerId && e.summary.latest?.revision?.ref?.artifactId === artifactId)
    if (found && valid()) {
      locateFetchController?.abort()
      locateFetchController = undefined
      locatedWorker = workerId
      setPendingLocate(undefined)
      highlightKey(artifactEntryKey(workerId, artifactId))
      queueMicrotask(() => {
        if (valid()) {
          listEl?.querySelector<HTMLElement>(
            `[data-artifact-sidebar-row="${CSS.escape(artifactId)}"][data-artifact-worker="${CSS.escape(workerId)}"]`,
          )?.scrollIntoView?.({ block: 'nearest' })
        }
      })
      return
    }
    if (target.targetedAttempted || !target.ready)
      return
    if (!valid()) {
      cancelLocate()
      return
    }
    setPendingLocate({ ...target, targetedAttempted: true })
    void readPin(workerId, artifactId)
  })

  function refreshPin(workerId: string) {
    const pin = pinnedEntry()
    const id = pin?.summary.latest?.revision?.ref?.artifactId
    if (!pin || pin.workerId !== workerId || !id)
      return
    const listed = catalog.entries().find(entry => entry.workerId === workerId && entry.summary.latest?.revision?.ref?.artifactId === id)
    if (listed) {
      locateFetchController?.abort()
      setPinnedEntry(listed)
    }
    else {
      void readPin(workerId, id)
    }
  }

  async function readPin(workerId: string, artifactId: string) {
    locateFetchController?.abort()
    const controller = new AbortController()
    locateFetchController = controller
    try {
      const summary = await catalog.findExactArtifact(workerId, artifactId, controller.signal)
      if (controller.signal.aborted || !catalog.canLocateWorker(workerId))
        return
      if (summary)
        setPinnedEntry({ workerId, workerName: props.workers.find(w => w.workerId === workerId)?.workerName, summary })
      else
        cancelLocate()
    }
    catch {
      if (!controller.signal.aborted && pendingLocate())
        cancelLocate()
    }
    finally {
      if (locateFetchController === controller)
        locateFetchController = undefined
    }
  }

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
        <Show when={multiWorker() || catalog.workerFilter()}>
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
          emptyMessage={!props.workers.some(worker => !worker.offline)
            ? 'No online Worker'
            : catalog.hasActiveFilters()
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
