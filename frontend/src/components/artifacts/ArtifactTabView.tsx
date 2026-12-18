import type { LucideIcon } from 'lucide-solid'
import type { ArtifactBody } from './artifactData'
import type { ArtifactScrollPosition } from './artifactViewState'
import type { PillOptions } from '~/components/common/pillOptions'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { ArtifactAddress, ArtifactBrowserProvenance } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactViewMode } from '~/stores/tab.types'
import BookmarkPlus from 'lucide-solid/icons/bookmark-plus'
import Copy from 'lucide-solid/icons/copy'
import CornerUpLeft from 'lucide-solid/icons/corner-up-left'
import Download from 'lucide-solid/icons/download'
import Ellipsis from 'lucide-solid/icons/ellipsis'
import FileCode from 'lucide-solid/icons/file-code'
import Globe from 'lucide-solid/icons/globe'
import LinkHorizontal from 'lucide-solid/icons/link-horizontal'
import PanelTopClose from 'lucide-solid/icons/panel-top-close'
import { createComputed, createEffect, createMemo, createSignal, For, Match, onCleanup, Show, Switch, untrack } from 'solid-js'
import { createRenderReadinessScope } from '~/components/chat/renderReadiness'
import { ClippedText } from '~/components/common/ClippedText'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { Icon } from '~/components/common/Icon'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { PillGroup } from '~/components/common/PillGroup'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { showWarnToast } from '~/components/common/Toast'
import { Tooltip } from '~/components/common/Tooltip'
import { ArtifactKind, ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { useIsMobileLayout } from '~/hooks/useIsMobileLayout'
import { copyTextToClipboard } from '~/lib/clipboard'
import { useDocumentVisibility } from '~/lib/documentVisibility'
import { saveBytesFile } from '~/lib/fileDownload'
import { browserLinkOrigin } from '~/lib/systemInfo'
import { artifactViewAddress, readArtifactBody } from './artifactData'
import { ArtifactDocument, artifactDocumentHasData, artifactSourceText, readArtifactDocument } from './ArtifactDocument'
import { artifactDownloadName, artifactHtmlExportName, canExportArtifactHtml } from './artifactExport'
import { buildPortableArtifactHtml } from './artifactHtmlExport'
import { copyArtifactRevisionLink } from './artifactLinks'
import { resolveArtifactQuoteContext } from './artifactQuoteContext'
import { ArtifactRasterCompare } from './ArtifactRasterCompare'
import { ArtifactRevisionPicker } from './ArtifactRevisionPicker'
import {
  artifactActionOutline,
  artifactHeaderControls,
  artifactHeaderDivider,
  artifactHeaderLeading,
  artifactHeaderTextButton,
  artifactHeaderTitle,
  artifactReader,
  artifactReaderBody,
  artifactReaderHeader,
  artifactReaderPane,
  artifactSource,
} from './artifacts.css'
import { ArtifactVersionMenu } from './ArtifactVersionMenu'
import { artifactFamilyViewState, artifactViewState, peekArtifactFamilyViewState } from './artifactViewState'
import { useArtifactBody } from './useArtifactBody'
import { useArtifactRevisions } from './useArtifactRevisions'

export interface ArtifactRevisionMeta {
  title: string
  originAgentId: string
  ordinal: bigint
}

export function ArtifactTabView(props: {
  workerId: string
  workspaceId: string
  workspaceArchived?: boolean | undefined
  address: ArtifactAddress
  visible: boolean
  viewMode?: ArtifactViewMode | undefined
  onViewModeChange?: (mode: ArtifactViewMode) => void
  onRevision: (address: ArtifactAddress) => void
  onRevisionMeta?: (meta: ArtifactRevisionMeta) => void
  selectionDestination?: (agentId?: string) => SelectionDestination | undefined
  closeOriginalViewer?: (() => Promise<boolean>) | undefined
  backToMessage?: ((workerId: string, agentId: string, messageSeq: bigint, messageId: string, signal: AbortSignal) => Promise<boolean>) | undefined
  onOpenProvenanceInBrowser?: ((provenance: ArtifactBrowserProvenance) => void) | undefined
  onOpenInOfflineBrowserTab?: ((info?: { address: ArtifactAddress, title: string }) => void) | undefined
}) {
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
  const compact = useIsMobileLayout()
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
  const revisions = useArtifactRevisions({
    workerId: () => props.workerId,
    address: () => props.address,
    active: () => props.visible && hydratedFamily(),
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
      })
    },
    {
      cache: true,
      active: () => props.visible,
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
  const supportsSource = (value: ArtifactKind | undefined) => value !== undefined
    && value !== ArtifactKind.BINARY
    && value !== ArtifactKind.IMAGE
    && value !== ArtifactKind.PDF
  const supportsCompare = () => (kind() === ArtifactKind.IMAGE || kind() === ArtifactKind.SVG)
    && revisions.versions().length >= 2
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
    const preview = { key: 'preview', label: 'Preview' } as const
    const compare = { key: 'compare', label: 'Compare' } as const
    const data = { key: 'data', label: 'Data' } as const
    const source = { key: 'source', label: 'Source' } as const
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
  const view = (): ArtifactViewMode => {
    const requested = requestedView()
    return viewOptions().some(option => option.key === requested)
      ? requested
      : 'preview'
  }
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
    const ref = props.address.ref
    const source = props.address.source?.reference
    if (!targetOrigin || !ref || source?.case === undefined)
      return
    const copied = await copyArtifactRevisionLink(
      source.case === 'library'
        ? {
            workspaceId: props.workspaceId,
            workerId: props.workerId,
            artifactId: ref.artifactId,
            revisionId: ref.revisionId,
            sourceKind: 'library',
            sourceId: '',
          }
        : {
            workspaceId: props.workspaceId,
            workerId: props.workerId,
            artifactId: ref.artifactId,
            revisionId: ref.revisionId,
            sourceKind: source.case === 'messageId'
              ? 'message'
              : 'tab',
            sourceId: source.value,
          },
      targetOrigin,
      { toast: false },
    )
    setNotice(copied ? 'Revision link copied.' : 'Could not copy the revision link.')
  }

  const pageVisible = useDocumentVisibility()
  const scrollVisible = () => props.visible && pageVisible()
  const contentReadiness = createRenderReadinessScope({ drawsOwnSkeleton: true })

  let bodyRef: HTMLDivElement | undefined
  let restoringScroll = false
  let restoredActiveTarget = false
  let expectedRestore: ArtifactScrollPosition | undefined
  interface ActiveScrollTarget {
    workerId: string
    familyId: string
    mode: ArtifactViewMode
    scrollStore?: Partial<Record<ArtifactViewMode, ArtifactScrollPosition>> | undefined
  }
  let activeScrollTarget: ActiveScrollTarget | undefined
  const [committedScrollTarget, setCommittedScrollTarget] = createSignal<ActiveScrollTarget>()

  const saveScroll = (target: ActiveScrollTarget) => {
    if (!bodyRef || !target.workerId || !target.familyId)
      return
    const top = bodyRef.scrollTop
    const left = bodyRef.scrollLeft
    let scrollStore = target.scrollStore ?? peekArtifactFamilyViewState(target.workerId, target.familyId)?.scroll
    if (!scrollStore) {
      if (top === 0 && left === 0)
        return
      scrollStore = artifactFamilyViewState(target.workerId, target.familyId).scroll
    }
    target.scrollStore = scrollStore
    const existing = scrollStore[target.mode]
    if (existing) {
      existing.top = top
      existing.left = left
    }
    else {
      scrollStore[target.mode] = { top, left }
    }
  }

  const restoreScroll = (target: ActiveScrollTarget) => {
    if (!bodyRef || !target.workerId || !target.familyId)
      return
    const scrollStore = target.scrollStore ?? peekArtifactFamilyViewState(target.workerId, target.familyId)?.scroll
    if (scrollStore)
      target.scrollStore = scrollStore
    const saved = scrollStore?.[target.mode]
    restoringScroll = true
    try {
      bodyRef.scrollTop = saved?.top ?? 0
      bodyRef.scrollLeft = saved?.left ?? 0
      expectedRestore = {
        top: bodyRef.scrollTop,
        left: bodyRef.scrollLeft,
      }
      restoredActiveTarget = true
    }
    finally {
      restoringScroll = false
    }
  }

  const recordScroll = () => {
    if (restoringScroll || !untrack(contentReadiness.measurable) || !scrollVisible())
      return
    const target = activeScrollTarget
    if (!target || !bodyRef)
      return
    if (expectedRestore) {
      const matchesRestore = bodyRef.scrollTop === expectedRestore.top
        && bodyRef.scrollLeft === expectedRestore.left
      expectedRestore = undefined
      if (matchesRestore)
        return
    }
    saveScroll(target)
  }

  const scrollTarget = createMemo(() => {
    const visible = scrollVisible()
    const loaded = displayedBody()
    const workerId = props.workerId
    const familyId = props.address.ref?.artifactId || props.address.ref?.revisionId || ''
    const mode = view()
    if (!visible || !loaded || !familyId)
      return undefined
    const loadedFamilyId = loaded.revision.ref?.artifactId || loaded.revision.ref?.revisionId || ''
    if (loadedFamilyId !== familyId)
      return undefined
    return {
      workerId,
      familyId,
      mode,
    }
  })

  // Capture the live viewport scroll before render effects swap DOM content
  // (on hide, mode/artifact switch, or same-family revision switch), and publish
  // the committed target via a signal so scroll restoration always runs after
  // the matching DOM mounts — including on synchronous cache hits.
  createComputed(() => {
    const next = scrollTarget()
    void props.address.ref?.revisionId
    const previous = activeScrollTarget
    const changed = Boolean(
      previous && (
        !next
        || previous.workerId !== next.workerId
        || previous.familyId !== next.familyId
        || previous.mode !== next.mode
      ),
    )
    if (previous && restoredActiveTarget && untrack(contentReadiness.measurable))
      saveScroll(previous)
    if (!next) {
      activeScrollTarget = undefined
      restoredActiveTarget = false
      expectedRestore = undefined
      setCommittedScrollTarget(undefined)
      return
    }
    if (!previous || changed) {
      const target: ActiveScrollTarget = {
        workerId: next.workerId,
        familyId: next.familyId,
        mode: next.mode,
      }
      activeScrollTarget = target
      restoredActiveTarget = false
      expectedRestore = undefined
      setCommittedScrollTarget(target)
    }
  })

  createEffect(() => {
    const target = committedScrollTarget()
    if (target && contentReadiness.measurable())
      restoreScroll(target)
  })

  createEffect(() => {
    // Clear transient revision-scoped state and abort in-flight exports when switching revisions.
    void props.address.ref?.revisionId
    writing?.abort()
    writing = undefined
    setSaving(false)
    setChoosingRevision(false)
    setPromoted(undefined)
    setNotice('')
  })

  let sourceSeek: AbortController | undefined
  createEffect(() => {
    if (props.visible && props.address)
      onCleanup(() => sourceSeek?.abort())
  })

  async function backToMessage() {
    const back = props.backToMessage
    if (!back)
      return
    sourceSeek?.abort()
    const controller = new AbortController()
    sourceSeek = controller
    const destination = origin()
    try {
      if (destination?.agentId && await back(
        props.workerId,
        destination.agentId,
        destination.messageSeq,
        destination.messageId,
        controller.signal,
      )) {
        return
      }
    }
    catch {
      // A failed history request leaves the viewer selected.
    }
    finally {
      if (sourceSeek === controller)
        sourceSeek = undefined
    }
    if (!controller.signal.aborted)
      setNotice('The source message is unavailable. The saved revision is still here.')
  }

  async function closeOriginalViewer() {
    const close = props.closeOriginalViewer
    if (!close || closingOriginal())
      return
    setClosingOriginal(true)
    try {
      if (await close())
        setNotice('Original viewer closed.')
    }
    catch {
      setNotice('The original viewer could not be closed. Try again.')
    }
    finally {
      setClosingOriginal(false)
    }
  }

  const title = () => revision()?.title || 'Artifact'
  const downloadLabel = () => kind() === ArtifactKind.HTML
    ? 'Download HTML source'
    : 'Download original'
  let pickerTrigger: HTMLButtonElement | undefined
  let moreTrigger: HTMLButtonElement | undefined
  const closePicker = () => {
    setChoosingRevision(false)
    const trigger = compact()
      ? moreTrigger
      : pickerTrigger
    trigger?.focus()
  }
  const canSaveRevision = () => !props.workspaceArchived && Boolean(revision())
  const promotionUnavailable = () => {
    if (!revision() || canSaveRevision())
      return undefined
    return 'Unarchive this workspace to save revisions.'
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
    disabled?: () => boolean
    ref?: (el: HTMLButtonElement) => void
    onClick: () => void
  }

  const readerActions: readonly ReaderAction[] = [
    {
      key: 'open-offline-browser',
      label: () => 'Open in offline Browser tab',
      icon: Globe,
      testId: 'artifact-open-offline-browser',
      visible: () => canOpenInOfflineBrowser(),
      disabled: () => !loadedRevision(),
      onClick: openInOfflineBrowserTab,
    },
    {
      key: 'save-revision',
      label: () => 'Save as revision',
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
      label: () => 'Copy revision link',
      icon: LinkHorizontal,
      visible: () => Boolean(linkOrigin()),
      onClick: () => void copyLink().catch(() => setNotice('Could not copy the revision link.')),
    },
    {
      key: 'close-original',
      label: () => 'Close original viewer',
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

  const renderReaderActions = (inMenu: boolean) => (
    <For each={readerActions}>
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
  return (
    <SelectionQuotePopover
      class={artifactReader}
      destination={quoteDestination()}
      active={props.visible}
      resolveQuoteContext={resolveArtifactQuoteContext}
    >
      <section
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
      >
        <header class={artifactReaderHeader} data-testid="artifact-tab-header">
          <div class={artifactHeaderLeading}>
            <h2 class={artifactHeaderTitle}>
              <ClippedText text={title()} focusWhenClipped />
            </h2>
            <Show when={revision()}>
              {metadata => (
                <ArtifactVersionMenu
                  versions={revisions.versions()}
                  current={metadata().ordinal}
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
          </div>
          <div class={artifactHeaderControls}>
            <Show when={hasViewToggle()}>
              <PillGroup label="Artifact view" options={viewOptions()} selectedKey={view()} onSelect={setView} small />
            </Show>
            <Show when={!compact() && hasViewToggle()}>
              <span class={artifactHeaderDivider} aria-hidden="true" />
            </Show>
            <Show when={view() === 'source' && displayedBody()?.representation === ArtifactRepresentation.SOURCE}>
              <IconButton
                icon={Copy}
                size="lg"
                title="Copy source"
                state={body()?.representation === ArtifactRepresentation.SOURCE
                  ? IconButtonState.Enabled
                  : IconButtonState.Disabled}
                onClick={() => void copySource().catch(() => setNotice('Could not copy the source.'))}
              />
            </Show>
            <Show when={!props.workspaceArchived && browserProvenance() && props.onOpenProvenanceInBrowser}>
              <HeaderLinkButton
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
              <HeaderLinkButton
                compact={compact()}
                icon={CornerUpLeft}
                label="Message"
                tooltip="Back to message"
                onClick={() => void backToMessage()}
              />
            </Show>
            <Show when={compact()} fallback={renderReaderActions(false)}>
              <DropdownMenu trigger={trigger => (
                <IconButton
                  {...trigger}
                  ref={(element) => {
                    trigger.ref(element)
                    moreTrigger = element
                  }}
                  icon={Ellipsis}
                  size="lg"
                  title="More artifact actions"
                />
              )}
              >
                {renderReaderActions(true)}
              </DropdownMenu>
            </Show>
          </div>
        </header>
        <div
          ref={bodyRef}
          class={artifactReaderBody}
          data-testid="artifact-tab-content"
          aria-busy={loading()
            ? 'true'
            : undefined}
          onScroll={recordScroll}
        >
          <Show when={promotionUnavailable()}>{reason => <p>{reason()}</p>}</Show>
          <Show when={notice()}><p role="status">{notice()}</p></Show>
          <Show when={promoted()}>
            {address => <button type="button" class={artifactActionOutline} onClick={() => props.onRevision(address())}>Open saved revision</button>}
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
              <p role="status">The saved revision is unavailable.</p>
              <button type="button" class={artifactActionOutline} onClick={retry}>Retry</button>
            </Match>
            <Match when={!displayedBody() && props.visible}>
              <p role="status">Loading revision…</p>
            </Match>
            <Match when={displayedBody()}>
              {loaded => (
                <Switch
                  fallback={(
                    <ArtifactDocument
                      body={loaded()}
                      document={document()}
                      workerId={props.workerId}
                      visible={props.visible}
                      dataOnly={view() === 'data'}
                      readiness={contentReadiness}
                      onOpenInOfflineBrowserTab={canOpenInOfflineBrowser()
                        ? openInOfflineBrowserTab
                        : undefined}
                    />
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
                      visible={props.visible}
                    />
                  </Match>
                </Switch>
              )}
            </Match>
          </Switch>
        </div>
      </section>
    </SelectionQuotePopover>
  )
}

function HeaderLinkButton(props: {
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
