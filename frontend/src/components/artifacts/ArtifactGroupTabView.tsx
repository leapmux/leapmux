import type { JSX } from 'solid-js'
import type { ArtifactGroupFolderNode, ArtifactGroupLeafNode, ArtifactGroupLeafSelection } from './artifactGroupData'
import type { ArtifactGroupHeaderAction } from './ArtifactGroupMobileBar'
import type { ArtifactGroupSelection } from './artifactGroupTreeState'
import type { ArtifactRevisionMeta, ArtifactScrollHandle, ArtifactScrollRestoreRequest, ArtifactViewerHandlers } from './ArtifactTabView'
import type { ArtifactAddress, ArtifactGroupAddress, ArtifactGroupNode, ArtifactGroupSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactGroupHistoryHandle, ArtifactGroupSubLocation } from '~/stores/navigationHistory.types'
import type { ArtifactGroupLeafTarget } from '~/stores/tabMetadata.store'
import { create } from '@bufbuild/protobuf'
import CornerUpLeft from 'lucide-solid/icons/corner-up-left'
import Download from 'lucide-solid/icons/download'
import Ellipsis from 'lucide-solid/icons/ellipsis'
import ExternalLink from 'lucide-solid/icons/external-link'
import Folder from 'lucide-solid/icons/folder'
import LinkHorizontal from 'lucide-solid/icons/link-horizontal'
import PanelLeft from 'lucide-solid/icons/panel-left'
import { batch, createEffect, createMemo, createSignal, For, Match, on, onCleanup, Show, Switch, untrack } from 'solid-js'
import { ClippedText } from '~/components/common/ClippedText'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { ViewerHeader } from '~/components/common/ViewerHeader'
import { createViewerSession } from '~/components/common/viewerPosition'
import { ArtifactAddressSchema } from '~/generated/proto/leapmux/v1/artifact_pb'
import { useIsMobileLayout } from '~/hooks/useIsMobileLayout'
import { useViewerWidth } from '~/hooks/useViewerWidth'
import { getStaticShortcutContext } from '~/lib/shortcuts/keybindings'
import { browserLinkOrigin } from '~/lib/systemInfo'
import { isEscapeBlockedByFocus } from '~/lib/textInputBehavior'
import { sameArtifactAddress } from './artifactData'
import {
  artifactGroupAddress,
  artifactGroupLeaves,
  groupEntryName,
  isArtifactGroupFolder,
  isUnloadedFolder,
} from './artifactGroupData'
import { ArtifactGroupMobileBar } from './ArtifactGroupMobileBar'
import { ArtifactGroupOverview, overviewIsFlat } from './ArtifactGroupOverview'
import * as styles from './artifactGroupTab.css'
import { artifactGroupTabState, rootGroupSelection } from './artifactGroupTabState'
import { ArtifactGroupTreePane, groupTreeWidthLimit, readArtifactGroupTreeWidth } from './ArtifactGroupTreePane'
import { ancestorFolders, createArtifactGroupTreeState, findFolder, findLeaf, leafArtifactId } from './artifactGroupTreeState'
import { artifactGroupAddressLink, copyArtifactGroupLink } from './artifactLinks'
import {
  artifactActionOutline,
  artifactGroupFolderIcon,
} from './artifacts.css'
import { createArtifactStepping, handleArtifactStepKey } from './ArtifactStepping'
import { ArtifactHeaderLinkButton, ArtifactTabView } from './ArtifactTabView'
import { createBackToMessage } from './createBackToMessage'
import { createGroupArchiveDownload } from './createGroupArchiveDownload'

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
  onSubLocationChange?: ((sub: ArtifactGroupSubLocation, cause: 'visit' | 'cycle') => void) | undefined
  onRegisterHistoryHandle?: ((handle: ArtifactGroupHistoryHandle) => (() => void) | void) | undefined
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

/** Tell whether the entry at `path` is this subgroup or lies below it. */
function folderContains(folder: ArtifactGroupFolderNode, path: string): boolean {
  return path === folder.relativePath || path.startsWith(`${folder.relativePath}/`)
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
  const [treeWidth, setTreeWidth] = createSignal(readArtifactGroupTreeWidth())
  const [previewSelection, setPreviewSelection] = createSignal(untrack(() => props.initialSelection))
  let rootElement!: HTMLDivElement
  const groupWidth = useViewerWidth(() => rootElement)
  const treeLimit = createMemo(() => groupTreeWidthLimit(groupWidth()))
  let detailElement: HTMLDivElement | undefined
  let treeElement: HTMLElement | undefined
  let restoringFromHistory = false
  let scrollHandle: ArtifactScrollHandle | undefined
  let pendingLeafScroll: ArtifactScrollRestoreRequest | undefined
  let currentHeadingId: string | undefined

  function emitSubLocation(nextSelection: ArtifactGroupSelection, cause: 'visit' | 'cycle', headingId?: string) {
    if (restoringFromHistory)
      return
    props.onSubLocationChange?.({
      kind: 'artifact-group',
      selection: nextSelection,
      ...(headingId ? { headingId } : {}),
    }, cause)
  }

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

  function showLeaf(leaf: ArtifactGroupLeafNode, revisionId?: string, cause: 'visit' | 'cycle' = 'visit') {
    const ref = leaf.entry.value.latest?.revision?.ref
    if (!ref)
      return
    const nextSelection: ArtifactGroupSelection = {
      kind: 'leaf',
      artifactId: ref.artifactId,
      revisionId: revisionId || ref.revisionId,
      relativePath: leaf.relativePath,
    }
    emitSubLocation(nextSelection, cause)
    currentHeadingId = undefined
    batch(() => {
      setNotice('')
      const shown = selection()
      if (shown.kind === 'folder')
        setReturnFolder(shown.groupId)
      setSelection(nextSelection)
      expandTo(leaf.relativePath)
    })
  }

  /** Open an artifact. `order` holds the artifacts of the gallery that it comes from. */
  function openLeaf(leaf: ArtifactGroupLeafNode, order: readonly string[] | undefined, revisionId?: string) {
    batch(() => {
      setGalleryOrder(order)
      showLeaf(leaf, revisionId, 'visit')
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
    const nextSelection: ArtifactGroupSelection = folder
      ? { kind: 'folder', groupId, relativePath: folder.relativePath }
      : rootSelection()
    emitSubLocation(nextSelection, 'visit')
    currentHeadingId = undefined
    batch(() => {
      setNotice('')
      if (previous !== groupId)
        setView(current => ({ ...current, kind: undefined }))
      if (folder)
        expandTo(folder.relativePath)
      setSelection(nextSelection)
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
  const stepping = createArtifactStepping(steppingLeaves, () => {
    const shown = selection()
    return shown.kind === 'leaf' ? shown.artifactId : undefined
  }, (target) => {
    showLeaf(target, undefined, 'cycle')
    // The browser drops the focus of a button that becomes disabled at the end of the list.
    if (!rootElement.contains(document.activeElement))
      focusDetail()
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

  const headerActions: readonly ArtifactGroupHeaderAction[] = [
    {
      label: 'Back to Message',
      textLabel: 'Message',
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
      const nextSelection: ArtifactGroupSelection = { ...shown, revisionId: ref.revisionId }
      emitSubLocation(nextSelection, 'visit')
      currentHeadingId = undefined
      setSelection(nextSelection)
      return
    }
    // "Save as Version" can add the version to another artifact.
    const leaf = findLeaf(nodes(), ref.artifactId)
    if (leaf)
      openLeaf(leaf, undefined, ref.revisionId)
    else
      props.onOpenStandaloneTab?.(address, '')
  }

  createEffect(() => {
    const register = props.onRegisterHistoryHandle
    if (!register)
      return
    const handle: ArtifactGroupHistoryHandle = {
      capture: () => {
        const shown = selection()
        const scrollTop = shown.kind === 'leaf' ? scrollHandle?.captureScrollTop() : undefined
        return {
          kind: 'artifact-group',
          selection: shown,
          ...(currentHeadingId ? { headingId: currentHeadingId } : {}),
          ...(scrollTop !== undefined ? { scrollTop } : {}),
        }
      },
      restore: (sub) => {
        restoringFromHistory = true
        try {
          currentHeadingId = sub.headingId
          if (sub.selection.kind === 'folder') {
            pendingLeafScroll = undefined
            scrollHandle?.restoreScroll(undefined)
            const folderTarget = sub.selection
            const loadedFolder = folderTarget.groupId === rootId()
              ? undefined
              : findFolder(nodes(), folderTarget.groupId)
            batch(() => {
              setPreviewSelection(undefined)
              setNotice('')
              if (loadedFolder)
                expandTo(loadedFolder.relativePath)
              else if (folderTarget.relativePath)
                expandTo(folderTarget.relativePath)
              setSelection(folderTarget)
            })
            return
          }
          const leafTarget = sub.selection
          const loadedLeaf = findLeaf(nodes(), leafTarget.artifactId)
          batch(() => {
            setPreviewSelection(undefined)
            setNotice('')
            if (loadedLeaf)
              expandTo(loadedLeaf.relativePath)
            else if (leafTarget.relativePath)
              expandTo(leafTarget.relativePath)
            setSelection(leafTarget)
          })
          if (sub.headingId !== undefined || sub.scrollTop !== undefined) {
            const req: ArtifactScrollRestoreRequest = {
              revisionId: leafTarget.revisionId,
              headingId: sub.headingId,
              scrollTop: sub.scrollTop,
            }
            if (scrollHandle) {
              pendingLeafScroll = undefined
              scrollHandle.restoreScroll(req)
            }
            else {
              pendingLeafScroll = req
            }
          }
          else {
            pendingLeafScroll = undefined
            scrollHandle?.restoreScroll(undefined)
          }
        }
        finally {
          restoringFromHistory = false
        }
      },
    }
    const unregister = register(handle)
    onCleanup(() => {
      unregister?.()
    })
  })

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
    if (event.defaultPrevented || selection().kind !== 'leaf' || !(target instanceof Element) || !rootElement.contains(target))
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
    handleArtifactStepKey(event, stepping(), getStaticShortcutContext().platform === 'mac')
  }

  const setFolderExpanded = (groupId: string, open: boolean) => setExpanded((current) => {
    if (current.has(groupId) === open)
      return current
    const next = new Set(current)
    if (open)
      next.add(groupId)
    else
      next.delete(groupId)
    return next
  })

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
      <GroupPath folders={shownPath()?.folders ?? []} current={shownPath()?.name ?? ''} onSelect={selectFolder} rootId={rootId()} />
    </>
  )

  const OverviewHeader = (header: { group: ArtifactGroupSummary }) => (
    <ViewerHeader
      leading={(
        <Show when={!isNested()} fallback={breadcrumb()}>
          {showTreeButton()}
          <Icon icon={Folder} size="sm" class={artifactGroupFolderIcon} />
          <h2 class={styles.breadcrumbCurrent}><ClippedText text={header.group.title} focusWhenClipped /></h2>
        </Show>
      )}
    >
      <For each={headerActions}>
        {action => (
          <Show when={action.visible()}>
            <Show
              when={action.textLabel}
              fallback={(
                <IconButton
                  icon={action.icon}
                  size="lg"
                  title={action.label}
                  state={action.busy?.()
                    ? IconButtonState.Loading
                    : IconButtonState.Enabled}
                  onClick={action.onClick}
                />
              )}
            >
              {textLabel => (
                <ArtifactHeaderLinkButton
                  compact={false}
                  icon={action.icon}
                  label={textLabel()}
                  tooltip={action.label}
                  onClick={action.onClick}
                />
              )}
            </Show>
          </Show>
        )}
      </For>
    </ViewerHeader>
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
            <Show when={compact()}>
              <ArtifactGroupMobileBar
                group={loaded().group}
                nodes={nodes()}
                selection={selection()}
                shownFolders={shownPath()?.folders}
                stepping={stepping()}
                actions={headerActions}
                onSelectFolder={selectFolder}
                onSelectLeaf={leaf => openLeaf(leaf, undefined)}
              />
            </Show>
            <div class={styles.groupSplit} classList={{ [styles.stacked]: treeLimit() === undefined }}>
              <Show when={!compact() && treeOpen()}>
                <ArtifactGroupTreePane
                  group={loaded().group}
                  nodes={nodes()}
                  selection={selection()}
                  expanded={expanded()}
                  width={treeWidth()}
                  widthLimit={treeLimit()}
                  onWidthChange={setTreeWidth}
                  treeRef={(element) => {
                    treeElement = element
                  }}
                  onHide={() => setTreeOpen(false)}
                  onExpandedChange={setFolderExpanded}
                  onSelectFolder={selectFolder}
                  onSelectLeaf={leaf => openLeaf(leaf, undefined)}
                  onOpenGroupInTab={props.onOpenGroupInTab && openGroupInTab}
                />
              </Show>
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
                        tabId={props.tabId}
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
                        onAnchorJump={(anchor) => {
                          const shown = selection()
                          if (shown.kind === 'leaf')
                            emitSubLocation(shown, 'visit', anchor)
                          currentHeadingId = anchor
                        }}
                        onRegisterScrollHandle={(handle) => {
                          scrollHandle = handle
                          if (handle && pendingLeafScroll) {
                            const req = pendingLeafScroll
                            pendingLeafScroll = undefined
                            handle.restoreScroll(req)
                          }
                        }}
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

function GroupPath(props: {
  rootId: string
  folders: readonly ArtifactGroupFolderNode[]
  current: string
  onSelect: (groupId: string) => void
}) {
  let nav!: HTMLElement
  const width = useViewerWidth(() => nav)
  // Leave room for Gallery and the filename, then allow each parent a short label.
  const collapse = createMemo(() => props.folders.length > 0 && width() < 160 + 80 * props.folders.length)
  return (
    <nav ref={nav} aria-label="Path in the group" class={styles.breadcrumbNav}>
      <ol class={styles.breadcrumb}>
        <li class={styles.breadcrumbItem}>
          <button type="button" class={styles.breadcrumbLink} onClick={() => props.onSelect(props.rootId)}>Gallery</button>
        </li>
        <Show
          when={!collapse()}
          fallback={(
            <li class={styles.breadcrumbItem}>
              <span aria-hidden="true">›</span>
              <DropdownMenu trigger={trigger => <IconButton {...trigger} icon={Ellipsis} size="md" title="Parent Folders" />}>
                <For each={props.folders}>
                  {folder => (
                    <button type="button" role="menuitem" onClick={() => props.onSelect(folder.entry.value.groupId)}>
                      <ClippedText text={groupEntryName(folder.relativePath)} />
                    </button>
                  )}
                </For>
              </DropdownMenu>
            </li>
          )}
        >
          <For each={props.folders}>
            {folder => (
              <li class={styles.breadcrumbFolder}>
                <span aria-hidden="true">›</span>
                <button type="button" class={styles.breadcrumbLink} onClick={() => props.onSelect(folder.entry.value.groupId)}>
                  <ClippedText text={groupEntryName(folder.relativePath)} />
                </button>
              </li>
            )}
          </For>
        </Show>
        <li class={styles.breadcrumbCurrentItem}>
          <span aria-hidden="true">›</span>
          <h2 class={styles.breadcrumbCurrent} aria-current="page">
            <ClippedText text={props.current} focusWhenClipped />
          </h2>
        </li>
      </ol>
    </nav>
  )
}

/** Tell whether the reply left out the content of a subgroup that `accepts` takes. */
function hasUnloaded(nodes: readonly ArtifactGroupNode[], accepts: (folder: ArtifactGroupFolderNode) => boolean): boolean {
  return nodes.some(node => isUnloadedFolder(node)
    ? accepts(node)
    : isArtifactGroupFolder(node) && hasUnloaded(node.children, accepts))
}
