import type { ArtifactBody } from './artifactData'
import type { SelectionDestination } from '~/components/common/selectionDestination'
import type { ArtifactAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import type { ArtifactViewMode } from '~/stores/tab.types'
import { createEffect, createMemo, createSignal, Match, onCleanup, Show, Switch } from 'solid-js'
import { DropdownMenu } from '~/components/common/DropdownMenu'
import { PillGroup } from '~/components/common/PillGroup'
import { SelectionQuotePopover } from '~/components/common/SelectionQuotePopover'
import { ArtifactKind, ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { useIsMobileLayout } from '~/hooks/useIsMobileLayout'
import { copyTextToClipboard } from '~/lib/clipboard'
import { saveBytesFile } from '~/lib/fileDownload'
import { hubOrigin } from '~/lib/hubSite'
import { artifactViewAddress, readArtifactBody } from './artifactData'
import { ArtifactDocument, artifactDocumentHasData, artifactSourceText, readArtifactDocument } from './ArtifactDocument'
import { artifactDownloadName } from './artifactExport'
import { artifactLinkHash } from './artifactLinks'
import { resolveArtifactQuoteContext } from './artifactQuoteContext'
import { ArtifactRevisionPicker } from './ArtifactRevisionPicker'
import { artifactReader, artifactScroll, artifactStack, artifactTitle, artifactToolbar, artifactToolbarAction } from './artifacts.css'
import { ArtifactVersionMenu } from './ArtifactVersionMenu'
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
  const quoteDestination = () => {
    const agentId = origin()?.agentId
    return props.visible && agentId
      ? props.selectionDestination?.(agentId)
      : undefined
  }
  const kind = () => revision()?.kind
  const isText = () => kind() !== undefined && kind() !== ArtifactKind.BINARY && kind() !== ArtifactKind.IMAGE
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
      if (loaded.origin?.agentId)
        props.onOriginAgent?.(loaded.origin.agentId)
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

  async function copySource() {
    const loaded = body()
    if (loaded?.representation !== ArtifactRepresentation.SOURCE)
      return
    const copied = await copyTextToClipboard(artifactSourceText(loaded.bytes))
    setNotice(copied ? 'Source copied.' : 'Could not copy the source.')
  }

  async function copyLink() {
    const ref = props.address.ref
    const source = props.address.source?.reference
    if (!ref || source?.case === undefined)
      return
    const hash = artifactLinkHash({
      workspaceId: props.workspaceId,
      workerId: props.workerId,
      artifactId: ref.artifactId,
      revisionId: ref.revisionId,
      sourceKind: source.case === 'messageId'
        ? 'message'
        : 'tab',
      sourceId: source.value,
    })
    const copied = await copyTextToClipboard(new URL(`/${hash}`, hubOrigin()).href)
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
  const canSaveRevision = () => !props.workspaceArchived && Boolean(origin()?.messageId)
  const promotionUnavailable = () => {
    if (!revision() || canSaveRevision())
      return undefined
    return props.workspaceArchived
      ? 'Unarchive this workspace to save revisions.'
      : 'Saving a revision requires the source message.'
  }
  const renderReaderActions = (inMenu: boolean) => {
    const role = inMenu ? 'menuitem' : undefined
    const actionClass = inMenu ? undefined : artifactToolbarAction
    return (
      <>
        <Show when={canSaveRevision()}>
          <button
            ref={(element) => {
              if (!inMenu)
                pickerTrigger = element
            }}
            type="button"
            role={role}
            class={actionClass}
            onClick={() => setChoosingRevision(true)}
          >
            Save as revision
          </button>
        </Show>
        <button
          type="button"
          role={role}
          class={inMenu
            ? undefined
            : `outline ${artifactToolbarAction}`}
          onClick={() => void copyLink().catch(() => setNotice('Could not copy the revision link.'))}
        >
          Copy revision link
        </button>
        <Show when={props.closeOriginalViewer}>
          <button type="button" role={role} class={actionClass} disabled={closingOriginal()} onClick={() => void closeOriginalViewer()}>
            Close original viewer
          </button>
        </Show>
        <button type="button" role={role} class={actionClass} disabled={!revision() || saving()} onClick={() => void download()}>
          {downloadLabel()}
        </button>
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
        class={artifactStack}
        aria-label={title()}
        data-artifact-id={revision()?.ref?.artifactId}
        data-artifact-revision={props.address.ref?.revisionId}
        data-artifact-title={title()}
        data-artifact-ordinal={revision()?.ordinal.toString()}
      >
        <div class={artifactToolbar}>
          <h2 class={artifactTitle}>{title()}</h2>
          <Show when={revision()}>
            {metadata => <ArtifactVersionMenu workerId={props.workerId} address={props.address} current={metadata().ordinal} visible={props.visible} open={props.onRevision} />}
          </Show>
        </div>
        <div class={artifactToolbar}>
          <Show when={isText()}>
            <PillGroup label="Artifact view" options={viewOptions()} selectedKey={view()} onSelect={setView} small />
          </Show>
          <Show when={origin()?.agentId}>
            <button type="button" class={`outline ${artifactToolbarAction}`} onClick={() => void backToMessage()}>Back to message</button>
          </Show>
          <Show when={compact()} fallback={renderReaderActions(false)}>
            <DropdownMenu trigger={trigger => (
              <button
                {...trigger}
                ref={(element) => {
                  trigger.ref(element)
                  moreTrigger = element
                }}
                type="button"
                class={`outline ${artifactToolbarAction}`}
                aria-label="More artifact actions"
              >
                More
              </button>
            )}
            >
              {renderReaderActions(true)}
            </DropdownMenu>
          </Show>
        </div>
        <Show when={view() === 'source' && body()?.representation === ArtifactRepresentation.SOURCE}>
          <div class={artifactToolbar}>
            <button type="button" class="outline" onClick={() => void copySource().catch(() => setNotice('Could not copy the source.'))}>Copy source</button>
          </div>
        </Show>
        <Show when={promotionUnavailable()}>{reason => <p>{reason()}</p>}</Show>
        <Show when={notice()}><p role="status">{notice()}</p></Show>
        <Show when={promoted()}>
          {address => <button type="button" onClick={() => props.onRevision(address())}>Open saved revision</button>}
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
            <button type="button" onClick={retry}>Retry</button>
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
                <pre class={artifactScroll}>{artifactSourceText(loaded.bytes)}</pre>
              </Show>
            )}
          </Match>
        </Switch>
      </section>
    </SelectionQuotePopover>
  )
}
