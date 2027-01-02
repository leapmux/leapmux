/** Entries that wait for their other half. Both halves arrive within a few frames. */
const MAX_WAITING_FRAMES = 32

export interface DrawnFrames<T> {
  /**
   * The metadata of frame `seq` arrived. Returns it when the decoder already drew
   * the frame. `isImage` states that the frame depends on no other frame, as a JPEG.
   */
  received: (seq: bigint, metadata: T, isImage: boolean) => T | undefined
  /** The decoder drew frame `seq`. Returns its metadata when it already arrived. */
  drawn: (seq: bigint) => T | undefined
  /** The decoder took or dropped every frame up to `seq`. */
  consumed: (seq: bigint) => void
  /**
   * The number of the newest frame when it will never be on the canvas, because the
   * decoder could not decode it. The canvas then shows an older picture, and nothing
   * replaces it while the desktop does not change.
   */
  newestLostImage: () => bigint | undefined
  /** Forget everything. A new stream counts its frames from the start. */
  reset: () => void
}

/**
 * Finds the metadata of the frame that is on the canvas.
 *
 * The page receives the metadata of a frame from the stream, and the report that
 * the frame is drawn from the decoder worker. The two come through different ports,
 * so either can be first. A point that the user presses belongs to the drawn frame,
 * and not to the one whose metadata arrived last.
 */
export function createDrawnFrames<T>(): DrawnFrames<T> {
  const waitingMetadata = new Map<bigint, T>()
  const waitingReports = new Set<bigint>()
  let newestFrame: { seq: bigint, isImage: boolean } | undefined
  let drawnSeq = -1n
  let consumedSeq = -1n

  const limit = (entries: Map<bigint, T> | Set<bigint>) => {
    for (const oldest of entries.keys()) {
      if (entries.size <= MAX_WAITING_FRAMES)
        return
      entries.delete(oldest)
    }
  }

  return {
    received(seq, metadata, isImage) {
      if (newestFrame === undefined || seq > newestFrame.seq)
        newestFrame = { seq, isImage }
      if (waitingReports.delete(seq))
        return metadata
      if (seq > drawnSeq) {
        waitingMetadata.set(seq, metadata)
        limit(waitingMetadata)
      }
      return undefined
    },
    drawn(seq) {
      if (seq <= drawnSeq)
        return undefined
      drawnSeq = seq
      const metadata = waitingMetadata.get(seq)
      if (metadata === undefined) {
        waitingReports.add(seq)
        limit(waitingReports)
      }
      // The decoder draws in order, so it skipped each older frame.
      for (const older of waitingMetadata.keys()) {
        if (older <= seq)
          waitingMetadata.delete(older)
      }
      return metadata
    },
    consumed(seq) {
      if (seq > consumedSeq)
        consumedSeq = seq
    },
    // The decoder reports a drawn image before it reports that it took the image. A
    // video decoder can take a frame long before it draws it, so its silence proves
    // nothing. It reports its own failures.
    newestLostImage: () => newestFrame !== undefined && newestFrame.isImage
      && newestFrame.seq <= consumedSeq && newestFrame.seq > drawnSeq
      ? newestFrame.seq
      : undefined,
    reset() {
      waitingMetadata.clear()
      waitingReports.clear()
      newestFrame = undefined
      drawnSeq = -1n
      consumedSeq = -1n
    },
  }
}
