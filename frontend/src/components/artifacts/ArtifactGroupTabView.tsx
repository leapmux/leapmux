import type { LucideIcon } from 'lucide-solid'
import type { JSX } from 'solid-js'
import type { ArtifactGroupFolderNode, ArtifactGroupLeafNode, ArtifactGroupLeafSelection } from './artifactGroupData'
import type { ArtifactRevisionMeta, ArtifactStepping, ArtifactViewerHandlers } from './ArtifactTabView'
import type { SelectMenuOption } from '~/components/common/SelectMenu'
import type { ArtifactAddress, ArtifactGroupAddress, ArtifactGroupNode, ArtifactGroupSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactGroupLeafTarget } from '~/stores/tabMetadata.store'
import { create } from '@bufbuild/protobuf'
import ChevronDown from 'lucide-solid/icons/chevron-down'
import CornerUpLeft from 'lucide-solid/icons/corner-up-left'
import Download from 'lucide-solid/icons/download'
import ExternalLink from 'lucide-solid/icons/external-link'
import Folder from 'lucide-solid/icons/folder'
import LinkHorizontal from 'lucide-solid/icons/link-horizontal'
import PanelLeft from 'lucide-solid/icons/panel-left'
import { batch, createEffect, createMemo, createSignal, For, Match, on, Show, Switch, untrack } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { SelectMenu } from '~/components/common/SelectMenu'
import { Tooltip } from '~/components/common/Tooltip'
import { createViewerSession } from '~/components/common/viewerPosition'
import { useWindowPointerDrag } from '~/components/shell/windowPointerDrag'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { useIsMobileLayout } from '~/hooks/useIsMobileLayout'
import { KEY_ARTIFACT_GROUP_TREE_WIDTH, localStorageGet, localStorageSet } from '~/lib/browserStorage'
import { clamp } from '~/lib/clamp'
import { browserLinkOrigin } from '~/lib/systemInfo'
import { hasOpenMenuPopover, INPUT_OR_EDITABLE_SELECTOR, isEscapeBlockedByFocus, isTypingElement } from '~/lib/textInputBehavior'
import { fieldTriggerChevron, fullWidthFieldTrigger } from '~/styles/shared.css'
import { sameArtifactAddress } from './artifactData'
import {
  artifactGroupAddress,
  artifactGroupLeaves,
  groupCountsLabel,
  groupEntryName,
  isArtifactGroupFolder,
  isArtifactGroupLeaf,
  isUnloadedFolder,
} from './artifactGroupData'
import { ArtifactGroupOverview, overviewIsFlat } from './ArtifactGroupOverview'
import * as styles from './artifactGroupTab.css'
import { artifactGroupTabState, rootGroupSelection } from './artifactGroupTabState'
import { ArtifactGroupTree } from './ArtifactGroupTree'
import { ancestorFolders, createArtifactGroupTreeState, findFolder, findLeaf, leafArtifactId } from './artifactGroupTreeState'
import { artifactKindIcon } from './artifactKind'
import { artifactGroupAddressLink, copyArtifactGroupLink } from './artifactLinks'
import { artifactActionOutline, artifactGroupFolderIcon } from './artifacts.css'
import { ArtifactTabView } from './ArtifactTabView'
import { createBackToMessage } from './createBackToMessage'
import { createGroupArchiveDownload } from './createGroupArchiveDownload'

const MIN_TREE_WIDTH = 180
const MAX_TREE_WIDTH = 480
const DEFAULT_TREE_WIDTH = 240
const TREE_WIDTH_STEP = 16

export interface ArtifactGroupMeta {
  title: string
  originAgentId: string
}

export interface ArtifactGroupTabViewProps extends ArtifactViewerHandlers {
  /** The tab that shows the group. A preview without a tab leaves it out. */
  tabId?: string | undefined
  /** Pending leaf selection target from `TabMetadata.artifactGroupLeafTarget`. */
  leafTarget?: ArtifactGroupLeafTarget | null | undefined
  /** Called once `leafTarget` is consumed so the caller clears it if its nonce still matches. */
  onLeafTargetConsumed?: ((nonce: number) => void) | undefined
  /** The artifact that a preview without a tab shows first. */
  initialSelection?: ArtifactGroupLeafSelection | undefined
  workerId: string
  workspaceId: string
  workspaceArchived?: boolean | undefined
  address: ArtifactGroupAddress
  visible: boolean
  onGroupMeta?: ((meta: ArtifactGroupMeta) => void) | undefined
  onRevisionMeta?: ((meta: ArtifactRevisionMeta) => void) | undefined
  onOpenGroupInTab?: ((address: ArtifactGroupAddress, title: string) => void) | undefined
  onOpenStandaloneTab?: ((address: ArtifactAddress, title: string) => void) | undefined
}

/** The tab of an artifact group: its tree on the left, and its gallery or one artifact on the right. */
export function ArtifactGroupTabView(props: ArtifactGroupTabViewProps): JSX.Element {
  const session = createViewerSession()
  const targetKey = () => `${props.workerId}\0${props.address.ref?.groupId ?? ''}`
  return (
    <Show when={session()} keyed>
      {_owner => (
        <Show when={targetKey()} keyed>
          {_target => <ArtifactGroupReader {...props} />}
        </Show>
      )}
    </Show>
  )
}

function readTreeWidth(): number {
  const saved = localStorageGet<unknown>(KEY_ARTIFACT_GROUP_TREE_WIDTH)
  return typeof saved === 'number' && Number.isFinite(saved)
    ? clamp(saved, MIN_TREE_WIDTH, MAX_TREE_WIDTH)
    : DEFAULT_TREE_WIDTH
}

/** Tell whether the entry at `path` is this subgroup or lies below it. */
function folderContains(folder: ArtifactGroupFolderNode, path: string): boolean {
  return path === folder.relativePath || path.startsWith(`${folder.relativePath}/`)
}

/** The step that a key asks for: -1 for the previous artifact, 1 for the next one, or 0. */
function stepOfKey(event: KeyboardEvent): -1 | 0 | 1 {
  if (event.metaKey)
    return 0
  // Some keyboard layouts type a bracket with AltGr or with Option.
  if (!event.ctrlKey || event.getModifierState('AltGraph')) {
    if (event.key === '[')
      return -1
    if (event.key === ']')
      return 1
  }
  if (event.altKey && !event.ctrlKey && !event.shiftKey) {
    if (event.key === 'ArrowLeft')
      return -1
    if (event.key === 'ArrowRight')
      return 1
  }
  return 0
}

function ArtifactGroupReader(props: ArtifactGroupTabViewProps): JSX.Element {
  const compact = useIsMobileLayout()
  const rootId = createMemo(() => props.address.ref?.groupId ?? '')
  const rootSelection = () => rootGroupSelection(rootId())
  const {
    selection,
    setSelection,
    returnFolder,
    setReturnFolder,
    galleryOrder,
    setGalleryOrder,
    view,
    setView,
    expanded,
    setExpanded,
    treeOpen,
    setTreeOpen,
  } = untrack(() => artifactGroupTabState(props.workerId, props.tabId, rootId()))
  const [notice, setNotice] = createSignal('')
  const [treeWidth, setTreeWidth] = createSignal(readTreeWidth())
  const [previewSelection, setPreviewSelection] = createSignal(untrack(() => props.initialSelection))
  let rootElement: HTMLDivElement | undefined
  let detailElement: HTMLDivElement | undefined
  let treeElement: HTMLElement | undefined

  const pendingRequest = () => props.leafTarget ?? undefined
  /** The artifact that somebody asked this tab to show and that it does not show yet. */
  const requested = () => pendingRequest()?.selection ?? previewSelection()

  const state = createArtifactGroupTreeState({
    workerId: () => props.workerId,
    address: () => props.address,
    active: () => props.visible,
    shows: (folder) => {
      const { groupId } = folder.entry.value
      const request = requested()?.relativePath
      const shown = selection()
      if (expanded().has(groupId) || folderContains(folder, shown.relativePath) || (request !== undefined && folderContains(folder, request)))
        return true
      return shown.kind === 'folder' && overviewIsFlat(view())
        && (shown.groupId === rootId() || folder.relativePath.startsWith(`${shown.relativePath}/`))
    },
  })
  const nodes = (): readonly ArtifactGroupNode[] => state.tree()?.nodes ?? []

  /** The group that the overview shows, or that holds the overview to return to. */
  const shownFolder = createMemo(() => {
    const loaded = state.tree()
    const shown = selection()
    if (!loaded || shown.kind !== 'folder')
      return undefined
    if (shown.groupId === rootId())
      return { group: loaded.group, nodes: loaded.nodes, unloaded: false }
    const folder = findFolder(loaded.nodes, shown.groupId)
    return folder && { group: folder.entry.value, nodes: folder.children, unloaded: isUnloadedFolder(folder) }
  })
  const leaves = createMemo(() => artifactGroupLeaves(nodes()))
  const shownLeaf = createMemo(() => {
    const shown = selection()
    return shown.kind === 'leaf'
      ? leaves().find(leaf => leafArtifactId(leaf) === shown.artifactId)
      : undefined
  })
  const isNested = () => {
    const shown = selection()
    return shown.kind === 'folder' && shown.groupId !== rootId()
  }

  // ---- Selection ----

  const inTree = () => treeElement?.contains(document.activeElement) ?? false
  /** Move the focus into the right side, so that its keys work. The tree keeps a focus that it has. */
  function focusDetail(artifactId?: string) {
    if (!props.visible || inTree())
      return
    const card = artifactId === undefined
      ? undefined
      : detailElement?.querySelector<HTMLElement>(`[data-artifact-group-leaf="${CSS.escape(artifactId)}"]`)
    if (card)
      card.focus()
    else
      detailElement?.focus({ preventScroll: true })
  }

  function expandTo(relativePath: string) {
    const wanted = [rootId(), ...ancestorFolders(nodes(), relativePath).map(folder => folder.entry.value.groupId)]
    const current = expanded()
    if (wanted.some(id => !current.has(id)))
      setExpanded(new Set([...current, ...wanted]))
  }

  function showLeaf(leaf: ArtifactGroupLeafNode, revisionId?: string) {
    const ref = leaf.entry.value.latest?.revision?.ref
    if (!ref)
      return
    batch(() => {
      setNotice('')
      const shown = selection()
      if (shown.kind === 'folder')
        setReturnFolder(shown.groupId)
      setSelection({
        kind: 'leaf',
        artifactId: ref.artifactId,
        revisionId: revisionId || ref.revisionId,
        relativePath: leaf.relativePath,
      })
      expandTo(leaf.relativePath)
    })
  }

  /** Open an artifact. `order` holds the artifacts of the gallery that it comes from. */
  function openLeaf(leaf: ArtifactGroupLeafNode, order: readonly string[] | undefined, revisionId?: string) {
    batch(() => {
      setGalleryOrder(order)
      showLeaf(leaf, revisionId)
    })
    focusDetail()
  }

  /** Show the overview of a group. The filters stay when the user comes back to the same group. */
  function selectFolder(groupId: string) {
    const shown = selection()
    const previous = shown.kind === 'folder'
      ? shown.groupId
      : returnFolder()
    const folder = groupId === rootId()
      ? undefined
      : findFolder(nodes(), groupId)
    batch(() => {
      setNotice('')
      if (previous !== groupId)
        setView(current => ({ ...current, kind: undefined }))
      if (folder)
        expandTo(folder.relativePath)
      setSelection(folder
        ? { kind: 'folder', groupId, relativePath: folder.relativePath }
        : rootSelection())
    })
    focusDetail(shown.kind === 'leaf'
      ? shown.artifactId
      : undefined)
  }

  const steppingLeaves = createMemo(() => {
    const shown = selection()
    if (shown.kind !== 'leaf')
      return []
    const byId = new Map(leaves().map(leaf => [leafArtifactId(leaf), leaf]))
    const listed = galleryOrder()?.flatMap(id => byId.get(id) ?? [])
    return listed?.some(leaf => leafArtifactId(leaf) === shown.artifactId)
      ? listed
      : leaves()
  })
  function step(by: -1 | 1) {
    const shown = selection()
    const list = steppingLeaves()
    const index = list.findIndex(leaf => shown.kind === 'leaf' && leafArtifactId(leaf) === shown.artifactId)
    const target = index < 0
      ? undefined
      : list[index + by]
    if (!target)
      return
    showLeaf(target)
    // The browser drops the focus of a button that becomes disabled at the end of the list.
    if (!rootElement?.contains(document.activeElement))
      focusDetail()
  }
  const stepping = createMemo<ArtifactStepping | undefined>(() => {
    const shown = selection()
    const list = steppingLeaves()
    const index = list.findIndex(leaf => shown.kind === 'leaf' && leafArtifactId(leaf) === shown.artifactId)
    return index < 0
      ? undefined
      : {
          index,
          total: list.length,
          hasPrev: index > 0,
          hasNext: index < list.length - 1,
          onPrev: () => step(-1),
          onNext: () => step(1),
        }
  })

  // A live change can remove the entry that the tab shows, or remove every artifact
  // matching the active kind filter. Reset cleanly so the view is never stuck.
  createEffect(on(state.tree, (loaded) => {
    if (!loaded)
      return
    const shown = selection()
    if (!(shown.kind === 'folder' && shown.groupId === rootId())) {
      const present = shown.kind === 'folder'
        ? findFolder(loaded.nodes, shown.groupId)
        : findLeaf(loaded.nodes, shown.artifactId)
      if (!present) {
        batch(() => {
          setSelection(rootSelection())
          setView(current => ({ ...current, kind: undefined }))
          setNotice('The item that you viewed is no longer in this group.')
        })
        return
      }
    }
    const activeKind = view().kind
    if (activeKind !== undefined) {
      const folder = shownFolder()
      if (folder && !folder.group.kindCounts.some(entry => entry.kind === activeKind && entry.count > 0))
        setView(current => ({ ...current, kind: undefined }))
    }
  }))

  createEffect(() => {
    const loaded = state.tree()
    const request = requested()
    if (!loaded || !request || !props.visible)
      return
    const leaf = findLeaf(loaded.nodes, request.artifactId)
    const failed = state.failedFolders()
    if (!leaf && request.relativePath !== undefined
      && ancestorFolders(loaded.nodes, request.relativePath).some(folder => isUnloadedFolder(folder) && !failed.has(folder.entry.value.groupId))) {
      // The tree state loads the subgroups on the path, and this effect then runs again.
      return
    }
    untrack(() => {
      const pending = pendingRequest()
      if (pending)
        props.onLeafTargetConsumed?.(pending.nonce)
      else
        setPreviewSelection(undefined)
      if (leaf) {
        openLeaf(leaf, undefined, request.revisionId)
        return
      }
      selectFolder(rootId())
      setNotice('The artifact is no longer in this group.')
    })
  })

  // `on` tracks the tree alone. The callback reads the state of the tab, and a change of
  // that state must not report the same group again.
  createEffect(on(() => state.tree()?.group, (group) => {
    if (group)
      props.onGroupMeta?.({ title: group.title, originAgentId: group.origin?.agentId ?? '' })
  }))

  // ---- Actions ----

  /** The group that the actions of the header act on. */
  const actionGroup = () => shownFolder()?.group
  const addressOf = (groupId: string) => groupId === rootId()
    ? props.address
    : artifactGroupAddress(groupId, props.address.source?.reference ?? { case: 'library', value: true })
  const archive = createGroupArchiveDownload({
    workerId: () => props.workerId,
    address: () => {
      const group = actionGroup()
      return group && addressOf(group.groupId)
    },
  })
  const backToMessage = createBackToMessage({
    workerId: () => props.workerId,
    origin: () => actionGroup()?.origin,
    reveal: () => props.backToMessage,
    subject: () => props.visible && selection(),
    onUnavailable: () => setNotice('The source message is unavailable. The group is still here.'),
  })
  const copyLink = async () => {
    const group = actionGroup()
    const link = group && artifactGroupAddressLink(props.workspaceId, props.workerId, addressOf(group.groupId))
    if (link)
      await copyArtifactGroupLink(link, browserLinkOrigin())
  }
  const openGroupInTab = (group: ArtifactGroupSummary) => props.onOpenGroupInTab?.(addressOf(group.groupId), group.title)

  interface HeaderAction {
    label: string
    icon: LucideIcon
    visible: () => boolean
    busy?: () => boolean
    onClick: () => void
  }
  const headerActions: readonly HeaderAction[] = [
    {
      label: 'Back to Message',
      icon: CornerUpLeft,
      visible: () => Boolean(actionGroup()?.origin?.agentId && props.backToMessage),
      onClick: () => void backToMessage(),
    },
    {
      label: 'Open Group in Tab',
      icon: ExternalLink,
      visible: () => isNested() && props.onOpenGroupInTab !== undefined,
      onClick: () => {
        const group = actionGroup()
        if (group)
          openGroupInTab(group)
      },
    },
    {
      label: 'Copy Group Link',
      icon: LinkHorizontal,
      visible: () => Boolean(browserLinkOrigin()),
      onClick: () => void copyLink(),
    },
    {
      label: 'Download Archive',
      icon: Download,
      visible: () => true,
      busy: archive.downloading,
      onClick: () => void archive.download(),
    },
  ]

  function openRevision(address: ArtifactAddress) {
    const shown = selection()
    const { ref } = address
    if (!ref || shown.kind !== 'leaf')
      return
    if (ref.artifactId === shown.artifactId) {
      setSelection({ ...shown, revisionId: ref.revisionId })
      return
    }
    // "Save as Version" can add the version to another artifact.
    const leaf = findLeaf(nodes(), ref.artifactId)
    if (leaf)
      openLeaf(leaf, undefined, ref.revisionId)
    else
      props.onOpenStandaloneTab?.(address, '')
  }

  const leafAddress = createMemo(() => {
    const shown = selection()
    const source = shownLeaf()?.entry.value.latest?.source
    return shown.kind === 'leaf' && source
      ? create(ArtifactAddressSchema, { ref: { artifactId: shown.artifactId, revisionId: shown.revisionId }, source })
      : undefined
  }, undefined, {
    // A live change replaces every node, and the viewer must not read the same version again.
    equals: sameArtifactAddress,
  })

  function onKeyDown(event: KeyboardEvent) {
    const { target } = event
    if (event.defaultPrevented || selection().kind !== 'leaf' || !(target instanceof Element) || !rootElement?.contains(target))
      return
    if (event.key === 'Escape') {
      if (isEscapeBlockedByFocus(event))
        return
      event.preventDefault()
      event.stopPropagation()
      selectFolder(findFolder(nodes(), returnFolder())
        ? returnFolder()
        : rootId())
      return
    }
    const by = stepOfKey(event)
    if (by === 0 || isTypingElement(target) || target.closest(`${INPUT_OR_EDITABLE_SELECTOR}, [role="menu"], [role="tree"]`) || hasOpenMenuPopover())
      return
    // Also at the end of the list, because Alt with an arrow key leaves the page in a browser.
    event.preventDefault()
    step(by)
  }

  // ---- Tree pane ----

  const drag = useWindowPointerDrag()
  const saveTreeWidth = () => void localStorageSet(KEY_ARTIFACT_GROUP_TREE_WIDTH, treeWidth())
  function startResize(event: PointerEvent) {
    event.preventDefault()
    const startX = event.clientX
    const startWidth = treeWidth()
    drag.start({
      onMove: move => setTreeWidth(clamp(startWidth + move.clientX - startX, MIN_TREE_WIDTH, MAX_TREE_WIDTH)),
      onUp: saveTreeWidth,
      coalesce: true,
    })
  }
  function resizeByKey(event: KeyboardEvent) {
    const next = {
      ArrowLeft: treeWidth() - TREE_WIDTH_STEP,
      ArrowRight: treeWidth() + TREE_WIDTH_STEP,
      Home: MIN_TREE_WIDTH,
      End: MAX_TREE_WIDTH,
    }[event.key]
    if (next === undefined || event.altKey || event.ctrlKey || event.metaKey)
      return
    event.preventDefault()
    setTreeWidth(clamp(next, MIN_TREE_WIDTH, MAX_TREE_WIDTH))
    saveTreeWidth()
  }

  const TreePane = (pane: { group: ArtifactGroupSummary }) => (
    <>
      <div class={styles.treePane} style={{ width: `${treeWidth()}px` }}>
        <div class={styles.treeHeader}>
          <span class={styles.treeTitle}>
            <Icon icon={Folder} size="sm" class={artifactGroupFolderIcon} />
            <ClippedText text={pane.group.title} />
          </span>
          <IconButton icon={PanelLeft} size="md" title="Hide Contents" onClick={() => setTreeOpen(false)} />
        </div>
        <p class={styles.treeMeta}>{groupCountsLabel(pane.group.itemCount, pane.group.subgroupCount)}</p>
        <div
          ref={(element) => {
            treeElement = element
          }}
          class={styles.treeBody}
        >
          <ArtifactGroupTree
            group={pane.group}
            nodes={nodes()}
            selection={selection()}
            expanded={expanded()}
            onExpandedChange={(groupId, open) => setExpanded((current) => {
              if (current.has(groupId) === open)
                return current
              const next = new Set(current)
              if (open)
                next.add(groupId)
              else
                next.delete(groupId)
              return next
            })}
            onSelectFolder={selectFolder}
            onSelectLeaf={leaf => openLeaf(leaf, undefined)}
            onOpenGroupInTab={props.onOpenGroupInTab && openGroupInTab}
          />
        </div>
      </div>
      <div
        class={styles.treeResizer}
        role="separator"
        tabIndex={0}
        aria-orientation="vertical"
        aria-label="Width of the contents"
        aria-valuemin={MIN_TREE_WIDTH}
        aria-valuemax={MAX_TREE_WIDTH}
        aria-valuenow={Math.round(treeWidth())}
        onPointerDown={startResize}
        onKeyDown={resizeByKey}
      />
    </>
  )

  const showTreeButton = () => (
    <Show when={!treeOpen()}>
      <IconButton icon={PanelLeft} size="md" title="Show Contents" onClick={() => setTreeOpen(true)} />
    </Show>
  )

  // ---- Path of the shown entry ----

  const shownPath = createMemo(() => {
    const shown = selection()
    return shown.kind === 'folder' && shown.groupId === rootId()
      ? undefined
      : { folders: ancestorFolders(nodes(), shown.relativePath), name: groupEntryName(shown.relativePath) }
  })

  const breadcrumb = () => (
    <>
      {showTreeButton()}
      <nav aria-label="Path in the group" class={styles.breadcrumbNav}>
        <ol class={styles.breadcrumb}>
          <li class={styles.breadcrumbItem}>
            <button type="button" class={styles.breadcrumbHome} onClick={() => selectFolder(rootId())}>Gallery</button>
          </li>
          <For each={shownPath()?.folders ?? []}>
            {folder => (
              <li class={styles.breadcrumbItem}>
                <span aria-hidden="true">›</span>
                <button type="button" class={styles.breadcrumbLink} onClick={() => selectFolder(folder.entry.value.groupId)}>
                  <ClippedText text={groupEntryName(folder.relativePath)} />
                </button>
              </li>
            )}
          </For>
          <li class={styles.breadcrumbItem}>
            <span aria-hidden="true">›</span>
            <h2 class={styles.breadcrumbCurrent} aria-current="page">
              <ClippedText text={shownPath()?.name ?? ''} focusWhenClipped />
            </h2>
          </li>
        </ol>
      </nav>
    </>
  )

  // ---- Mobile picker ----

  /** The path below the group of this tab, such as "desktop / step-1.png". */
  const pathLabel = (relativePath: string) => {
    const own = state.tree()?.group.relativePath
    return (own
      ? relativePath.slice(own.length + 1)
      : relativePath).split('/').join(' / ')
  }
  const pickerOptions = createMemo<SelectMenuOption[]>(() => {
    const loaded = state.tree()
    if (!loaded || !compact())
      return []
    const options: SelectMenuOption[] = [{
      value: `group:${rootId()}`,
      label: 'Overview',
      leading: () => <Icon icon={Folder} size="sm" class={artifactGroupFolderIcon} />,
      detail: { text: () => String(loaded.group.itemCount) },
    }]
    const add = (entries: readonly ArtifactGroupNode[]) => {
      for (const node of entries) {
        if (isArtifactGroupFolder(node)) {
          options.push({
            value: `group:${node.entry.value.groupId}`,
            label: pathLabel(node.relativePath),
            leading: () => <Icon icon={Folder} size="sm" class={artifactGroupFolderIcon} />,
            detail: { text: () => String(node.entry.value.itemCount) },
          })
          add(node.children)
        }
        else if (isArtifactGroupLeaf(node)) {
          const revision = node.entry.value.latest?.revision
          options.push({
            value: `artifact:${leafArtifactId(node)}`,
            label: pathLabel(node.relativePath),
            leading: () => <Icon icon={artifactKindIcon(revision?.kind ?? 0)} size="sm" class={styles.entryIcon} />,
            detail: { text: () => `v${revision?.ordinal ?? 0}` },
          })
        }
      }
    }
    add(loaded.nodes)
    return options
  })
  const pickerValue = () => {
    const shown = selection()
    return shown.kind === 'folder'
      ? `group:${shown.groupId}`
      : `artifact:${shown.artifactId}`
  }
  function pick(value: string) {
    if (value.startsWith('group:')) {
      selectFolder(value.slice('group:'.length))
      return
    }
    const leaf = findLeaf(nodes(), value.slice('artifact:'.length))
    if (leaf)
      openLeaf(leaf, undefined)
  }
  const mobilePosition = (group: ArtifactGroupSummary) => {
    const place = stepping()
    const path = [group.title, ...(shownPath()?.folders ?? []).map(folder => groupEntryName(folder.relativePath))].join(' › ')
    return place
      ? `${path} (${place.index + 1} of ${place.total})`
      : path
  }

  const MobileBar = (bar: { group: ArtifactGroupSummary }) => (
    <div class={styles.mobileBar}>
      <SelectMenu
        variant="field"
        ariaLabel="Contents"
        value={pickerValue()}
        options={pickerOptions()}
        emptyLabel="This group has no artifacts."
        onChange={pick}
        data-testid="artifact-group-picker"
        trigger={trigger => (
          <button type="button" class={fullWidthFieldTrigger} {...trigger}>
            <span class={styles.mobileTrigger}>
              <Icon icon={Folder} size="sm" class={artifactGroupFolderIcon} />
              <ClippedText text={shownPath()
                ? pathLabel(selection().relativePath)
                : 'Overview'}
              />
            </span>
            <Icon icon={ChevronDown} size="xs" class={fieldTriggerChevron} aria-hidden="true" />
          </button>
        )}
      />
      <div class={styles.mobileBarRow}>
        <ClippedText text={mobilePosition(bar.group)} />
        <Show
          when={stepping()}
          fallback={(
            <span class={styles.overviewHeaderActions}>
              <For each={headerActions}>
                {action => (
                  <Show when={action.visible()}>
                    <IconButton
                      icon={action.icon}
                      size="lg"
                      title={action.label}
                      state={action.busy?.()
                        ? IconButtonState.Loading
                        : IconButtonState.Enabled}
                      onClick={action.onClick}
                    />
                  </Show>
                )}
              </For>
            </span>
          )}
        >
          {place => (
            <span class={styles.overviewHeaderActions}>
              <Tooltip text="Previous Item" ariaLabel>
                <button type="button" class={artifactActionOutline} disabled={!place().hasPrev} onClick={() => step(-1)}>Prev</button>
              </Tooltip>
              <Tooltip text="Next Item" ariaLabel>
                <button type="button" class={artifactActionOutline} disabled={!place().hasNext} onClick={() => step(1)}>Next</button>
              </Tooltip>
            </span>
          )}
        </Show>
      </div>
    </div>
  )

  const OverviewHeader = (header: { group: ArtifactGroupSummary }) => (
    <header class={styles.overviewHeader}>
      <div class={styles.overviewHeaderLeading}>
        <Show when={!isNested()} fallback={breadcrumb()}>
          {showTreeButton()}
          <Icon icon={Folder} size="sm" class={artifactGroupFolderIcon} />
          <h2 class={styles.breadcrumbCurrent}><ClippedText text={header.group.title} focusWhenClipped /></h2>
        </Show>
      </div>
      <div class={styles.overviewHeaderActions}>
        <For each={headerActions}>
          {action => (
            <Show when={action.visible()}>
              <button
                type="button"
                class={artifactActionOutline}
                disabled={action.busy?.()}
                onClick={action.onClick}
              >
                {action.label}
              </button>
            </Show>
          )}
        </For>
      </div>
    </header>
  )

  const failedInView = () => {
    const shown = shownFolder()
    if (!shown)
      return false
    const failed = state.failedFolders()
    if (failed.size === 0)
      return false
    return failed.has(shown.group.groupId) || (overviewIsFlat(view()) && hasUnloaded(shown.nodes, folder => failed.has(folder.entry.value.groupId)))
  }
  const loadingInView = () => {
    const shown = shownFolder()
    if (!shown)
      return false
    const failed = state.failedFolders()
    const waits = (folder: ArtifactGroupFolderNode) => !failed.has(folder.entry.value.groupId)
    return (shown.unloaded && !failed.has(shown.group.groupId)) || (overviewIsFlat(view()) && hasUnloaded(shown.nodes, waits))
  }

  return (
    <div
      ref={rootElement}
      class={styles.groupRoot}
      data-testid="artifact-group-tab"
      data-artifact-group={rootId()}
      onKeyDown={onKeyDown}
    >
      <Show
        when={state.tree()}
        fallback={(
          <div class={styles.emptyMessage} role="status">
            <Switch fallback="Loading artifact group…">
              <Match when={state.failure() === 'unavailable'}>This artifact group is not available anymore.</Match>
              <Match when={state.failure() === 'failed'}>
                <p>Could not load this artifact group.</p>
                <button type="button" class={artifactActionOutline} onClick={() => void state.refresh()}>Retry</button>
              </Match>
            </Switch>
          </div>
        )}
      >
        {loaded => (
          <>
            <Show when={compact()}><MobileBar group={loaded().group} /></Show>
            <div class={styles.groupSplit}>
              <Show when={!compact() && treeOpen()}><TreePane group={loaded().group} /></Show>
              <div
                ref={(element) => {
                  detailElement = element
                }}
                class={styles.detailPane}
                tabIndex={-1}
              >
                <Show when={!compact() && shownFolder()}>
                  {shown => <OverviewHeader group={shown().group} />}
                </Show>
                <Show when={notice() || archive.error()}>
                  {text => <p class={styles.tabNotice} role="status">{text()}</p>}
                </Show>
                <Switch>
                  <Match when={shownFolder()}>
                    {shown => (
                      <ArtifactGroupOverview
                        workerId={props.workerId}
                        group={shown().group}
                        nodes={shown().nodes}
                        view={view()}
                        onViewChange={setView}
                        loading={loadingInView()}
                        failed={failedInView()}
                        onRetry={() => void state.refresh()}
                        incomplete={loaded().incomplete.has(shown().group.groupId)}
                        onOpenLeaf={(leaf, order) => openLeaf(leaf, order)}
                        onOpenFolder={selectFolder}
                        onOpenGroupInTab={props.onOpenGroupInTab && openGroupInTab}
                      />
                    )}
                  </Match>
                  <Match when={leafAddress()}>
                    {address => (
                      <ArtifactTabView
                        workerId={props.workerId}
                        workspaceId={props.workspaceId}
                        workspaceArchived={props.workspaceArchived}
                        address={address()}
                        visible={props.visible}
                        onRevision={openRevision}
                        onRevisionMeta={meta => props.onRevisionMeta?.(meta)}
                        selectionDestination={props.selectionDestination}
                        backToMessage={props.backToMessage}
                        onOpenProvenanceInBrowser={props.onOpenProvenanceInBrowser}
                        onOpenInOfflineBrowserTab={props.onOpenInOfflineBrowserTab}
                        onOpenStandaloneTab={props.onOpenStandaloneTab}
                        embeddedBreadcrumb={breadcrumb}
                        embeddedStepping={stepping()}
                      />
                    )}
                  </Match>
                </Switch>
              </div>
            </div>
          </>
        )}
      </Show>
    </div>
  )
}

/** Tell whether the reply left out the content of a subgroup that `accepts` takes. */
function hasUnloaded(nodes: readonly ArtifactGroupNode[], accepts: (folder: ArtifactGroupFolderNode) => boolean): boolean {
  return nodes.some(node => isUnloadedFolder(node)
    ? accepts(node)
    : isArtifactGroupFolder(node) && hasUnloaded(node.children, accepts))
}
