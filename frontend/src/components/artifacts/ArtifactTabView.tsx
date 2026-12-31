import type { LucideIcon } from 'lucide-solid'
import type { JSX } from 'solid-js'
import type { ArtifactBody } from './artifactData'
import type { ArtifactStepping } from './ArtifactStepping'
import type { RevealMessage } from './createBackToMessage'
import type { FileAttachment } from '~/components/chat/attachments'
import type { PillOptions } from '~/components/common/pillOptions'
import type { SelectionComment, SelectionCommentTargetOf } from '~/components/common/selectionComment'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { ArtifactAddress, ArtifactBrowserProvenance } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactViewMode } from '~/stores/tab.types'
import { Code, ConnectError } from '@connectrpc/connect'
import ArrowDown from 'lucide-solid/icons/arrow-down'
import ArrowUp from 'lucide-solid/icons/arrow-up'
import BookmarkPlus from 'lucide-solid/icons/bookmark-plus'
import CodeXml from 'lucide-solid/icons/code-xml'
import Columns2 from 'lucide-solid/icons/columns-2'
import Copy from 'lucide-solid/icons/copy'
import CornerUpLeft from 'lucide-solid/icons/corner-up-left'
import Download from 'lucide-solid/icons/download'
import Ellipsis from 'lucide-solid/icons/ellipsis'
import ExternalLink from 'lucide-solid/icons/external-link'
import Eye from 'lucide-solid/icons/eye'
import FileCode from 'lucide-solid/icons/file-code'
import Globe from 'lucide-solid/icons/globe'
import LinkHorizontal from 'lucide-solid/icons/link-horizontal'
import PanelTopClose from 'lucide-solid/icons/panel-top-close'
import Search from 'lucide-solid/icons/search'
import Table from 'lucide-solid/icons/table'
import X from 'lucide-solid/icons/x'
import { createEffect, createMemo, createSignal, For, Match, onCleanup, onMount, Show, Switch, untrack, useContext } from 'solid-js'
import { toReviewDraftAttachments } from '~/components/chat/attachments'
import { MarkdownToc } from '~/components/chat/markdownToc/MarkdownToc'
import { VIEWER_TOC_RIGHT_OFFSET } from '~/components/chat/markdownToc/MarkdownToc.css'
import { createRenderReadinessScope } from '~/components/chat/renderReadiness'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { SelectionCommentContext } from '~/components/common/selectionComment'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { createViewerActions } from '~/components/common/viewerActions'
import { ViewerHeader } from '~/components/common/ViewerHeader'
import { createViewerPosition, createViewerSession } from '~/components/common/viewerPosition'
import * as findStyles from '~/components/fileviewer/FileFindBar.css'
import { FloatingCommentOverlay } from '~/components/review/FloatingCommentOverlay'
import { ArtifactKind, ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { useIsMobileLayout } from '~/hooks/useIsMobileLayout'
import { copyTextToClipboard } from '~/lib/clipboard'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { saveBytesFile } from '~/lib/fileDownload'
import { randomUUID } from '~/lib/idGenerator'
import { bindElementSignal } from '~/lib/keyedElementRefs'
import { activateMarkdownAnchorTarget, findMarkdownAnchorElement } from '~/lib/linkFragments'
import {
  buildFindMatcher,
  clearPaneHighlights,
  collectTextRangesInRoot,
  setPaneHighlights,
} from '~/lib/search/documentHighlights'
import { browserLinkOrigin } from '~/lib/systemInfo'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { breakpoints } from '~/styles/tokens'
import { artifactViewAddress, readArtifactBody } from './artifactData'
import { ArtifactDocument, artifactDocumentHasData, artifactSourceText, isValidUtf8TextArtifact, readArtifactDocument } from './ArtifactDocument'
import { createArtifactOverlayReadiness } from './artifactDraftComments'
import { artifactDownloadName, artifactHtmlExportName, canExportArtifactHtml } from './artifactExport'
import { buildPortableArtifactHtml } from './artifactHtmlExport'
import { previewRegion } from './artifactHtmlPreview.css'
import { artifactAddressLink, copyArtifactRevisionLink } from './artifactLinks'
import { resolveArtifactCommentTarget, resolveArtifactQuoteContext } from './artifactQuoteContext'
import { artifactCompareCandidates, ArtifactRasterCompare } from './ArtifactRasterCompare'
import { ArtifactRevisionPicker } from './ArtifactRevisionPicker'
import {
  artifactActionOutline,
  artifactDocumentContent,
  artifactHeaderDivider,
  artifactHeaderTextButton,
  artifactReader,
  artifactReaderBody,
  artifactReaderPane,
  artifactReaderStage,
  artifactScroll,
  artifactSource,
} from './artifacts.css'
import { ArtifactSteppingControls } from './ArtifactStepping'
import { ArtifactVersionMenu } from './ArtifactVersionMenu'
import { artifactFamilyViewState, artifactViewState } from './artifactViewState'
import { createBackToMessage } from './createBackToMessage'
import { useArtifactBody } from './useArtifactBody'
import { useArtifactRevisions } from './useArtifactRevisions'
import { useViewerWidth } from './useViewerWidth'

export interface ArtifactRevisionMeta {
  title: string
  originAgentId: string
  ordinal: bigint
  /** The directory that the version came from, or an empty string. */
  workingDir: string
}

/** The actions of an artifact viewer that need its surroundings. Each one is absent where they do not support it. */
export interface ArtifactViewerHandlers {
  selectionDestination?: ((agentId?: string) => SelectionDestination | undefined) | undefined
  backToMessage?: RevealMessage | undefined
  onOpenProvenanceInBrowser?: ((provenance: ArtifactBrowserProvenance) => void) | undefined
  onOpenInOfflineBrowserTab?: ((info: { address: ArtifactAddress, title: string }) => void) | undefined
}

export interface ArtifactScrollRestoreRequest {
  revisionId: string
  headingId?: string | undefined
  scrollTop?: number | undefined
}

export interface ArtifactScrollHandle {
  captureScrollTop: () => number | undefined
  restoreScroll: (opts: ArtifactScrollRestoreRequest | undefined) => void
}

interface ArtifactTabViewProps extends ArtifactViewerHandlers {
  workerId: string
  workspaceId: string
  workspaceArchived?: boolean | undefined
  address: ArtifactAddress
  visible: boolean
  focused?: boolean
  viewMode?: ArtifactViewMode | undefined
  onViewModeChange?: (mode: ArtifactViewMode) => void
  onRevision: (address: ArtifactAddress) => void
  onRevisionMeta?: (meta: ArtifactRevisionMeta) => void
  focusedDraftCommentId?: string | undefined
  onFocusedDraftCommentHandled?: (() => void) | undefined
  closeOriginalViewer?: (() => Promise<boolean>) | undefined
  /**
   * The path of the artifact in the group tab that holds this viewer. It takes the place
   * of the title, so that the two share one header. A mobile layout has no room for it,
   * and there the group tab shows the path itself.
   */
  embeddedBreadcrumb?: (() => JSX.Element) | undefined
  embeddedStepping?: ArtifactStepping | undefined
  /** Open the artifact in a tab of its own. */
  onOpenStandaloneTab?: ((address: ArtifactAddress, title: string) => void) | undefined
  /** Called when the user jumps to a Markdown heading or fragment anchor. */
  onAnchorJump?: ((anchor: string) => void) | undefined
  /** Register an imperative handle for local history scroll/heading capture and restore. */
  onRegisterScrollHandle?: ((handle: ArtifactScrollHandle | undefined) => void) | undefined
  /** Optional search query forwarded from Global Search to open and highlight matches. */
  searchQuery?: string | undefined
  /** Monotonic nonce identifying the active Global Search query handoff. */
  searchQueryNonce?: number | undefined
  /** Called immediately after `searchQuery` (with `searchQueryNonce`) is consumed. */
  onSearchQueryConsumed?: ((nonce: number) => void) | undefined
  /** Register contextual Find trigger for this artifact viewer pane. */
  onRegisterFind?: ((openFind: (initialQuery?: string) => void) => () => void) | undefined
}

export function ArtifactTabView(props: ArtifactTabViewProps) {
  const session = createViewerSession()
  return <Show when={session()} keyed>{_owner => <ArtifactReader {...props} />}</Show>
}

function ArtifactReader(props: ArtifactTabViewProps) {
  const previewActions = createViewerActions()
  const [localView, setLocalView] = createSignal<ArtifactViewMode>('preview')
  const requestedView = () => props.viewMode ?? localView()
  const setView = (mode: ArtifactViewMode) => {
    setLocalView(mode)
    props.onViewModeChange?.(mode)
  }
  const [known, setKnown] = createSignal<{
    workerId: string
    revisionId: string
    revision: ArtifactBody['revision']
    origin: ArtifactBody['origin']
  }>()
  const [notice, setNotice] = createSignal('')
  const [saving, setSaving] = createSignal(false)
  const [closingOriginal, setClosingOriginal] = createSignal(false)
  const [choosingRevision, setChoosingRevision] = createSignal(false)
  const [promoted, setPromoted] = createSignal<ArtifactAddress>()
  const [findOpen, setFindOpen] = createSignal(false)
  const [findQuery, setFindQuery] = createSignal('')
  const [findCase, setFindCase] = createSignal(false)
  const [findWholeWord, setFindWholeWord] = createSignal(false)
  const [findRegex, setFindRegex] = createSignal(false)
  const [findMatchCount, setFindMatchCount] = createSignal(0)
  const [findActiveIndex, setFindActiveIndex] = createSignal(-1)
  const artifactFindOwnerId = `artifact-find-${randomUUID()}`
  let findInputEl: HTMLInputElement | undefined
  let cachedFindRanges: Range[] = []
  let lastSearchQueryNonce = 0
  let readBodyEl: () => HTMLDivElement | undefined = () => undefined

  onMount(() => {
    const unregister = props.onRegisterFind?.((initialQuery) => {
      if (initialQuery !== undefined)
        setFindQuery(initialQuery)
      setFindOpen(true)
      queueMicrotask(() => {
        findInputEl?.focus()
        findInputEl?.select()
      })
    })
    if (unregister)
      onCleanup(unregister)
  })

  createEffect(() => {
    const q = props.searchQuery
    if (!q)
      return
    const nonce = props.searchQueryNonce
    if (nonce !== undefined) {
      if (nonce === lastSearchQueryNonce)
        return
      lastSearchQueryNonce = nonce
    }
    setFindQuery(q)
    setFindOpen(true)
    if (nonce !== undefined)
      props.onSearchQueryConsumed?.(nonce)
  })

  const refreshArtifactHighlights = (selectIndex?: number): void => {
    const q = findQuery().trim()
    const root = readBodyEl()
    if (!findOpen() || !q || !root) {
      cachedFindRanges = []
      setFindMatchCount(0)
      setFindActiveIndex(-1)
      clearPaneHighlights(artifactFindOwnerId)
      return
    }
    const matcher = buildFindMatcher(q, {
      caseSensitive: findCase(),
      wholeWord: findWholeWord(),
      regex: findRegex(),
    })
    if (!matcher) {
      cachedFindRanges = []
      setFindMatchCount(0)
      setFindActiveIndex(-1)
      clearPaneHighlights(artifactFindOwnerId)
      return
    }
    const ranges = collectTextRangesInRoot(root, matcher)
    cachedFindRanges = ranges
    setFindMatchCount(ranges.length)
    if (ranges.length === 0) {
      setFindActiveIndex(-1)
      clearPaneHighlights(artifactFindOwnerId)
      return
    }
    const idx = selectIndex !== undefined
      ? ((selectIndex % ranges.length) + ranges.length) % ranges.length
      : Math.max(0, Math.min(findActiveIndex() < 0 ? 0 : findActiveIndex(), ranges.length - 1))
    setFindActiveIndex(idx)
    const active = ranges[idx]!
    setPaneHighlights(artifactFindOwnerId, ranges, [active])
    const targetEl = active.startContainer.nodeType === Node.ELEMENT_NODE
      ? (active.startContainer as Element)
      : active.startContainer.parentElement
    targetEl?.scrollIntoView?.({ block: 'nearest' })
  }

  onCleanup(() => {
    clearPaneHighlights(artifactFindOwnerId)
  })
  const mobile = useIsMobileLayout()
  const embedded = () => props.embeddedBreadcrumb !== undefined
  let pane!: HTMLElement
  const width = useViewerWidth(() => pane)
  // A group also needs the path and the previous and next buttons.
  const compact = createMemo(() => mobile() || width() < (embedded() ? breakpoints.md : breakpoints.sm))
  const currentKnown = () => {
    const entry = known()
    if (!entry)
      return undefined
    return entry.workerId === props.workerId && entry.revisionId === (props.address.ref?.revisionId ?? '')
      ? entry
      : undefined
  }
  const familyKnown = () => {
    const entry = known()
    const artifactId = props.address.ref?.artifactId
    if (!entry || !artifactId)
      return undefined
    return entry.workerId === props.workerId && entry.revision.ref?.artifactId === artifactId
      ? entry
      : undefined
  }
  const hydratedFamily = createMemo(() => Boolean(familyKnown()))
  const pageVisible = useDocumentVisibility()
  const scrollVisible = createMemo(() => props.visible && pageVisible())
  const revisions = useArtifactRevisions({
    workerId: () => props.workerId,
    address: () => props.address,
    active: () => scrollVisible() && hydratedFamily(),
  })
  const listedCurrent = createMemo(() => {
    const revisionId = props.address.ref?.revisionId
    if (!revisionId)
      return undefined
    return revisions.versions().find(item => item.revision?.ref?.revisionId === revisionId)
  })
  const representation = createMemo(() => requestedView() === 'source'
    ? ArtifactRepresentation.SOURCE
    : ArtifactRepresentation.PREVIEW)
  const { body, displayedBody, error, loading, retry } = useArtifactBody(
    () => props.address,
    () => props.workerId,
    representation,
    (loaded) => {
      setKnown({
        workerId: props.workerId,
        revisionId: loaded.revision.ref?.revisionId ?? '',
        revision: loaded.revision,
        origin: loaded.origin,
      })
      props.onRevisionMeta?.({
        title: loaded.revision.title,
        originAgentId: loaded.origin?.agentId ?? '',
        ordinal: loaded.revision.ordinal,
        workingDir: loaded.revision.workingDir,
      })
    },
    {
      cache: true,
      active: scrollVisible,
      keepLoaded: true,
      keepPreviousOnSameArtifact: true,
    },
  )
  const loadedRevision = () => currentKnown()?.revision
  const revision = () => currentKnown()?.revision
    ?? (error() === undefined
      ? (listedCurrent()?.revision ?? familyKnown()?.revision)
      : undefined)
  const origin = () => currentKnown()?.origin
    ?? (error() === undefined
      ? (listedCurrent()?.origin ?? familyKnown()?.origin)
      : undefined)
  const browserProvenance = () => {
    const prov = revision()?.provenance?.source
    return prov?.case === 'browser'
      ? prov.value
      : undefined
  }
  const linkOrigin = () => browserLinkOrigin()
  const quoteDestination = () => props.visible && !props.workspaceArchived
    ? props.selectionDestination?.(origin()?.agentId || undefined)
    : undefined
  const kind = () => revision()?.kind
  const media = () => kind() === ArtifactKind.MERMAID || kind() === ArtifactKind.IMAGE || kind() === ArtifactKind.SVG
  const supportsSource = (value: ArtifactKind | undefined) => {
    if (value === undefined || value === ArtifactKind.IMAGE || value === ArtifactKind.PDF)
      return false
    if (value === ArtifactKind.BINARY) {
      const loaded = displayedBody()
      return loaded !== undefined && isValidUtf8TextArtifact(loaded.bytes)
    }
    return true
  }
  const supportsCompare = createMemo(() => {
    const currentKind = kind()
    if (currentKind !== ArtifactKind.IMAGE && currentKind !== ArtifactKind.SVG)
      return false
    const currentId = displayedBody()?.revision.ref?.revisionId ?? props.address.ref?.revisionId
    return artifactCompareCandidates(revisions.versions(), currentId).length > 0
  })
  const document = createMemo(() => {
    const loaded = displayedBody()
    if (loaded === undefined)
      return undefined
    // A Source request for a non-text revision displays Preview from the same
    // bytes. Charts also use their original bytes in both views.
    const loadedKind = loaded.revision.kind
    if (!supportsSource(loadedKind) || loadedKind === ArtifactKind.CHART
      || representation() === ArtifactRepresentation.PREVIEW) {
      return readArtifactDocument(loaded)
    }
    return undefined
  })
  const dataAvailability = createMemo<{ workerId: string, artifactId: string, revisionId: string, available: boolean } | undefined>((previous) => {
    const workerId = props.workerId
    const artifactId = props.address.ref?.artifactId ?? ''
    const revisionId = props.address.ref?.revisionId
    const loaded = body()
    if (revisionId === undefined)
      return undefined
    if (loaded === undefined || loaded.revision.ref?.revisionId !== revisionId) {
      return previous?.workerId === workerId
        && (previous.revisionId === revisionId || (Boolean(artifactId) && previous.artifactId === artifactId))
        ? previous
        : undefined
    }
    return {
      workerId,
      artifactId,
      revisionId,
      available: artifactDocumentHasData(document()),
    }
  })
  const showsData = () => dataAvailability()?.available === true
  const viewOptions = createMemo<PillOptions<ArtifactViewMode>>(() => {
    const preview = { key: 'preview', label: 'Preview', ...(compact() ? { icon: Eye } : {}) } as const
    const compare = { key: 'compare', label: 'Compare', ...(compact() ? { icon: Columns2 } : {}) } as const
    const data = { key: 'data', label: 'Data', ...(compact() ? { icon: Table } : {}) } as const
    const source = { key: 'source', label: 'Source', ...(compact() ? { icon: CodeXml } : {}) } as const
    if (!supportsSource(kind())) {
      return supportsCompare()
        ? [preview, compare]
        : [preview]
    }
    if (supportsCompare())
      return [preview, compare, source]
    return showsData()
      ? [preview, data, source]
      : [preview, source]
  })
  const hasViewToggle = () => viewOptions().length > 1
  const view = createMemo<ArtifactViewMode>(() => {
    const requested = requestedView()
    return viewOptions().some(option => option.key === requested)
      ? requested
      : 'preview'
  })
  let writing: AbortController | undefined
  onCleanup(() => writing?.abort())

  async function download() {
    if (saving())
      return
    const controller = new AbortController()
    writing = controller
    setSaving(true)
    setNotice('')
    try {
      const loaded = body()
      const data = loaded?.representation === ArtifactRepresentation.SOURCE
        ? loaded
        : await readArtifactBody(props.workerId, props.address, ArtifactRepresentation.SOURCE, controller.signal)
      controller.signal.throwIfAborted()
      await saveBytesFile(data.bytes, artifactDownloadName(data.revision), 'application/octet-stream', 'dialog')
    }
    catch {
      if (!controller.signal.aborted)
        setNotice('The artifact download failed. Try again.')
    }
    finally {
      if (writing === controller) {
        writing = undefined
        setSaving(false)
      }
    }
  }

  async function exportHtml() {
    if (saving() || !canExportArtifactHtml(kind()))
      return
    const controller = new AbortController()
    writing = controller
    setSaving(true)
    setNotice('')
    try {
      const requiresPreview = kind() === ArtifactKind.MERMAID
        || kind() === ArtifactKind.CAROUSEL
        || kind() === ArtifactKind.TABLE
      const loaded = body()
      const reusable = loaded !== undefined && (!requiresPreview || loaded.representation === ArtifactRepresentation.PREVIEW)
      const data = reusable
        ? loaded
        : await readArtifactBody(props.workerId, props.address, ArtifactRepresentation.PREVIEW, controller.signal)
      controller.signal.throwIfAborted()
      const revId = data.revision.ref?.revisionId ?? ''
      const html = await buildPortableArtifactHtml({
        body: data,
        view: revId
          ? artifactViewState(props.workerId, revId)
          : undefined,
        signal: controller.signal,
      })
      controller.signal.throwIfAborted()
      await saveBytesFile(
        new TextEncoder().encode(html),
        artifactHtmlExportName(data.revision),
        'text/html;charset=utf-8',
        'dialog',
      )
    }
    catch {
      if (!controller.signal.aborted) {
        setNotice('The HTML export failed. Try again.')
        showWarnToast('The HTML export failed. Try again.')
      }
    }
    finally {
      if (writing === controller) {
        writing = undefined
        setSaving(false)
      }
    }
  }

  async function copySource() {
    const loaded = body()
    if (loaded?.representation !== ArtifactRepresentation.SOURCE)
      return
    const copied = await copyTextToClipboard(artifactSourceText(loaded.bytes))
    setNotice(copied ? 'Source copied.' : 'Could not copy the source.')
  }

  async function copyLink() {
    const targetOrigin = linkOrigin()
    const link = artifactAddressLink(props.workspaceId, props.workerId, props.address)
    if (!targetOrigin || !link)
      return
    const copied = await copyArtifactRevisionLink(link, targetOrigin, { toast: false })
    setNotice(copied ? 'Version link copied.' : 'Could not copy the version link.')
  }

  const contentReadiness = createRenderReadinessScope({ drawsOwnSkeleton: true })

  // A failed projection can show diagnostics without a tree. Do not
  // consume the saved offsets until the replacement images settle.
  const [staticRegion, setStaticRegion] = createSignal<HTMLElement>()
  const measurable = () => contentReadiness.measurable()
    && (document()?.kind !== 'html' || !!staticRegion())

  const [bodyEl, setBodyEl] = createSignal<HTMLDivElement | undefined>(undefined)
  readBodyEl = bodyEl
  const [documentContentEl, setDocumentContentEl] = createSignal<HTMLDivElement | undefined>(undefined)
  const scrollTarget = createMemo(() => {
    const familyId = displayedBody()?.revision.ref?.artifactId
    if (!familyId || !props.workerId || familyId !== props.address.ref?.artifactId)
      return undefined
    return {
      family: artifactFamilyViewState(props.workerId, familyId),
      mode: view(),
    }
  }, undefined, {
    equals: (a, b) => a?.family === b?.family && a?.mode === b?.mode,
  })

  const position = createViewerPosition({
    root: bodyEl,
    key: scrollTarget,
    identity: displayedBody,
    visible: scrollVisible,
    measurable,
    readPosition: target => target.family.scroll[target.mode] ?? {
      outer: { top: 0, left: 0 },
    },
    writePosition(target, position) {
      target.family.scroll[target.mode] = position
    },
    resolvePanes: root => ({
      source: root.querySelector<HTMLElement>(`pre.${artifactSource}`),
      preview: root.querySelector<HTMLElement>(`.${previewRegion}`),
      table: root.querySelector<HTMLElement>(`.${artifactScroll} > table`)?.parentElement ?? null,
    }),
  })

  const [pendingScrollRestore, setPendingScrollRestore] = createSignal<ArtifactScrollRestoreRequest | undefined>(undefined)

  createEffect(() => {
    const register = props.onRegisterScrollHandle
    if (!register)
      return
    const handle: ArtifactScrollHandle = {
      captureScrollTop: () => position.readCurrent()?.outer.top,
      restoreScroll: opts => setPendingScrollRestore(opts),
    }
    register(handle)
    onCleanup(() => register(undefined))
  })

  createEffect(() => {
    const req = pendingScrollRestore()
    if (!req || !scrollVisible() || !measurable())
      return
    const loadedRevId = displayedBody()?.revision.ref?.revisionId
    if (loadedRevId !== req.revisionId)
      return
    const docRoot = documentContentEl() ?? bodyEl()
    if (!docRoot)
      return
    untrack(() => {
      setPendingScrollRestore(undefined)
      if (req.headingId) {
        const anchorEl = findMarkdownAnchorElement(docRoot, req.headingId)
        if (anchorEl) {
          position.cancelRestore()
          activateMarkdownAnchorTarget(anchorEl, { docRoots: [docRoot] })
          return
        }
      }
      if (req.scrollTop !== undefined)
        position.restoreNow({ outer: { top: req.scrollTop, left: 0 } })
    })
  })

  createEffect(() => {
    // Clear transient revision-scoped state and abort in-flight exports when switching revisions.
    const nextRevisionId = props.address.ref?.revisionId
    setPendingScrollRestore(prev => (prev && prev.revisionId === nextRevisionId ? prev : undefined))
    writing?.abort()
    writing = undefined
    setSaving(false)
    setChoosingRevision(false)
    setPromoted(undefined)
    setNotice('')
  })

  const backToMessage = createBackToMessage({
    workerId: () => props.workerId,
    origin,
    reveal: () => props.backToMessage,
    subject: () => props.visible && props.address,
    onUnavailable: () => setNotice('The source message is unavailable. The saved version is still here.'),
  })

  async function closeOriginalViewer() {
    const close = props.closeOriginalViewer
    if (!close || closingOriginal())
      return
    setClosingOriginal(true)
    try {
      if (await close())
        setNotice('Original viewer closed.')
    }
    catch (error) {
      if (!(error instanceof ConnectError) || error.code !== Code.FailedPrecondition)
        setNotice('The original viewer could not be closed. Try again.')
      else if (props.workspaceArchived)
        setNotice('Unarchive this workspace to close the original viewer.')
      else
        setNotice('Unpin the original viewer before closing it.')
    }
    finally {
      setClosingOriginal(false)
    }
  }

  const title = () => revision()?.title || 'Artifact'
  const downloadLabel = () => kind() === ArtifactKind.HTML
    ? 'Download HTML Source'
    : 'Download Original'
  let pickerTrigger: HTMLButtonElement | undefined
  let moreTrigger: HTMLButtonElement | undefined
  const closePicker = () => {
    setChoosingRevision(false)
    const trigger = compact() || embedded()
      ? moreTrigger
      : pickerTrigger
    trigger?.focus()
  }
  const canSaveRevision = () => !props.workspaceArchived && Boolean(revision())
  const promotionUnavailable = () => {
    if (!revision() || canSaveRevision())
      return undefined
    return 'Unarchive this workspace to save versions.'
  }
  const canOpenInOfflineBrowser = () => {
    if (props.workspaceArchived || !props.onOpenInOfflineBrowserTab)
      return false
    const k = kind()
    return k === ArtifactKind.HTML || k === ArtifactKind.SVG
  }

  const openInOfflineBrowserTab = () => {
    if (!canOpenInOfflineBrowser())
      return
    const rev = revision()
    props.onOpenInOfflineBrowserTab?.({
      address: props.address,
      title: rev?.title ?? '',
    })
  }

  interface ReaderAction {
    key: string
    label: () => string
    icon: LucideIcon
    testId?: string
    visible: () => boolean
    /** Stays in the header of an embedded viewer, which has less room and puts the other actions into the menu. */
    primary?: boolean
    disabled?: () => boolean
    ref?: (el: HTMLButtonElement) => void
    onClick: () => void
  }

  const readerActions: readonly ReaderAction[] = [
    {
      key: 'open-tab',
      label: () => 'Open in Tab',
      icon: ExternalLink,
      visible: () => Boolean(props.onOpenStandaloneTab),
      primary: true,
      onClick: () => props.onOpenStandaloneTab?.(props.address, revision()?.title ?? ''),
    },
    {
      key: 'open-offline-browser',
      label: () => 'Open in Offline Browser Tab',
      icon: Globe,
      testId: 'artifact-open-offline-browser',
      visible: () => canOpenInOfflineBrowser(),
      disabled: () => !loadedRevision(),
      onClick: openInOfflineBrowserTab,
    },
    {
      key: 'save-revision',
      label: () => 'Save as Version…',
      icon: BookmarkPlus,
      visible: () => canSaveRevision(),
      disabled: () => !loadedRevision(),
      ref: (element) => {
        pickerTrigger = element
      },
      onClick: () => setChoosingRevision(true),
    },
    {
      key: 'copy-link',
      label: () => 'Copy Version Link',
      icon: LinkHorizontal,
      visible: () => Boolean(linkOrigin()),
      onClick: () => void copyLink().catch(() => setNotice('Could not copy the version link.')),
    },
    {
      key: 'close-original',
      label: () => 'Close Original Viewer',
      icon: PanelTopClose,
      visible: () => Boolean(props.closeOriginalViewer),
      disabled: () => closingOriginal(),
      onClick: () => void closeOriginalViewer(),
    },
    {
      key: 'export-html',
      label: () => 'Export as HTML',
      icon: FileCode,
      visible: () => canExportArtifactHtml(kind()),
      disabled: () => !loadedRevision() || saving(),
      onClick: () => void exportHtml(),
    },
    {
      key: 'download',
      label: () => downloadLabel(),
      icon: Download,
      visible: () => true,
      disabled: () => !loadedRevision() || saving(),
      onClick: () => void download(),
    },
  ]

  const headerActions = createMemo(() => {
    // Download SVG is the drawing. Keep Download Original in the menu for
    // readers who want the Mermaid file itself.
    const diagram = kind() === ArtifactKind.MERMAID && view() === 'preview'
    return readerActions.filter((action) => {
      if (action.key === 'download')
        return !diagram && (!compact() || media())
      return !compact() && (!embedded() || action.primary)
    })
  })
  const menuActions = createMemo(() => readerActions.filter(action => !headerActions().includes(action)))

  // Keep the same buttons mounted while the document loads and its actions change.
  const renderReaderActions = (actions: () => readonly ReaderAction[], inMenu: boolean) => (
    <For each={actions()}>
      {action => (
        <Show when={action.visible()}>
          {inMenu
            ? (
                <button
                  type="button"
                  role="menuitem"
                  data-testid={action.testId}
                  disabled={action.disabled?.()}
                  onClick={action.onClick}
                >
                  {action.label()}
                </button>
              )
            : (
                <IconButton
                  ref={action.ref}
                  icon={action.icon}
                  size="lg"
                  title={action.label()}
                  data-testid={action.testId}
                  state={action.disabled?.()
                    ? IconButtonState.Disabled
                    : IconButtonState.Enabled}
                  onClick={action.onClick}
                />
              )}
        </Show>
      )}
    </For>
  )
  const versionMenu = () => (
    <Show when={revision()}>
      {metadata => (
        <ArtifactVersionMenu
          versions={revisions.versions()}
          current={metadata().ordinal}
          compact={compact()}
          currentTitle={metadata().title}
          earlier={revisions.earlier()}
          loading={revisions.loading()}
          failed={revisions.failed()}
          onOpen={props.onRevision}
          onLoadMore={revisions.loadMore}
          onRetry={revisions.retry}
        />
      )}
    </Show>
  )
  const draftComments = useContext(DraftCommentsContext)
  const [pendingCommentTarget, setPendingCommentTarget] = createSignal<SelectionCommentTargetOf<'artifact'> | undefined>(undefined)
  const overlayReadiness = createArtifactOverlayReadiness({
    loaded: displayedBody,
    documentKind: () => document()?.kind,
    resetKey: view,
    onStaticRegion: setStaticRegion,
  })
  const artifactDrafts = createMemo(() => {
    const artId = revision()?.ref?.artifactId ?? props.address.ref?.artifactId
    const revId = revision()?.ref?.revisionId ?? props.address.ref?.revisionId
    if (!draftComments || !artId || !revId)
      return []
    return draftComments.draftsForArtifact(props.workerId, artId, revId).map(entry => entry.comment)
  })
  // Switch back to Preview when jumping to a draft comment from Source or Compare view.
  createEffect(() => {
    if (props.focusedDraftCommentId && view() !== 'preview')
      setView('preview')
  })
  const selectionComment = createMemo((): SelectionComment | undefined => {
    if (!draftComments)
      return undefined
    return {
      disabledReason: () => props.workspaceArchived ? 'Unarchive this workspace to add comments.' : undefined,
      start: (target) => {
        if (target.anchor.target.case !== 'artifact')
          return false
        setPendingCommentTarget(target as SelectionCommentTargetOf<'artifact'>)
        return true
      },
    }
  })
  const handleSaveArtifactComment = async (body: string, attachments: readonly FileAttachment[]): Promise<boolean> => {
    const target = pendingCommentTarget()
    if (!draftComments || !target)
      return false
    await draftComments.addComment(props.workerId, {
      comment: {
        anchor: target.anchor,
        quotedHunk: target.quotedHunk,
        body,
        attachments: toReviewDraftAttachments(attachments),
      },
    })
    return true
  }

  return (
    <SelectionCommentContext.Provider value={selectionComment}>
      <SelectionQuotePopover
        class={artifactReader}
        destination={quoteDestination()}
        active={scrollVisible() && !!body() && measurable()}
        resolveQuoteContext={resolveArtifactQuoteContext}
        resolveCommentTarget={resolveArtifactCommentTarget}
      >
        <section
          ref={pane}
          class={artifactReaderPane}
          aria-label={title()}
          data-artifact-id={revision()?.ref?.artifactId}
          data-artifact-revision={props.address.ref?.revisionId}
          data-artifact-title={title()}
          data-artifact-ordinal={revision()?.ordinal.toString()}
          data-artifact-origin-kind={browserProvenance()
            ? 'browser'
            : undefined}
          data-artifact-origin-url={browserProvenance()?.sanitizedUrl || undefined}
          onKeyDown={(e) => {
            if (e.key === 'Escape' && !e.defaultPrevented && findOpen()) {
              e.preventDefault()
              setFindOpen(false)
              clearPaneHighlights(artifactFindOwnerId)
            }
          }}
        >
          <ViewerHeader
            testId="artifact-tab-header"
            title={embedded() ? undefined : title()}
            leading={(
              <Show when={embedded() && !mobile()} fallback={versionMenu()}>
                {props.embeddedBreadcrumb?.()}
                <Show when={props.embeddedStepping}>
                  {stepping => <ArtifactSteppingControls stepping={stepping()} />}
                </Show>
              </Show>
            )}
          >
            <Show when={embedded() && !mobile()}>
              {versionMenu()}
            </Show>
            <Show when={hasViewToggle()}>
              <PillGroup label="Artifact view" options={viewOptions()} selectedKey={view()} onSelect={setView} small />
            </Show>
            <Show when={!compact() && hasViewToggle()}>
              <span class={artifactHeaderDivider} aria-hidden="true" />
            </Show>
            <IconButton
              icon={Search}
              size="lg"
              title="Find"
              aria-pressed={findOpen()}
              data-testid="artifact-find-trigger"
              state={findOpen() ? IconButtonState.Active : IconButtonState.Enabled}
              onClick={() => {
                if (findOpen()) {
                  setFindOpen(false)
                  clearPaneHighlights(artifactFindOwnerId)
                }
                else {
                  setFindOpen(true)
                  queueMicrotask(() => {
                    findInputEl?.focus()
                    findInputEl?.select()
                  })
                }
              }}
            />
            <Show when={view() === 'source' && displayedBody()?.representation === ArtifactRepresentation.SOURCE}>
              <IconButton
                icon={Copy}
                size="lg"
                title="Copy Source"
                state={body()?.representation === ArtifactRepresentation.SOURCE
                  ? IconButtonState.Enabled
                  : IconButtonState.Disabled}
                onClick={() => void copySource().catch(() => setNotice('Could not copy the source.'))}
              />
            </Show>
            <Show when={!props.workspaceArchived && browserProvenance() && props.onOpenProvenanceInBrowser}>
              <ArtifactHeaderLinkButton
                compact={compact()}
                icon={Globe}
                label="Browser"
                tooltip={browserProvenance()?.sanitizedUrl
                  ? `Open in Browser (${browserProvenance()!.sanitizedUrl})`
                  : 'Open in Browser'}
                testId="artifact-open-provenance-browser"
                onClick={() => {
                  const prov = browserProvenance()
                  if (prov)
                    props.onOpenProvenanceInBrowser?.(prov)
                }}
              />
            </Show>
            <Show when={origin()?.agentId && props.backToMessage}>
              <ArtifactHeaderLinkButton
                compact={compact()}
                icon={CornerUpLeft}
                label="Message"
                tooltip="Back to Message"
                onClick={() => void backToMessage()}
              />
            </Show>
            {previewActions.actions()}
            {renderReaderActions(headerActions, false)}
            <Show when={menuActions().some(action => action.visible())}>
              <DropdownMenu trigger={trigger => (
                <IconButton
                  {...trigger}
                  ref={(element) => {
                    trigger.ref(element)
                    moreTrigger = element
                  }}
                  icon={Ellipsis}
                  size="lg"
                  title="More Artifact Actions"
                />
              )}
              >
                {renderReaderActions(menuActions, true)}
              </DropdownMenu>
            </Show>
          </ViewerHeader>
          <div class={artifactReaderStage}>
            <Show when={findOpen()}>
              <div class={findStyles.findBar} role="search" aria-label="Find in Artifact" data-testid="artifact-find-bar">
                <div class={findStyles.inputGroup}>
                  <Icon icon={Search} size="xs" />
                  <input
                    ref={findInputEl}
                    type="text"
                    class={findStyles.input}
                    data-testid="artifact-find-input"
                    placeholder="Find in Artifact…"
                    aria-label="Find in Artifact"
                    value={findQuery()}
                    onInput={e => setFindQuery(e.currentTarget.value)}
                    onKeyDown={(e) => {
                      if (e.key === 'Escape') {
                        e.preventDefault()
                        setFindOpen(false)
                        clearPaneHighlights(artifactFindOwnerId)
                      }
                      else if (e.key === 'Enter' && cachedFindRanges.length > 0) {
                        e.preventDefault()
                        refreshArtifactHighlights(findActiveIndex() + (e.shiftKey ? -1 : 1))
                      }
                    }}
                  />
                  <span class={findStyles.countBadge} data-testid="artifact-find-count">
                    {findQuery().trim()
                      ? (findMatchCount() === 0 ? '0 / 0' : `${findActiveIndex() + 1} / ${findMatchCount()}`)
                      : ''}
                  </span>
                </div>
                <div class={findStyles.toggleGroup}>
                  <Tooltip text="Match Case" ariaLabel>
                    <button
                      type="button"
                      class={findStyles.toggleButton}
                      classList={{ [findStyles.toggleButtonActive]: findCase() }}
                      data-testid="artifact-find-case"
                      aria-pressed={findCase()}
                      onClick={() => setFindCase(v => !v)}
                    >
                      Aa
                    </button>
                  </Tooltip>
                  <Tooltip text="Match Whole Word" ariaLabel>
                    <button
                      type="button"
                      class={findStyles.toggleButton}
                      classList={{ [findStyles.toggleButtonActive]: findWholeWord() }}
                      data-testid="artifact-find-word"
                      aria-pressed={findWholeWord()}
                      onClick={() => setFindWholeWord(v => !v)}
                    >
                      ab
                    </button>
                  </Tooltip>
                  <Tooltip text="Use Regular Expression" ariaLabel>
                    <button
                      type="button"
                      class={findStyles.toggleButton}
                      classList={{ [findStyles.toggleButtonActive]: findRegex() }}
                      data-testid="artifact-find-regex"
                      aria-pressed={findRegex()}
                      onClick={() => setFindRegex(v => !v)}
                    >
                      .*
                    </button>
                  </Tooltip>
                </div>
                <Tooltip text="Previous Match" ariaLabel>
                  <button
                    type="button"
                    class={findStyles.toggleButton}
                    data-testid="artifact-find-prev"
                    disabled={findMatchCount() === 0}
                    onClick={() => refreshArtifactHighlights(findActiveIndex() - 1)}
                  >
                    <Icon icon={ArrowUp} size="xs" />
                  </button>
                </Tooltip>
                <Tooltip text="Next Match" ariaLabel>
                  <button
                    type="button"
                    class={findStyles.toggleButton}
                    data-testid="artifact-find-next"
                    disabled={findMatchCount() === 0}
                    onClick={() => refreshArtifactHighlights(findActiveIndex() + 1)}
                  >
                    <Icon icon={ArrowDown} size="xs" />
                  </button>
                </Tooltip>
                <Tooltip text="Close Find" ariaLabel>
                  <button
                    type="button"
                    class={findStyles.toggleButton}
                    data-testid="artifact-find-close"
                    onClick={() => {
                      setFindOpen(false)
                      clearPaneHighlights(artifactFindOwnerId)
                    }}
                  >
                    <Icon icon={X} size="xs" />
                  </button>
                </Tooltip>
              </div>
            </Show>
            <div
              ref={setBodyEl}
              class={artifactReaderBody}
              data-testid="artifact-tab-content"
              aria-busy={loading()
                ? 'true'
                : undefined}
            >
              <Show when={promotionUnavailable()}>{reason => <p>{reason()}</p>}</Show>
              <Show when={notice()}><p role="status">{notice()}</p></Show>
              <Show when={promoted()}>
                {address => <button type="button" class={artifactActionOutline} onClick={() => props.onRevision(address())}>Open Saved Version</button>}
              </Show>
              <Show when={props.visible && canSaveRevision() && choosingRevision()
                ? loadedRevision()
                : undefined}
              >
                {base => (
                  <ArtifactRevisionPicker
                    target={{
                      kind: 'base',
                      revision: base(),
                      address: props.address,
                    }}
                    workerId={props.workerId}
                    workspaceId={props.workspaceId}
                    close={closePicker}
                    saved={(result) => {
                      setPromoted(artifactViewAddress(result))
                      closePicker()
                      if (result.revision)
                        setNotice(`Saved ${result.revision.title} v${result.revision.ordinal}.`)
                    }}
                  />
                )}
              </Show>
              <Switch>
                <Match when={error() !== undefined}>
                  <p role="status">The saved version is unavailable.</p>
                  <button type="button" class={artifactActionOutline} onClick={retry}>Retry</button>
                </Match>
                <Match when={!displayedBody() && props.visible}>
                  <p role="status">Loading version…</p>
                </Match>
                <Match when={displayedBody()}>
                  {(loaded) => {
                    createEffect(() => {
                      const _q = findQuery()
                      const _c = findCase()
                      const _w = findWholeWord()
                      const _r = findRegex()
                      const _open = findOpen()
                      const _view = view()
                      const _rev = loaded().revision.ref?.revisionId
                      const _overlay = overlayReadiness.overlayVersion()
                      if (!_open) {
                        clearPaneHighlights(artifactFindOwnerId)
                        return
                      }
                      const id = requestAnimationFrame(() => refreshArtifactHighlights())
                      onCleanup(() => cancelAnimationFrame(id))
                    })
                    const renderDocument = () => (
                      <previewActions.Provider>
                        <ArtifactDocument
                          body={loaded()}
                          document={document()}
                          workerId={props.workerId}
                          visible={scrollVisible()}
                          carouselTabActive={!embedded() && props.focused !== false}
                          dataOnly={view() === 'data'}
                          readiness={contentReadiness}
                          onStaticMount={overlayReadiness.onStaticMount}
                          onContentApplied={overlayReadiness.onContentApplied}
                          onFragmentNavigation={(anchor) => {
                            position.cancelRestore()
                            if (anchor)
                              props.onAnchorJump?.(anchor)
                          }}
                          onOpenInOfflineBrowserTab={canOpenInOfflineBrowser()
                            ? openInOfflineBrowserTab
                            : undefined}
                        />
                      </previewActions.Provider>
                    )
                    return (
                      <Switch
                        fallback={(
                          <Show
                            when={loaded().revision.kind === ArtifactKind.MARKDOWN}
                            fallback={renderDocument()}
                          >
                            <div
                              class={artifactDocumentContent}
                              ref={bindElementSignal(setDocumentContentEl)}
                            >
                              {renderDocument()}
                            </div>
                          </Show>
                        )}
                      >
                        <Match when={view() === 'source'}>
                          <pre class={artifactSource}>{artifactSourceText(loaded().bytes)}</pre>
                        </Match>
                        <Match when={view() === 'compare' && supportsCompare()}>
                          <ArtifactRasterCompare
                            workerId={props.workerId}
                            body={loaded()}
                            versions={revisions.versions()}
                            readiness={contentReadiness}
                            visible={scrollVisible()}
                          />
                        </Match>
                      </Switch>
                    )
                  }}
                </Match>
              </Switch>
              <Show when={view() === 'preview' && (artifactDrafts().length > 0 || pendingCommentTarget() !== undefined)}>
                <FloatingCommentOverlay
                  container={bodyEl}
                  workerId={() => props.workerId}
                  comments={artifactDrafts}
                  contentVersion={overlayReadiness.overlayVersion}
                  contentReady={() => contentReadiness.measurable() && overlayReadiness.contentReady()}
                  pendingTarget={pendingCommentTarget}
                  onSavePending={handleSaveArtifactComment}
                  onCancelPending={() => setPendingCommentTarget(undefined)}
                  focusedCommentId={() => props.focusedDraftCommentId}
                  onFocusedCommentHandled={props.onFocusedDraftCommentHandled}
                  disabled={props.workspaceArchived}
                />
              </Show>
            </div>
            <MarkdownToc
              mode="viewer"
              disabled={displayedBody()?.revision.kind !== ArtifactKind.MARKDOWN || view() !== 'preview' || loading()}
              contentEl={documentContentEl}
              scrollEl={bodyEl}
              stickyTopPx={8}
              bottomClearancePx={12}
              rightOffset={VIEWER_TOC_RIGHT_OFFSET}
              onAnchorJump={(anchor) => {
                position.cancelRestore()
                props.onAnchorJump?.(anchor)
              }}
            />
          </div>
        </section>
      </SelectionQuotePopover>
    </SelectionCommentContext.Provider>
  )
}

export function ArtifactHeaderLinkButton(props: {
  compact: boolean
  icon: LucideIcon
  label: string
  tooltip: string
  testId?: string
  onClick: () => void
}) {
  return (
    <Show
      when={props.compact}
      fallback={(
        <Tooltip text={props.tooltip} ariaLabel>
          <button
            type="button"
            class={artifactHeaderTextButton}
            data-testid={props.testId}
            onClick={props.onClick}
          >
            <Icon icon={props.icon} size="sm" />
            <span>{props.label}</span>
          </button>
        </Tooltip>
      )}
    >
      <IconButton
        icon={props.icon}
        size="lg"
        title={props.tooltip}
        data-testid={props.testId}
        onClick={props.onClick}
      />
    </Show>
  )
}
