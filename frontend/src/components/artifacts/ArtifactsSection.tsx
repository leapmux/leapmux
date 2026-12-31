import type { JSX } from 'solid-js'
import type {
  ArtifactCatalogEntry,
  ArtifactCatalogWorkerTarget,
  CatalogOpenHandlers,
  OpenArtifactTabInfo,
} from './artifactCatalog'
import type { SelectionSource } from '~/components/common/selectionDestination'
import { batch, createEffect, createMemo, createSelector, createSignal, For, onCleanup, onMount, Show } from 'solid-js'
import { RelativeTime } from '~/components/chat/RelativeTime'
import { ClippedText } from '~/components/common/ClippedText'
import { createContextMenuAnchor, DropdownMenu } from '~/components/common/DropdownMenu'
import { MentionInChatMenuItem } from '~/components/common/MentionInChatMenuItem'
import { moreHorizontalTrigger } from '~/components/common/moreHorizontalTrigger'
import { PillGroup } from '~/components/common/PillGroup'
import { showWarnToast } from '~/components/common/Toast'
import { menuTrigger, sidebarActionsTop } from '~/components/tree/sidebarActions.css'
import { onStorageAccountChange } from '~/lib/browserStorage'
import { provideCompletionMentions } from '~/lib/completion/sources/mentionSource'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { formatMentionMarkdown, MENTION_DRAG_MIME } from '~/lib/mentions/mentionUri'
import { createOwnedTimers } from '~/lib/ownedTimers'
import { pluralize } from '~/lib/plural'
import { observeScrollbarWidth } from '~/lib/scrollbarWidth'
import { browserLinkOrigin } from '~/lib/systemInfo'
import {
  artifactEntryKey,
  canOpenCatalogEntryAsChild,
  catalogEntryInfo,
  catalogEntryOpenVerb,
  catalogItemDetails,
  catalogItemId,
  copyCatalogEntryLink,
  createArtifactCatalogController,
  downloadCatalogEntry,
  hideCatalogEntries,
  openCatalogEntry,
  openCatalogEntryAsChild,
  revealCatalogEntryOrigin,
} from './artifactCatalog'
import { ArtifactCatalogLoadMoreFooter, ArtifactCatalogStatus } from './ArtifactCatalogStates'
import { ArtifactEntryIcons } from './ArtifactEntryIcons'
import { ArtifactKindFilterMenu, ArtifactWorkerFilterMenu } from './ArtifactKindFilterMenu'
import * as styles from './artifactsLibrary.css'

export interface ArtifactsSectionHandle {
  refresh: () => void
  loading?: () => boolean
  locateArtifact: (workerId: string, artifactId: string, kind?: 'artifact' | 'group') => void
}

export interface ArtifactsSectionProps extends CatalogOpenHandlers {
  workers: readonly ArtifactCatalogWorkerTarget[]
  workspaceId: string
  workspaceArchived?: boolean | undefined
  visible?: boolean | undefined
  openArtifacts?: ReadonlyMap<string, OpenArtifactTabInfo> | undefined
  onRevealOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string) => void | Promise<boolean>) | undefined
  selectionSource?: SelectionSource | undefined
  onCountChange?: ((count: number) => void) | undefined
  ref?: ((handle: ArtifactsSectionHandle | undefined) => void) | undefined
}

export function ArtifactsSection(props: ArtifactsSectionProps): JSX.Element {
  let listEl: HTMLDivElement | undefined
  const [pendingLocate, setPendingLocate] = createSignal<{
    workerId: string
    artifactId: string
    kind?: 'artifact' | 'group' | undefined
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

  provideCompletionMentions(() => catalog.entries().map((entry) => {
    const info = catalogItemDetails(entry)
    return {
      kind: entry.kind === 'group' ? 'artifact-group' : 'artifact',
      id: catalogItemId(entry),
      label: info.title,
      workerId: entry.workerId,
      params: { rev: info.revision?.ref?.revisionId },
    }
  }))

  const displayedEntries = createMemo(() => {
    const list = catalog.entries()
    const pinned = pinnedEntry()
    if (!pinned || !catalog.canLocateWorker(pinned.workerId) || !eligible(pinned.workerId))
      return list
    const pinnedId = catalogItemId(pinned)
    if (!pinnedId || list.some(e => e.workerId === pinned.workerId && catalogItemId(e) === pinnedId))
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

  const locateArtifact = (workerId: string, artifactId: string, kind?: 'artifact' | 'group') => {
    if (!workerId || !artifactId || !visible() || !online(workerId))
      return
    const present = batch(() => {
      cancelLocate()
      const found = displayedEntries().some(e =>
        e.workerId === workerId && catalogItemId(e) === artifactId)
      if (!found)
        catalog.resetFilters({ scope: 'worker', keepWorkerId: workerId })
      locateFilters = filters()
      setPendingLocate({ workerId, artifactId, kind, ready: false })
      return found
    })
    if (present)
      return
    const generation = locateGeneration
    void catalog.refreshWorker(workerId).then((ready) => {
      if (generation !== locateGeneration || !pendingLocate())
        return
      if (ready)
        setPendingLocate({ workerId, artifactId, kind, ready })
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
      e.workerId === workerId && catalogItemId(e) === artifactId)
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
    void readPin(workerId, artifactId, target.kind)
  })

  function refreshPin(workerId: string) {
    const pin = pinnedEntry()
    const id = pin && catalogItemId(pin)
    if (!pin || pin.workerId !== workerId || !id)
      return
    const listed = catalog.entries().find(entry => entry.workerId === workerId && catalogItemId(entry) === id)
    if (listed) {
      locateFetchController?.abort()
      setPinnedEntry(listed)
    }
    else {
      void readPin(workerId, id, pin.kind)
    }
  }

  async function readPin(workerId: string, id: string, kind: 'artifact' | 'group' = 'artifact') {
    locateFetchController?.abort()
    const controller = new AbortController()
    locateFetchController = controller
    try {
      const workerName = props.workers.find(w => w.workerId === workerId)?.workerName
      const item = kind === 'group'
        ? await catalog.findExactGroup(workerId, id, controller.signal)
        : await catalog.findExactArtifact(workerId, id, controller.signal).then(summary => summary
            ? ({ kind: 'artifact', summary } as const)
            : undefined)
      if (controller.signal.aborted || !catalog.canLocateWorker(workerId))
        return
      if (item)
        setPinnedEntry({ ...item, workerId, workerName })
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
    try {
      await hideCatalogEntries(entry.workerId, [entry])
    }
    catch (err: unknown) {
      showWarnToast(entry.kind === 'group' ? 'Could not hide group.' : 'Could not hide artifact.', err)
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
            const info = createMemo(() => catalogEntryInfo(entry, props.openArtifacts))
            const meta = () => [
              info().kindLabel,
              entry.kind === 'group'
                ? pluralize(entry.group.itemCount, 'item')
                : `v${info().ordinal}`,
            ].join(' · ')
            const primaryActionLabel = () => catalogEntryOpenVerb(info(), props.workspaceArchived)
            const mentionMarkdown = () => entry.kind === 'group'
              ? formatMentionMarkdown('artifact-group', info().id, info().title, { worker: entry.workerId })
              : formatMentionMarkdown('artifact', info().id, info().title, {
                  worker: entry.workerId,
                  ...(info().revision?.ref?.revisionId ? { rev: info().revision!.ref!.revisionId } : {}),
                })
            const [rowEl, setRowEl] = createContextMenuAnchor()
            return (
              <div
                ref={setRowEl}
                draggable={true}
                onDragStart={(e) => {
                  const md = mentionMarkdown()
                  e.dataTransfer?.setData(MENTION_DRAG_MIME, md)
                  e.dataTransfer?.setData('text/plain', md)
                }}
                class={[
                  styles.sectionRow,
                  info().isActive
                    ? styles.sectionRowActive
                    : '',
                  isLocated(info().key)
                    ? styles.sectionRowLocated
                    : '',
                ].filter(Boolean).join(' ')}
                data-artifact-sidebar-row={info().id}
                data-artifact-worker={entry.workerId}
                data-active={info().isActive
                  ? 'true'
                  : undefined}
              >
                <button
                  type="button"
                  class={styles.sectionRowMain}
                  onClick={() => openCatalogEntry(entry, props)}
                >
                  <span class={styles.sectionRowLine}>
                    <ArtifactEntryIcons entry={entry} icon={info().icon} showWorker={multiWorker()} />
                    <ClippedText class={styles.sectionRowTitle} text={info().title} />
                  </span>
                  <span class={styles.sectionRowMeta}>
                    <ClippedText text={meta()} />
                    <RelativeTime timestamp={info().updatedAt} class={styles.libraryTime} />
                    <Show when={info().openBadge}>
                      {badge => <span class="badge compact" data-variant="success">{badge()}</span>}
                    </Show>
                  </span>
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
                      onClick={() => openCatalogEntry(entry, props)}
                    >
                      {primaryActionLabel()}
                    </button>
                    <MentionInChatMenuItem
                      source={props.selectionSource ?? { workerId: entry.workerId }}
                      text={mentionMarkdown}
                      testId="artifact-mention-button"
                    />
                    <Show when={!props.workspaceArchived && canOpenCatalogEntryAsChild(entry, props)}>
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => openCatalogEntryAsChild(entry, props)}
                      >
                        Open as Child Tab…
                      </button>
                    </Show>
                    <Show when={info().origin?.agentId && props.onRevealOrigin}>
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => revealCatalogEntryOrigin(entry, info().origin, props.onRevealOrigin)}
                      >
                        Back to Message
                      </button>
                    </Show>
                    <Show when={linkOrigin()}>
                      <button type="button" role="menuitem" onClick={() => void copyCatalogEntryLink(entry, props.workspaceId, linkOrigin())}>
                        {entry.kind === 'group'
                          ? 'Copy Group Link'
                          : 'Copy Version Link'}
                      </button>
                    </Show>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => void downloadCatalogEntry(entry)}
                    >
                      {entry.kind === 'group'
                        ? 'Download Archive'
                        : 'Download'}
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
