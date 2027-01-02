import type { Accessor, JSX } from 'solid-js'
import type { InspectedArtifactRaster } from '~/components/artifacts/artifactRasterSource'
import type { OpeningPinch } from '~/components/common/panZoomController'
import { createEffect, createSignal, Show, useContext } from 'solid-js'
import { ArtifactRaster } from '~/components/artifacts/ArtifactRaster'
import { PanZoomImage } from '~/components/common/PanZoomImage'
import { createStableContext } from '~/lib/createStableContext'
import { ExpandedViewer, OpenInTabButton } from './ExpandedViewer'

export interface ExpandedImage {
  /** The displayed data or blob URL, or the animation with its playback metadata. */
  source: string | InspectedArtifactRaster
  alt: string
  original?: Blob | undefined
  fileName?: string | undefined
  openInTab?: (() => void) | undefined
}

type Expansion = (close: () => void) => JSX.Element
const ChatExpansionContext = createStableContext<(render: Expansion) => void>('chat/expansion')

export function useChatExpansion() {
  return useContext(ChatExpansionContext)
}

export function useChatImageExpansion() {
  const expand = useChatExpansion()
  return expand && ((current: ExpandedImage, pinch?: Accessor<OpeningPinch>) => expand((close) => {
    const open = current.openInTab
    const actions = open && <OpenInTabButton close={close} open={open} />
    return (
      <ExpandedViewer title="Image" onClose={close} testId="image-expand-dialog">
        {typeof current.source === 'string'
          ? <PanZoomImage openingPinch={pinch?.()} src={current.source} original={current.original} fileName={current.fileName} name={current.alt} extraActions={actions} />
          : <ArtifactRaster source={current.source} title={current.alt} visible fileName={current.fileName} extraActions={actions} />}
      </ExpandedViewer>
    )
  }))
}

/** Keep the viewer alive when streaming or scrolling replaces the row that opened it. */
export function ChatExpansion(props: { active: boolean, children: JSX.Element }) {
  const [content, setContent] = createSignal<Expansion>()
  const close = () => setContent(undefined)
  createEffect(() => {
    if (!props.active)
      close()
  })

  return (
    <ChatExpansionContext.Provider value={render => setContent(() => render)}>
      {props.children}
      <Show when={content()} keyed>{render => render(close)}</Show>
    </ChatExpansionContext.Provider>
  )
}
