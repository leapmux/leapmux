import { IDBFactory } from 'fake-indexeddb'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { TEST_USER_ID } from '~/test-support/testAccount'
import { flushStorageWrites, KEY_CHANNEL_RELAY_SEQ, KEY_MEDIA_RELAY_SEQ, KEY_USER_EVENTS_RELAY_SEQ, localStorageGet, localStorageSet, resetBrowserStorageForTests, setStorageAccountForTests } from './browserStorage'
import { readKvRow } from './browserStorageDb'
import { createPersistedSeq, saveRelaySeqFloorsForReload } from './persistedSeq'

// The seeding/clock-regression behavior is pinned through both consumers
// (relayClaim.test.ts and useUserEvents.test.ts drive it via vi.resetModules);
// what only this test pins is the mark/id algebra, key isolation, and the
// cross-process uniqueness the per-process random low bits exist for.

// A deterministic CSPRNG mock: each call to getRandomValues advances a counter
// so two allocator instances constructed in the same test get DISTINCT low
// bits (which is what the uniqueness property turns on). Restored in afterEach.
let cryptoSpy: { mockRestore: () => void } | null = null
let cryptoCounter = 0

function installCryptoMock(): void {
  cryptoCounter = 0
  cryptoSpy = vi.spyOn(globalThis.crypto, 'getRandomValues').mockImplementation((arr: ArrayBufferView<ArrayBuffer>) => {
    // getRandomValues is generic over ArrayBufferView; the production caller
    // passes a Uint16Array, so index its elements (not bytes) to preserve the
    // deterministic per-element counter the uniqueness assertions depend on.
    const view = arr as unknown as { length: number, [i: number]: number }
    for (let i = 0; i < view.length; i++) {
      view[i] = cryptoCounter & 0xFF
      cryptoCounter = (cryptoCounter + 1) & 0xFF
    }
    return arr
  })
}

/** Extract the low bits below a power-of-two stride via BigInt bitmasking (exact past 32 bits). */
function lowBits(value: number, stride: number): number {
  return Number(BigInt(value) & BigInt(stride - 1))
}

describe('createPersistedSeq', () => {
  afterEach(() => {
    if (cryptoSpy) {
      cryptoSpy.mockRestore()
      cryptoSpy = null
    }
  })

  // The persisted value is the high-water MARK; the returned id carries that
  // mark in its high bits plus a per-process random in its low bits. So the
  // mark advances by 1 per allocation and is what storage holds, while the id
  // advances by 2^TAB_BITS per allocation (the low bits stay constant within
  // one allocator).
  it('persists the monotonic mark and derives ids from it', () => {
    installCryptoMock()
    const next = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
    const first = next()
    const second = next()

    // A fresh install seeds the mark from 0, then ++ on each call, so after two
    // allocations the persisted mark is exactly 2.
    expect(localStorageGet<number>(KEY_CHANNEL_RELAY_SEQ)).toBe(2)
    // Consecutive ids from one allocator advance by a constant stride (the low
    // bits are fixed per allocator; the high mark advances by 1).
    expect(second).toBeGreaterThan(first)
    const stride = second - first
    // Stride is exactly one power of two (the low-bits width).
    expect(stride & (stride - 1)).toBe(0)
    expect(stride).toBeGreaterThan(1)
    // Same low bits across consecutive allocations within one allocator.
    expect(lowBits(first, stride)).toBe(lowBits(second, stride))
  })

  // The counter continues from EXACTLY the persisted mark (then +1), not "some
  // value above it" -- the sidecar's strict-greater owner fence requires the
  // reload's first id to land above the stale owner, and a value that merely
  // exceeded the mark by an unspecified amount would not pin that property to
  // the mark itself.
  it('continues from exactly the persisted mark on the first call', () => {
    installCryptoMock()
    const persistedMark = 42
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, persistedMark)
    const next = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
    next()
    // The persisted mark was honored as-is and advanced by exactly 1.
    expect(localStorageGet<number>(KEY_CHANNEL_RELAY_SEQ)).toBe(persistedMark + 1)
  })

  it('keeps sequences over different keys independent', () => {
    installCryptoMock()
    const nextA = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
    const nextB = createPersistedSeq(KEY_USER_EVENTS_RELAY_SEQ)

    const a1 = nextA()
    const a2 = nextA()
    const b1 = nextB()
    const a3 = nextA()

    expect(a2).toBeGreaterThan(a1)
    expect(a3).toBeGreaterThan(a2)
    expect(b1).not.toBe(a1)
    // Each key persists its own mark independently.
    expect(localStorageGet<number>(KEY_CHANNEL_RELAY_SEQ)).not.toBe(
      localStorageGet<number>(KEY_USER_EVENTS_RELAY_SEQ),
    )
  })

  // The uniqueness property the per-process random exists for: two processes
  // sharing the browser store (two Tauri windows, or two desktop apps on one
  // machine) read the SAME persisted mark. Without the random low bits their
  // ids would collide and the sidecar's strict-greater owner fence would admit
  // both, letting one process's close tear down the other's relay. The low
  // bits differ per allocator instance, so the ids differ even for the same
  // mark.
  it('mints distinct ids for two processes sharing the same persisted mark', () => {
    // Pre-seed the mark so both allocators read the same starting value,
    // simulating two processes that share the store and read the same mark
    // before either has written.
    const sharedMark = 1_000_000
    const writeShared = () => localStorageSet(KEY_CHANNEL_RELAY_SEQ, sharedMark)
    writeShared()

    installCryptoMock()
    // Two allocator instances = two processes. Process A reads the shared mark,
    // then we RESTORE storage to the shared mark before process B reads --
    // simulating two processes whose reads both saw the same mark (in one JS
    // runtime the mirror would otherwise serialize A's write ahead of B's
    // read).
    const nextA = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
    const a = nextA()
    writeShared() // restore: process B reads the same mark A did
    const nextB = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
    const b = nextB()

    expect(a).not.toBe(b)
    // Both ids are above the shared mark (each process incremented it by 1),
    // and they differ in the low bits -- the per-process differentiator that
    // breaks the cross-process collision. The composed id = mark * stride +
    // random; with mark = sharedMark + 1 it is strictly greater than the mark
    // for any TAB_BITS >= 1.
    expect(a).toBeGreaterThan(sharedMark)
    expect(b).toBeGreaterThan(sharedMark)
    // Derive the stride from a single allocator's two consecutive ids.
    const a2 = nextA()
    const realStride = a2 - a
    expect(realStride).toBeGreaterThan(1)
    expect(lowBits(a, realStride)).not.toBe(lowBits(b, realStride))
  })

  // Reload monotonicity: a fresh allocator (simulating a webview reload) reads
  // the persisted mark and continues above it, so its open supersedes the
  // stale owner the sidecar still holds. The per-process low bits regenerate,
  // but the high mark advanced by the prior process's allocations keeps the
  // new id strictly greater.
  it('continues above the persisted mark across a fresh allocator (reload)', () => {
    installCryptoMock()
    const first = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
    const id1 = first()
    const id2 = first()

    // A fresh allocator on the same key simulates a reload: it reads the mark
    // the prior allocator persisted and continues from there.
    const reloaded = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
    const id3 = reloaded()

    // A reload's first id must supersede the stale one (see the comment above).
    expect(id3).toBeGreaterThan(id2)
    expect(id3).toBeGreaterThan(id1)
  })

  // A corrupt mark can poison every later allocation. Structured cloning keeps
  // NaN and Infinity, so validation must reject them before arithmetic. This
  // table covers invalid finite marks; separate cases cover NaN, Infinity,
  // and persistence of the repaired mark.
  it.each([
    ['negative', -1],
    ['fractional', 1.5],
    ['a non-integer beyond MAX_SAFE_INTEGER', Number.MAX_SAFE_INTEGER + 1],
    ['above the composition ceiling (MARK_LIMIT + 1)', 2_199_023_255_552],
  ])('rejects a %s persisted mark and re-seeds from 0', (_label, corrupted) => {
    installCryptoMock()
    // Seed through the gateway so the allocator reads its production mirror.
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, corrupted)
    const next = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
    const first = next()
    // The corrupted value was rejected; the mark starts at 0 and the first id
    // is exactly 1 * stride + (per-process random low bits).
    expect(Number.isSafeInteger(first)).toBe(true)
    expect(first).toBeGreaterThan(0)
    const mark = localStorageGet<number>(KEY_CHANNEL_RELAY_SEQ)
    expect(mark).toBe(1)
  })

  // A stored NaN reaches the allocator AS NaN. Values are structured-cloned
  // rather than serialized as JSON, and structured clone carries NaN and
  // Infinity where JSON had no literal for either and wrote `null` instead. So
  // the guard that catches this is `Number.isSafeInteger`, not the
  // `typeof === 'number'` test that used to catch the null -- and a change that
  // dropped it would now let NaN poison the sequence for the install's life.
  it('rejects a stored NaN and re-seeds from 0', () => {
    installCryptoMock()
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, Number.NaN)
    // Sanity-check the arrival path the test depends on: the value survives as
    // NaN, so it is a number and only the range guard rejects it.
    const stored = localStorageGet<number>(KEY_CHANNEL_RELAY_SEQ)
    expect(typeof stored).toBe('number')
    expect(Number.isNaN(stored)).toBe(true)
    const next = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
    const first = next()
    expect(Number.isSafeInteger(first)).toBe(true)
    expect(first).toBeGreaterThan(0)
    const persisted = localStorageGet<number>(KEY_CHANNEL_RELAY_SEQ)
    expect(persisted).toBe(1)
  })

  // Infinity is the other value JSON flattened to null and structured clone
  // keeps. Same guard, same outcome.
  // THE REPAIR REACHES DISK, which is the half a mirror-only assertion misses.
  // The key merges as a high-water mark, so a poisoned value -- Infinity, a
  // fraction, a mark past the composition ceiling -- compares greater than every
  // real one and no ordinary write can replace it. Without the delete the row
  // keeps the bad value, every reload lands here again, and the allocator mints
  // 1 for ever while the sidecar's fence sits somewhere else entirely.
  it.each([1, 3])('clears the poisoned row so %s re-seeded marks reach disk', async (allocations) => {
    installCryptoMock()
    // A real database, because this asserts what is ON DISK. The mirror-only
    // assertions above pass either way: the mirror takes the re-seeded 1 while
    // the row keeps the poison, and that split is the defect.
    vi.stubGlobal('indexedDB', new IDBFactory())
    resetBrowserStorageForTests()
    setStorageAccountForTests(TEST_USER_ID)
    try {
      localStorageSet(KEY_CHANNEL_RELAY_SEQ, Number.POSITIVE_INFINITY)
      await flushStorageWrites()

      const next = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
      for (let index = 0; index < allocations; index++)
        expect(next()).toBeGreaterThan(0)
      await flushStorageWrites()

      expect(await readKvRow('leapmux:channel-relay-seq')).toMatchObject({ v: allocations })
    }
    finally {
      resetBrowserStorageForTests()
      vi.unstubAllGlobals()
    }
  })

  it('rejects a stored Infinity and re-seeds from 0', () => {
    installCryptoMock()
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, Number.POSITIVE_INFINITY)
    expect(localStorageGet<number>(KEY_CHANNEL_RELAY_SEQ)).toBe(Number.POSITIVE_INFINITY)
    const next = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
    expect(next()).toBeGreaterThan(0)
    expect(localStorageGet<number>(KEY_CHANNEL_RELAY_SEQ)).toBe(1)
  })

  // THE ONLY DIAGNOSTIC for the hazard this module exists to prevent, and it
  // replaced a real check. The old code read the mark back and compared, which
  // worked because `setItem` either threw or committed. Reading back now would
  // only re-read the in-memory mirror the write just updated -- true for a mark
  // that never reached disk. So durability is the check, and it lands a
  // microtask later.
  //
  // What it warns about is the NEXT reload: this session's ids are correct
  // regardless, because the in-memory mark is authoritative and only advances.
  // A reload that reads a stale lower mark can mint an id below the owner the
  // still-live sidecar holds, and the relay then refuses every open until an
  // app restart.
  describe('when the mark cannot be persisted', () => {
    it('warns once the write has settled', async () => {
      installCryptoMock()
      const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
      try {
        // No `indexedDB` in this file, so every write is refused at the flush.
        const next = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
        next()

        // NOTHING yet: the durability answer is a microtask away, and a warning
        // raised before the write was even attempted would be a guess.
        expect(warn).not.toHaveBeenCalled()

        await flushStorageWrites()
        expect(warn).toHaveBeenCalledWith(
          '[persistedSeq]',
          expect.stringContaining('did not persist'),
          expect.objectContaining({ key: KEY_CHANNEL_RELAY_SEQ }),
        )
      }
      finally {
        warn.mockRestore()
      }
    })

    it('stays quiet when the write reaches disk', async () => {
      installCryptoMock()
      vi.stubGlobal('indexedDB', new IDBFactory())
      resetBrowserStorageForTests()
      setStorageAccountForTests(TEST_USER_ID)
      const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
      try {
        const next = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
        next()
        await flushStorageWrites()

        expect(warn).not.toHaveBeenCalled()
      }
      finally {
        warn.mockRestore()
        resetBrowserStorageForTests()
        vi.unstubAllGlobals()
        setStorageAccountForTests(TEST_USER_ID)
      }
    })
  })

  // The mark is a plain monotonic counter, NOT derived from the wall clock. This
  // is the whole point of issue #298: a clock-seeded mark carries a finite
  // horizon (it eventually crosses Number.MAX_SAFE_INTEGER once packed into the
  // high bits), whereas a counter has no horizon. Pin the invariant so a future
  // change cannot quietly reintroduce a clock dependency: with the clock mocked
  // far below a persisted mark, the allocator still honors the persisted mark.
  // (The allocator itself no longer calls Date.now, so the spy is a regression
  // guard against re-introducing a clock seed, not a direct exercise of
  // allocator code -- the `first > persistedMark` assertion is what pins the
  // behavior, identical to the exact-continuation test above.)
  it('does not seed from the wall clock', () => {
    installCryptoMock()
    const persistedMark = 1_000_000
    localStorageSet(KEY_CHANNEL_RELAY_SEQ, persistedMark)
    const dateSpy = vi.spyOn(Date, 'now').mockReturnValue(1)
    try {
      const next = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
      const first = next()
      // The persisted mark is honored (1_000_001 * stride), not the mocked
      // Date.now()=1: the composed id is far above what a clock seed of 1
      // could produce, regardless of TAB_BITS.
      expect(first).toBeGreaterThan(persistedMark)
    }
    finally {
      dateSpy.mockRestore()
    }
  })

  describe('saveRelaySeqFloorsForReload', () => {
    it('seeds each relay sequence strictly above the saved Desktop floor and consumes it once', () => {
      installCryptoMock()
      // Simulate a Desktop shell whose channel relay fence is at 5 * 4096 + 4095
      // and user-events relay fence is at 12 * 4096 + 3.
      const channelFloorId = 5 * 4096 + 4095
      const mediaFloorId = 8 * 4096 + 21
      const userEventsFloorId = 12 * 4096 + 3
      saveRelaySeqFloorsForReload({ channel: channelFloorId, media: mediaFloorId, userEvents: userEventsFloorId })

      const channelNext = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
      const mediaNext = createPersistedSeq(KEY_MEDIA_RELAY_SEQ)
      const userEventsNext = createPersistedSeq(KEY_USER_EVENTS_RELAY_SEQ)

      const firstChannel = channelNext()
      const firstMedia = mediaNext()
      const firstUserEvents = userEventsNext()
      expect(firstChannel).toBeGreaterThan(channelFloorId)
      expect(firstMedia).toBeGreaterThan(mediaFloorId)
      expect(firstUserEvents).toBeGreaterThan(userEventsFloorId)

      // The floor was consumed once; clearing local storage leaves no stale floor.
      resetBrowserStorageForTests()
      setStorageAccountForTests(TEST_USER_ID)
      const freshChannel = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
      expect(freshChannel()).toBeLessThan(channelFloorId)
    })

    it('keeps a higher persisted mark when it already exceeds the saved floor', () => {
      installCryptoMock()
      localStorageSet(KEY_CHANNEL_RELAY_SEQ, 50)
      saveRelaySeqFloorsForReload({ channel: 3 * 4096 + 100, userEvents: 0 })

      const next = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
      expect(next()).toBeGreaterThanOrEqual(51 * 4096)
    })

    it('ignores zero, negative, and out-of-range floors', () => {
      installCryptoMock()
      saveRelaySeqFloorsForReload({ channel: -1, userEvents: Number.MAX_SAFE_INTEGER })

      const channelNext = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
      const userEventsNext = createPersistedSeq(KEY_USER_EVENTS_RELAY_SEQ)
      expect(channelNext()).toBeLessThan(2 * 4096)
      expect(userEventsNext()).toBeLessThan(2 * 4096)
    })

    it('falls back to the saved Desktop floor when the persisted mark is corrupt', () => {
      installCryptoMock()
      localStorageSet(KEY_CHANNEL_RELAY_SEQ, Number.NaN)
      const floorId = 7 * 4096 + 10
      saveRelaySeqFloorsForReload({ channel: floorId, userEvents: 0 })

      const next = createPersistedSeq(KEY_CHANNEL_RELAY_SEQ)
      expect(next()).toBeGreaterThan(floorId)
    })
  })
})
