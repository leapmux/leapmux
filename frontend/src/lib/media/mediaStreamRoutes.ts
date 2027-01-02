import type { MediaStreamKind } from '../channelSessionProtocol'
import type { MediaPacket } from '~/generated/proto/leapmux/v1/media_pb'
import { fromBinary, toBinary } from '@bufbuild/protobuf'
import { BinaryReader, WireType } from '@bufbuild/protobuf/wire'
import { BrowserEventSchema, BrowserMediaFrameSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { ComputerEventSchema } from '~/generated/proto/leapmux/v1/computer_pb'
import { movableBytes } from '../bytes'
import { isClearedComputerStatus } from '../computerStatus'

// ---------------------------------------------------------------------------
// Media stream routes
//
// Splits one decrypted event of a WatchBrowser or WatchComputer stream between
// its two readers. The media decoder takes the picture and the clear fences. The
// main thread takes the event without the picture. This module knows the events
// of each stream kind, so that the channel session worker needs to know none.
// ---------------------------------------------------------------------------

export interface RoutedMediaPayload {
  /** The event for the main thread: the payload itself, or a copy without the picture. */
  rest: Uint8Array
  /**
   * The encoded MediaPacket for the media decoder, when the event holds a picture.
   * It is a view into the payload. A transfer of its buffer therefore needs no
   * copy, and detaches the payload.
   */
  packetBytes?: Uint8Array<ArrayBuffer>
  /** The first generation that the decoder may still show, when the event clears the frame. */
  clearGeneration?: bigint
}

/** Empty the picture of `packet`. Returns false for a packet that holds none, such as a cursor or audio. */
function stripPicture({ packet }: MediaPacket): boolean {
  switch (packet.case) {
    case 'video':
      packet.value.data = new Uint8Array(0)
      packet.value.codecConfig = new Uint8Array(0)
      return true
    case 'stillPatch':
      packet.value.image = new Uint8Array(0)
      return true
    default:
      return false
  }
}

/**
 * The encoded message at `path` in `message`, as a view. Each step of `path` is
 * the number of a message field, and the caller already decoded that field.
 *
 * The Worker writes each field once. For a repeated field, a decoder would merge
 * the values, and this returns only the first.
 */
function embeddedMessage(message: Uint8Array, path: readonly number[]): Uint8Array {
  let bytes = message
  for (const fieldNumber of path) {
    const reader = new BinaryReader(bytes)
    for (;;) {
      const [number, wireType] = reader.tag()
      if (number === fieldNumber && wireType === WireType.LengthDelimited) {
        bytes = reader.bytes()
        break
      }
      reader.skip(wireType, number)
    }
  }
  return bytes
}

const BROWSER_PACKET_PATH = [BrowserEventSchema.field.frame.number, BrowserMediaFrameSchema.field.packet.number]
const COMPUTER_PACKET_PATH = [ComputerEventSchema.field.media.number]

function routeBrowserEvent(payload: Uint8Array): RoutedMediaPayload {
  const browserEvent = fromBinary(BrowserEventSchema, payload)
  const { event } = browserEvent
  if (event.case !== 'frame' || event.value.packet === undefined || !stripPicture(event.value.packet))
    return { rest: payload }
  return {
    rest: toBinary(BrowserEventSchema, browserEvent),
    packetBytes: movableBytes(embeddedMessage(payload, BROWSER_PACKET_PATH)),
  }
}

function routeComputerEvent(payload: Uint8Array): RoutedMediaPayload {
  const computerEvent = fromBinary(ComputerEventSchema, payload)
  const { event } = computerEvent
  switch (event.case) {
    case 'media':
      if (!stripPicture(event.value))
        return { rest: payload }
      return {
        rest: toBinary(ComputerEventSchema, computerEvent),
        packetBytes: movableBytes(embeddedMessage(payload, COMPUTER_PACKET_PATH)),
      }
    case 'clearFrame':
      return { rest: payload, clearGeneration: event.value.sessionGeneration }
    case 'state':
      return isClearedComputerStatus(event.value.status)
        ? { rest: payload, clearGeneration: event.value.sessionGeneration }
        : { rest: payload }
    default:
      return { rest: payload }
  }
}

const ROUTES: Record<MediaStreamKind, (payload: Uint8Array) => RoutedMediaPayload> = {
  browser: routeBrowserEvent,
  computer: routeComputerEvent,
}

/**
 * Split one event of a stream of `kind`. A payload that does not decode goes to
 * the main thread unchanged, whose own decode fails the stream.
 */
export function routeMediaPayload(kind: MediaStreamKind, payload: Uint8Array): RoutedMediaPayload {
  try {
    return ROUTES[kind](payload)
  }
  catch {
    return { rest: payload }
  }
}
