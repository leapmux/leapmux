import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import { AudioCodec, MediaAudioPacketSchema } from '~/generated/proto/leapmux/v1/media_pb'
import { createFakeAudioRuntime } from '~/test-support/mediaMocks'
import { MediaAudioPlayer } from './audioPlayer'

function audioPacket(seq: bigint, sessionGeneration: bigint) {
  return create(MediaAudioPacketSchema, {
    seq,
    ptsUs: seq * 20_000n,
    codec: AudioCodec.OPUS,
    sampleRate: 48_000,
    channels: 2,
    durationUs: 20_000,
    data: new Uint8Array([0xFC, 0x01, 0x02]),
    sessionGeneration,
  })
}

describe('MediaAudioPlayer', () => {
  it('starts muted by default and ignores packets without creating AudioContext until unmuted', () => {
    const harness = createFakeAudioRuntime()
    const player = new MediaAudioPlayer({ runtime: harness.runtime })
    try {
      player.pushPacket(audioPacket(1n, 1n))
      expect(harness.contextCount).toBe(0)
      expect(harness.startedSources).toHaveLength(0)

      player.setMuted(false)
      player.pushPacket(audioPacket(2n, 1n))
      expect(harness.contextCount).toBe(1)
      expect(harness.startedSources).toHaveLength(1)
      harness.assertAllClosed()
    }
    finally {
      player.dispose()
    }
  })

  it('writes each channel of a packet to its own channel of the output', () => {
    const harness = createFakeAudioRuntime()
    const player = new MediaAudioPlayer({ runtime: harness.runtime })
    try {
      player.setMuted(false)
      player.pushPacket(audioPacket(1n, 1n))
      expect(harness.startedSources[0]!.samples.map(plane => [plane.length, plane[0], plane.at(-1)])).toEqual([[960, 0.25, 0.25], [960, 0.5, 0.5]])
    }
    finally {
      player.dispose()
    }
  })

  it('suspends the audio output while muted, and plays again after an unmute', async () => {
    const harness = createFakeAudioRuntime()
    const player = new MediaAudioPlayer({ runtime: harness.runtime })
    try {
      player.setMuted(false)
      player.pushPacket(audioPacket(1n, 1n))
      expect(harness.contextState).toBe('running')
      player.setMuted(true)
      expect(harness.contextState).toBe('suspended')
      expect(harness.startedSources[0]!.stopped).toBe(true)
      player.pushPacket(audioPacket(2n, 1n))
      expect(harness.startedSources).toHaveLength(1)

      player.setMuted(false)
      expect(harness.contextState).toBe('running')
      player.pushPacket(audioPacket(3n, 1n))
      expect(harness.startedSources).toHaveLength(2)
      expect(harness.contextCount).toBe(1)
    }
    finally {
      player.dispose()
    }
  })

  it('resumes after a mute that the browser did not complete before the unmute', () => {
    const harness = createFakeAudioRuntime()
    const player = new MediaAudioPlayer({ runtime: harness.runtime })
    try {
      player.setMuted(false)
      const resumed = harness.resumeCalls
      player.setMuted(true)
      // A browser changes the state only when the suspension is complete.
      harness.setContextState('running')
      player.setMuted(false)
      expect(harness.resumeCalls).toBe(resumed + 1)
    }
    finally {
      player.dispose()
    }
  })

  it.each(['suspended', 'interrupted'] as const)('resumes a context that is %s when audio arrives', (state) => {
    const harness = createFakeAudioRuntime()
    const player = new MediaAudioPlayer({ runtime: harness.runtime })
    try {
      player.setMuted(false)
      const resumed = harness.resumeCalls
      harness.setContextState(state as AudioContextState)
      player.pushPacket(audioPacket(1n, 1n))
      expect(harness.resumeCalls).toBe(resumed + 1)
      expect(harness.startedSources).toHaveLength(0)
    }
    finally {
      player.dispose()
    }
  })

  it('flushes immediately on clearFrame and session_generation change and drops stale generations', () => {
    const harness = createFakeAudioRuntime()
    const player = new MediaAudioPlayer({ runtime: harness.runtime })
    try {
      player.setMuted(false)
      player.pushPacket(audioPacket(1n, 1n))
      expect(harness.startedSources).toHaveLength(1)
      expect(harness.startedSources[0]!.stopped).toBe(false)

      // clearFrame stops active sources and advances minGeneration.
      player.clearFrame(2n)
      expect(harness.startedSources[0]!.stopped).toBe(true)
      expect(harness.closedDecoders).toBe(1)

      // Stale generation 1 packet is ignored.
      player.pushPacket(audioPacket(2n, 1n))
      expect(harness.startedSources).toHaveLength(1)

      // Generation 2 plays cleanly, then generation 3 flushes generation 2 before playing.
      player.pushPacket(audioPacket(3n, 2n))
      expect(harness.startedSources).toHaveLength(2)
      expect(harness.startedSources[1]!.stopped).toBe(false)

      player.pushPacket(audioPacket(4n, 3n))
      expect(harness.startedSources[1]!.stopped).toBe(true)
      expect(harness.startedSources).toHaveLength(3)
      harness.assertAllClosed()
    }
    finally {
      player.dispose()
    }
  })

  it('drops a stale older generation packet (5 followed by 4 without clearFrame) without flushing 5', () => {
    const harness = createFakeAudioRuntime()
    const player = new MediaAudioPlayer({ runtime: harness.runtime })
    try {
      player.setMuted(false)
      player.pushPacket(audioPacket(1n, 5n))
      expect(harness.startedSources).toHaveLength(1)
      expect(harness.startedSources[0]!.stopped).toBe(false)

      // Late generation 4 packet must be dropped cleanly without stopping gen 5 audio.
      player.pushPacket(audioPacket(2n, 4n))
      expect(harness.startedSources).toHaveLength(1)
      expect(harness.startedSources[0]!.stopped).toBe(false)
      harness.assertAllClosed()
    }
    finally {
      player.dispose()
    }
  })

  it('plays the lower generation of a Worker that started again, after the stream ended', () => {
    const harness = createFakeAudioRuntime()
    const player = new MediaAudioPlayer({ runtime: harness.runtime })
    try {
      player.setMuted(false)
      player.clearFrame(12n)
      player.pushPacket(audioPacket(1n, 12n))
      expect(harness.startedSources).toHaveLength(1)

      player.endStream()
      expect(harness.startedSources[0]!.stopped).toBe(true)
      player.pushPacket(audioPacket(1n, 4n))
      expect(harness.startedSources).toHaveLength(2)

      // The new stream still rejects the generation that its own clear ended.
      player.clearFrame(5n)
      player.pushPacket(audioPacket(2n, 4n))
      expect(harness.startedSources).toHaveLength(2)
      harness.assertAllClosed()
    }
    finally {
      player.dispose()
    }
  })

  it('catches AudioDecoder configure errors via onError and ignores stale decoder errors after replacement', () => {
    const harness = createFakeAudioRuntime()
    const errors: string[] = []
    const player = new MediaAudioPlayer({
      runtime: harness.runtime,
      onError: msg => errors.push(msg),
    })
    try {
      player.setMuted(false)
      harness.setConfigureError(new Error('unsupported opus profile'))
      expect(() => player.pushPacket(audioPacket(1n, 1n))).not.toThrow()
      expect(errors).toHaveLength(1)
      expect(errors[0]).toContain('unsupported opus profile')

      // Recover cleanly with a working decoder, then replace it via flush.
      harness.setConfigureError(null)
      player.pushPacket(audioPacket(2n, 1n)) // decoder index 1
      player.flush()
      player.pushPacket(audioPacket(3n, 2n)) // decoder index 2 (active replacement)
      const closedBeforeStaleError = harness.closedDecoders

      // A late error callback from the superseded decoder (index 1) must NOT reset index 2.
      harness.triggerDecoderError(1, new DOMException('stale decoder error'))
      expect(harness.closedDecoders).toBe(closedBeforeStaleError)
      expect(errors).toHaveLength(1)
      harness.assertAllClosed()
    }
    finally {
      player.dispose()
    }
  })

  it('prevents overlapping audio when lead exceeds MAX_PLAYOUT_LEAD_SEC and drops audio while AudioContext is suspended', () => {
    const harness = createFakeAudioRuntime()
    const player = new MediaAudioPlayer({ runtime: harness.runtime })
    try {
      // Suspended AudioContext must not accumulate overlapping scheduled sources.
      harness.setContextState('suspended')
      player.setMuted(false)
      for (let i = 1; i <= 30; i++)
        player.pushPacket(audioPacket(BigInt(i), 1n))
      expect(harness.startedSources).toHaveLength(0)

      // Once running, a burst past MAX_PLAYOUT_LEAD_SEC (200ms) must never schedule overlapping buffers.
      harness.setContextState('running')
      for (let i = 31; i <= 60; i++)
        player.pushPacket(audioPacket(BigInt(i), 1n))
      expect(harness.startedSources.length).toBeGreaterThan(0)
      for (let i = 1; i < harness.startedSources.length; i++) {
        const prev = harness.startedSources[i - 1]!
        const curr = harness.startedSources[i]!
        expect(curr.when).toBeGreaterThanOrEqual(prev.when + prev.duration - 1e-6)
      }
      harness.assertAllClosed()
    }
    finally {
      player.dispose()
    }
  })
})
