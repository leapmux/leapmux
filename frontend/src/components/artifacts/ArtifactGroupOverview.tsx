import type { JSX } from 'solid-js'
import type { ArtifactGroupFolderNode, ArtifactGroupLeafNode } from './artifactGroupData'
import type { PillOptions } from '~/components/common/pillOptions'
import type { ArtifactGroupNode, ArtifactGroupSummary, ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import ExternalLink from 'lucide-solid/icons/external-link'
import Folder from 'lucide-solid/icons/folder'
import { createMemo, createUniqueId, For, Show } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { formatBytes } from '~/lib/formatBytes'
import { createStableKeys } from '~/lib/keyedRows'
import { pluralize } from '~/lib/plural'
import { artifactGroupLeaves, groupEntryName, isArtifactGroupFolder, isArtifactGroupLeaf } from './artifactGroupData'
import { ArtifactGroupFolderCard, ArtifactGroupLeafCard, folderMetaText, leafMetaText } from './ArtifactGroupGalleryCard'
import * as styles from './artifactGroupTab.css'
import { leafArtifactId } from './artifactGroupTreeState'
import { artifactKindCountLabel, artifactKindIcon } from './artifactKind'
import { artifactActionOutline, artifactGroupFolderIcon } from './artifacts.css'

export type GroupOverviewLayout = 'gallery' | 'list'
export type GroupOverviewScope = 'folder' | 'all'

/** How the overview shows its artifacts. A tab keeps it while the user looks at an artifact. */
export interface GroupOverviewView {
  layout: GroupOverviewLayout
  scope: GroupOverviewScope
  /** The one kind that the overview shows, or undefined for every kind. */
  kind: ArtifactKind | undefined
}

export const DEFAULT_GROUP_OVERVIEW_VIEW: GroupOverviewView = { layout: 'gallery', scope: 'folder', kind: undefined }

/** Tell whether the overview mixes the artifacts of all subgroups. A kind filter searches all of them. */
export function overviewIsFlat(view: GroupOverviewView): boolean {
  return view.scope === 'all' || view.kind !== undefined
}

const LAYOUT_OPTIONS: PillOptions<GroupOverviewLayout> = [
  { key: 'gallery', label: 'Gallery' },
  { key: 'list', label: 'List' },
]
const SCOPE_OPTIONS: PillOptions<GroupOverviewScope> = [
  { key: 'folder', label: 'This Folder' },
  { key: 'all', label: 'All Items' },
]

export interface ArtifactGroupOverviewProps {
  workerId: string
  group: ArtifactGroupSummary
  nodes: readonly ArtifactGroupNode[]
  view: GroupOverviewView
  onViewChange: (view: GroupOverviewView) => void
  /** Some of the content that this view shows is not loaded yet. */
  loading: boolean
  /** The Worker did not answer the request for some of the content. */
  failed: boolean
  onRetry: () => void
  /** The group holds more entries than one reply can carry. */
  incomplete: boolean
  /** Open an artifact. `order` lists the artifacts that this view shows, for stepping. */
  onOpenLeaf: (leaf: ArtifactGroupLeafNode, order: readonly string[]) => void
  onOpenFolder: (groupId: string) => void
  onOpenGroupInTab?: ((group: ArtifactGroupSummary) => void) | undefined
}

/** The path of the subgroup that holds an entry, below the group that the overview shows. */
function folderBelow(group: ArtifactGroupSummary, relativePath: string): string {
  const parent = relativePath.slice(0, Math.max(0, relativePath.lastIndexOf('/')))
  if (parent === group.relativePath)
    return ''
  return group.relativePath
    ? parent.slice(group.relativePath.length + 1)
    : parent
}

/** The content of one group: its subgroups and its artifacts, as cards or as rows. */
export function ArtifactGroupOverview(props: ArtifactGroupOverviewProps): JSX.Element {
  const headingId = createUniqueId()
  const flat = () => overviewIsFlat(props.view)
  const scope = (): GroupOverviewScope => flat()
    ? 'all'
    : 'folder'
  const leaves = createMemo(() => {
    const { kind } = props.view
    const candidates = flat()
      ? artifactGroupLeaves(props.nodes)
      : props.nodes.filter(isArtifactGroupLeaf)
    return kind === undefined
      ? candidates
      : candidates.filter(leaf => leaf.entry.value.latest?.revision?.kind === kind)
  })
  const folders = createMemo(() => flat()
    ? []
    : props.nodes.filter(isArtifactGroupFolder))
  const leavesById = createMemo(() => new Map(leaves().map(leaf => [leafArtifactId(leaf), leaf])))
  const foldersById = createMemo(() => new Map(folders().map(folder => [folder.entry.value.groupId, folder])))
  // A live change replaces every node. The cards are keyed by ID, so they keep their previews.
  const leafIds = createStableKeys(leaves, leafArtifactId)
  const folderIds = createStableKeys(folders, folder => folder.entry.value.groupId)
  const kinds = createMemo(() => props.group.kindCounts.toSorted((a, b) => b.count - a.count).map(({ kind }) => kind))
  const kindLabel = (kind: ArtifactKind) => artifactKindCountLabel(kind, props.group.kindCounts.find(entry => entry.kind === kind)?.count ?? 0)

  const description = () => {
    const { kind } = props.view
    if (kind !== undefined && props.group.subgroupCount > 0)
      return `Showing ${kindLabel(kind)} across all subgroups · click any item to step through them`
    return [props.group.summary, formatBytes(props.group.totalSize)].filter(Boolean).join(' · ')
  }
  const setView = (change: Partial<GroupOverviewView>) => props.onViewChange({ ...props.view, ...change })
  const folderOf = (leaf: ArtifactGroupLeafNode) => flat()
    ? folderBelow(props.group, leaf.relativePath)
    : ''
  const openLeaf = (leaf: ArtifactGroupLeafNode) => props.onOpenLeaf(leaf, leafIds())
  const openInTab = (folder: ArtifactGroupFolderNode) => props.onOpenGroupInTab?.(folder.entry.value)

  const FolderSection = () => (
    <Show when={folderIds().length > 0}>
      <h4 class={styles.sectionLabel}>Subgroups</h4>
      <ul class={props.view.layout === 'gallery'
        ? styles.cardGrid
        : styles.entryList}
      >
        <For each={folderIds()}>
          {id => (
            <Show when={foldersById().get(id)}>
              {folder => (
                <Show
                  when={props.view.layout === 'gallery'}
                  fallback={(
                    <FolderRow
                      node={folder()}
                      onOpen={() => props.onOpenFolder(id)}
                      onOpenInTab={props.onOpenGroupInTab && (() => openInTab(folder()))}
                    />
                  )}
                >
                  <li class={styles.cardSlot}>
                    <ArtifactGroupFolderCard
                      workerId={props.workerId}
                      node={folder()}
                      onOpen={() => props.onOpenFolder(id)}
                      onOpenInTab={props.onOpenGroupInTab && (() => openInTab(folder()))}
                    />
                  </li>
                </Show>
              )}
            </Show>
          )}
        </For>
      </ul>
    </Show>
  )

  const LeafSection = () => (
    <Show when={leafIds().length > 0}>
      <Show when={!flat()}>
        <h4 class={styles.sectionLabel}>Artifacts in this group</h4>
      </Show>
      <ul
        class={props.view.layout === 'gallery'
          ? styles.cardGrid
          : styles.entryList}
        data-artifact-group-leaves
      >
        <For each={leafIds()}>
          {id => (
            <Show when={leavesById().get(id)}>
              {leaf => (
                <Show
                  when={props.view.layout === 'gallery'}
                  fallback={<LeafRow node={leaf()} folder={folderOf(leaf())} onOpen={() => openLeaf(leaf())} />}
                >
                  <li class={styles.cardSlot}>
                    <ArtifactGroupLeafCard
                      workerId={props.workerId}
                      node={leaf()}
                      folder={folderOf(leaf())}
                      onOpen={() => openLeaf(leaf())}
                    />
                  </li>
                </Show>
              )}
            </Show>
          )}
        </For>
      </ul>
    </Show>
  )

  return (
    <section class={styles.overviewBody} aria-labelledby={headingId} data-testid="artifact-group-overview">
      <div class={styles.overviewTitleRow}>
        <div class={styles.overviewTitleText}>
          <h3 id={headingId} class={styles.overviewTitle}>{props.group.title}</h3>
          <p class={styles.overviewSummary}>{description()}</p>
        </div>
        <div class={styles.overviewControls}>
          <Show when={props.group.subgroupCount > 0}>
            <PillGroup
              label="Scope"
              options={SCOPE_OPTIONS}
              selectedKey={scope()}
              // A kind filter always searches the subgroups, so a return to this folder ends it.
              onSelect={next => setView(next === 'folder'
                ? { scope: next, kind: undefined }
                : { scope: next })}
              small
            />
          </Show>
          <PillGroup
            label="Layout"
            options={LAYOUT_OPTIONS}
            selectedKey={props.view.layout}
            onSelect={layout => setView({ layout })}
            small
          />
        </div>
      </div>
      <Show when={props.group.itemCount > 0}>
        <div class={styles.filterRow} role="group" aria-label="Filter by kind">
          <button
            type="button"
            class={styles.filterChip}
            aria-pressed={props.view.kind === undefined}
            onClick={() => setView({ kind: undefined })}
          >
            {`All (${props.group.itemCount})`}
          </button>
          <For each={kinds()}>
            {kind => (
              <button
                type="button"
                class={styles.filterChip}
                aria-pressed={props.view.kind === kind}
                onClick={() => setView({ kind })}
              >
                {kindLabel(kind)}
              </button>
            )}
          </For>
        </div>
      </Show>
      <Show when={props.incomplete}>
        <p class={styles.notice} role="status">This group is too large to show every item here.</p>
      </Show>
      <Show when={props.failed}>
        <p class={styles.notice} role="status">
          {'Could not load all items. '}
          <button type="button" class={artifactActionOutline} onClick={() => props.onRetry()}>Retry</button>
        </p>
      </Show>
      <FolderSection />
      <LeafSection />
      <Show when={props.loading}>
        <p class={styles.emptyMessage} role="status">Loading items…</p>
      </Show>
      <Show when={!props.loading && !props.failed && !props.incomplete && folderIds().length === 0 && leafIds().length === 0}>
        <p class={styles.emptyMessage}>
          {props.group.itemCount === 0
            ? 'This group has no artifacts.'
            : 'No artifacts match.'}
        </p>
      </Show>
    </section>
  )
}

function FolderRow(props: {
  node: ArtifactGroupFolderNode
  onOpen: () => void
  onOpenInTab?: (() => void) | undefined
}): JSX.Element {
  return (
    <li class={styles.entryListItem}>
      <button
        type="button"
        class={styles.entryListMain}
        data-artifact-group-folder={props.node.entry.value.groupId}
        onClick={() => props.onOpen()}
      >
        <Icon icon={Folder} size="sm" class={artifactGroupFolderIcon} />
        <ClippedText text={groupEntryName(props.node.relativePath)} class={styles.entryListName} />
        <span class={styles.entryListDetail}>{pluralize(props.node.entry.value.itemCount, 'item')}</span>
        <span class={styles.entryListMeta}>{folderMetaText(props.node)}</span>
      </button>
      <Show when={props.onOpenInTab}>
        <IconButton icon={ExternalLink} size="md" title="Open Group in Tab" onClick={() => props.onOpenInTab?.()} />
      </Show>
    </li>
  )
}

function LeafRow(props: { node: ArtifactGroupLeafNode, folder: string, onOpen: () => void }): JSX.Element {
  const revision = () => props.node.entry.value.latest?.revision
  return (
    <li class={styles.entryListItem}>
      <button
        type="button"
        class={styles.entryListMain}
        data-artifact-group-leaf={leafArtifactId(props.node)}
        onClick={() => props.onOpen()}
      >
        <Icon icon={artifactKindIcon(revision()?.kind ?? 0)} size="sm" class={styles.entryIcon} />
        <ClippedText text={groupEntryName(props.node.relativePath)} class={styles.entryListName} />
        <span class="badge compact" data-variant="secondary">{`v${revision()?.ordinal ?? 0}`}</span>
        <span class={styles.entryListMeta}>{leafMetaText(props.node, props.folder)}</span>
      </button>
    </li>
  )
}
