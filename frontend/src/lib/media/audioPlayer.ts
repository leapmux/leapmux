import type { MediaAudioPacket } from '~/generated/proto/leapmux/v1/media_pb'
import { AudioCodec } from '~/generated/proto/leapmux/v1/media_pb'
import { formatErrorMessage } from '../errors'
import { createLogger } from '../logger'

// ---------------------------------------------------------------------------
// MediaAudioPlayer
//
// Web Audio + WebCodecs AudioDecoder (`opus`) jitter-buffered audio player.
// Muted by default until explicitly unmuted from the toolbar, respecting
// autoplay policies and preventing unexpected audio output. Immediately flushes
// all queued/scheduled audio on `clearFrame` or `session_generation` changes.
// ---------------------------------------------------------------------------

const log = createLogger('mediaAudio')

const TARGET_JITTER_BUFFER_SEC = 0.04
const MAX_PLAYOUT_LEAD_SEC = 0.2

export interface AudioPlayerRuntime {
  AudioContext?: new () => AudioContext
  AudioDecoder?: typeof AudioDecoder
  EncodedAudioChunk?: typeof EncodedAudioChunk
}

export interface MediaAudioPlayerOptions {
  runtime?: AudioPlayerRuntime
  onError?: (message: string) => void
}

function defaultAudioRuntime(): AudioPlayerRuntime {
  return {
    ...(typeof globalThis.AudioContext === 'function' ? { AudioContext: globalThis.AudioContext } : {}),
    ...(typeof globalThis.AudioDecoder === 'function' ? { AudioDecoder: globalThis.AudioDecoder } : {}),
    ...(typeof globalThis.EncodedAudioChunk === 'function' ? { EncodedAudioChunk: globalThis.EncodedAudioChunk } : {}),
  }
}

export class MediaAudioPlayer {
  private readonly runtime: AudioPlayerRuntime
  private readonly onError: ((message: string) => void) | undefined

  private muted = true
  private disposed = false
  /** The oldest generation that may play: the newest one that a packet or a clear stated. */
  private minGeneration = 0n
  private clearToken = 0

  private audioCtx: AudioContext | null = null
  private gainNode: GainNode | null = null
  private decoder: AudioDecoder | null = null
  private configuredSampleRate = 0
  private configuredChannels = 0
  private nextPlayoutTime = 0
  private scheduledSources = new Set<AudioBufferSourceNode>()

  constructor(options: MediaAudioPlayerOptions = {}) {
    this.runtime = options.runtime ?? defaultAudioRuntime()
    this.onError = options.onError
  }

  /** Toggle mute state. Audio stays muted by default until unmuted from the toolbar. */
  setMuted(muted: boolean): void {
    if (this.disposed || this.muted === muted)
      return
    this.muted = muted
    if (muted) {
      this.flush()
      if (this.gainNode)
        this.gainNode.gain.value = 0
      // A context that runs keeps the audio device open, also without a source.
      void this.audioCtx?.suspend().catch((err: unknown) => {
        log.warn('suspending AudioContext failed', { error: formatErrorMessage(err) })
      })
      return
    }
    // In each state: a context that did not complete its suspension still
    // reports `running`.
    void this.ensureAudioContext()?.resume().catch((err: unknown) => {
      log.warn('resuming AudioContext failed', { error: formatErrorMessage(err) })
    })
    if (this.gainNode)
      this.gainNode.gain.value = 1
  }

  /** Handle an inbound MediaAudioPacket. Drops packets while muted or stale. */
  pushPacket(packet: MediaAudioPacket): void {
    if (this.disposed || this.muted)
      return
    if (packet.codec !== AudioCodec.OPUS || packet.data.byteLength === 0)
      return
    if (packet.sessionGeneration < this.minGeneration)
      return
    if (packet.sessionGeneration > this.minGeneration) {
      this.flush()
      this.minGeneration = packet.sessionGeneration
    }

    const sampleRate = packet.sampleRate > 0 ? packet.sampleRate : 48_000
    const channels = packet.channels > 0 ? packet.channels : 2
    const ChunkCtor = this.runtime.EncodedAudioChunk
    if (!ChunkCtor)
      return

    try {
      const decoder = this.ensureDecoder(sampleRate, channels)
      if (!decoder)
        return
      decoder.decode(new ChunkCtor({
        type: 'key',
        timestamp: Number(packet.ptsUs),
        ...(packet.durationUs > 0 ? { duration: packet.durationUs } : {}),
        data: packet.data,
      }))
    }
    catch (err) {
      this.resetDecoder()
      this.onError?.(`audio decode failed: ${formatErrorMessage(err)}`)
    }
  }

  /** Immediately stop all scheduled audio and advance `minGeneration` if provided. */
  clearFrame(minGeneration?: bigint): void {
    if (minGeneration !== undefined && minGeneration > this.minGeneration)
      this.minGeneration = minGeneration
    this.flush()
  }

  /**
   * Stop all scheduled audio, and accept each generation of the next stream. A
   * generation is comparable only within one stream, because a Worker that
   * starts again counts from 1. Call this only after the last packet of the
   * stream, because the player cannot reject one that arrives later.
   */
  endStream(): void {
    this.minGeneration = 0n
    this.flush()
  }

  /** Stop all queued audio and reset the decoder without closing AudioContext. */
  flush(): void {
    this.clearToken++
    this.nextPlayoutTime = 0
    for (const source of [...this.scheduledSources]) {
      this.scheduledSources.delete(source)
      try {
        source.stop()
      }
      catch {
        // Ignore already-stopped nodes.
      }
      try {
        source.disconnect()
      }
      catch {
        // Ignore already-disconnected nodes.
      }
    }
    this.resetDecoder()
  }

  /** Dispose all audio resources. */
  dispose(): void {
    if (this.disposed)
      return
    this.disposed = true
    this.flush()
    if (this.audioCtx !== null) {
      const ctx = this.audioCtx
      this.audioCtx = null
      this.gainNode = null
      void ctx.close().catch(() => {})
    }
  }

  private ensureAudioContext(): AudioContext | null {
    if (this.audioCtx !== null)
      return this.audioCtx
    const Ctor = this.runtime.AudioContext
    if (!Ctor)
      return null
    const ctx = new Ctor()
    const gain = ctx.createGain()
    gain.gain.value = this.muted ? 0 : 1
    gain.connect(ctx.destination)
    this.audioCtx = ctx
    this.gainNode = gain
    return ctx
  }

  private resetDecoder(): void {
    if (this.decoder !== null) {
      try {
        if (this.decoder.state !== 'closed')
          this.decoder.close()
      }
      catch {
        // Best-effort cleanup.
      }
      this.decoder = null
    }
    this.configuredSampleRate = 0
    this.configuredChannels = 0
  }

  private ensureDecoder(sampleRate: number, channels: number): AudioDecoder | null {
    const Ctor = this.runtime.AudioDecoder
    if (!Ctor)
      return null
    if (
      this.decoder !== null
      && this.decoder.state === 'configured'
      && this.configuredSampleRate === sampleRate
      && this.configuredChannels === channels
    ) {
      return this.decoder
    }

    this.resetDecoder()
    const tokenAtCreate = this.clearToken
    let created: AudioDecoder | null = null
    created = new Ctor({
      output: (audioData: AudioData) => {
        try {
          if (this.disposed || this.muted || tokenAtCreate !== this.clearToken || this.decoder !== created)
            return
          this.scheduleAudioData(audioData)
        }
        finally {
          audioData.close()
        }
      },
      error: (err: DOMException) => {
        if (this.disposed || this.decoder !== created)
          return
        this.resetDecoder()
        this.onError?.(`audio decoder error: ${formatErrorMessage(err)}`)
      },
    })

    try {
      created.configure({
        codec: 'opus',
        sampleRate,
        numberOfChannels: channels,
      })
    }
    catch (err) {
      try {
        if (created.state !== 'closed')
          created.close()
      }
      catch {
        // Best-effort cleanup of half-initialized decoder.
      }
      throw err
    }
    this.decoder = created
    this.configuredSampleRate = sampleRate
    this.configuredChannels = channels
    return created
  }

  private scheduleAudioData(audioData: AudioData): void {
    const ctx = this.ensureAudioContext()
    if (!ctx || !this.gainNode)
      return
    // Never schedule buffers unless the context runs: currentTime does not
    // advance in another state, which would otherwise stack unbounded
    // overlapping sources at the same playout timestamp. iOS puts a context in
    // the state `interrupted`, as for a phone call, and only a resume ends it.
    if (ctx.state !== 'running') {
      if (ctx.state !== 'closed')
        void ctx.resume().catch(() => {})
      return
    }
    const frames = audioData.numberOfFrames
    const channels = Math.max(1, audioData.numberOfChannels)
    const sampleRate = audioData.sampleRate > 0 ? audioData.sampleRate : 48_000
    if (frames <= 0)
      return

    const now = ctx.currentTime
    // If playout backlog already exceeds MAX_PLAYOUT_LEAD_SEC, drop this excess
    // frame instead of resetting nextPlayoutTime backward over still-pending audio.
    if (this.nextPlayoutTime > now + MAX_PLAYOUT_LEAD_SEC)
      return
    if (this.nextPlayoutTime < now)
      this.nextPlayoutTime = now + TARGET_JITTER_BUFFER_SEC

    const buffer = ctx.createBuffer(channels, frames, sampleRate)
    for (let ch = 0; ch < channels; ch++)
      audioData.copyTo(buffer.getChannelData(ch), { planeIndex: ch, format: 'f32-planar' })

    const source = ctx.createBufferSource()
    source.buffer = buffer
    source.connect(this.gainNode)
    source.onended = () => {
      this.scheduledSources.delete(source)
    }
    this.scheduledSources.add(source)
    source.start(this.nextPlayoutTime)
    this.nextPlayoutTime += buffer.duration
  }
}
