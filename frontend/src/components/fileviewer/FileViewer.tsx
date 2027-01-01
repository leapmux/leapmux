import type { Component, JSX } from 'solid-js'
import type { FileReview } from './fileReview'
import type { FileSideChat, FileViewerComments, InlineComposerState, SideChatPlace } from './fileViewerComments'
import type { DiffSourceMode, GitVersionRead, ReadFailure, ViewerSource } from './fileViewerSource'
import type { HiddenCards } from './ReviewCommentsBar'
import type { UnsupportedReason } from './UnsupportedFileView'
import type { ComparedVersions, ShownVersionDiff } from './versionDiff'
import type { FileAttachment } from '~/components/chat/attachments'
import type { ComputedDiff } from '~/components/chat/diff/diffCompute'
import type { SelectionComment, SelectionCommentTarget, SelectionCommentTargetOf } from '~/components/common/selectionComment'
import type { AgentSelectionDestination } from '~/components/common/selectionDestination'
import type { ScrollOffset, ViewerPosition } from '~/components/common/viewerPosition'
import type { FileReviewJump } from '~/components/review/reviewJump'
import type { DiffViewPreference } from '~/context/PreferencesContext'
import type { SideChatSource } from '~/generated/proto/leapmux/v1/agent_pb'
import type { ArtifactAddress, ArtifactRevisionView, ArtifactSummary } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { GitFileStatusEntry } from '~/generated/proto/leapmux/v1/common_pb'
import type { ReviewCommentAnchor, ReviewDraftComment } from '~/generated/proto/leapmux/v1/git_pb'
import type { FileView, ShownFileView } from '~/lib/anchorPlacement'
import type { FileNavigationTarget } from '~/lib/linkFragments'
import type { WorkerFileWindowResult } from '~/lib/readWorkerFile'
import type { FileHistoryHandle, FileSubLocation } from '~/stores/navigationHistory.types'
import type { FileDiffBase, FileDisplayMode, FileViewMode as TabFileViewMode } from '~/stores/tab.types'
import BookmarkPlus from 'lucide-solid/icons/bookmark-plus'
import Search from 'lucide-solid/icons/search'
import { batch, createComputed, createEffect, createMemo, createSignal, Match, on, onCleanup, onMount, Show, Switch, untrack, useContext } from 'solid-js'
import { isTauriApp } from '~/api/platformBridge'
import { workerArtifact } from '~/api/workerRpc'
import { libraryArtifactAddress } from '~/components/artifacts/artifactCatalog'
import { artifactViewAddress } from '~/components/artifacts/artifactData'
import { invalidateArtifactHistory, onArtifactHistoryChange } from '~/components/artifacts/artifactHistory'
import { previewRegion } from '~/components/artifacts/artifactHtmlPreview.css'
import { ArtifactRevisionPicker } from '~/components/artifacts/ArtifactRevisionPicker'
import { toReviewDraftAttachments } from '~/components/chat/attachments'
import { queryDiffChangeElements } from '~/components/chat/diff'
import { requestComputedDiff } from '~/components/chat/diff/diffWorkerClient'
import { createRenderReadinessScope } from '~/components/chat/renderReadiness'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { FileActionsMenu } from '~/components/common/FileActionsMenu'
import { createFileSaveActions } from '~/components/common/fileSaveActions'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { SelectionActionsProvider } from '~/components/common/SelectionActionsProvider'
import { showInfoToast, showWarnToast } from '~/components/common/Toast'
import { createViewerActions } from '~/components/common/viewerActions'
import { ViewerHeader } from '~/components/common/ViewerHeader'
import { createViewerPosition, createViewerSession } from '~/components/common/viewerPosition'
import { SideChatHostContext } from '~/components/sidechat/sideChatHost'
import { sideChatAnchor } from '~/components/sidechat/sideChatSource'
import { useSideChatStarter } from '~/components/sidechat/sideChatStarter'
import { usePreferences } from '~/context/PreferencesContext'
import { ARTIFACT_KIND_BY_EXTENSION } from '~/generated/contracts/artifact-kinds'
import { MAX_ARTIFACT_SOURCE_BYTES } from '~/generated/contracts/artifacts'
import { FILE_READ_LIMIT_BYTES } from '~/generated/contracts/file-read'
import { ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { GitFileStatusCode } from '~/generated/proto/leapmux/v1/common_pb'
import { GitFileRef, ReviewCommentSide } from '~/generated/proto/leapmux/v1/git_pb'
import { anchorPlacement, fileModesOf, plainViewOf, writtenView } from '~/lib/anchorPlacement'
import { PREFIX_FILE_SCROLL, sessionStorageGet, sessionStorageRemove, sessionStorageSet } from '~/lib/browserStorage'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { matchesFileAnchor } from '~/lib/draftCommentFileAnchor'
import { isHtmlExt, isSvgExt } from '~/lib/fileType'
import { formatBytes } from '~/lib/formatBytes'
import { randomUUID } from '~/lib/idGenerator'
import { MAX_FILE_IMAGE_BYTES } from '~/lib/imageBlocks'
import { resolveNavigationLineRange } from '~/lib/linkFragments'
import { basename, detectFlavor, extname, parentDirectory, relativeUnder, toPosixSeparators } from '~/lib/paths'
import { readSelectedGitBlob } from '~/lib/readGitBlob'
import { readWorkerFileWindow, splitNumberedLines } from '~/lib/readWorkerFile'
import { DraftCommentsContext } from '~/stores/draftComments.store'
import { SideChatsContext } from '~/stores/sideChats.store'
import { useUnsavedComment } from '~/stores/unsavedComments'
import { DiffModeToolbar } from './DiffModeToolbar'
import { FileFindBar } from './FileFindBar'
import * as styles from './FileViewer.css'
import { FileViewerCommentsContext } from './fileViewerComments'
import { isDiffSourceMode, isRefMode, leftRefOf, showsWorkingFile, statWorkingFile, viewOfMode } from './fileViewerSource'
import { HexView } from './HexView'
import { effectiveHtmlMode, HtmlFileView } from './HtmlFileView'
import { createImageViewport, ImageFileView } from './ImageFileView'
import { MarkdownFileView } from './MarkdownFileView'
import { ReviewCommentsBar } from './ReviewCommentsBar'
import { TextFileView } from './TextFileView'
import { UnsupportedFileView } from './UnsupportedFileView'
import { useFileViewerSource } from './useFileViewerSource'
import { shownVersionDiff } from './versionDiff'
import { VersionDiffView } from './VersionDiffView'
import { ViewToggle } from './ViewToggle'

/**
 * The diff that diff mode draws: none (another mode, a binary file, or a version
 * that has not loaded), computing in the diff worker, or ready.
 */
type ViewerDiff
  = | { status: 'none' }
    | { status: 'computing' }
    | { status: 'ready', source: ViewerSource, diff: ComputedDiff, versions: ComparedVersions }

/**
 * Whether two answers of the viewer diff are the same: the same status and the
 * same diff of the same versions. A memo that compares with this keeps its value
 * when it runs again with the same answer, so its readers do not run again: the
 * scroll restore among them would move the scroll back to the first change.
 */
function sameViewerDiff(a: ViewerDiff, b: ViewerDiff): boolean {
  if (a.status === 'ready' || b.status === 'ready') {
    return a.status === 'ready' && b.status === 'ready'
      && a.diff === b.diff && a.versions === b.versions
  }
  return a.status === b.status
}

/**
 * Build the binary-file diff message from what git reports about the file: its
 * status entry, or the change of the branch for a diff against the merge base.
 *
 * We can't byte-compare directly — `readFile` only delivers the first
 * `FILE_READ_LIMIT_BYTES` (1 MiB) of the working copy and we'd report a
 * false "identical" on anything that diverges later. Git already tracks
 * this comparison accurately for the index/working tree and is the
 * authoritative source.
 *
 * Returns `null` when the staged diff has no staged change to show. Otherwise
 * returns a sentence describing the change in terms of the diff base.
 */
function binaryDiffMessageFromGit(
  entry: GitFileStatusEntry,
  diffBase: FileDiffBase,
  name: string,
): string | null {
  if (diffBase === 'head-vs-staged') {
    // HEAD vs INDEX: only the staged-side codes matter.
    return entry.stagedStatus === GitFileStatusCode.UNSPECIFIED
      ? null
      : binaryChangeMessage(entry.stagedStatus, 'staged copy', name)
  }
  // HEAD vs the on-disk file. Combine both status sides — staged-ADDED means
  // the file is newly created in INDEX (and thus working), unstaged-DELETED
  // means the working file is gone even if INDEX still has it.
  const { stagedStatus: staged, unstagedStatus: unstaged } = entry
  if (staged === GitFileStatusCode.ADDED)
    return binaryChangeMessage(staged, 'working copy', name)
  return binaryChangeMessage(unstaged === GitFileStatusCode.UNSPECIFIED
    ? staged
    : unstaged, 'working copy', name)
}

function binaryChangeMessage(status: GitFileStatusCode, newSide: string, name: string): string {
  switch (status) {
    case GitFileStatusCode.ADDED:
    case GitFileStatusCode.UNTRACKED:
      return `Binary file ${name} was added in the ${newSide}.`
    case GitFileStatusCode.DELETED:
      return `Binary file ${name} was deleted in the ${newSide}.`
    default:
      return `Binary file ${name} differs in the ${newSide}.`
  }
}

/** Map a file extension (with or without leading dot) to the matching ArtifactKind from the shared contract. */
function inferArtifactKindFromExt(fileExt: string): ArtifactKind {
  const normalized = fileExt.toLowerCase().replace(/^\./u, '')
  return (normalized
    ? ARTIFACT_KIND_BY_EXTENSION[`.${normalized}`]
    : undefined) ?? ArtifactKind.BINARY
}

function readScrollEntry(key: string): ViewerPosition | undefined {
  const value = sessionStorageGet<ViewerPosition>(key)
  function valid(pair: ScrollOffset) {
    return pair && Number.isFinite(pair.top) && pair.top >= 0 && Number.isFinite(pair.left) && pair.left >= 0
  }
  if (value === undefined)
    return undefined
  if (value && valid(value.outer) && Object.values(value).every(valid))
    return value
  sessionStorageRemove(key)
  return undefined
}

interface FileViewerProps {
  workerId: string
  filePath: string
  /** An archived preview already shows the file name in its dialog header. */
  headerNotice?: JSX.Element
  workerOnline?: boolean | undefined
  visible?: boolean
  displayMode?: string
  onDisplayModeChange?: (mode: string) => void
  selectionDestination?: AgentSelectionDestination | undefined
  selectionCheckout?: string | undefined
  allowMention?: boolean | undefined
  /**
   * Worker-root path, threaded through to the FileActionsMenu so its
   * "Copy relative path" item can show. Omit to hide that menu entry.
   */
  rootPath?: string
  /** Worker home directory; used together with `rootPath` for tilde collapse. */
  homeDir?: string
  /** Tab-level diff mode. */
  fileViewMode?: TabFileViewMode
  fileDiffBase?: FileDiffBase
  hasStagedAndUnstaged?: boolean
  /**
   * The git-status entry of the file in its own checkout. Null means that
   * git lists no uncommitted change of the file, and undefined that nobody
   * knows the status yet. Drives three behaviors:
   *   - the Unified/Split toolbar buttons are shown for a changed file or an active diff.
   *   - without a chosen base, a diff of a committed file starts at the merge base.
   *   - for binary files, the diff verdict (identical/differs/added/
   *     deleted) is derived from this entry instead of attempted byte
   *     comparison (our readFile only sees the first FILE_READ_LIMIT_BYTES).
   */
  gitFileStatus?: GitFileStatusEntry | null | undefined
  /** The base branch of a merge base. Empty or absent means the default base. */
  baseRef?: string | undefined
  /** The Worker does not find the branch `baseRef`. Without another `baseRef`, the viewer shows the reason. */
  onBaseGone?: ((baseRef: string) => void) | undefined
  /** The review of the branch that holds the file. Absent where nobody can review, as in an archived workspace. */
  review?: FileReview | undefined
  navigationTarget?: FileNavigationTarget | undefined
  onNavigationConsumed?: ((nonce: number) => void) | undefined
  onFileViewModeChange?: (mode: TabFileViewMode) => void
  onFileDiffBaseChange?: (base: FileDiffBase) => void
  workspaceId?: string | undefined
  tileId?: string | undefined
  workspaceArchived?: boolean | undefined
  /** The tab of the viewer. It keeps an unsaved comment when the layout builds the viewer again. */
  tabId?: string | undefined
  onOpenArtifact?: ((address: ArtifactAddress) => void) | undefined
  onOpenInOfflineBrowserTab?: ((bytes: Uint8Array) => void) | undefined
  /** Imperative jump to a draft comment (from the Review Drawer) or to a side chat in this file. */
  reviewJump?: FileReviewJump | undefined
  onReviewJumpConsumed?: ((nonce: number) => void) | undefined
  onOpenDraftsDrawer?: (() => void) | undefined
  /** Goes to a draft comment of this file in the version that it describes. */
  onShowDraftComment?: ((comment: ReviewDraftComment) => void) | undefined
  draftsDrawerOpen?: boolean | undefined
  onSubLocationJump?: ((sub: FileSubLocation) => void) | undefined
  onRegisterHistoryHandle?: ((handle: FileHistoryHandle) => (() => void) | void) | undefined
  /** Register this FileViewer's contextual Find trigger with TileRenderer. */
  onRegisterFind?: ((openFind: (initialQuery?: string) => void) => () => void) | undefined
  /** Optional >1 MiB byte-window reveal request from Global Search. */
  searchWindowRequest?: {
    aroundByteOffset: number
    matchEndByteOffset?: number | undefined
    targetLine: number
    query?: string | undefined
    nonce: number
  } | undefined
  /** Called immediately after `searchWindowRequest` is consumed so reopening does not replay it. */
  onSearchWindowConsumed?: ((nonce: number) => void) | undefined
}

export const FileViewer: Component<FileViewerProps> = (props) => {
  const session = createViewerSession()
  return <Show when={session()} keyed>{owner => <FileViewerContent {...props} owner={owner} />}</Show>
}

function FileViewerContent(props: FileViewerProps & { owner: { active: boolean } }) {
  const isDesktop = isTauriApp()
  const prefs = usePreferences()

  // The file and the view mode, each a memo of its value. The tile reads each
  // prop from the whole tab object (see TileRenderer), so a patch of any field
  // of the tab, such as a switch between unified and split, re-reads every prop
  // with its old value too. The loads, the scroll restore and the child views
  // below read these memos, which change only with a value, so such a patch
  // reloads nothing, scrolls nothing, and draws nothing again: an image view
  // that read the raw path would create its blob URL again and flash blank.
  const workerIdValue = createMemo(() => props.workerId)
  const filePathValue = createMemo(() => props.filePath)
  const fileViewModeValue = createMemo(() => props.fileViewMode)

  const [lastConsumedExternalNonce, setLastConsumedExternalNonce] = createSignal(0)
  const [historyNavigationTarget, setHistoryNavigationTarget] = createSignal<FileNavigationTarget | undefined>(undefined)
  let nextChildNavNonce = 0
  let lastExternalNonce = 0
  let lastExternalChildTarget: FileNavigationTarget | undefined
  const [findOpen, setFindOpen] = createSignal(false)
  const [findFocusNonce, setFindFocusNonce] = createSignal(0)
  const [findInitialQuery, setFindInitialQuery] = createSignal<string | undefined>(undefined)
  const [findInitialTargetLine, setFindInitialTargetLine] = createSignal<number | undefined>(undefined)
  const [findScrollToLine, setFindScrollToLine] = createSignal<{ line: number, nonce: number } | undefined>(undefined)
  const [fileWindow, setFileWindow] = createSignal<WorkerFileWindowResult | null>(null)
  const [windowAnchor, setWindowAnchor] = createSignal<{ aroundByteOffset: number, matchEndByteOffset?: number | undefined, targetLine: number } | null>(null)
  const [windowLoading, setWindowLoading] = createSignal(false)
  const findOwnerId = `file-find-${randomUUID()}`
  let findContainerEl: HTMLDivElement | undefined
  let reapplyFileHighlights: (() => void) | undefined
  let findScrollNonce = 0
  const [lastWindowRequestNonce, setLastWindowRequestNonce] = createSignal(0)
  let lastHistoryWindowNonce = 0
  let activeWindowAbort: AbortController | null = null
  const knownWindowAnchors = new Map<number, { aroundByteOffset: number, matchEndByteOffset?: number | undefined }>()

  const abortFileWindowLoad = (): void => {
    if (activeWindowAbort) {
      activeWindowAbort.abort()
      activeWindowAbort = null
    }
    setWindowLoading(false)
  }
  const clearFileWindow = (): void => {
    abortFileWindowLoad()
    setFileWindow(null)
    setWindowAnchor(null)
  }
  onCleanup(abortFileWindowLoad)

  createComputed(on(() => [
    workerIdValue(),
    filePathValue(),
  ] as const, ([nextWorkerId, nextFilePath], prev) => {
    const [prevWorkerId, prevFilePath] = prev ?? ['', '']
    if (prevWorkerId === nextWorkerId && prevFilePath === nextFilePath)
      return
    // Preserve a queued history target across initial payload hydration ('' -> path)
    // after a reload, when history restore runs before Worker metadata resolves.
    if (!prevWorkerId || !prevFilePath)
      return
    clearFileWindow()
    knownWindowAnchors.clear()
    lastHistoryWindowNonce = 0
    setLastConsumedExternalNonce(0)
    lastExternalNonce = 0
    lastExternalChildTarget = undefined
    setHistoryNavigationTarget(undefined)
    setFindOpen(false)
    setFindInitialQuery(undefined)
    setFindInitialTargetLine(undefined)
  }, { defer: true }))

  createComputed(() => {
    const external = props.navigationTarget
    if (external && external.nonce > lastConsumedExternalNonce())
      setHistoryNavigationTarget(undefined)
  })

  const pendingNavigationTarget = createMemo<FileNavigationTarget | undefined>(() => {
    // Hold line-fragment navigation while a >1 MiB search window is loading so
    // TextFileView does not reject the target line against the 1 MiB prefix.
    const req = props.searchWindowRequest
    if ((req && req.nonce !== lastWindowRequestNonce() && req.aroundByteOffset >= FILE_READ_LIMIT_BYTES) || windowLoading())
      return undefined
    const external = props.navigationTarget
    if (external && external.nonce > lastConsumedExternalNonce()) {
      if (external.nonce !== lastExternalNonce || lastExternalChildTarget === undefined) {
        lastExternalNonce = external.nonce
        lastExternalChildTarget = {
          ...external,
          origin: external.origin ?? 'user',
          nonce: ++nextChildNavNonce,
        }
      }
      return lastExternalChildTarget
    }
    return historyNavigationTarget()
  })

  const displayModeRequestHandler = () => {
    const target = pendingNavigationTarget()
    return target?.origin === 'history'
      ? undefined
      : props.onDisplayModeChange
  }

  const handleNavigationConsumed = (childNonce: number): void => {
    const history = historyNavigationTarget()
    if (history?.nonce === childNonce) {
      setHistoryNavigationTarget(undefined)
      return
    }
    if (lastExternalChildTarget?.nonce === childNonce) {
      const externalNonce = lastExternalNonce
      setLastConsumedExternalNonce(prev => Math.max(prev, externalNonce))
      props.onNavigationConsumed?.(externalNonce)
    }
  }

  const flavor = createMemo(() => detectFlavor(props.filePath))
  const ext = createMemo(() => extname(props.filePath))

  // Render/source/split mode for the markdown and SVG-image viewers,
  // lifted up here so the toggle row and the FileActionsMenu can share
  // the file header. The tab store is the source of
  // truth — emit through `onDisplayModeChange` and read back from
  // `props.displayMode` on the next tick. Memoized like `fileViewModeValue`
  // above so unrelated tab metadata patches never re-notify child viewers.
  const requestedDisplayMode = createMemo<FileDisplayMode>(() => (props.displayMode as FileDisplayMode | undefined) ?? 'render')

  // Keep the HTML presentation across Working reloads and Git ref
  // switches. Each snapshot owns its own script and static tree.
  const [htmlMode, setHtmlMode] = createSignal<'source' | 'preview' | undefined>(undefined)
  const openHtmlOffline = () => props.workspaceArchived ? undefined : props.onOpenInOfflineBrowserTab
  createComputed(on(
    () => [
      workerIdValue(),
      filePathValue(),
    ] as const,
    () => setHtmlMode(undefined),
    { defer: true },
  ))

  // **Since Last Review** compares the version that the user viewed with the
  // working file. It lasts while the file is changed since that review, and no
  // tab stores it.
  const changedSinceReview = () => props.review?.state() === 'changed'
  const [sinceReviewChosen, setSinceReviewChosen] = createSignal(false)
  createComputed(on(
    () => [
      workerIdValue(),
      filePathValue(),
      changedSinceReview(),
    ] as const,
    ([wId, path, changed], prev) => {
      if (!prev || prev[0] !== wId || prev[1] !== path || (prev[2] && !changed))
        setSinceReviewChosen(false)
    },
    { defer: true },
  ))
  const sinceReview = createMemo(() => sinceReviewChosen() && changedSinceReview())

  // A commit leaves the file without a git status, and the branch then holds its change. An unknown
  // status says nothing about a commit.
  const diffBase = createMemo<FileDiffBase>(() => props.fileDiffBase
    ?? (props.gitFileStatus === null && props.review?.change()
      ? 'merge-base-vs-working'
      : 'head-vs-working'))

  // Diff source mode — collapses `unified-diff` / `split-diff` into a
  // single value keyed by the diff base so toggling the view (unified
  // vs. split) doesn't re-fire the fetch effect. The diff bytes only
  // depend on workerId / filePath / diffBase; the view choice is
  // render-only.
  const diffSourceMode = createMemo<DiffSourceMode>(() => {
    if (sinceReview())
      return 'diff:reviewed-vs-working'
    const fv = fileViewModeValue()
    if (!fv)
      return 'working'
    return fv === 'unified-diff' || fv === 'split-diff'
      ? `diff:${diffBase()}`
      : fv
  })
  const baseRef = createMemo(() => leftRefOf(diffSourceMode()) === GitFileRef.MERGE_BASE
    ? props.baseRef ?? ''
    : '')
  const reviewedBlobOid = createMemo(() => sinceReview()
    ? props.review?.viewedBlob() ?? ''
    : '')
  /** Whether the view shows the working copy as it is, with no git version. */
  const isWorkingMode = () => diffSourceMode() === 'working'
  createComputed(on(diffSourceMode, () => setHistoryNavigationTarget(undefined), { defer: true }))

  onMount(() => {
    const unregister = props.onRegisterFind?.((initialQuery) => {
      if (!untrack(isWorkingMode))
        return
      if (initialQuery !== undefined)
        setFindInitialQuery(initialQuery)
      setFindOpen(true)
      setFindFocusNonce(n => n + 1)
    })
    if (unregister)
      onCleanup(unregister)
  })

  // Close in-file Find when switching away from working mode (e.g. into Diff/Ref mode)
  // so an invisible `findOpen(true)` does not stay stuck when returning later.
  createEffect(() => {
    if (!isWorkingMode() && findOpen())
      setFindOpen(false)
  })

  const pageVisible = useDocumentVisibility()
  const [mounted, setMounted] = createSignal(false)
  onMount(() => setMounted(true))
  const contentVisible = createMemo(() => mounted() && props.visible !== false && pageVisible())
  const active = createMemo(() => contentVisible() && props.workerOnline !== false)
  const source = createMemo(() => ({
    workerId: workerIdValue(),
    filePath: filePathValue(),
    mode: diffSourceMode(),
    baseRef: baseRef(),
    reviewedBlobOid: reviewedBlobOid(),
  }))
  const {
    working,
    comparedWorking,
    content,
    totalSize,
    viewMode,
    error,
    workingFailure,
    loading,
    gitModeContent,
    showAnyway,
    handleShowAnyway,
    loadingAnyway,
    showDownloadView,
  } = useFileViewerSource({
    source,
    active,
    transferActive,
    beforeReplacement,
    onBaseGone: ref => props.onBaseGone?.(ref),
  })

  // Derived: an image file (by extension or magic-byte sniffing) too large to
  // preview inline. For extension-identified images no bytes are fetched up
  // front. "Show anyway" requests the first bytes (or reuses the probe
  // chunk already fetched for a sniffed extensionless image).

  const oversizeImage = createMemo(() => viewMode() === 'image' && totalSize() > MAX_FILE_IMAGE_BYTES)
  const isDiffMode = () => isDiffSourceMode(diffSourceMode())

  const loadFileWindow = (
    aroundByteOffset: number,
    matchEndByteOffset: number | undefined,
    targetLine: number,
    options?: { scrollToLine?: boolean },
  ): void => {
    abortFileWindowLoad()
    const ctrl = new AbortController()
    activeWindowAbort = ctrl
    knownWindowAnchors.set(targetLine, { aroundByteOffset, matchEndByteOffset })
    setWindowAnchor({ aroundByteOffset, matchEndByteOffset, targetLine })
    setWindowLoading(true)
    void readWorkerFileWindow({
      workerId: workerIdValue(),
      path: filePathValue(),
      aroundByteOffset,
      matchEndByteOffset,
      targetLine,
      signal: ctrl.signal,
    }).then((win) => {
      if (ctrl.signal.aborted)
        return
      if (activeWindowAbort === ctrl)
        activeWindowAbort = null
      setFileWindow(win)
      setWindowLoading(false)
      if (options?.scrollToLine !== false) {
        findScrollNonce++
        setFindScrollToLine({ line: targetLine, nonce: findScrollNonce })
      }
    }).catch(() => {
      if (activeWindowAbort === ctrl) {
        activeWindowAbort = null
        setWindowLoading(false)
      }
      // Ignore cancelled or failed window reads; fallback prefix remains visible.
    })
  }

  // Handle explicit >1 MiB search-window jumps from Global Search.
  createEffect(() => {
    const req = props.searchWindowRequest
    if (!req || req.nonce === untrack(lastWindowRequestNonce))
      return
    setLastWindowRequestNonce(req.nonce)
    if (req.query) {
      setFindInitialQuery(req.query)
      setFindInitialTargetLine(req.targetLine)
      setFindOpen(true)
    }
    if (req.aroundByteOffset >= FILE_READ_LIMIT_BYTES) {
      loadFileWindow(req.aroundByteOffset, req.matchEndByteOffset, req.targetLine)
    }
    else {
      abortFileWindowLoad()
      setFileWindow(null)
      setWindowAnchor(null)
      findScrollNonce++
      setFindScrollToLine({ line: req.targetLine, nonce: findScrollNonce })
    }
    props.onSearchWindowConsumed?.(req.nonce)
  })

  // Re-fetch the active >1 MiB window whenever working()'s modTime advances.
  createEffect(on(() => working()?.modTime, (modTime, prevModTime) => {
    const anchor = windowAnchor()
    if (!anchor || !modTime || !prevModTime || modTime === prevModTime)
      return
    loadFileWindow(anchor.aroundByteOffset, anchor.matchEndByteOffset, anchor.targetLine)
  }, { defer: true }))

  // Decode and split working-file bytes once so TextFileView and FileFindBar share the same lines.
  const decodedWorkingLines = createMemo(() => {
    const bytes = content()
    if (!bytes)
      return []
    return splitNumberedLines(new TextDecoder().decode(bytes))
  })

  const activeTextLines = createMemo(() => {
    const win = fileWindow()
    if (win)
      return win.lines
    return decodedWorkingLines()
  })

  const loadHistoryWindowForLine = (targetLine: number): void => {
    const cached = knownWindowAnchors.get(targetLine)
    if (cached) {
      loadFileWindow(cached.aroundByteOffset, cached.matchEndByteOffset, targetLine, { scrollToLine: false })
      return
    }
    const prefixLines = decodedWorkingLines().length
    const prefixBytes = content()?.length ?? FILE_READ_LIMIT_BYTES
    const avgBytesPerLine = prefixLines > 0 ? prefixBytes / prefixLines : 80
    const maxOffset = Math.max(FILE_READ_LIMIT_BYTES, totalSize() - 1)
    const estimatedOffset = Math.max(
      FILE_READ_LIMIT_BYTES,
      Math.min(maxOffset, Math.round(targetLine * avgBytesPerLine)),
    )
    loadFileWindow(estimatedOffset, undefined, targetLine, { scrollToLine: false })
  }

  // The selected diff can read Git versions before the status list arrives.
  // Keep its controls available even if the file is clean.
  const diffAvailable = () => Boolean(props.gitFileStatus) || props.review?.change() !== undefined || isDiffMode()

  // The binary diff shows Git’s comparison without decoding file contents.
  // An absent status entry leaves its comparison unavailable; a staged diff
  // on a file with only unstaged changes has no staged difference to show.
  const binaryDiffMessage = createMemo<string | null>(() => {
    if (!isDiffMode() || gitModeContent()?.kind !== 'binary')
      return null
    const name = basename(props.filePath, flavor())
    if (leftRefOf(diffSourceMode()) !== GitFileRef.HEAD) {
      const change = props.review?.change()
      if (!change)
        return 'The changes of this branch are unavailable for this file.'
      if (!showsWorkingFile(diffSourceMode()))
        return `Binary file ${name} has no text to compare.`
      if (!sinceReview() || change.status === GitFileStatusCode.DELETED)
        return binaryChangeMessage(change.status, 'working copy', name)
      return binaryChangeMessage(reviewedBlobOid() === ''
        ? GitFileStatusCode.ADDED
        : GitFileStatusCode.MODIFIED, 'working copy', name)
    }
    if (props.gitFileStatus === undefined)
      return 'Git status for this file is unavailable.'
    if (props.gitFileStatus === null) {
      return diffBase() === 'head-vs-staged'
        ? 'No staged changes for this binary file.'
        : `Binary file ${name} matches HEAD.`
    }
    return binaryDiffMessageFromGit(props.gitFileStatus, diffBase(), name)
      ?? 'No staged changes for this binary file.'
  })

  /** Whether a ref or diff mode waits for its versions. */
  const diffLoading = () => !isWorkingMode() && gitModeContent() === undefined
  // The file menu and unsupported-file view share one save state.
  const saveActions = createFileSaveActions({
    workerId: workerIdValue,
    path: filePathValue,
    flavor,
    // Navigation cancels the transfer. The reader below captures and
    // verifies its OID independently, even if access to the view changes.
    selectedVersionKey: () => JSON.stringify([
      workerIdValue(),
      filePathValue(),
      diffSourceMode(),
      baseRef(),
    ]),
    selectedVersionReader: () => {
      const mode = diffSourceMode()
      if (!isHtmlExt(ext()) || !isRefMode(mode))
        return undefined
      const loaded = gitModeContent()
      const selected = loaded?.kind === 'ref'
        ? loaded.version?.selection
        : undefined
      return (signal, onProgress) => {
        if (selected === undefined)
          throw new Error('The selected Git version is unavailable.')
        return readSelectedGitBlob({
          selection: selected,
          maxBytes: MAX_ARTIFACT_SOURCE_BYTES,
          signal,
          onProgress,
        })
      }
    },
  })

  const fileMetadata = createMemo(() => {
    const file = isWorkingMode()
      ? working()
      : comparedWorking()
    if (file) {
      return {
        size: Number(file.totalSize),
        modTime: file.modTime,
      }
    }
    const ref = refVersion()?.version
    return ref
      ? {
          size: Number(ref.selection.totalSize),
        }
      : {}
  })

  function transferActive() {
    return saveActions.op() !== null
  }

  // The diff of the two versions, which the diff worker computes (see
  // diffWorkerClient). A binary file that draws its notice diffs nothing. The
  // versions hold one input object for the whole load, so each run asks for the
  // diff of the same object.
  const viewerDiff = createMemo((previous: ViewerDiff): ViewerDiff => {
    const loaded = gitModeContent()
    if (loaded?.kind !== 'diff' || binaryDiffMessage() !== null)
      return { status: 'none' }
    const diff = requestComputedDiff(loaded.versions.input)
    if (!diff && previous.status === 'ready' && previous.source === source())
      return previous
    return diff === undefined
      ? { status: 'computing' }
      : {
          status: 'ready',
          source: source(),
          diff,
          versions: loaded.versions,
        }
  }, { status: 'none' } as const, { equals: sameViewerDiff })
  /**
   * Where the diff view reports initial mount (`pending`) and in-place diff
   * replacement (`replacing`). The loading indicator follows `pending`; scroll
   * restore waits for both so it never clamps against empty or stale content.
   */
  const diffReadiness = createRenderReadinessScope()
  const viewerReadiness = createRenderReadinessScope({ drawsOwnSkeleton: true })
  /**
   * Whether the current ref or diff mode has nothing to draw yet: its versions
   * load, the diff worker computes their diff, or the diff view mounts its
   * initial paint.
   */
  const gitModePending = () => diffLoading() || viewerDiff().status === 'computing' || diffReadiness.pending()
  /** What diff mode draws once the diff is ready: the diff stops where a read of one version stops. */
  const shownDiff = createMemo((): ShownVersionDiff | undefined => {
    const current = viewerDiff()
    return current.status === 'ready'
      ? shownVersionDiff(current.diff, current.versions)
      : undefined
  })
  const isTruncated = () => content() !== null && content()!.length < totalSize()
  /** Whether the read limit cut a version that the current ref or diff mode shows. */
  const gitVersionTruncated = () => {
    const loaded = gitModeContent()
    switch (loaded?.kind) {
      case 'ref':
        return loaded.version?.truncated === true
      case 'diff':
        return shownDiff()?.stopsAtCut ?? (loaded.versions.oldTruncated || loaded.versions.newTruncated)
      default:
        return false
    }
  }
  /** Whether a version that the current mode shows is cut at FILE_READ_LIMIT_BYTES. */
  const shownVersionTruncated = () => isWorkingMode()
    ? isTruncated()
    : gitVersionTruncated()

  const cardReason = createMemo<UnsupportedReason | null>(() => {
    if (oversizeImage())
      return 'oversize-image'
    if (viewMode() === 'binary')
      return 'binary'
    return null
  })

  // The unsupported-file view supersedes the inline viewers when the
  // file is non-renderable AND the user hasn't opted in via "Show
  // anyway". Only applies in working mode (diff/ref modes have their
  // own dispatch).
  const shouldShowUnsupported = () =>
    !loading() && !error()
    && isWorkingMode()
    && !showAnyway()
    && cardReason() !== null

  /**
   * Whether the status bar offers the return to the download view. That view
   * belongs to working mode, so the bar of a ref or diff mode offers nothing.
   */
  const downloadViewReturnShown = () => isWorkingMode() && showAnyway() && cardReason() !== null

  /**
   * Whether the status bar has something to say. In working mode it states the
   * size and any truncation. In the ref and diff modes it states only a
   * truncation, because the size it holds is the working copy's.
   */
  const statusBarShown = () => isWorkingMode()
    ? !loading() && !error() && !shouldShowUnsupported() && (totalSize() > 0 || isTruncated())
    : gitVersionTruncated()

  /** Why the version that the view shows cannot be read, or undefined when it loads or shows. */
  const shownReadFailure = (): ReadFailure | undefined => {
    if (isWorkingMode())
      return workingFailure() ?? undefined
    const loaded = gitModeContent()
    return loaded?.kind === 'failed'
      ? loaded
      : undefined
  }
  /** The reason that the read of a ref or diff mode failed, or undefined. */
  const gitReadFailure = (): string | undefined => isWorkingMode()
    ? undefined
    : shownReadFailure()?.message

  const showToolbar = () => fileViewModeValue() !== undefined
  const showFileActions = () => isWorkingMode()
    ? !loading() && !error()
    : !diffLoading() && !gitReadFailure()

  // Markdown and SVG-image viewers expose a render/source/split toggle
  // beside the FileActionsMenu in the file header. Other
  // modes show just the actions menu.
  const showViewToggle = () =>
    !loading() && !error() && isWorkingMode()
    && (viewMode() === 'markdown' || (viewMode() === 'image' && isSvgExt(ext())))

  // The version that a ref mode shows, null when the file does not exist at the ref, or undefined in another state.
  function refVersion(): { version: GitVersionRead | null } | undefined {
    const loaded = gitModeContent()
    return loaded?.kind === 'ref'
      ? loaded
      : undefined
  }
  const diffViewPref = (): DiffViewPreference => {
    switch (fileViewModeValue()) {
      case 'split-diff':
        return 'split'
      case 'unified-diff':
        return 'unified'
      default:
        // **Since Last Review** is the one diff that starts from a mode without a layout.
        return prefs.diffView()
    }
  }

  /** The mode that the toolbar marks: the layout of the diff during **Since Last Review**. */
  const toolbarMode = (): TabFileViewMode => {
    if (!sinceReview())
      return fileViewModeValue()!
    return diffViewPref() === 'split'
      ? 'split-diff'
      : 'unified-diff'
  }

  // Artifact promotion state: detect an existing family for this file's working-copy
  // path so the user can append v(N+1) in one click, or open the revision picker.
  const inferredArtifactKind = createMemo(() => inferArtifactKindFromExt(ext()))
  const [matchedFamily, setMatchedFamily] = createSignal<ArtifactSummary | undefined>(undefined)
  const [savingArtifact, setSavingArtifact] = createSignal(false)
  const [revisionPickerOpen, setRevisionPickerOpen] = createSignal(false)
  const [artifactLookupTick, setArtifactLookupTick] = createSignal(0)

  let lastCompletedLookupKey: string | undefined
  createComputed(on([workerIdValue, filePathValue, isWorkingMode], () => {
    lastCompletedLookupKey = undefined
    setMatchedFamily(undefined)
  }))
  let publishController: AbortController | undefined
  let viewerDisposed = false
  onCleanup(() => {
    viewerDisposed = true
    publishController?.abort()
  })

  // Stay subscribed while mounted so artifact updates occurring while the tab
  // is hidden invalidate the cached lookup key and refresh on next reveal.
  createEffect(() => {
    const wId = workerIdValue()
    if (!wId)
      return
    onCleanup(onArtifactHistoryChange(wId, undefined, () => {
      setArtifactLookupTick(n => n + 1)
    }))
  })

  createEffect(() => {
    const wId = workerIdValue()
    const path = filePathValue()
    const working = isWorkingMode()
    const workerOnline = props.workerOnline !== false
    const visible = active()
    const tick = artifactLookupTick()
    if (!workerOnline)
      lastCompletedLookupKey = undefined
    if (!wId || !path || !working) {
      lastCompletedLookupKey = undefined
      setMatchedFamily(undefined)
      return
    }
    if (!visible)
      return
    const lookupKey = JSON.stringify([wId, path, working, tick])
    if (lastCompletedLookupKey === lookupKey)
      return
    const controller = new AbortController()
    let current = true
    onCleanup(() => {
      current = false
      controller.abort()
    })
    void (async () => {
      try {
        const resp = await workerArtifact.listArtifacts(wId, {
          sourcePath: path,
          limit: 1,
        }, { signal: controller.signal })
        if (current) {
          lastCompletedLookupKey = lookupKey
          const first = resp?.entries?.[0]?.item
          setMatchedFamily(first?.case === 'artifact'
            ? first.value
            : undefined)
        }
      }
      catch {
        if (current) {
          lastCompletedLookupKey = undefined
          setMatchedFamily(undefined)
        }
      }
    })()
  })

  const matchingSameKindFamily = createMemo(() => {
    if (!isWorkingMode())
      return undefined
    const summary = matchedFamily()
    const rev = summary?.latest?.revision
    if (!rev?.ref?.artifactId || !rev.ref.revisionId || rev.kind !== inferredArtifactKind())
      return undefined
    return summary
  })

  const artifactSourceSize = createMemo(() => {
    if (isWorkingMode())
      return totalSize()
    const selected = refVersion()?.version?.selection
    return selected
      ? Number(selected.totalSize)
      : 0
  })

  const artifactDisabledReason = createMemo<string | undefined>(() => {
    if (props.workspaceArchived)
      return 'Unarchive this workspace to save artifacts.'
    if (isDiffMode())
      return 'Switch to Working or HEAD to save the file as an artifact.'
    if (!isWorkingMode() && !refVersion()?.version)
      return 'This file does not exist in the selected Git version.'
    if (artifactSourceSize() > MAX_ARTIFACT_SOURCE_BYTES)
      return `Files larger than ${formatBytes(MAX_ARTIFACT_SOURCE_BYTES)} cannot be saved as artifacts.`
    return undefined
  })

  async function publishFileAsArtifact(options: {
    base?: ArtifactAddress | undefined
    title?: string | undefined
  }): Promise<ArtifactRevisionView> {
    publishController?.abort()
    const controller = new AbortController()
    publishController = controller
    const wId = workerIdValue()
    const path = filePathValue()
    const kind = inferredArtifactKind()
    const title = options.title || basename(path, flavor())
    const requestId = randomUUID()

    try {
      let sourceBytes: Uint8Array<ArrayBuffer> | undefined
      if (!isWorkingMode()) {
        const selected = refVersion()?.version?.selection
        if (!selected)
          throw new Error('The selected Git version is unavailable.')
        const loaded = await readSelectedGitBlob({
          selection: selected,
          maxBytes: MAX_ARTIFACT_SOURCE_BYTES,
          signal: controller.signal,
        })
        sourceBytes = new Uint8Array(loaded)
      }

      const view = await workerArtifact.publishArtifact(wId, {
        kind,
        title,
        sourcePath: path,
        workingDir: props.rootPath ?? '',
        requestId,
        ...(sourceBytes !== undefined
          ? { source: sourceBytes }
          : {}),
        ...(options.base !== undefined
          ? { base: options.base }
          : {}),
      }, { signal: controller.signal })
      if (!view?.revision?.ref?.artifactId || !view.revision.ref.revisionId)
        throw new Error('The Worker returned an incomplete version of the artifact.')
      invalidateArtifactHistory(wId, view.revision.ref.artifactId)
      if (!viewerDisposed && !controller.signal.aborted && workerIdValue() === wId && filePathValue() === path) {
        const address = artifactViewAddress(view)
        if (address)
          props.onOpenArtifact?.(address)
      }
      return view
    }
    finally {
      if (publishController === controller)
        publishController = undefined
    }
  }

  async function runDirectArtifactSave(options: {
    base?: ArtifactAddress | undefined
    title?: string | undefined
  }) {
    if (savingArtifact() || artifactDisabledReason())
      return
    setSavingArtifact(true)
    try {
      await publishFileAsArtifact(options)
    }
    catch (err: unknown) {
      showWarnToast('Could not save artifact.', err)
    }
    finally {
      setSavingArtifact(false)
    }
  }

  let contentRef: HTMLDivElement | undefined
  const [staticRegion, setStaticRegion] = createSignal<HTMLElement>()
  const imageActions = createViewerActions()
  const imageViewport = createMemo(on([workerIdValue, filePathValue], createImageViewport))
  const positions = new Map<string, ViewerPosition>()
  // Capture before the SVG or Markdown layout disposes its Source pane.
  // Pierre removes its lines before the pane's own cleanup can read the offset.
  const displayMode = createMemo(on(requestedDisplayMode, (mode, previous) => {
    if (previous && showViewToggle() && !shouldShowUnsupported() && !showAnyway())
      beforeReplacement()
    return mode
  }))
  const presentation = createMemo(() => {
    if (isDiffMode()) {
      return shownDiff()?.diff.hunks.length
        ? 'diff'
        : undefined
    }
    const ref = refVersion()?.version
    if (isWorkingMode()) {
      if (loading() || error() || shouldShowUnsupported())
        return undefined
      if (showAnyway())
        return 'hex'
      if (viewMode() === 'markdown' || (viewMode() === 'image' && isSvgExt(ext())))
        return displayMode()
      if (viewMode() !== 'html')
        return viewMode()
    }
    else if (!ref) {
      return undefined
    }
    if (!isHtmlExt(ext()))
      return 'text'
    return effectiveHtmlMode(htmlMode() ?? 'preview', ref?.bytes.length ?? content()?.length ?? 0, ref
      ? Number(ref.selection.totalSize)
      : totalSize())
  })
  const draftComments = useContext(DraftCommentsContext)
  const unsavedComment = useUnsavedComment<SelectionCommentTarget>(draftComments?.unsavedComments, () => props.tabId && `tab:${props.tabId}`)
  const activeCommentTarget = () => unsavedComment().target()
  const closeInlineComposer = () => unsavedComment().close()
  const [highlightedCommentId, setHighlightedCommentId] = createSignal<string | undefined>(undefined)

  createComputed(on([workerIdValue, filePathValue], () => {
    closeInlineComposer()
    setHighlightedCommentId(undefined)
  }, { defer: true }))

  const supportsQuoteOverlay = createMemo(() => {
    const role = presentation()
    return role === 'render' || role === 'preview' || (role === 'split' && viewMode() === 'markdown')
  })

  function startComment(target: SelectionCommentTarget): boolean {
    if (props.workspaceArchived) {
      showWarnToast('Unarchive this workspace to add comments.')
      return false
    }
    const anchorTarget = target.anchor.target
    if (anchorTarget.case === 'fileDiff') {
      const a = anchorTarget.value
      if (a.side === ReviewCommentSide.OLD && a.oldStartLine < 1) {
        showWarnToast('Select lines to comment on them.')
        return false
      }
      if (a.side === ReviewCommentSide.NEW && a.newStartLine < 1) {
        showWarnToast('Select lines to comment on them.')
        return false
      }
      if (a.side === ReviewCommentSide.BOTH && (a.oldStartLine < 1 || a.newStartLine < 1)) {
        showWarnToast('Select lines to comment on them.')
        return false
      }
      unsavedComment().setError(undefined)
      unsavedComment().setTarget(target)
      return true
    }
    if (anchorTarget.case === 'fileLines') {
      if (anchorTarget.value.startLine < 1) {
        showWarnToast('Select lines to comment on them.')
        return false
      }
      unsavedComment().setError(undefined)
      unsavedComment().setTarget(target)
      return true
    }
    if (anchorTarget.case === 'fileQuote') {
      if (!supportsQuoteOverlay()) {
        showWarnToast('Select lines to comment on this view.')
        return false
      }
      unsavedComment().setError(undefined)
      unsavedComment().setTarget(target)
      return true
    }
    return false
  }

  const currentFileAnchorPaths = () => {
    const absPath = filePathValue()
    const checkout = props.selectionCheckout ?? props.rootPath ?? ''
    if (props.review && checkout) {
      const rel = relativeUnder(absPath, checkout, flavor())
      if (rel !== null) {
        return {
          repoPath: checkout,
          filePath: toPosixSeparators(rel),
          workingDir: checkout,
        }
      }
    }
    return {
      repoPath: '',
      filePath: absPath,
      workingDir: checkout || parentDirectory(absPath, flavor()) || absPath,
    }
  }

  const currentView = () => viewOfMode(diffSourceMode())

  async function saveActiveComment(
    target: SelectionCommentTarget,
    body: string,
    attachments: readonly FileAttachment[],
  ): Promise<boolean> {
    // The layout can build the viewer again during the save, and the new viewer shows the same comment.
    const composer = unsavedComment()
    if (!draftComments || composer.submitting())
      return false
    const anchorCase = target.anchor.target.case
    if (anchorCase !== 'fileDiff' && anchorCase !== 'fileLines' && anchorCase !== 'fileQuote')
      return false
    const { repoPath } = currentFileAnchorPaths()
    const protoAttachments = toReviewDraftAttachments(attachments)
    composer.setSubmitting(true)
    composer.setError(undefined)
    try {
      await draftComments.addComment(workerIdValue(), {
        path: repoPath,
        comment: {
          anchor: target.anchor,
          quotedHunk: target.quotedHunk,
          body,
          attachments: protoAttachments,
        },
      })
      composer.close()
      return true
    }
    catch (err) {
      composer.setError(err instanceof Error ? err.message : 'Failed to save comment.')
      return false
    }
    finally {
      composer.setSubmitting(false)
    }
  }

  const selectionComment = createMemo((): SelectionComment | undefined => {
    const role = presentation()
    const allowed = role && ['text', 'source', 'split', 'diff', 'render', 'preview'].includes(role)
    if (!allowed || (!draftComments && !props.review))
      return undefined
    return {
      disabledReason: () => props.workspaceArchived ? 'Unarchive this workspace to add comments.' : undefined,
      start: startComment,
    }
  })

  const fileDrafts = createMemo(() =>
    (draftComments?.draftsForFile(workerIdValue(), filePathValue(), props.selectionCheckout ?? props.rootPath) ?? [])
      .map(entry => entry.comment),
  )

  function createInlineComposer<K extends 'fileDiff' | 'fileLines'>(kind: K) {
    return createMemo((): InlineComposerState<SelectionCommentTargetOf<K>> | undefined => {
      const composer = unsavedComment()
      const initialTarget = composer.target()
      if (!initialTarget || initialTarget.anchor.target.case !== kind)
        return undefined
      return {
        target: initialTarget as SelectionCommentTargetOf<K>,
        value: composer.body,
        onChange: composer.setBody,
        attachments: composer.attachments,
        onAttachmentsChange: composer.setAttachments,
        submitting: composer.submitting,
        error: composer.error,
        onSubmit: (body: string, attachments: readonly FileAttachment[]) =>
          saveActiveComment(initialTarget, body, attachments),
        onCancel: closeInlineComposer,
      }
    })
  }

  const activeDiffComposer = createInlineComposer('fileDiff')
  const activeLinesComposer = createInlineComposer('fileLines')

  const pendingQuoteTarget = createMemo((): SelectionCommentTargetOf<'fileQuote'> | undefined => {
    const target = activeCommentTarget()
    return target?.anchor.target.case === 'fileQuote'
      ? target as SelectionCommentTargetOf<'fileQuote'>
      : undefined
  })

  const handleSaveQuoteComment = (body: string, attachments: readonly FileAttachment[]): Promise<boolean> => {
    const target = pendingQuoteTarget()
    return target ? saveActiveComment(target, body, attachments) : Promise.resolve(false)
  }

  const fileAnchorMeta = createMemo(() => {
    const { filePath: anchorFilePath, workingDir } = currentFileAnchorPaths()
    return {
      filePath: anchorFilePath,
      workingDir,
      diffBase: currentView(),
    }
  })

  const sideChats = useContext(SideChatsContext)
  const sideChatHost = useContext(SideChatHostContext)
  const selectionSideChat = useSideChatStarter({
    workerId: workerIdValue,
    label: filePathValue,
    origin: () => ({
      workingDir: parentDirectory(filePathValue(), flavor()),
      gitToplevel: props.selectionCheckout,
    }),
    baseRef,
    inline: true,
  })
  /** The side chats with a card in this file, in any version of it. An answer that grows changes none of these fields. */
  const fileSideChats = createMemo(() => {
    const path = filePathValue()
    const checkoutRoot = props.selectionCheckout ?? props.rootPath
    const matches = (source: SideChatSource) =>
      matchesFileAnchor({ anchor: sideChatAnchor(source), repoRoot: '', branchName: '' }, path, { checkoutRoot })
    return (sideChats?.forFile(workerIdValue(), matches) ?? []).flatMap(({ id, source }): FileSideChat[] => {
      const anchor = sideChatAnchor(source)
      return source && anchor ? [{ id, anchor, baseRef: source.baseRef }] : []
    })
  }, [], {
    equals: (a, b) => a.length === b.length && a.every((chat, index) => chat.id === b[index]?.id && chat.anchor === b[index]?.anchor),
  })
  /** A folder without a checkout never gets a review. Git then cannot read the diff of its branch. */
  const isCheckoutGone = () => props.selectionCheckout === undefined
    && currentView() === 'merge-base-vs-working' && shownReadFailure()?.transient === false
  /** Whether the version of the last review is gone. Undefined while the review of the checkout can still load. */
  const isReviewGone = (): boolean | undefined => {
    const { review } = props
    if (!review)
      return props.workspaceArchived || isCheckoutGone() ? true : undefined
    return review.marksSettled() ? review.state() !== 'changed' : undefined
  }
  const shownView = createMemo((): ShownFileView => ({ view: currentView(), baseRef: baseRef(), isReviewGone: isReviewGone() === true }), undefined, {
    equals: (a, b) => a.view === b.view && a.baseRef === b.baseRef && a.isReviewGone === b.isReviewGone,
  })
  /** Whether the view shows each version that an anchor needs. */
  const showsVersionOf = (anchor: ReviewCommentAnchor | undefined, chatBase?: string) =>
    anchorPlacement(anchor, chatBase, shownView()) !== undefined
  const [sideChatReports, setSideChatReports] = createSignal<ReadonlyMap<string, ReadonlyMap<string, SideChatPlace>>>(new Map())
  const sideChatPlace = (id: string): SideChatPlace | undefined => {
    for (const places of sideChatReports().values()) {
      const place = places.get(id)
      if (place)
        return place
    }
    return undefined
  }
  /** Whether the view shows its version, or the reason that it cannot. Until then, nobody knows the place of a card. */
  const versionSettled = () => isWorkingMode()
    ? !loading()
    : gitReadFailure() !== undefined || !gitModePending()
  /** Why each side chat without a card between the lines has none. */
  const hiddenSideChats = createMemo(() => {
    const ids = { elsewhere: [] as string[], unshown: [] as string[], past: [] as string[] }
    for (const { id, anchor, baseRef: chatBase } of fileSideChats()) {
      if (!showsVersionOf(anchor, chatBase)) {
        ids.elsewhere.push(id)
        continue
      }
      const place = sideChatPlace(id)
      if (place === 'past')
        ids.past.push(id)
      else if (place === 'missing' || (place === undefined && versionSettled()))
        ids.unshown.push(id)
    }
    return [
      { ids: ids.elsewhere, where: 'in another version' },
      // The file lost the line, the diff has no change, or the view shows the rendered file.
      { ids: ids.unshown, where: 'on a line not shown here' },
      { ids: ids.past, where: 'past the shown part' },
    ]
      .filter(({ ids }) => ids.length > 0)
      .map(({ ids, where }) => ({ kind: 'side-chat' as const, count: ids.length, where, onShow: () => sideChatHost?.showSource(ids[0]!) }))
  })

  const hiddenDrafts = createMemo(() => fileDrafts().filter(({ anchor }) => writtenView(anchor) !== undefined && !showsVersionOf(anchor)))
  const hiddenCards = createMemo((): HiddenCards[] => {
    const hidden = hiddenDrafts()
    const comments: HiddenCards = {
      kind: 'comment',
      count: hidden.length,
      where: 'in another version',
      onShow: props.onShowDraftComment && (() => props.onShowDraftComment?.(hidden[0]!)),
    }
    return [...(hidden.length > 0 ? [comments] : []), ...hiddenSideChats()]
  })

  const viewerComments: FileViewerComments = {
    workerId: workerIdValue,
    draftComments: fileDrafts,
    sideChats: fileSideChats,
    reportSideChats: (view, places) => setSideChatReports((previous) => {
      const next = new Map(previous)
      if (places)
        next.set(view, places)
      else
        next.delete(view)
      return next
    }),
    shownView,
    fileAnchorMeta,
    activeLinesComposer,
    activeDiffComposer,
    pendingQuoteTarget,
    onSaveQuoteComment: handleSaveQuoteComment,
    onCancelQuoteComment: closeInlineComposer,
    unsavedQuoteComment: unsavedComment,
    highlightedCommentId,
    onHighlightedCommentHandled: () => setHighlightedCommentId(undefined),
    disabled: () => props.workspaceArchived,
  }

  const [lastConsumedJumpNonce, setLastConsumedJumpNonce] = createSignal(0)
  let lastFallbackToastNonce: number | undefined
  const pendingReviewJump = createMemo(() => {
    const jump = props.reviewJump
    return jump && jump.nonce > lastConsumedJumpNonce()
      ? jump
      : undefined
  })

  const finishReviewJump = (jump: FileReviewJump) => {
    setLastConsumedJumpNonce(jump.nonce)
    props.onReviewJumpConsumed?.(jump.nonce)
  }
  const scrollToCard = (attribute: string, id: string) => {
    const cards = [...contentRef?.querySelectorAll<HTMLElement>(`[${attribute}="${CSS.escape(id)}"]`) ?? []]
    // The plain and the highlighted body of a file can both hold the card, and only one of them shows.
    const card = cards.find(el => el.getClientRects().length > 0) ?? cards[0]
    card?.scrollIntoView?.({ block: 'center', behavior: 'smooth' })
  }

  /** Ends a jump in the view that it asked for. */
  const completeReviewJump = (jump: FileReviewJump, scrollCard: boolean) => {
    const { kind, id } = jump.target
    if (kind === 'comment') {
      setHighlightedCommentId(id)
      if (scrollCard)
        scrollToCard('data-comment-id', id)
    }
    else if (scrollCard) {
      const place = sideChatPlace(id)
      if (place === 'placed')
        scrollToCard('data-side-chat-id', id)
      else
        showWarnToast(place === 'past' ? 'The viewer does not read this part of the file.' : 'This version of the file is no longer available.')
    }
    finishReviewJump(jump)
  }

  /** Whether the viewer could not read the version, and the next read can succeed. */
  const isReadRepeated = () => shownReadFailure()?.transient === true

  /** The views that the present jump asked for. A tab stores its view on the Hub, so the answer can take a moment. */
  let requested: { nonce: number, views: Set<FileView> } | undefined
  /** Changes the view for a jump, once for each view. */
  const openViewFor = (jump: FileReviewJump, view: FileView) => {
    if (requested?.nonce !== jump.nonce)
      requested = { nonce: jump.nonce, views: new Set() }
    if (requested.views.has(view))
      return
    requested.views.add(view)
    if (view === 'reviewed-vs-working') {
      setSinceReviewChosen(true)
      return
    }
    setSinceReviewChosen(false)
    const { fileViewMode, fileDiffBase } = fileModesOf(view, prefs.diffView())
    if (fileDiffBase && fileDiffBase !== diffBase())
      props.onFileDiffBaseChange?.(fileDiffBase)
    if (!fileDiffBase || !isDiffMode())
      props.onFileViewModeChange?.(fileViewMode)
  }

  /** Opens a view that shows the version of an anchor. Returns false when no view has it. */
  const openVersionFor = (jump: FileReviewJump): boolean => {
    const written = writtenView(jump.target.anchor)
    if (!written)
      return false
    if (written !== 'reviewed-vs-working') {
      // The view is right already, so the base branch of the card is gone.
      if (currentView() === written)
        return false
      openViewFor(jump, written)
      return true
    }
    const reviewGone = isReviewGone()
    if (reviewGone === false) {
      openViewFor(jump, written)
      return true
    }
    // The branch of the checkout can load after the jump. Its diff shows meanwhile, and also when the review is gone.
    if (!props.review || reviewGone) {
      if (currentView() === 'merge-base-vs-working')
        return !reviewGone
      if (reviewGone && lastFallbackToastNonce !== jump.nonce) {
        lastFallbackToastNonce = jump.nonce
        showInfoToast('This file has not changed since you last marked it viewed; showing branch diff instead.')
      }
      openViewFor(jump, 'merge-base-vs-working')
    }
    return true
  }

  // Handle imperative jumps to a comment or to a side chat. The present view stays when it shows the version of the
  // card. Each step that changes the view returns, and the new view runs the effect again.
  createEffect(() => {
    const jump = pendingReviewJump()
    if (!jump)
      return
    const { anchor, kind } = jump.target
    const isSideChat = kind === 'sideChat'
    const isQuote = anchor?.target.case === 'fileQuote'
    if (!isQuote && !writtenView(anchor)) {
      finishReviewJump(jump)
      return
    }
    if (isQuote) {
      // The text can be absent from another version, so a quote always opens the working file.
      if (!isWorkingMode()) {
        openViewFor(jump, 'working')
        return
      }
    }
    else {
      const chatBase = isSideChat ? fileSideChats().find(chat => chat.id === jump.target.id)?.baseRef : undefined
      if (!showsVersionOf(anchor, chatBase)) {
        if (!openVersionFor(jump))
          completeReviewJump(jump, true)
        return
      }
    }
    if (isDiffMode()) {
      // A file without a diff, such as a binary one or one that nobody can read, never shows a diff.
      const withoutDiff = isSideChat && !diffLoading() && viewerDiff().status === 'none' && !isReadRepeated()
      if (!withoutDiff && (!shownDiff() || gitModePending() || !diffReadiness.measurable()))
        return
      // A diff of two equal versions draws no line.
      const plain = plainViewOf(anchor)
      if (plain && shownDiff()?.diff.hunks.length === 0) {
        openViewFor(jump, plain)
        return
      }
      completeReviewJump(jump, true)
      return
    }
    const isRefReady = refVersion()?.version !== undefined && !gitModePending()
    const isWorkingReady = isWorkingMode() && !loading() && content() !== null
    if (!isWorkingReady && !isRefReady) {
      // A version that nobody can read has no card to wait for.
      if (isSideChat && versionSettled() && !isReadRepeated())
        completeReviewJump(jump, true)
      return
    }
    if (!isQuote) {
      if (isHtmlExt(ext()) && presentation() === 'preview') {
        setHtmlMode('source')
        return
      }
      if ((viewMode() === 'markdown' || (viewMode() === 'image' && isSvgExt(ext()))) && displayMode() === 'render' && props.onDisplayModeChange) {
        props.onDisplayModeChange('source')
        return
      }
      if (!viewerReadiness.measurable())
        return
      completeReviewJump(jump, true)
      return
    }
    // A quote needs the rendered file, where FloatingCommentOverlay finds its text.
    if (isHtmlExt(ext()) && htmlMode() === 'source') {
      setHtmlMode('preview')
      return
    }
    if (viewMode() === 'markdown' && displayMode() === 'source' && props.onDisplayModeChange) {
      props.onDisplayModeChange('render')
      return
    }
    completeReviewJump(jump, false)
  })

  /** The slim review footer shows when Git branch review exists, file drafts exist, or workspace drafts exist. */
  const showReviewFooter = createMemo(() =>
    Boolean(props.review?.change())
    || fileDrafts().length > 0
    || (draftComments?.draftCount() ?? 0) > 0
    || hiddenCards().length > 0,
  )

  /** The working file as the view shows it, on its own or beside a git version. */
  const shownWorking = () => isWorkingMode()
    ? working()
    : comparedWorking()

  /**
   * Whether the view shows the file as it is on the disk. The view checks the file every two
   * seconds, and the list of the branch, whose blob **Mark Viewed** confirms, can be newer.
   */
  async function showsPresentFile(): Promise<boolean> {
    if (!showsWorkingFile(diffSourceMode()))
      throw new Error('Switch to Working or a diff against the working file to mark it as viewed.')
    const shown = shownWorking()
    if (!shown) {
      if (props.review?.change()?.status === GitFileStatusCode.DELETED && !(isWorkingMode() ? loading() : diffLoading())) {
        try {
          await statWorkingFile(source(), new AbortController().signal)
          return false
        }
        catch {
          return true
        }
      }
      return false
    }
    const present = await statWorkingFile(source(), new AbortController().signal)
    return present.modTime === shown.modTime && present.totalSize === shown.totalSize
  }

  // The branch lists the blob that **Mark Viewed** confirms, so read it again when the file differs.
  createEffect(on(
    () => [filePathValue(), shownWorking()?.modTime] as const,
    ([path, modTime], last) => {
      if (last?.[1] && modTime && last[0] === path && last[1] !== modTime)
        props.review?.refresh()
    },
  ))

  const scrollStorageKey = createMemo(() => {
    const role = presentation()
    if (!workerIdValue() || !filePathValue() || !role)
      return undefined
    return PREFIX_FILE_SCROLL + JSON.stringify([
      workerIdValue(),
      filePathValue(),
      fileViewModeValue() ?? 'working',
      isDiffMode()
        ? diffSourceMode().slice(5)
        : '',
      role,
    ])
  })
  const displayed = createMemo(() => {
    if (isDiffMode())
      return shownDiff()?.diff
    const ref = refVersion()?.version
    const preview = isWorkingMode()
      ? working()?.filePreview
      : ref?.filePreview
    if (presentation() === 'preview' && preview?.retired)
      return preview
    return isWorkingMode()
      ? content()
      : ref?.bytes
  })
  const position = createViewerPosition({
    root: () => contentRef,
    key: scrollStorageKey,
    identity: displayed,
    visible: contentVisible,
    measurable: () => diffReadiness.measurable() && viewerReadiness.measurable()
      && (presentation() !== 'preview' || !!staticRegion()),
    navigating: () => (isWorkingMode() && !!pendingNavigationTarget()) || !!pendingReviewJump(),
    resolvePanes: root => ({
      preview: root.querySelector<HTMLElement>(`.${previewRegion}`),
    }),
    readPosition: key => positions.get(key) ?? readScrollEntry(key),
    onRestored(key, value) {
      positions.set(key, value)
      // A second viewer can save a newer position while this restore waits.
      if (props.owner.active && JSON.stringify(sessionStorageGet(key)) === JSON.stringify(value))
        sessionStorageRemove(key)
    },
    writePosition(key, value) {
      positions.set(key, value)
      if (props.owner.active)
        sessionStorageSet(key, value)
    },
    initial(container) {
      if (!isDiffMode())
        return
      const diffElements = queryDiffChangeElements(container)
      if (diffElements.length === 0)
        return

      const firstEl = diffElements[0]!
      const lastEl = diffElements.at(-1)!
      const containerRect = container.getBoundingClientRect()
      const firstRect = firstEl.getBoundingClientRect()
      const lastRect = lastEl.getBoundingClientRect()

      // The top and the bottom of the diff area relative to scroll.
      const diffTop = firstRect.top - containerRect.top + container.scrollTop
      const diffBottom = lastRect.bottom - containerRect.top + container.scrollTop

      // Stay at the top of the file when the first diff line already stands in the upper half of the
      // viewport. Otherwise, center the diff area while keeping the first diff line visible.
      const roomMiddle = container.clientHeight / 2
      const centered = (diffTop + diffBottom) / 2 - roomMiddle
      container.scrollTop = diffTop <= roomMiddle
        ? 0
        : Math.max(0, Math.min(centered, diffTop))
    },
  })

  function beforeReplacement() {
    position.beforeReplacement()
  }

  createEffect(() => {
    const register = props.onRegisterHistoryHandle
    if (!register)
      return
    const handle: FileHistoryHandle = {
      capture: () => {
        const viewerPosition = position.readCurrent()
        if (!viewerPosition)
          return undefined
        return {
          kind: 'file',
          filePath: filePathValue(),
          viewerPosition,
        }
      },
      restore: (sub) => {
        // Consume any stale searchWindowRequest so a pending Global Search handoff
        // cannot overwrite the history destination after restore runs.
        const pendingReq = props.searchWindowRequest
        if (pendingReq && pendingReq.nonce !== untrack(lastWindowRequestNonce)) {
          setLastWindowRequestNonce(pendingReq.nonce)
          props.onSearchWindowConsumed?.(pendingReq.nonce)
        }
        if (isWorkingMode() && (sub.lineRange !== undefined || sub.fragment !== undefined)) {
          const resolvedLineRange = sub.lineRange
            ?? (sub.fragment ? resolveNavigationLineRange({ fragment: sub.fragment }) ?? undefined : undefined)
          const win = fileWindow()
          const coveredByWindow = win !== null
            && resolvedLineRange !== undefined
            && resolvedLineRange.startLine >= win.startLine
            && resolvedLineRange.startLine <= win.endLine
          if (!coveredByWindow) {
            batch(() => {
              clearFileWindow()
              const nonce = ++nextChildNavNonce
              setHistoryNavigationTarget({
                ...(sub.lineRange !== undefined ? { lineRange: sub.lineRange } : {}),
                ...(sub.fragment !== undefined ? { fragment: sub.fragment } : {}),
                origin: 'history',
                nonce,
              })
              const prefixLineCount = decodedWorkingLines().length
              if (
                !loading()
                && isTruncated()
                && resolvedLineRange !== undefined
                && prefixLineCount > 0
                && resolvedLineRange.startLine > prefixLineCount
              ) {
                lastHistoryWindowNonce = nonce
                loadHistoryWindowForLine(resolvedLineRange.startLine)
              }
            })
            return
          }
          const nonce = ++nextChildNavNonce
          setHistoryNavigationTarget({
            ...(sub.lineRange !== undefined ? { lineRange: sub.lineRange } : {}),
            ...(sub.fragment !== undefined ? { fragment: sub.fragment } : {}),
            origin: 'history',
            nonce,
          })
          return
        }
        clearFileWindow()
        setHistoryNavigationTarget(undefined)
        if (sub.viewerPosition)
          position.restoreNow(sub.viewerPosition)
      },
    }
    const unregister = register(handle)
    onCleanup(() => {
      unregister?.()
    })
  })

  // Load a >1 MiB window when a queued history restore targets a line past the
  // 1 MiB prefix after initial file hydration completes.
  createEffect(() => {
    if (!isWorkingMode() || loading() || !isTruncated() || windowLoading())
      return
    const target = historyNavigationTarget()
    if (!target || target.nonce === lastHistoryWindowNonce)
      return
    const resolvedLineRange = resolveNavigationLineRange(target)
    const prefixLineCount = decodedWorkingLines().length
    if (!resolvedLineRange || prefixLineCount === 0 || resolvedLineRange.startLine <= prefixLineCount)
      return
    const win = fileWindow()
    if (win && resolvedLineRange.startLine >= win.startLine && resolvedLineRange.startLine <= win.endLine)
      return
    lastHistoryWindowNonce = target.nonce
    loadHistoryWindowForLine(resolvedLineRange.startLine)
  })

  // Binary and raster-image views cannot resolve anchors or lines: consume pending
  // targets silently for non-line fragments and warn only for explicit line targets.
  createEffect(() => {
    if (!isWorkingMode() || loading() || error())
      return
    const target = pendingNavigationTarget()
    if (!target)
      return
    const isBinaryOrRaster = shouldShowUnsupported()
      || showAnyway()
      || (viewMode() === 'image' && !isSvgExt(ext()))
    if (!isBinaryOrRaster)
      return
    const explicitLine = resolveNavigationLineRange(target)
    if (explicitLine !== null && target.origin !== 'history')
      showWarnToast(`Cannot jump to line ${explicitLine.startLine} in a binary or image file`)
    handleNavigationConsumed(target.nonce)
  })

  return (
    <div class={styles.container}>
      <ViewerHeader
        title={props.headerNotice === undefined ? basename(filePathValue(), flavor()) : undefined}
        leading={props.headerNotice}
        class={styles.fileHeader}
        testId="file-viewer-top-bar"
      >
        <Show when={showToolbar()}>
          <DiffModeToolbar
            mode={toolbarMode()}
            {...(sinceReview()
              ? {}
              : { diffBase: diffBase() })}
            {...(props.hasStagedAndUnstaged !== undefined
              ? { hasStagedAndUnstaged: props.hasStagedAndUnstaged }
              : {})}
            diffAvailable={diffAvailable()}
            review={props.review}
            showsPresentFile={showsPresentFile}
            onModeChange={(mode) => {
              // Unified and Split change the layout of the diff that the viewer shows.
              if (mode !== 'unified-diff' && mode !== 'split-diff')
                setSinceReviewChosen(false)
              props.onFileViewModeChange?.(mode)
            }}
            onDiffBaseChange={(base) => {
              setSinceReviewChosen(false)
              props.onFileDiffBaseChange?.(base)
            }}
          />
        </Show>
        <Show when={showFileActions()}>
          <div class={styles.fileActions}>
            <Show when={showViewToggle()}>
              <ViewToggle mode={displayMode()} onToggle={m => props.onDisplayModeChange?.(m)} showSplit />
            </Show>
            {imageActions.actions()}
            <Show when={isWorkingMode() && !shouldShowUnsupported() && viewMode() !== 'image'}>
              <IconButton
                icon={Search}
                size="lg"
                title="Find"
                aria-pressed={findOpen()}
                data-testid="file-find-trigger"
                state={findOpen() ? IconButtonState.Active : IconButtonState.Enabled}
                onClick={() => setFindOpen(v => !v)}
              />
            </Show>
            <Show
              when={!artifactDisabledReason()}
              fallback={(
                <IconButton
                  icon={BookmarkPlus}
                  size="lg"
                  title={artifactDisabledReason()!}
                  aria-label="Save as Artifact"
                  data-testid="file-save-artifact-trigger"
                  state={IconButtonState.Disabled}
                />
              )}
            >
              <DropdownMenu
                trigger={triggerProps => (
                  <IconButton
                    {...triggerProps}
                    icon={BookmarkPlus}
                    size="lg"
                    title="Save as Artifact"
                    data-testid="file-save-artifact-trigger"
                    state={savingArtifact() ? IconButtonState.Loading : IconButtonState.Enabled}
                  />
                )}
              >
                <Show when={matchingSameKindFamily()}>
                  {(family) => {
                    const rev = () => family().latest!.revision!
                    const nextOrdinal = () => Number(rev().ordinal) + 1
                    const familyTitle = () => rev().title || basename(filePathValue(), flavor())
                    return (
                      <button
                        type="button"
                        role="menuitem"
                        onClick={() => {
                          const ref = rev().ref
                          if (!ref)
                            return
                          const base = libraryArtifactAddress(ref.artifactId, ref.revisionId)
                          void runDirectArtifactSave({
                            base,
                            title: familyTitle(),
                          })
                        }}
                      >
                        {`Save as v${nextOrdinal()} of "${familyTitle()}"`}
                      </button>
                    )
                  }}
                </Show>
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => { void runDirectArtifactSave({}) }}
                >
                  Save as New Artifact
                </button>
                <button
                  type="button"
                  role="menuitem"
                  onClick={() => setRevisionPickerOpen(true)}
                >
                  Add as Version…
                </button>
              </DropdownMenu>
            </Show>
            <FileActionsMenu
              workerId={workerIdValue()}
              path={filePathValue()}
              flavor={flavor()}
              {...(props.rootPath !== undefined
                ? { rootPath: props.rootPath }
                : {})}
              {...(props.homeDir !== undefined
                ? { homeDir: props.homeDir }
                : {})}
              {...fileMetadata()}
              selectionCheckout={props.selectionCheckout}
              allowMention={props.allowMention}
              triggerTestId="file-actions-trigger"
              actions={saveActions}
            />
          </div>
        </Show>
      </ViewerHeader>
      <SelectionActionsProvider comment={selectionComment} sideChat={selectionSideChat}>
        <FileViewerCommentsContext.Provider value={viewerComments}>
          <div class={styles.body}>
            <Show when={isWorkingMode() ? fileWindow() : null}>
              {win => (
                <div
                  class={styles.largeFileWindowBanner}
                  role="status"
                  data-testid="file-large-window-banner"
                >
                  <span>
                    {`Showing lines ${win().startLine.toLocaleString()}–${win().endLine.toLocaleString()} around match at byte ${(windowAnchor()?.aroundByteOffset ?? win().startByteOffset).toLocaleString()} (large file window)`}
                  </span>
                  <button
                    type="button"
                    class={styles.largeFileWindowBackButton}
                    data-testid="file-large-window-back-to-top"
                    onClick={() => {
                      abortFileWindowLoad()
                      setFileWindow(null)
                      setWindowAnchor(null)
                    }}
                  >
                    Back to Top
                  </button>
                </div>
              )}
            </Show>
            <div
              class={styles.content}
              data-testid="file-viewer-content"
              ref={contentRef}
            >
              <Show when={isWorkingMode()
                ? loading()
                : gitModePending()}
              >
                <div class={styles.loadingState} data-testid="file-viewer-loading" role="status">
                  {props.workerOnline === false
                    ? 'The Worker is offline.'
                    : 'Loading…'}
                </div>
              </Show>
              <Show when={isWorkingMode() && error()}>
                <div class={styles.errorState}>{error()}</div>
              </Show>
              <Show when={findOpen() && isWorkingMode()}>
                <FileFindBar
                  ownerId={findOwnerId}
                  workerId={workerIdValue()}
                  filePath={filePathValue()}
                  lines={activeTextLines()}
                  isTruncated={isTruncated() || (windowAnchor()?.aroundByteOffset ?? 0) >= FILE_READ_LIMIT_BYTES}
                  containerEl={() => findContainerEl}
                  initialQuery={findInitialQuery()}
                  initialTargetLine={findInitialTargetLine()}
                  focusNonce={findFocusNonce()}
                  onRegisterReapply={(fn) => { reapplyFileHighlights = fn }}
                  onNavigateMatch={(match, _query, _opts, reason) => {
                    // Never let an automatic initial search result override a pending history restore.
                    if (reason === 'initial' && historyNavigationTarget() !== undefined)
                      return
                    if (match.byteOffset !== undefined && match.byteOffset >= FILE_READ_LIMIT_BYTES) {
                      const anchor = windowAnchor()
                      if (
                        anchor?.aroundByteOffset === match.byteOffset
                        && anchor.targetLine === match.line
                        && (fileWindow() !== null || activeWindowAbort !== null)
                      ) {
                        findScrollNonce++
                        setFindScrollToLine({ line: match.line, nonce: findScrollNonce })
                      }
                      else {
                        loadFileWindow(match.byteOffset, match.matchEndByteOffset, match.line)
                      }
                    }
                    else {
                      if (fileWindow() !== null && match.byteOffset !== undefined && match.byteOffset < FILE_READ_LIMIT_BYTES) {
                        clearFileWindow()
                      }
                      findScrollNonce++
                      setFindScrollToLine({ line: match.line, nonce: findScrollNonce })
                    }
                    if (reason !== 'initial' && match.line > 0) {
                      props.onSubLocationJump?.({
                        kind: 'file',
                        filePath: filePathValue(),
                        lineRange: { startLine: match.line, endLine: match.line },
                      })
                    }
                  }}
                  onClose={() => {
                    setFindOpen(false)
                    setFindInitialQuery(undefined)
                    setFindInitialTargetLine(undefined)
                  }}
                />
              </Show>
              <Show when={!isWorkingMode() || (!loading() && !error())}>
                {/* Ref mode shows the selected Git content. */}
                <Show when={refVersion()}>
                  {ref => (
                    <Show
                      when={ref().version}
                      fallback={<div class={styles.errorState}>File does not exist at this ref</div>}
                    >
                      {version => (
                        <Show
                          when={isHtmlExt(ext())}
                          fallback={(
                            <TextFileView
                              position={position}
                              viewerReadiness={viewerReadiness}
                              content={version().bytes}
                              filePath={filePathValue()}
                              totalSize={version().bytes.length}
                              visible={props.visible !== false}
                              selectionDestination={props.selectionDestination}
                            />
                          )}
                        >
                          <Show when={version()} keyed>
                            {selected => (
                              <HtmlFileView
                                position={position}
                                onStaticMount={setStaticRegion}
                                filePreview={selected.filePreview}
                                bytes={selected.bytes}
                                totalSize={Number(selected.selection.totalSize)}
                                filePath={filePathValue()}
                                visible={props.visible !== false}
                                mode={htmlMode()}
                                onModeChange={setHtmlMode}
                                onOpenInOfflineBrowserTab={openHtmlOffline()}
                                readiness={viewerReadiness}
                                selectionDestination={props.selectionDestination}
                              />
                            )}
                          </Show>
                        </Show>
                      )}
                    </Show>
                  )}
                </Show>

                {/* Diff mode: binary indicator OR unified/split text diff. */}
                <Show when={isDiffMode() && !diffLoading() && binaryDiffMessage() !== null}>
                  <div class={styles.errorState} data-testid="binary-diff-indicator">
                    {binaryDiffMessage()}
                  </div>
                </Show>
                <Show when={gitReadFailure()}>
                  {message => <div class={styles.errorState}>{message()}</div>}
                </Show>
                <Show when={shownDiff()}>
                  {shown => (
                    <VersionDiffView
                      shown={shown()}
                      view={diffViewPref()}
                      filePath={filePathValue()}
                      readLimit={FILE_READ_LIMIT_BYTES}
                      readiness={diffReadiness}
                      selectionDestination={props.selectionDestination}
                    />
                  )}
                </Show>

                {/* Working mode or no mode: show normal file content. */}
                <Show when={isWorkingMode()}>
                  <Show
                    when={showAnyway()}
                    fallback={(
                      <Switch>
                        <Match when={shouldShowUnsupported()}>
                          <UnsupportedFileView
                            filePath={filePathValue()}
                            flavor={flavor()}
                            totalSize={totalSize()}
                            reason={cardReason()!}
                            op={saveActions.op()}
                            loadingAnyway={loadingAnyway()}
                            canShowAnyway={totalSize() > 0}
                            onDownload={saveActions.handleDownload}
                            onShowAnyway={handleShowAnyway}
                            {...(isDesktop
                              ? {
                                  desktop: {
                                    onSaveAs: saveActions.handleSaveAs,
                                    onSaveToDownloads: saveActions.handleSaveToDownloads,
                                    revealAfterDownload: prefs.revealAfterDownload(),
                                    onRevealAfterDownloadChange: prefs.setRevealAfterDownload,
                                  },
                                }
                              : {})}
                          />
                        </Match>
                        <Match when={viewMode() === 'text' && (fileWindow() !== null || Boolean(content()))}>
                          <TextFileView
                            position={position}
                            viewerReadiness={viewerReadiness}
                            content={content() ?? new Uint8Array()}
                            lines={activeTextLines()}
                            filePath={filePathValue()}
                            totalSize={totalSize()}
                            visible={props.visible !== false}
                            isTruncated={isTruncated()}
                            navigationTarget={pendingNavigationTarget()}
                            onNavigationConsumed={handleNavigationConsumed}
                            scrollToLine={findScrollToLine()}
                            containerRef={(el) => { findContainerEl = el }}
                            onPostRender={() => reapplyFileHighlights?.()}
                            selectionDestination={props.selectionDestination}
                          />
                        </Match>
                        <Match when={viewMode() === 'html' && (fileWindow() ?? content())} keyed>
                          {source => (
                            <HtmlFileView
                              position={position}
                              onStaticMount={setStaticRegion}
                              filePreview={working()?.filePreview}
                              bytes={source instanceof Uint8Array ? source : (content() ?? new Uint8Array())}
                              lines={source instanceof Uint8Array ? undefined : source.lines}
                              totalSize={totalSize()}
                              filePath={filePathValue()}
                              visible={props.visible !== false}
                              mode={source instanceof Uint8Array ? htmlMode() : 'source'}
                              onModeChange={setHtmlMode}
                              onOpenInOfflineBrowserTab={openHtmlOffline()}
                              readiness={viewerReadiness}
                              isTruncated={isTruncated()}
                              navigationTarget={pendingNavigationTarget()}
                              onNavigationConsumed={handleNavigationConsumed}
                              scrollToLine={findScrollToLine()}
                              containerRef={(el) => { findContainerEl = el }}
                              onPostRender={() => reapplyFileHighlights?.()}
                              selectionDestination={props.selectionDestination}
                            />
                          )}
                        </Match>
                        <Match when={viewMode() === 'markdown' && (fileWindow() !== null || Boolean(content()))}>
                          <MarkdownFileView
                            position={position}
                            viewerReadiness={viewerReadiness}
                            content={content() ?? new Uint8Array()}
                            lines={fileWindow()?.lines}
                            filePath={filePathValue()}
                            totalSize={totalSize()}
                            mode={fileWindow() !== null ? 'source' : displayMode()}
                            visible={props.visible !== false}
                            isTruncated={isTruncated()}
                            navigationTarget={pendingNavigationTarget()}
                            onRequestDisplayMode={displayModeRequestHandler()}
                            onNavigationConsumed={handleNavigationConsumed}
                            onAnchorJump={anchor => props.onSubLocationJump?.({
                              kind: 'file',
                              filePath: filePathValue(),
                              fragment: anchor,
                            })}
                            scrollToLine={findScrollToLine()}
                            containerRef={(el) => { findContainerEl = el }}
                            onPostRender={() => reapplyFileHighlights?.()}
                            selectionDestination={props.selectionDestination}
                          />
                        </Match>
                        <Match when={viewMode() === 'image' && content()}>
                          <Show when={imageViewport()} keyed>
                            {viewport => (
                              <imageActions.Provider>
                                <ImageFileView
                                  imageViewport={viewport}
                                  position={position}
                                  viewerReadiness={viewerReadiness}
                                  content={content()!}
                                  filePath={filePathValue()}
                                  totalSize={totalSize()}
                                  mode={displayMode()}
                                  visible={props.visible !== false}
                                  isTruncated={isTruncated()}
                                  navigationTarget={pendingNavigationTarget()}
                                  onRequestDisplayMode={displayModeRequestHandler()}
                                  onNavigationConsumed={handleNavigationConsumed}
                                  selectionDestination={props.selectionDestination}
                                />
                              </imageActions.Provider>
                            )}
                          </Show>
                        </Match>
                      </Switch>
                    )}
                  >
                    <Show when={cardReason() !== null && content()}>
                      <HexView
                        position={position}
                        content={content()!}
                        totalSize={totalSize()}
                      />
                    </Show>
                  </Show>
                </Show>
              </Show>
            </div>
            <Show when={statusBarShown()}>
              <div
                class={styles.statusBar}
                classList={{
                  [styles.statusBarInteractive]: downloadViewReturnShown(),
                }}
              >
                <Show when={downloadViewReturnShown()}>
                  <button
                    type="button"
                    class={styles.statusActionButton}
                    data-testid="file-show-download-view-button"
                    aria-label={`Return to the File Download View for ${basename(props.filePath, flavor())}`}
                    onClick={showDownloadView}
                  >
                    Show Download View
                  </button>
                </Show>
                <Show when={shownVersionTruncated()}>
                  <span class={styles.truncationWarning}>
                    {`Truncated at ${formatBytes(FILE_READ_LIMIT_BYTES)}`}
                  </span>
                </Show>
                {/* The size of the working copy, which only working mode shows. */}
                <Show when={isWorkingMode() && totalSize() > 0}>
                  <span class={styles.statusMeta}>{formatBytes(totalSize())}</span>
                </Show>
              </div>
            </Show>
          </div>
        </FileViewerCommentsContext.Provider>
      </SelectionActionsProvider>
      <Show when={showReviewFooter()}>
        <ReviewCommentsBar
          review={props.review}
          workerId={workerIdValue()}
          workingDir={props.selectionCheckout ?? props.rootPath}
          workspaceArchived={props.workspaceArchived}
          sinceLastReview={sinceReview()}
          onSinceLastReviewChange={setSinceReviewChosen}
          onOpenDraftsDrawer={props.onOpenDraftsDrawer}
          draftsDrawerOpen={props.draftsDrawerOpen}
          hiddenCards={hiddenCards()}
        />
      </Show>
      <Show when={revisionPickerOpen()}>
        <ArtifactRevisionPicker
          workerId={workerIdValue()}
          workspaceId={props.workspaceId ?? ''}
          target={{
            kind: 'select-base',
            artifactKind: inferredArtifactKind(),
            preferredSourcePath: filePathValue(),
            title: basename(filePathValue(), flavor()),
            onSelect: (base, baseTitle) => publishFileAsArtifact({ base, title: baseTitle }),
          }}
          close={() => setRevisionPickerOpen(false)}
          saved={() => setRevisionPickerOpen(false)}
        />
      </Show>
    </div>
  )
}
