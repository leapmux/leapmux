import type { JSX } from 'solid-js'
import type { InspectedArtifactRaster } from '~/components/artifacts/artifactRasterSource'
import { createEffect, createSignal, Show, useContext } from 'solid-js'
import { ArtifactRaster } from '~/components/artifacts/ArtifactRaster'
import { PanZoomImage } from '~/components/common/PanZoomImage'
import { createStableContext } from '~/lib/createStableContext'
import { ExpandedViewer, OpenInTabButton } from './ExpandedViewer'

interface ExpandedImage {
  /** The displayed data or blob URL, or the animation with its playback metadata. */
  source: string | InspectedArtifactRaster
  alt: string
  original?: Blob | undefined
  fileName?: string | undefined
  openInTab?: (() => void) | undefined
}

const ChatImageExpansionContext = createStableContext<(image: ExpandedImage) => void>('chat/imageExpansion')

export function useChatImageExpansion() {
  return useContext(ChatImageExpansionContext)
}

/** Keep the viewer alive when streaming or scrolling replaces the row that opened it. */
export function ChatImageExpansion(props: { active: boolean, children: JSX.Element }) {
  const [image, setImage] = createSignal<ExpandedImage>()
  const close = () => setImage(undefined)
  createEffect(() => {
    if (!props.active)
      close()
  })

  return (
    <ChatImageExpansionContext.Provider value={setImage}>
      {props.children}
      <Show when={image()} keyed>
        {(current) => {
          const open = current.openInTab
          const actions = open && <OpenInTabButton close={close} open={open} />
          return (
            <ExpandedViewer title="Image" onClose={close} testId="image-expand-dialog">
              {typeof current.source === 'string'
                ? <PanZoomImage src={current.source} original={current.original} fileName={current.fileName} name={current.alt} extraActions={actions} />
                : <ArtifactRaster source={current.source} title={current.alt} visible fileName={current.fileName} extraActions={actions} />}
            </ExpandedViewer>
          )
        }}
      </Show>
    </ChatImageExpansionContext.Provider>
  )
}
