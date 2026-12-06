import type { ArtifactBody } from './artifactData'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactViewMode } from '~/stores/tab.types'
import BookmarkPlus from 'lucide-solid/icons/bookmark-plus'
import Copy from 'lucide-solid/icons/copy'
import CornerUpLeft from 'lucide-solid/icons/corner-up-left'
import Download from 'lucide-solid/icons/download'
import Ellipsis from 'lucide-solid/icons/ellipsis'
import FileCode from 'lucide-solid/icons/file-code'
import Link2 from 'lucide-solid/icons/link-2'
import PanelTopClose from 'lucide-solid/icons/panel-top-close'
import { createEffect, createMemo, createSignal, Match, onCleanup, Show, Switch } from 'solid-js'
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
import { saveBytesFile } from '~/lib/fileDownload'
import { browserLinkOrigin } from '~/lib/systemInfo'
import { artifactViewAddress, readArtifactBody } from './artifactData'
import { ArtifactDocument, artifactDocumentHasData, artifactSourceText, readArtifactDocument } from './ArtifactDocument'
import { artifactDownloadName, artifactHtmlExportName, canExportArtifactHtml } from './artifactExport'
import { buildPortableArtifactHtml } from './artifactHtmlExport'
import { artifactLinkHash } from './artifactLinks'
import { resolveArtifactQuoteContext } from './artifactQuoteContext'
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
import { artifactViewState } from './artifactViewState'
import { useArtifactBody } from './useArtifactBody'

export function ArtifactTabView(props: {
  workerId: string
  workspaceId: string
  workspaceArchived?: boolean | undefined
  address: ArtifactAddress
  visible: boolean
  viewMode?: ArtifactViewMode | undefined
  onViewModeChange?: (mode: ArtifactViewMode) => void
  onRevision: (address: ArtifactAddress) => void
  onTitle?: (title: string) => void
  onOriginAgent?: (agentId: string) => void
  selectionDestination?: (agentId: string) => SelectionDestination | undefined
  closeOriginalViewer?: (() => Promise<boolean>) | undefined
  backToMessage: (workerId: string, agentId: string, messageSeq: bigint, messageId: string, signal: AbortSignal) => Promise<boolean>
}) {
  const [localView, setLocalView] = createSignal<ArtifactViewMode>('preview')
  const requestedView = () => props.viewMode ?? localView()
  const setView = (mode: ArtifactViewMode) => {
    setLocalView(mode)
    props.onViewModeChange?.(mode)
  }
  const [known, setKnown] = createSignal<Pick<ArtifactBody, 'revision' | 'origin'>>()
  const [notice, setNotice] = createSignal('')
  const [saving, setSaving] = createSignal(false)
  const [closingOriginal, setClosingOriginal] = createSignal(false)
  const [choosingRevision, setChoosingRevision] = createSignal(false)
  const [promoted, setPromoted] = createSignal<ArtifactAddress>()
  const compact = useIsMobileLayout()
  const revision = () => known()?.revision
  const origin = () => known()?.origin
  const linkOrigin = () => browserLinkOrigin()
  const quoteDestination = () => {
    const agentId = origin()?.agentId
    return props.visible && agentId
      ? props.selectionDestination?.(agentId)
      : undefined
  }
  const kind = () => revision()?.kind
  const isText = () => kind() !== undefined
    && kind() !== ArtifactKind.BINARY
    && kind() !== ArtifactKind.IMAGE
    && kind() !== ArtifactKind.PDF
  const representation = createMemo(() => requestedView() === 'source'
    ? ArtifactRepresentation.SOURCE
    : ArtifactRepresentation.PREVIEW)
  const { body, error, retry } = useArtifactBody(
    () => props.visible ? props.address : undefined,
    () => props.workerId,
    representation,
    (loaded) => {
      setKnown({ revision: loaded.revision, origin: loaded.origin })
      props.onTitle?.(loaded.revision.title)
      props.onOriginAgent?.(loaded.origin?.agentId ?? '')
    },
  )
  const document = createMemo(() => {
    const loaded = body()
    if (loaded === undefined)
      return undefined
    // Reports and charts use the original bytes in Source and Preview.
    if (loaded.revision.kind === ArtifactKind.REPORT || loaded.revision.kind === ArtifactKind.CHART
      || representation() === ArtifactRepresentation.PREVIEW) {
      return readArtifactDocument(loaded)
    }
    return undefined
  })
  const dataAvailability = createMemo<{ workerId: string, revisionId: string, available: boolean } | undefined>((previous) => {
    const workerId = props.workerId
    const revisionId = props.address.ref?.revisionId
    const loaded = body()
    if (revisionId === undefined)
      return undefined
    if (loaded === undefined || loaded.revision.ref?.revisionId !== revisionId) {
      return previous?.workerId === workerId && previous.revisionId === revisionId
        ? previous
        : undefined
    }
    const kind = loaded.revision.kind
    const delimitedSource = (kind === ArtifactKind.CSV || kind === ArtifactKind.TSV)
      && representation() === ArtifactRepresentation.SOURCE
    return { workerId, revisionId, available: delimitedSource || artifactDocumentHasData(document()) }
  })
  const showsData = () => dataAvailability()?.available === true
  const view = () => requestedView() === 'data' && !showsData()
    ? 'preview'
    : requestedView()
  const viewOptions = createMemo(() => {
    const preview = { key: 'preview', label: 'Preview' } as const
    const source = { key: 'source', label: 'Source' } as const
    return showsData()
      ? [
          preview,
          { key: 'data', label: 'Data' },
          source,
        ] as const
      : [preview, source] as const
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
      const loaded = body()
      const data = loaded ?? await readArtifactBody(props.workerId, props.address, ArtifactRepresentation.PREVIEW, controller.signal)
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
    const hash = artifactLinkHash(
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
    )
    const copied = await copyTextToClipboard(new URL(`/${hash}`, targetOrigin).href)
    setNotice(copied ? 'Revision link copied.' : 'Could not copy the revision link.')
  }

  let sourceSeek: AbortController | undefined
  createEffect(() => {
    if (props.visible && props.address)
      onCleanup(() => sourceSeek?.abort())
  })

  async function backToMessage() {
    sourceSeek?.abort()
    const controller = new AbortController()
    sourceSeek = controller
    const destination = origin()
    try {
      if (destination?.agentId && await props.backToMessage(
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
  const renderReaderActions = (inMenu: boolean) => {
    if (inMenu) {
      return (
        <>
          <Show when={canSaveRevision()}>
            <button
              type="button"
              role="menuitem"
              onClick={() => setChoosingRevision(true)}
            >
              Save as revision
            </button>
          </Show>
          <Show when={linkOrigin()}>
            <button
              type="button"
              role="menuitem"
              onClick={() => void copyLink().catch(() => setNotice('Could not copy the revision link.'))}
            >
              Copy revision link
            </button>
          </Show>
          <Show when={props.closeOriginalViewer}>
            <button type="button" role="menuitem" disabled={closingOriginal()} onClick={() => void closeOriginalViewer()}>
              Close original viewer
            </button>
          </Show>
          <Show when={canExportArtifactHtml(kind())}>
            <button type="button" role="menuitem" disabled={!revision() || saving()} onClick={() => void exportHtml()}>
              Export as HTML
            </button>
          </Show>
          <button type="button" role="menuitem" disabled={!revision() || saving()} onClick={() => void download()}>
            {downloadLabel()}
          </button>
        </>
      )
    }
    return (
      <>
        <Show when={canSaveRevision()}>
          <IconButton
            ref={(element) => {
              pickerTrigger = element
            }}
            icon={BookmarkPlus}
            size="lg"
            title="Save as revision"
            onClick={() => setChoosingRevision(true)}
          />
        </Show>
        <Show when={linkOrigin()}>
          <IconButton
            icon={Link2}
            size="lg"
            title="Copy revision link"
            onClick={() => void copyLink().catch(() => setNotice('Could not copy the revision link.'))}
          />
        </Show>
        <Show when={props.closeOriginalViewer}>
          <IconButton
            icon={PanelTopClose}
            size="lg"
            title="Close original viewer"
            state={closingOriginal()
              ? IconButtonState.Disabled
              : IconButtonState.Enabled}
            onClick={() => void closeOriginalViewer()}
          />
        </Show>
        <Show when={canExportArtifactHtml(kind())}>
          <IconButton
            icon={FileCode}
            size="lg"
            title="Export as HTML"
            state={!revision() || saving()
              ? IconButtonState.Disabled
              : IconButtonState.Enabled}
            onClick={() => void exportHtml()}
          />
        </Show>
        <IconButton
          icon={Download}
          size="lg"
          title={downloadLabel()}
          state={!revision() || saving()
            ? IconButtonState.Disabled
            : IconButtonState.Enabled}
          onClick={() => void download()}
        />
      </>
    )
  }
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
      >
        <header class={artifactReaderHeader} data-testid="artifact-tab-header">
          <div class={artifactHeaderLeading}>
            <h2 class={artifactHeaderTitle}>{title()}</h2>
            <Show when={revision()}>
              {metadata => (
                <ArtifactVersionMenu
                  workerId={props.workerId}
                  address={props.address}
                  current={metadata().ordinal}
                  currentTitle={metadata().title}
                  visible={props.visible}
                  open={props.onRevision}
                />
              )}
            </Show>
          </div>
          <div class={artifactHeaderControls}>
            <Show when={isText()}>
              <PillGroup label="Artifact view" options={viewOptions()} selectedKey={view()} onSelect={setView} small />
            </Show>
            <Show when={!compact() && isText()}>
              <span class={artifactHeaderDivider} aria-hidden="true" />
            </Show>
            <Show when={view() === 'source' && body()?.representation === ArtifactRepresentation.SOURCE}>
              <IconButton
                icon={Copy}
                size="lg"
                title="Copy source"
                onClick={() => void copySource().catch(() => setNotice('Could not copy the source.'))}
              />
            </Show>
            <Show when={origin()?.agentId}>
              <Show
                when={compact()}
                fallback={(
                  <Tooltip text="Back to message" ariaLabel>
                    <button type="button" class={artifactHeaderTextButton} onClick={() => void backToMessage()}>
                      <Icon icon={CornerUpLeft} size="sm" />
                      <span>Message</span>
                    </button>
                  </Tooltip>
                )}
              >
                <IconButton
                  icon={CornerUpLeft}
                  size="lg"
                  title="Back to message"
                  onClick={() => void backToMessage()}
                />
              </Show>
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
        <div class={artifactReaderBody} data-testid="artifact-tab-content">
          <Show when={promotionUnavailable()}>{reason => <p>{reason()}</p>}</Show>
          <Show when={notice()}><p role="status">{notice()}</p></Show>
          <Show when={promoted()}>
            {address => <button type="button" class={artifactActionOutline} onClick={() => props.onRevision(address())}>Open saved revision</button>}
          </Show>
          <Show when={props.visible && canSaveRevision() && choosingRevision()
            ? revision()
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
            <Match when={!body() && props.visible}>
              <p role="status">Loading revision…</p>
            </Match>
            <Match when={body()} keyed>
              {loaded => (
                <Show
                  when={view() === 'source'}
                  fallback={(
                    <ArtifactDocument body={loaded} document={document()} workerId={props.workerId} visible={props.visible} dataOnly={view() === 'data'} />
                  )}
                >
                  <pre class={artifactSource}>{artifactSourceText(loaded.bytes)}</pre>
                </Show>
              )}
            </Match>
          </Switch>
        </div>
      </section>
    </SelectionQuotePopover>
  )
}
