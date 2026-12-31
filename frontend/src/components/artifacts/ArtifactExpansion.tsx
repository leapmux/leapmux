import type { ArtifactAddress, ArtifactGroupAddress } from '~/generated/proto/leapmux/v1/artifact_pb'
import Download from 'lucide-solid/icons/download'
import RefreshCw from 'lucide-solid/icons/refresh-cw'
import { createMemo, createSignal, Match, Show, Switch, untrack } from 'solid-js'
import { CarouselNavigation } from '~/components/chat/CarouselNavigation'
import { ExpandedViewer, OpenInTabButton } from '~/components/chat/ExpandedViewer'
import { MarkdownLocalLinkProvider, useMarkdownLocalLinks, withMarkdownLocalLinkBeforeActivate } from '~/components/chat/markdownLocalLinks'
import { useCarouselGestures } from '~/components/chat/useCarouselGestures'
import { IconButton, IconButtonState } from '~/components/common/IconButton'
import { createViewerActions } from '~/components/common/viewerActions'
import { ArtifactRepresentation } from '~/generated/proto/leapmux/v1/artifact_pb'
import { artifactViewAddress } from './artifactData'
import { ArtifactDocument, readArtifactDocument } from './ArtifactDocument'
import { artifactGroupLeaves, groupEntryName } from './artifactGroupData'
import { createArtifactGroupTreeState, leafArtifactId } from './artifactGroupTreeState'
import { artifactActionOutline, artifactReaderBody } from './artifacts.css'
import { createArtifactStepping, handleArtifactStepKey } from './ArtifactStepping'
import { createArtifactDownload } from './createArtifactDownload'
import { useArtifactBody } from './useArtifactBody'

export interface ExpandedArtifact {
  address: ArtifactAddress
  relativePath: string
}

/** Show the clicked version immediately. Only navigation waits for the group tree. */
export function ArtifactExpansion(props: {
  workerId: string
  group: ArtifactGroupAddress
  initial: ExpandedArtifact
  openInTab?: ((item: ExpandedArtifact) => void) | undefined
  onClose: () => void
}) {
  const workerId = () => props.workerId
  const [current, setCurrent] = createSignal(untrack(() => props.initial))
  const address = () => current().address
  const group = createArtifactGroupTreeState({ workerId, address: () => props.group, active: () => true, shows: () => true })
  const leaves = createMemo(() => artifactGroupLeaves(group.tree()?.nodes ?? []))
  let navigation: HTMLDivElement | undefined
  let pane!: HTMLDivElement
  const stepping = createArtifactStepping(leaves, () => address().ref?.artifactId, (leaf) => {
    const target = artifactViewAddress(leaf.entry.value.latest)
    if (!target)
      return
    // The card can refer to an older revision than the latest one in the tree.
    setCurrent(leafArtifactId(leaf) === props.initial.address.ref?.artifactId
      ? props.initial
      : { address: target, relativePath: leaf.relativePath })
    pane.scrollTop = 0
    if (document.activeElement === document.body)
      pane.focus({ preventScroll: true })
  })
  const canStep = createMemo(() => (stepping()?.total ?? 0) > 1)
  useCarouselGestures(() => pane, canStep, (by) => {
    const place = stepping()
    if (place)
      place.onSelect(place.index + by)
  })
  const { body, error, retry } = useArtifactBody(address, workerId, () => ArtifactRepresentation.PREVIEW, undefined, { cache: true })
  const { download, downloading, downloadFailed } = createArtifactDownload(workerId, address, body)
  const links = withMarkdownLocalLinkBeforeActivate(useMarkdownLocalLinks(), untrack(() => props.onClose))
  const actions = createViewerActions()

  return (
    <ExpandedViewer
      title={groupEntryName(current().relativePath)}
      onClose={props.onClose}
      initialFocus={() => navigation ?? pane}
      onKeyDown={event => handleArtifactStepKey(event, stepping(), true)}
      testId="artifact-expand-dialog"
    >
      <CarouselNavigation
        noun="Item"
        count={stepping()?.total ?? 0}
        activeIndex={stepping()?.index ?? 0}
        onSelect={index => stepping()?.onSelect(index)}
        searchTexts={leaves().map(leaf => leaf.relativePath)}
        navigationRef={(el) => {
          navigation = el
          // The group tree can arrive after the dialog took focus.
          queueMicrotask(() => {
            if (el.isConnected && document.activeElement === pane)
              el.focus({ preventScroll: true })
          })
        }}
      >
        <Show when={group.failure() === 'failed'}>
          <IconButton icon={RefreshCw} size="lg" title="Retry Loading Group" onClick={() => void group.refresh()} />
        </Show>
        {actions.actions()}
        <Show when={body()}>
          <IconButton
            icon={Download}
            size="lg"
            title="Download Original"
            state={downloading() ? IconButtonState.Loading : IconButtonState.Enabled}
            onClick={() => void download()}
          />
        </Show>
        <Show when={props.openInTab} keyed>
          {open => <OpenInTabButton close={props.onClose} open={() => open(current())} />}
        </Show>
      </CarouselNavigation>
      <div ref={pane} tabindex={-1} class={artifactReaderBody}>
        <Show when={downloadFailed()}><p role="status">The artifact download failed. Try again.</p></Show>
        <Switch fallback={<p role="status">Loading version…</p>}>
          <Match when={error() !== undefined}>
            <p role="status">The saved version is unavailable.</p>
            <button type="button" class={artifactActionOutline} onClick={retry}>Retry</button>
          </Match>
          <Match when={body()} keyed>
            {(loaded) => {
              const document = readArtifactDocument(loaded)
              return (
                <actions.Provider>
                  <MarkdownLocalLinkProvider value={links}>
                    <ArtifactDocument workerId={props.workerId} body={loaded} document={document} visible />
                  </MarkdownLocalLinkProvider>
                </actions.Provider>
              )
            }}
          </Match>
        </Switch>
      </div>
    </ExpandedViewer>
  )
}
