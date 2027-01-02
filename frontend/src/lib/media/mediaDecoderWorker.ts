import type { MediaDecoderCommand } from './mediaDecoderEndpoint'
import { createMediaDecoderEndpoint } from './mediaDecoderEndpoint'

// ---------------------------------------------------------------------------
// Media decoder worker
//
// Decodes inbound video frames (WebCodecs VideoDecoder + JPEG/still-patch
// ImageBitmap) and composites them onto a transferred OffscreenCanvas off the
// main thread.
// ---------------------------------------------------------------------------

const endpoint = createMediaDecoderEndpoint({
  post: (event, transfer) => globalThis.postMessage(event, { transfer: transfer ?? [] }),
  closeSelf: () => globalThis.close(),
})

globalThis.onmessage = (event: MessageEvent<MediaDecoderCommand>) => {
  endpoint.handleCommand(event.data)
}
