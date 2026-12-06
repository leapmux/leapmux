import type { JSX } from 'solid-js'
import type { ArtifactAddress, ArtifactSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import Ellipsis from 'lucide-solid/icons/ellipsis'
import { createEffect, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { IconButton } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { copyTextToClipboard } from '~/lib/clipboard'
import { formatCompactAge } from '~/lib/dateFormat'
import { browserLinkOrigin } from '~/lib/systemInfo'
import {
  ARTIFACT_FILTER_KINDS,
  artifactKindLabel,
  artifactSummaryAddress,
  fetchArtifactCatalogPage,
  hideCatalogArtifacts,
} from './artifactCatalog'
import { onArtifactHistoryChange } from './artifactHistory'
import { artifactLinkHash } from './artifactLinks'
import { artifactActionOutline } from './artifacts.css'
import * as styles from './artifactsLibrary.css'

export interface ArtifactsSectionHandle {
  refresh: () => void
}

export interface ArtifactsSectionProps {
  workerId: string
  workspaceId: string
  workspaceArchived?: boolean | undefined
  workspaceAgentIds?: readonly string[] | undefined
  workspaceWorkingDirs?: readonly string[] | undefined
  onOpenArtifact?: ((address: ArtifactAddress) => void) | undefined
  onRevealOrigin?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string) => void) | undefined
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
  const [search, setSearch] = createSignal('')
  const [kindFilter, setKindFilter] = createSignal<ArtifactKind>(ArtifactKind.UNSPECIFIED)
  const [scope, setScope] = createSignal<'workspace' | 'worker'>('workspace')
  const [items, setItems] = createSignal<ArtifactSummary[]>([])
  const [nextCursor, setNextCursor] = createSignal('')
  const [loading, setLoading] = createSignal(false)
  const [loadingMore, setLoadingMore] = createSignal(false)
  const [error, setError] = createSignal('')
  const [refreshTick, setRefreshTick] = createSignal(0)

  const linkOrigin = () => browserLinkOrigin()

  const triggerRefresh = () => setRefreshTick(n => n + 1)

  createEffect(() => {
    props.ref?.({ refresh: triggerRefresh })
    onCleanup(() => props.ref?.(undefined))
  })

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
      includeHidden: false,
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
    }
    catch {
      if (!controller.signal.aborted)
        setError('Could not load artifacts.')
    }
    finally {
      if (!controller.signal.aborted) {
        setLoading(false)
        setLoadingMore(false)
      }
    }
  }

  createEffect(() => {
    if (!props.workerId)
      return
    void queryParams()
    void refreshTick()
    void loadPage('', false)
  })

  createEffect(() => {
    if (!props.workerId)
      return
    const unsubscribe = onArtifactHistoryChange(props.workerId, undefined, triggerRefresh)
    onCleanup(unsubscribe)
  })

  async function copyLink(summary: ArtifactSummary) {
    const origin = linkOrigin()
    const ref = summary.latest?.revision?.ref
    if (!origin || !ref?.artifactId || !ref.revisionId)
      return
    const hash = artifactLinkHash({
      workspaceId: props.workspaceId,
      workerId: props.workerId,
      artifactId: ref.artifactId,
      revisionId: ref.revisionId,
      sourceKind: 'library',
      sourceId: '',
    })
    const copied = await copyTextToClipboard(new URL(`/${hash}`, origin).href)
    if (copied)
      showInfoToast('Revision link copied.')
    else
      showWarnToast('Could not copy the revision link.')
  }

  async function hideOne(summary: ArtifactSummary) {
    const id = summary.latest?.revision?.ref?.artifactId
    if (!id)
      return
    try {
      await hideCatalogArtifacts(props.workerId, [
        { artifactId: id, title: summary.latest?.revision?.title ?? 'Artifact' },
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
            value={search()}
            onInput={e => setSearch(e.currentTarget.value)}
          />
        </div>
        <div class={styles.sectionFilterRow}>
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
            label="Sidebar artifact scope"
            options={[
              { key: 'workspace', label: 'Workspace' },
              { key: 'worker', label: 'All' },
            ] as const}
            selectedKey={scope()}
            onSelect={setScope}
            small
          />
        </div>
      </div>

      <div class={styles.sectionList}>
        <Show when={error()}>
          {msg => (
            <div class={styles.libraryEmptyState}>
              <p role="alert">{msg()}</p>
              <button type="button" class={artifactActionOutline} onClick={triggerRefresh}>
                Retry
              </button>
            </div>
          )}
        </Show>

        <Show when={!error() && loading() && items().length === 0}>
          <p class={styles.libraryEmptyState} role="status">Loading artifacts…</p>
        </Show>

        <Show when={!error() && !loading() && items().length === 0}>
          <p class={styles.libraryEmptyState}>
            {search().trim() || kindFilter() !== ArtifactKind.UNSPECIFIED
              ? 'No matching artifacts.'
              : 'No artifacts yet.'}
          </p>
        </Show>

        <For each={items()}>
          {(summary) => {
            const rev = () => summary.latest?.revision
            const origin = () => summary.latest?.origin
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
            return (
              <div class={styles.sectionRow} data-artifact-sidebar-row={rev()?.ref?.artifactId ?? ''}>
                <button
                  type="button"
                  class={styles.sectionRowMain}
                  onClick={() => {
                    const addr = artifactSummaryAddress(summary)
                    if (addr)
                      props.onOpenArtifact?.(addr)
                  }}
                >
                  <span class={styles.sectionRowTitle}>{rev()?.title || 'Artifact'}</span>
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
                    onClick={() => {
                      const addr = artifactSummaryAddress(summary)
                      if (addr)
                        props.onOpenArtifact?.(addr)
                    }}
                  >
                    Open
                  </button>
                  <Show when={origin()?.agentId && props.onRevealOrigin}>
                    <button
                      type="button"
                      role="menuitem"
                      onClick={() => {
                        const o = origin()
                        if (o?.agentId)
                          props.onRevealOrigin?.(props.workerId, o.agentId, o.messageSeq, o.messageId)
                      }}
                    >
                      Back to message
                    </button>
                  </Show>
                  <Show when={linkOrigin()}>
                    <button type="button" role="menuitem" onClick={() => void copyLink(summary)}>
                      Copy revision link
                    </button>
                  </Show>
                  <Show when={!props.workspaceArchived}>
                    <button type="button" role="menuitem" onClick={() => void hideOne(summary)}>
                      Hide
                    </button>
                  </Show>
                </DropdownMenu>
              </div>
            )
          }}
        </For>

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
      </div>
    </div>
  )
}
