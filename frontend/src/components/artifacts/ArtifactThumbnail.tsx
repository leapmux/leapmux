import type { JSX } from 'solid-js'
import type { ArtifactBody } from './artifactData'
import type { ArtifactAddress, ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { createEffect, createMemo, createSignal, onCleanup, Show } from 'solid-js'
import { Icon } from '~/components/common/Icon'
import { createRevealed } from '~/hooks/createRevealed'
import { inlineFlex } from '~/styles/shared.css'
import { peekCachedArtifactThumbnail, readArtifactThumbnail, sameArtifactAddress } from './artifactData'
import { artifactKindIcon } from './artifactKind'
import { blobBytes, useManagedImageUrl } from './artifactRasterUrl'
import { artifactThumbnailImage } from './artifacts.css'

/**
 * The thumbnail of one image or one SVG.
 *
 * It loads when it comes near the viewport. Until then, and when the Worker has no
 * thumbnail, it shows the icon of the kind. An SVG draws through `<img>`, where the
 * browser runs none of its scripts.
 *
 * The image is decoration: the control or the card around it states the name.
 */
export function ArtifactThumbnail(props: {
  workerId: string
  address: ArtifactAddress
  kind: ArtifactKind
}): JSX.Element {
  const { revealed, observe } = createRevealed({ waitForViewport: true })
  const [body, setBody] = createSignal<ArtifactBody>()
  const request = createMemo(() => revealed()
    ? { workerId: props.workerId, address: props.address }
    : undefined, undefined, {
    equals: (a, b) => a?.workerId === b?.workerId && sameArtifactAddress(a?.address, b?.address),
  })

  createEffect(() => {
    const read = request()
    setBody(undefined)
    if (!read)
      return
    const cached = peekCachedArtifactThumbnail(read.workerId, read.address)
    if (cached !== undefined) {
      setBody(cached)
      return
    }
    const controller = new AbortController()
    onCleanup(() => controller.abort())
    readArtifactThumbnail(read.workerId, read.address, controller.signal).then(
      (loaded) => {
        if (!controller.signal.aborted)
          setBody(loaded)
      },
      // The icon stays. A broken thumbnail needs no message, because the artifact itself still opens.
      () => {},
    )
  })

  const image = useManagedImageUrl(() => {
    const loaded = body()
    return loaded && {
      blob: new Blob([blobBytes(loaded.bytes)], { type: loaded.contentMediaType ?? loaded.revision.mediaType }),
      posterOnly: false,
    }
  })

  return (
    <Show
      when={!image.failed() && image.url()}
      fallback={(
        <span ref={observe} class={inlineFlex} aria-hidden="true">
          <Icon icon={artifactKindIcon(props.kind)} size="md" />
        </span>
      )}
    >
      {url => (
        <img
          class={artifactThumbnailImage}
          src={url()}
          alt=""
          draggable={false}
          onError={() => image.setFailed(true)}
        />
      )}
    </Show>
  )
}
