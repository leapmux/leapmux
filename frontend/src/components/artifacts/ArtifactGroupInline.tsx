import type { JSX } from 'solid-js'
import type { ExpandedArtifact } from './ArtifactExpansion'
import type { ArtifactGroupTree } from './artifactGroupData'
import type { ArtifactInlineContext } from './artifactInlineContext'
import type { ArtifactGroupPublicationItem, ArtifactGroupPublicationLeaf, ArtifactGroupPublicationRow } from '~/components/chat/model/artifactGroupPublication'
import type { ArtifactAddress, ArtifactGroupNode } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import ChevronRight from 'lucide-solid/icons/chevron-right'
import CornerDownRight from 'lucide-solid/icons/corner-down-right'
import Download from 'lucide-solid/icons/download'
import ExternalLink from 'lucide-solid/icons/external-link'
import Folder from 'lucide-solid/icons/folder'
import FolderOpen from 'lucide-solid/icons/folder-open'
import { createEffect, createMemo, createSignal, For, onCleanup, Show } from 'solid-js'
import { useChatExpansion } from '~/components/chat/ChatExpansion'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { base as iconButtonBase, sizeMd as iconButtonSizeMd } from '~/components/common/IconButton.css'
import { chevron, chevronExpanded, chevronPlaceholder } from '~/components/tree/sharedTree.css'
import { MAX_ARTIFACT_GROUP_THUMBNAIL_STRIP } from '~/generated/contracts/artifacts'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createAccountScopedCache } from '~/lib/accountScopedCache'
import { lruSet } from '~/lib/mapLru'
import { pluralize } from '~/lib/plural'
import { clippedText } from '~/styles/shared.css'
import { artifactViewAddress } from './artifactData'
import { ArtifactExpansion } from './ArtifactExpansion'
import {
  artifactGroupAddress,
  groupContentLabel,
  groupCountsLabel,
  groupEntryName,
  isArtifactGroupFolder,
  isArtifactGroupLeaf,
  readArtifactGroupTree,
} from './artifactGroupData'
import { onArtifactHistoryChange } from './artifactHistory'
import { artifactKindIcon, artifactKindLabel, hasArtifactThumbnail } from './artifactKind'
import {
  artifactActionGhost,
  artifactActionPrimary,
  artifactCard,
  artifactCardActions,
  artifactCardHeader,
  artifactCardMeta,
  artifactCardStatus,
  artifactCardSummary,
  artifactCardText,
  artifactCardTitle,
  artifactGroupBadge,
  artifactGroupDescription,
  artifactGroupDisclosure,
  artifactGroupFolderIcon,
  artifactGroupHeader,
  artifactGroupHint,
  artifactGroupMeta,
  artifactGroupSubtree,
  artifactGroupTree,
  artifactGroupTreeAction,
  artifactGroupTreeDetail,
  artifactGroupTreeFooter,
  artifactGroupTreeItem,
  artifactGroupTreeMain,
  artifactGroupTreeName,
  artifactGroupTreeNote,
  artifactGroupTreeRow,
  artifactThumbnailMore,
  artifactThumbnailMoreSlot,
  artifactThumbnailSlot,
  artifactThumbnailStrip,
  artifactThumbnailTile,
} from './artifacts.css'
import { ArtifactThumbnail } from './ArtifactThumbnail'
import { createGroupArchiveDownload } from './createGroupArchiveDownload'

const MAX_CACHED_SUBTREES = 64
const INDENT_PX = 16

/** The subgroups that a card loaded, so that a card that mounts again shows them at once. */
const subtrees = new Map<string, ArtifactGroupTree>()
const subtreeAccount = createAccountScopedCache(() => subtrees.clear())

function subtreeKey(workerId: string, messageId: string, groupId: string): string {
  return JSON.stringify([workerId, messageId, groupId])
}

function cachedSubtree(key: string): ArtifactGroupTree | undefined {
  subtreeAccount.sync()
  return subtrees.get(key)
}

function rememberSubtree(key: string, tree: ArtifactGroupTree) {
  subtreeAccount.sync()
  lruSet(subtrees, key, tree, MAX_CACHED_SUBTREES)
}

function forgetSubtreesFor(workerId: string, messageId: string) {
  subtreeAccount.sync()
  const prefix = `${JSON.stringify([workerId, messageId]).slice(0, -1)},`
  for (const key of subtrees.keys()) {
    if (key.startsWith(prefix))
      subtrees.delete(key)
  }
}

/** One row of the content: an entry of the message, or a node that the card loaded. */
type GroupRowEntry
  = | { kind: 'group', groupId: string, name: string, title: string, itemCount: number }
    | { kind: 'artifact', name: string, title: string, detail: string, icon: ReturnType<typeof artifactKindIcon>, address: ArtifactAddress | undefined }

export interface ArtifactGroupInlineProps {
  publication: ArtifactGroupPublicationRow
  context?: ArtifactInlineContext | undefined
  /** Hidden measurement: draw the same boxes without a request and without a control. */
  measure?: boolean | undefined
  expanded: boolean
  onToggleExpanded: () => void
  openSubgroups: ReadonlySet<string>
  onToggleSubgroup: (groupId: string) => void
}

/** The chat card of one artifact group. */
export function ArtifactGroupInline(props: ArtifactGroupInlineProps): JSX.Element {
  const interactive = () => !props.measure && props.context !== undefined
  const groupAddress = (groupId: string) => artifactGroupAddress(groupId, { case: 'messageId', value: props.context?.messageId ?? '' })
  const leafAddress = (leaf: ArtifactGroupPublicationLeaf) => create(ArtifactAddressSchema, {
    ref: { artifactId: leaf.artifactId, revisionId: leaf.revisionId },
    source: { reference: { case: 'messageId', value: props.context?.messageId ?? '' } },
  })
  const openGroup = (groupId: string) => props.context?.openGroup?.(groupAddress(groupId))
  const openThisGroup = () => openGroup(props.publication.groupId)

  const expand = useChatExpansion()
  // Capture the address and the tab action before the virtualizer can unmount this row.
  const preview = (initial: ExpandedArtifact, fromThumbnail: boolean) => {
    const host = props.context
    if (!host)
      return
    const { workerId, open, openGroup, workspaceArchived } = host
    const group = groupAddress(props.publication.groupId)
    const openInTab = fromThumbnail && openGroup
      ? ({ address, relativePath }: ExpandedArtifact) => {
          const ref = address.ref!
          openGroup(group, { artifactId: ref.artifactId, revisionId: ref.revisionId, relativePath })
        }
      : open && ((item: ExpandedArtifact) => open(item.address))
    if (!expand) {
      openInTab?.(initial)
      return
    }
    expand(close => (
      <ArtifactExpansion
        workerId={workerId}
        group={group}
        initial={initial}
        openInTab={workspaceArchived ? undefined : openInTab}
        onClose={close}
      />
    ))
  }

  const canOpenAsChild = () => props.context?.openGroupAsChild !== undefined && !props.context.workspaceArchived

  const mediaCount = () => props.publication.kindCounts.reduce((total, { kind, count }) => total + (hasArtifactThumbnail(kind)
    ? count
    : 0), 0)
  // The last place of the row holds "+N more" when not every image fits.
  const thumbnails = () => mediaCount() > props.publication.mediaPreviews.length
    ? props.publication.mediaPreviews.slice(0, MAX_ARTIFACT_GROUP_THUMBNAIL_STRIP - 1)
    : props.publication.mediaPreviews
  const listedItems = () => props.publication.previewItems.reduce((total, item) => total + (item.isGroup
    ? item.itemCount
    : 1), 0)

  const archive = createGroupArchiveDownload({
    workerId: () => props.context?.workerId,
    address: () => groupAddress(props.publication.groupId),
  })
  const [historyTick, setHistoryTick] = createSignal(0)
  createEffect(() => {
    const workerId = props.context?.workerId
    const messageId = props.context?.messageId ?? ''
    if (props.measure || !workerId)
      return
    onCleanup(onArtifactHistoryChange(workerId, { groupId: props.publication.groupId }, () => {
      forgetSubtreesFor(workerId, messageId)
      setHistoryTick(count => count + 1)
    }))
  })

  const previewEntry = (item: ArtifactGroupPublicationItem): GroupRowEntry => item.isGroup
    ? { kind: 'group', groupId: item.groupId, name: groupEntryName(item.relativePath), title: item.title, itemCount: item.itemCount }
    : {
        kind: 'artifact',
        name: groupEntryName(item.relativePath),
        title: item.title,
        detail: `${artifactKindLabel(item.artifactKind)} · v${item.ordinal}`,
        icon: artifactKindIcon(item.artifactKind),
        address: leafAddress(item),
      }

  const nodeEntry = (node: ArtifactGroupNode): GroupRowEntry[] => {
    const name = groupEntryName(node.relativePath)
    if (isArtifactGroupFolder(node)) {
      const group = node.entry.value
      return [{ kind: 'group', groupId: group.groupId, name, title: group.title, itemCount: group.itemCount }]
    }
    if (!isArtifactGroupLeaf(node))
      return []
    const view = node.entry.value.latest
    const revision = view?.revision
    return revision === undefined
      ? []
      : [
          {
            kind: 'artifact',
            name,
            title: revision.title,
            detail: `${artifactKindLabel(revision.kind)} · v${revision.ordinal}`,
            icon: artifactKindIcon(revision.kind),
            address: artifactViewAddress(view),
          },
        ]
  }

  const Subtree = (subtree: { groupId: string, depth: number }): JSX.Element => {
    const key = createMemo(() => subtreeKey(props.context?.workerId ?? '', props.context?.messageId ?? '', subtree.groupId))
    const [loaded, setLoaded] = createSignal<ArtifactGroupTree>()
    const [failed, setFailed] = createSignal(false)
    const [attempt, setAttempt] = createSignal(0)
    const tree = () => loaded() ?? cachedSubtree(key())
    createEffect(() => {
      const workerId = props.context?.workerId
      const current = key()
      void historyTick()
      void attempt()
      setLoaded(undefined)
      setFailed(false)
      if (props.measure || !workerId)
        return
      const cached = cachedSubtree(current)
      if (cached !== undefined) {
        setLoaded(cached)
        return
      }
      const controller = new AbortController()
      onCleanup(() => controller.abort())
      readArtifactGroupTree(workerId, groupAddress(subtree.groupId), { maxDepth: 1, signal: controller.signal }).then((result) => {
        rememberSubtree(current, result)
        if (!controller.signal.aborted)
          setLoaded(result)
      }, () => {
        if (!controller.signal.aborted)
          setFailed(true)
      })
    })
    return (
      <Show
        when={tree()}
        fallback={(
          <p class={artifactGroupTreeNote} role="status">
            <Show when={failed()} fallback="Loading…">
              {'Could not load this subgroup. '}
              <button type="button" class={artifactActionGhost} onClick={() => setAttempt(count => count + 1)}>Retry</button>
            </Show>
          </p>
        )}
      >
        {current => (
          <ul class={artifactGroupSubtree}>
            <For each={current().nodes.flatMap(nodeEntry)}>
              {entry => <Row entry={entry} depth={subtree.depth} />}
            </For>
          </ul>
        )}
      </Show>
    )
  }

  function Row(row: { entry: GroupRowEntry, depth: number }): JSX.Element {
    const open = () => row.entry.kind === 'group' && props.openSubgroups.has(row.entry.groupId)
    const detail = () => row.entry.kind === 'group'
      ? pluralize(row.entry.itemCount, 'item')
      : row.entry.detail
    const icon = () => row.entry.kind === 'group'
      ? (open() ? FolderOpen : Folder)
      : row.entry.icon
    const label = () => (
      <>
        <Show when={row.entry.kind === 'group'} fallback={<span class={chevronPlaceholder} />}>
          <Icon
            icon={ChevronRight}
            size="md"
            class={open()
              ? `${chevron} ${chevronExpanded}`
              : chevron}
          />
        </Show>
        <Icon
          icon={icon()}
          size="sm"
          {...(row.entry.kind === 'group'
            ? { class: artifactGroupFolderIcon }
            : {})}
        />
        <Show
          when={!props.measure}
          fallback={<span class={`${clippedText} ${artifactGroupTreeName}`}>{row.entry.name}</span>}
        >
          <ClippedText
            text={row.entry.name}
            class={artifactGroupTreeName}
            {...(row.entry.title !== row.entry.name
              ? { detail: row.entry.title }
              : {})}
          />
        </Show>
        <span class={artifactGroupTreeDetail}>{detail()}</span>
      </>
    )
    const openEntry = () => {
      if (row.entry.kind === 'group')
        openGroup(row.entry.groupId)
      else if (row.entry.address)
        props.context?.open?.(row.entry.address)
    }
    const activate = () => {
      if (row.entry.kind === 'group')
        props.onToggleSubgroup(row.entry.groupId)
      else if (row.entry.address)
        preview({ address: row.entry.address, relativePath: row.entry.name }, false)
    }
    const indent = () => ({ 'padding-left': `${row.depth * INDENT_PX}px` })
    return (
      <li class={artifactGroupTreeItem}>
        <div class={artifactGroupTreeRow} style={indent()}>
          <Show
            when={interactive()}
            fallback={<span class={artifactGroupTreeMain}>{label()}</span>}
          >
            <button
              type="button"
              class={artifactGroupTreeMain}
              aria-expanded={row.entry.kind === 'group'
                ? open()
                : undefined}
              onClick={activate}
            >
              {label()}
            </button>
            <IconButton
              class={artifactGroupTreeAction}
              icon={ExternalLink}
              iconSize="xs"
              size="sm"
              title={row.entry.kind === 'group'
                ? 'Open Group in Tab'
                : 'Open in Tab'}
              onClick={openEntry}
            />
          </Show>
        </div>
        <Show when={open() && row.entry.kind === 'group' && row.entry}>
          {entry => <Subtree groupId={entry().groupId} depth={row.depth + 1} />}
        </Show>
      </li>
    )
  }

  const disclosureLabel = () => `${props.expanded
    ? 'Hide'
    : 'View'} Contents (${props.publication.itemCount})`
  const moreLabel = () => (
    <>
      <span>{`+${mediaCount() - thumbnails().length} more`}</span>
      <span>Gallery</span>
    </>
  )

  return (
    <section class={artifactCard} aria-label={props.publication.title} data-artifact-group={props.publication.groupId}>
      <div class={`${artifactCardHeader} ${artifactGroupHeader}`}>
        <div class={`${artifactCardMeta} ${artifactGroupMeta}`}>
          <span class={artifactGroupBadge} aria-hidden="true">
            <Icon icon={Folder} size="md" />
          </span>
          <div class={artifactCardText}>
            <h3 class={artifactCardTitle}>
              <Show
                when={!props.measure}
                fallback={<span class={clippedText}>{props.publication.title}</span>}
              >
                <ClippedText text={props.publication.title} focusWhenClipped />
              </Show>
              {' '}
              <span class="badge compact" data-variant="secondary">
                {groupCountsLabel(props.publication.itemCount, props.publication.subgroupCount)}
              </span>
            </h3>
            <p class={artifactCardSummary}>
              <Show
                when={!props.measure}
                fallback={<span class={clippedText}>{groupContentLabel(props.publication.kindCounts, props.publication.totalSize)}</span>}
              >
                <ClippedText text={groupContentLabel(props.publication.kindCounts, props.publication.totalSize)} />
              </Show>
            </p>
            <Show when={props.publication.summary}>
              <p class={artifactGroupDescription}>{props.publication.summary}</p>
            </Show>
          </div>
        </div>
        <Show when={props.context?.openGroup}>
          <div class={artifactCardActions}>
            <Show
              when={!props.measure}
              fallback={(
                <>
                  <span class={artifactActionPrimary} aria-hidden="true">Open in Tab</span>
                  <Show when={canOpenAsChild()}>
                    <span class={`${iconButtonBase} ${iconButtonSizeMd}`} aria-hidden="true" />
                  </Show>
                  <span class={`${iconButtonBase} ${iconButtonSizeMd}`} aria-hidden="true" />
                </>
              )}
            >
              <button type="button" class={artifactActionPrimary} onClick={() => openThisGroup()}>Open in Tab</button>
              <Show when={canOpenAsChild()}>
                <IconButton
                  icon={CornerDownRight}
                  size="md"
                  title="Open as Child Tab…"
                  onClick={() => props.context?.openGroupAsChild?.(groupAddress(props.publication.groupId), props.publication.title)}
                />
              </Show>
              <IconButton
                icon={Download}
                size="md"
                title="Download Archive"
                state={archive.downloading()
                  ? IconButtonState.Loading
                  : IconButtonState.Enabled}
                onClick={() => { void archive.download() }}
              />
            </Show>
          </div>
        </Show>
      </div>
      <Show when={archive.error()}>
        <div class={artifactCardStatus}><p role="status">{archive.error()}</p></div>
      </Show>
      <Show when={thumbnails().length > 0}>
        <ul class={artifactThumbnailStrip} aria-label="Image previews">
          <For each={thumbnails()}>
            {leaf => (
              <li class={artifactThumbnailSlot}>
                <Show when={interactive()} fallback={<span class={artifactThumbnailTile} aria-hidden="true" />}>
                  <button
                    type="button"
                    class={artifactThumbnailTile}
                    aria-label={`Open ${groupEntryName(leaf.relativePath)}`}
                    onClick={() => preview({ address: leafAddress(leaf), relativePath: leaf.relativePath }, true)}
                  >
                    <ArtifactThumbnail workerId={props.context?.workerId ?? ''} address={leafAddress(leaf)} kind={leaf.artifactKind} />
                  </button>
                </Show>
              </li>
            )}
          </For>
          <Show when={mediaCount() > thumbnails().length}>
            <li class={artifactThumbnailMoreSlot}>
              <Show when={interactive()} fallback={<span class={artifactThumbnailMore} aria-hidden="true">{moreLabel()}</span>}>
                <button type="button" class={artifactThumbnailMore} onClick={() => openThisGroup()}>{moreLabel()}</button>
              </Show>
            </li>
          </Show>
        </ul>
      </Show>
      <Show when={props.publication.previewItems.length > 0}>
        <div class={artifactGroupDisclosure}>
          <Show
            when={!props.measure}
            fallback={(
              <span class={artifactActionGhost}>
                <Icon icon={ChevronRight} size="md" class={chevron} />
                <span>{disclosureLabel()}</span>
              </span>
            )}
          >
            <button type="button" class={artifactActionGhost} aria-expanded={props.expanded} onClick={() => props.onToggleExpanded()}>
              <Icon
                icon={ChevronRight}
                size="md"
                class={props.expanded
                  ? `${chevron} ${chevronExpanded}`
                  : chevron}
              />
              <span>{disclosureLabel()}</span>
            </button>
          </Show>
          <Show when={thumbnails().length > 0}>
            <span class={artifactGroupHint}>
              <Show
                when={!props.measure}
                fallback={<span class={clippedText}>Click thumbnail to open image</span>}
              >
                <ClippedText text="Click thumbnail to open image" />
              </Show>
            </span>
          </Show>
        </div>
        <Show when={props.expanded}>
          <ul class={artifactGroupTree} aria-label={`Contents of ${props.publication.title}`}>
            <For each={props.publication.previewItems}>
              {item => <Row entry={previewEntry(item)} depth={0} />}
            </For>
            <Show when={props.publication.previewTruncated === true || listedItems() < props.publication.itemCount}>
              <li class={artifactGroupTreeFooter}>
                <Show when={interactive()} fallback={<span class={artifactActionGhost}>Show All in Tab</span>}>
                  <button type="button" class={artifactActionGhost} onClick={() => openThisGroup()}>Show All in Tab</button>
                </Show>
              </li>
            </Show>
          </ul>
        </Show>
      </Show>
    </section>
  )
}
