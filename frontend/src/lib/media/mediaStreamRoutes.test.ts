import type { MessageInitShape } from '@bufbuild/protobuf'
import { create, fromBinary, toBinary } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { BrowserEventSchema } from '~/generated/proto/leapmux/v1/browser_pb'
import { ComputerEventSchema, ComputerSessionStatus } from '~/generated/proto/leapmux/v1/computer_pb'
import { MediaCodec, MediaPacketSchema } from '~/generated/proto/leapmux/v1/media_pb'
import { routeMediaPayload } from './mediaStreamRoutes'

type PacketInit = MessageInitShape<typeof MediaPacketSchema>

const PICTURE = new Uint8Array(300).map((_, index) => index)
const CONFIG = new Uint8Array([9, 8, 7])

const video = { case: 'video', value: { seq: 4n, codec: MediaCodec.H264, encodedWidth: 800, sessionGeneration: 6n, data: PICTURE, codecConfig: CONFIG } } as const
const still = { case: 'stillPatch', value: { seq: 5n, x: 10, width: 20, sessionGeneration: 6n, image: PICTURE } } as const

/** The event of each stream kind that carries `packet`, as the Worker encodes it. */
const events = {
  browser: (packet: PacketInit) => toBinary(BrowserEventSchema, create(BrowserEventSchema, {
    event: { case: 'frame', value: { pageId: 'page-1', packet, deviceWidth: 640 } },
  })),
  computer: (packet: PacketInit) => toBinary(ComputerEventSchema, create(ComputerEventSchema, {
    event: { case: 'media', value: packet },
  })),
}

/** The packet of an event for the main thread. */
function packetOf(kind: keyof typeof events, rest: Uint8Array) {
  if (kind === 'browser') {
    const { event } = fromBinary(BrowserEventSchema, rest)
    return event.case === 'frame' ? event.value.packet?.packet : undefined
  }
  const { event } = fromBinary(ComputerEventSchema, rest)
  return event.case === 'media' ? event.value.packet : undefined
}

function computerEvent(init: MessageInitShape<typeof ComputerEventSchema>): Uint8Array {
  return toBinary(ComputerEventSchema, create(ComputerEventSchema, init))
}

describe.each(['browser', 'computer'] as const)('routeMediaPayload for a %s stream', (kind) => {
  it.each([video, still])('gives the complete $case packet to the decoder, and its metadata to the main thread', (packet) => {
    const { rest, packetBytes, clearGeneration } = routeMediaPayload(kind, events[kind]({ packet }))

    expect(fromBinary(MediaPacketSchema, packetBytes!)).toEqual(create(MediaPacketSchema, { packet }))
    const empty = new Uint8Array(0)
    expect(packetOf(kind, rest)).toMatchObject(packet.case === 'video'
      ? { case: 'video', value: { ...packet.value, data: empty, codecConfig: empty } }
      : { case: 'stillPatch', value: { ...packet.value, image: empty } })
    expect(clearGeneration).toBeUndefined()
  })

  it('takes the packet out of the decrypted buffer without a copy, also when the payload is a view into it', () => {
    const encoded = events[kind]({ packet: video })
    const envelope = new Uint8Array(encoded.byteLength + 7)
    envelope.set(encoded, 5)
    const payload = envelope.subarray(5, 5 + encoded.byteLength)

    const { rest, packetBytes } = routeMediaPayload(kind, payload)

    expect(packetBytes!.buffer).toBe(envelope.buffer)
    expect(rest.buffer).not.toBe(envelope.buffer)
    // The decoder port transfers the buffer. The main thread's part stays readable.
    structuredClone(packetBytes, { transfer: [envelope.buffer] })
    expect(envelope.byteLength).toBe(0)
    expect(packetOf(kind, rest)).toMatchObject({ case: 'video', value: { seq: 4n } })
  })

  it.each([
    { name: 'a cursor', packet: { packet: { case: 'cursor', value: { x: 3, y: 4 } } } },
    { name: 'audio', packet: { packet: { case: 'audio', value: { seq: 1n, data: PICTURE } } } },
    { name: 'an empty packet', packet: {} },
  ] satisfies { name: string, packet: PacketInit }[])('leaves $name to the main thread', ({ packet }) => {
    const payload = events[kind](packet)
    expect(routeMediaPayload(kind, payload)).toEqual({ rest: payload })
  })

  it('leaves a payload that does not decode to the main thread', () => {
    const payload = events[kind]({ packet: video }).subarray(0, 20)
    const routed = routeMediaPayload(kind, payload)
    expect(routed.rest).toBe(payload)
    expect(routed.packetBytes).toBeUndefined()
  })
})

describe('routeMediaPayload for the events without a picture', () => {
  it('leaves a Browser state and a Browser frame without a packet to the main thread', () => {
    const inits: MessageInitShape<typeof BrowserEventSchema>[] = [
      { event: { case: 'state', value: {} } },
      { event: { case: 'frame', value: { pageId: 'page-1' } } },
    ]
    for (const init of inits) {
      const payload = toBinary(BrowserEventSchema, create(BrowserEventSchema, init))
      expect(routeMediaPayload('browser', payload)).toEqual({ rest: payload })
    }
  })

  it('clears the decoder up to the generation of a Computer clear event', () => {
    const payload = computerEvent({ event: { case: 'clearFrame', value: { sessionGeneration: 8n, message: 'locked' } } })
    expect(routeMediaPayload('computer', payload)).toEqual({ rest: payload, clearGeneration: 8n })
  })

  it.each([
    ComputerSessionStatus.AWAITING_HANDBACK,
    ComputerSessionStatus.OFFLINE,
  ])('clears the decoder for the Computer status %s', (status) => {
    const payload = computerEvent({ event: { case: 'state', value: { status, sessionGeneration: 3n } } })
    expect(routeMediaPayload('computer', payload)).toEqual({ rest: payload, clearGeneration: 3n })
  })

  it('keeps the frame for an active Computer state', () => {
    const payload = computerEvent({ event: { case: 'state', value: { status: ComputerSessionStatus.ACTIVE, sessionGeneration: 3n } } })
    expect(routeMediaPayload('computer', payload)).toEqual({ rest: payload })
  })
})
