import type { JSX } from 'solid-js'
import type { ArtifactAddress, ArtifactSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import Ellipsis from 'lucide-solid/icons/ellipsis'
import { createEffect, For, onCleanup, Show } from 'solid-js'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { IconButton } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { showWarnToast } from '~/components/common/Toast'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { formatCompactAge } from '~/lib/dateFormat'
import { browserLinkOrigin } from '~/lib/systemInfo'
import {
  artifactKindLabel,
  artifactSummaryAddress,
  createArtifactCatalogController,
  hideCatalogArtifacts,
} from './artifactCatalog'
import { ArtifactKindFilterMenu } from './ArtifactKindFilterMenu'
import { copyArtifactRevisionLink } from './artifactLinks'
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
  const catalog = createArtifactCatalogController({
    workerId: () => props.workerId,
    workspaceAgentIds: () => props.workspaceAgentIds,
    workspaceWorkingDirs: () => props.workspaceWorkingDirs,
    loadErrorMessage: 'Could not load artifacts.',
  })

  const linkOrigin = () => browserLinkOrigin()

  createEffect(() => {
    props.ref?.({ refresh: catalog.triggerRefresh })
    onCleanup(() => props.ref?.(undefined))
  })

  async function copyLink(summary: ArtifactSummary) {
    const ref = summary.latest?.revision?.ref
    if (!ref?.artifactId || !ref.revisionId)
      return
    await copyArtifactRevisionLink({
      workspaceId: props.workspaceId,
      workerId: props.workerId,
      artifactId: ref.artifactId,
      revisionId: ref.revisionId,
      sourceKind: 'library',
      sourceId: '',
    }, linkOrigin())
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
      </div>

      <div class={styles.sectionList}>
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

        <Show when={!catalog.error() && catalog.loading() && catalog.items().length === 0}>
          <p class={styles.libraryEmptyState} role="status">Loading artifacts…</p>
        </Show>

        <Show when={!catalog.error() && !catalog.loading() && catalog.items().length === 0}>
          <p class={styles.libraryEmptyState}>
            {catalog.search().trim() || catalog.kindFilter() !== ArtifactKind.UNSPECIFIED
              ? 'No matching artifacts.'
              : 'No artifacts yet.'}
          </p>
        </Show>

        <For each={catalog.items()}>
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

        <Show when={catalog.nextCursor()}>
          <div class={styles.libraryFooter}>
            <button
              type="button"
              class={artifactActionOutline}
              disabled={catalog.loadingMore()}
              onClick={() => void catalog.loadPage(catalog.nextCursor(), true)}
            >
              {catalog.loadingMore()
                ? 'Loading…'
                : 'Load more'}
            </button>
          </div>
        </Show>
      </div>
    </div>
  )
}
