import { expect, vi } from 'vitest'

/** The file reads that {@link holdFileReads} holds, in the order in which they started. */
export interface HeldFileReads {
  /** How many reads started. */
  count: () => number
  /** Resolves when `count` reads started. */
  waitForCount: (count: number) => Promise<void>
  /** Ends the read `index` with one byte. */
  finish: (index: number) => void
  /** Ends the read `index` with an error, as an unreadable file does. */
  fail: (index: number) => void
}

/**
 * Holds every `FileReader` read until the test ends it, so that a test can act while a
 * file is still being read. `vi.restoreAllMocks()` restores the real reader.
 */
export function holdFileReads(): HeldFileReads {
  const reads: FileReader[] = []
  const waiters: { count: number, resolve: () => void }[] = []
  vi.spyOn(FileReader.prototype, 'readAsArrayBuffer').mockImplementation(function (this: FileReader) {
    reads.push(this)
    for (const waiter of waiters) {
      if (reads.length >= waiter.count)
        waiter.resolve()
    }
  })
  return {
    count: () => reads.length,
    waitForCount: count => reads.length >= count
      ? Promise.resolve()
      : new Promise<void>(resolve => waiters.push({ count, resolve })),
    finish(index) {
      const reader = reads[index]
      expect(reader).toBeDefined()
      Object.defineProperty(reader!, 'result', { configurable: true, value: new Uint8Array([1]).buffer })
      reader!.onload?.(new ProgressEvent('load') as ProgressEvent<FileReader>)
    },
    fail(index) {
      const reader = reads[index]
      expect(reader).toBeDefined()
      Object.defineProperty(reader!, 'error', {
        configurable: true,
        value: new DOMException('The file is unavailable.', 'NotReadableError'),
      })
      reader!.onerror?.(new ProgressEvent('error') as ProgressEvent<FileReader>)
    },
  }
}
