import type { StoredReadPosition } from './readPosition'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createReadPosition, decideReturnPoint, READ_AWAY_MS, READ_REPORT_INTERVAL_MS } from './readPosition'

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (err: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

async function flushMicrotasks(rounds = 6) {
  for (let i = 0; i < rounds; i++)
    await Promise.resolve()
}

afterEach(() => {
  vi.useRealTimers()
  Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
})

describe('decideReturnPoint', () => {
  const base = new Date(2026, 10, 26, 13, 0).getTime()

  it('sets the return point after 10 minutes with a lower sequence', () => {
    expect(decideReturnPoint({ seq: 5n, readAtMs: base }, base + READ_AWAY_MS, 10n)).toEqual({
      kind: 'set',
      point: { seq: 5n, atMs: base },
    })
  })

  it('keeps when the absence is 9 minutes 59 seconds or when readAtMs is absent', () => {
    expect(decideReturnPoint({ seq: 5n, readAtMs: base }, base + READ_AWAY_MS - 1000, 10n)).toEqual({ kind: 'keep' })
    expect(decideReturnPoint({ seq: 5n, readAtMs: undefined }, base + READ_AWAY_MS, 10n)).toEqual({ kind: 'keep' })
  })

  it('clears after 10 minutes when seq is 0 or equals maxSeq', () => {
    expect(decideReturnPoint({ seq: 0n, readAtMs: base }, base + READ_AWAY_MS, 10n)).toEqual({ kind: 'clear' })
    expect(decideReturnPoint({ seq: 10n, readAtMs: base }, base + READ_AWAY_MS, 10n)).toEqual({ kind: 'clear' })
  })
})

describe('createReadPosition', () => {
  const t0 = new Date(2026, 10, 26, 13, 0).getTime()

  it('reads at creation when shown is true and sets the return point for an old position', async () => {
    const clock = t0 + READ_AWAY_MS
    const get = vi.fn().mockResolvedValue({ seq: 5n, readAtMs: t0 })
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => 10n,
        maxSeq: () => 10n,
        enabled,
        shown,
        now: () => clock,
      })
      await flushMicrotasks()
      expect(get).toHaveBeenCalledTimes(1)
      expect(rp.returnPoint()).toEqual({ seq: 5n, atMs: t0 })
      dispose()
    })
  })

  it('runs no visit while shown is false and runs one when shown becomes true', async () => {
    const get = vi.fn().mockResolvedValue({ seq: 4n, readAtMs: t0 })
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown, setShown] = createSignal(false)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => 10n,
        maxSeq: () => 10n,
        enabled,
        shown,
        now: () => t0 + READ_AWAY_MS,
      })
      await flushMicrotasks()
      expect(get).not.toHaveBeenCalled()

      setShown(true)
      await flushMicrotasks()
      expect(get).toHaveBeenCalledTimes(1)
      expect(rp.returnPoint()).toEqual({ seq: 4n, atMs: t0 })
      dispose()
    })
  })

  it('reads again on visibilitychange, replaces/clears after long absence, and keeps after short absence', async () => {
    let clock = t0 + READ_AWAY_MS
    const get = vi.fn<() => Promise<StoredReadPosition>>()
      .mockResolvedValueOnce({ seq: 5n, readAtMs: t0 })
      .mockResolvedValueOnce({ seq: 8n, readAtMs: clock - 1000 }) // short absence -> keep
      .mockResolvedValueOnce({ seq: 8n, readAtMs: t0 + 1000 }) // long absence -> replace
      .mockResolvedValueOnce({ seq: 10n, readAtMs: t0 + 1000 }) // long absence, caught up -> clear
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => 10n,
        maxSeq: () => 10n,
        enabled,
        shown,
        now: () => clock,
      })
      await flushMicrotasks()
      expect(rp.returnPoint()).toEqual({ seq: 5n, atMs: t0 })

      const triggerVisible = async () => {
        Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
        document.dispatchEvent(new Event('visibilitychange'))
        await flushMicrotasks()
      }

      await triggerVisible()
      expect(rp.returnPoint()).toEqual({ seq: 5n, atMs: t0 })

      clock = t0 + 2 * READ_AWAY_MS
      await triggerVisible()
      expect(rp.returnPoint()).toEqual({ seq: 8n, atMs: t0 + 1000 })

      await triggerVisible()
      expect(rp.returnPoint()).toBeUndefined()
      dispose()
    })
  })

  it('throttles reports to 5 seconds and sends the sequence captured by the last input', async () => {
    vi.useFakeTimers()
    let clock = t0
    let currentSeen: bigint | undefined = 5n
    const get = vi.fn().mockResolvedValue({ seq: 5n, readAtMs: t0 })
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => currentSeen,
        maxSeq: () => 20n,
        enabled,
        shown,
        now: () => clock,
      })
      await flushMicrotasks()

      rp.noteInput()
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(1)
      expect(advance).toHaveBeenLastCalledWith(5n)

      clock += 1000
      currentSeen = 7n
      rp.noteInput()
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(1)

      // A new row arrives before the trailing timer fires; trailing report must still send 7n.
      currentSeen = 9n
      clock += READ_REPORT_INTERVAL_MS
      await vi.advanceTimersByTimeAsync(READ_REPORT_INTERVAL_MS)
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(2)
      expect(advance).toHaveBeenLastCalledWith(7n)
      dispose()
    })
  })

  it('reads before reporting when the first input arrives 10 minutes after creation', async () => {
    let clock = t0
    const order: string[] = []
    const secondGet = deferred<StoredReadPosition>()
    const get = vi.fn()
      .mockResolvedValueOnce({ seq: 5n, readAtMs: t0 })
      .mockImplementationOnce(() => {
        order.push('get')
        return secondGet.promise
      })
    const advance = vi.fn().mockImplementation(async (seq: bigint) => {
      order.push(`advance:${seq}`)
    })

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => 10n,
        maxSeq: () => 10n,
        enabled,
        shown,
        now: () => clock,
      })
      await flushMicrotasks()

      // First input of the view counts 10 minutes from creation visit.
      clock += READ_AWAY_MS
      rp.noteInput()
      await flushMicrotasks()
      expect(order).toEqual(['get'])

      secondGet.resolve({ seq: 5n, readAtMs: t0 })
      await flushMicrotasks()
      expect(order).toEqual(['get', 'advance:10'])
      expect(rp.returnPoint()).toEqual({ seq: 5n, atMs: t0 })
      dispose()
    })
  })

  it('reads before reporting when an input arrives 10 minutes after the last input', async () => {
    let clock = t0
    let currentSeen = 7n
    const order: string[] = []
    const awayGet = deferred<StoredReadPosition>()
    const get = vi.fn()
      .mockResolvedValueOnce({ seq: 5n, readAtMs: t0 })
      .mockImplementationOnce(() => {
        order.push('get')
        return awayGet.promise
      })
    const advance = vi.fn().mockImplementation(async (seq: bigint) => {
      order.push(`advance:${seq}`)
    })

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => currentSeen,
        maxSeq: () => 10n,
        enabled,
        shown,
        now: () => clock,
      })
      await flushMicrotasks()
      expect(get).toHaveBeenCalledTimes(1)

      // Input 5 minutes after creation resets the absence clock and reports without reading.
      clock = t0 + READ_AWAY_MS / 2
      rp.noteInput()
      await flushMicrotasks()
      expect(get).toHaveBeenCalledTimes(1)
      expect(order).toEqual(['advance:7'])

      // Input 5 minutes later (10 minutes after creation) is only 5 minutes after the last input,
      // so it must not trigger a visit.
      clock = t0 + READ_AWAY_MS
      currentSeen = 8n
      rp.noteInput()
      await flushMicrotasks()
      expect(get).toHaveBeenCalledTimes(1)
      expect(order).toEqual(['advance:7', 'advance:8'])

      // Input 10 minutes after the previous input reads first, then reports once get settles.
      clock = t0 + 2 * READ_AWAY_MS
      currentSeen = 10n
      rp.noteInput()
      await flushMicrotasks()
      expect(get).toHaveBeenCalledTimes(2)
      expect(order).toEqual(['advance:7', 'advance:8', 'get'])

      awayGet.resolve({ seq: 8n, readAtMs: t0 + READ_AWAY_MS })
      await flushMicrotasks()
      expect(order).toEqual([
        'advance:7',
        'advance:8',
        'get',
        'advance:10',
      ])
      expect(rp.returnPoint()).toEqual({ seq: 8n, atMs: t0 + READ_AWAY_MS })
      dispose()
    })
  })

  it('serializes input after an in-flight read and visit after an in-flight advance, including rejections', async () => {
    const clock = t0
    const firstGet = deferred<StoredReadPosition>()
    const firstAdvance = deferred<void>()
    const secondGet = deferred<StoredReadPosition>()
    const get = vi.fn()
      .mockReturnValueOnce(firstGet.promise)
      .mockReturnValueOnce(secondGet.promise)
    const advance = vi.fn()
      .mockReturnValueOnce(firstAdvance.promise)
      .mockResolvedValueOnce(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => 8n,
        maxSeq: () => 10n,
        enabled,
        shown,
        now: () => clock,
      })
      await flushMicrotasks()
      expect(get).toHaveBeenCalledTimes(1)

      // Input while get is in flight waits until get settles (even on rejection).
      rp.noteInput()
      await flushMicrotasks()
      expect(advance).not.toHaveBeenCalled()

      firstGet.reject(new Error('offline'))
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(1)
      expect(advance).toHaveBeenCalledWith(8n)

      // Visit while advance is in flight waits until advance settles (even on rejection).
      Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
      await flushMicrotasks()
      expect(get).toHaveBeenCalledTimes(1)

      firstAdvance.reject(new Error('denied'))
      await flushMicrotasks()
      expect(get).toHaveBeenCalledTimes(2)
      // Failed advance is not retried automatically.
      expect(advance).toHaveBeenCalledTimes(1)

      secondGet.resolve({ seq: 4n, readAtMs: t0 - READ_AWAY_MS })
      await flushMicrotasks()
      expect(rp.returnPoint()).toEqual({ seq: 4n, atMs: t0 - READ_AWAY_MS })
      dispose()
    })
  })

  it('flushes a pending trailing report when shown becomes false, and keeps read-before-advance order', async () => {
    vi.useFakeTimers()
    let clock = t0
    let currentSeen = 5n
    const secondGet = deferred<StoredReadPosition>()
    const get = vi.fn()
      .mockResolvedValueOnce({ seq: 5n, readAtMs: t0 })
      .mockReturnValueOnce(secondGet.promise)
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown, setShown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => currentSeen,
        maxSeq: () => 10n,
        enabled,
        shown,
        now: () => clock,
      })
      await flushMicrotasks()

      rp.noteInput()
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(1)

      // Start a visit that stays in flight.
      clock += 1000
      Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
      await flushMicrotasks()
      expect(get).toHaveBeenCalledTimes(2)

      // Second input within 5s schedules a trailing report, then pane hides.
      currentSeen = 7n
      rp.noteInput()
      setShown(false)
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(1)

      // Once get settles, return point applies and then advance(7n) runs.
      secondGet.resolve({ seq: 3n, readAtMs: t0 - READ_AWAY_MS })
      await flushMicrotasks()
      expect(rp.returnPoint()).toEqual({ seq: 3n, atMs: t0 - READ_AWAY_MS })
      expect(advance).toHaveBeenCalledTimes(2)
      expect(advance).toHaveBeenLastCalledWith(7n)
      dispose()
    })
  })

  it('sends a pending report immediately on pagehide bypassing an in-flight read and ignores that read', async () => {
    vi.useFakeTimers()
    const inFlightGet = deferred<StoredReadPosition>()
    const get = vi.fn().mockReturnValueOnce(inFlightGet.promise)
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown, setShown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => 6n,
        maxSeq: () => 10n,
        enabled,
        shown,
        now: () => t0 + READ_AWAY_MS,
      })
      await flushMicrotasks()

      rp.noteInput()
      setShown(false)
      await flushMicrotasks()
      expect(advance).not.toHaveBeenCalled()

      window.dispatchEvent(new Event('pagehide'))
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(1)
      expect(advance).toHaveBeenCalledWith(6n)

      inFlightGet.resolve({ seq: 2n, readAtMs: t0 })
      await flushMicrotasks()
      expect(rp.returnPoint()).toBeUndefined()
      dispose()
    })
  })

  it('sends a trailing report immediately on pagehide while a read is in flight', async () => {
    vi.useFakeTimers()
    let clock = t0
    const secondGet = deferred<StoredReadPosition>()
    const get = vi.fn()
      .mockResolvedValueOnce({ seq: 1n, readAtMs: t0 })
      .mockReturnValueOnce(secondGet.promise)
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => 6n,
        maxSeq: () => 10n,
        enabled,
        shown,
        now: () => clock,
      })
      await flushMicrotasks()
      rp.noteInput()
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(1)

      clock += 1000
      Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
      await flushMicrotasks()
      rp.noteInput()
      expect(advance).toHaveBeenCalledTimes(1)

      window.dispatchEvent(new Event('pagehide'))
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(2)

      secondGet.resolve({ seq: 1n, readAtMs: t0 - READ_AWAY_MS })
      await flushMicrotasks()
      expect(rp.returnPoint()).toBeUndefined()
      dispose()
    })
  })

  it('clears an existing return point and reports on dismiss', async () => {
    const get = vi.fn().mockResolvedValueOnce({ seq: 3n, readAtMs: t0 })
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => 9n,
        maxSeq: () => 10n,
        enabled,
        shown,
        now: () => t0 + READ_AWAY_MS,
      })
      await flushMicrotasks()
      expect(rp.returnPoint()).toEqual({ seq: 3n, atMs: t0 })

      rp.dismiss()
      expect(rp.returnPoint()).toBeUndefined()
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(1)
      expect(advance).toHaveBeenCalledWith(9n)
      dispose()
    })
  })

  it('ignores a read that resolves after dismiss and reports as an input', async () => {
    const firstGet = deferred<StoredReadPosition>()
    const get = vi.fn().mockReturnValueOnce(firstGet.promise)
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => 9n,
        maxSeq: () => 10n,
        enabled,
        shown,
        now: () => t0 + READ_AWAY_MS,
      })
      await flushMicrotasks()

      rp.dismiss()
      firstGet.resolve({ seq: 3n, readAtMs: t0 })
      await flushMicrotasks()
      expect(rp.returnPoint()).toBeUndefined()
      expect(advance).toHaveBeenCalledWith(9n)
      dispose()
    })
  })

  it('handles enabled toggling, absent seenSeq, replaced visits, and cleanup', async () => {
    vi.useFakeTimers()
    let clock = t0 + READ_AWAY_MS
    let seen: bigint | undefined
    const staleGet = deferred<StoredReadPosition>()
    const freshGet = deferred<StoredReadPosition>()
    const get = vi.fn()
      .mockReturnValueOnce(staleGet.promise)
      .mockReturnValueOnce(freshGet.promise)
    const advance = vi.fn().mockResolvedValue(undefined)

    let disposeFn!: () => void
    const [enabled, setEnabled] = createSignal(false)
    const [shown] = createSignal(true)

    const rp = createRoot((dispose) => {
      disposeFn = dispose
      return createReadPosition({
        get,
        advance,
        seenSeq: () => seen,
        maxSeq: () => 20n,
        enabled,
        shown,
        now: () => clock,
      })
    })
    await flushMicrotasks()
    rp.noteInput()
    expect(get).not.toHaveBeenCalled()
    expect(advance).not.toHaveBeenCalled()
    expect(rp.returnPoint()).toBeUndefined()

    // Enabling while shown starts a visit.
    setEnabled(true)
    await flushMicrotasks()
    expect(get).toHaveBeenCalledTimes(1)

    // A later visit replaces the in-flight read.
    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
    staleGet.resolve({ seq: 2n, readAtMs: t0 })
    await flushMicrotasks()
    expect(rp.returnPoint()).toBeUndefined()
    expect(get).toHaveBeenCalledTimes(2)

    freshGet.resolve({ seq: 6n, readAtMs: t0 })
    await flushMicrotasks()
    expect(rp.returnPoint()).toEqual({ seq: 6n, atMs: t0 })

    // No report while seenSeq is absent.
    rp.noteInput()
    await flushMicrotasks()
    expect(advance).not.toHaveBeenCalled()

    // Disabling clears the return point and prevents in-flight reads from setting one.
    setEnabled(false)
    await flushMicrotasks()
    expect(rp.returnPoint()).toBeUndefined()

    // Re-enable, send one immediate report and one trailing report, then dispose.
    get.mockResolvedValueOnce({ seq: 20n, readAtMs: clock })
    setEnabled(true)
    await flushMicrotasks()
    seen = 12n
    rp.noteInput()
    await flushMicrotasks()
    expect(advance).toHaveBeenCalledTimes(1)

    clock += 1000
    seen = 15n
    rp.noteInput()
    expect(advance).toHaveBeenCalledTimes(1)

    // Cleanup flushes the trailing report and clears its timer and listeners.
    disposeFn()
    await flushMicrotasks()
    expect(advance).toHaveBeenCalledTimes(2)
    expect(advance).toHaveBeenLastCalledWith(15n)
    await vi.advanceTimersByTimeAsync(READ_REPORT_INTERVAL_MS * 2)
    expect(advance).toHaveBeenCalledTimes(2)

    // Listeners were removed at cleanup.
    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    document.dispatchEvent(new Event('visibilitychange'))
    await flushMicrotasks()
    expect(get).toHaveBeenCalledTimes(3)
  })

  it('ignores an in-flight read when enabled turns false', async () => {
    const inFlight = deferred<StoredReadPosition>()
    const get = vi.fn().mockReturnValueOnce(inFlight.promise)
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled, setEnabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => 5n,
        maxSeq: () => 10n,
        enabled,
        shown,
        now: () => t0 + READ_AWAY_MS,
      })
      await flushMicrotasks()
      setEnabled(false)
      inFlight.resolve({ seq: 2n, readAtMs: t0 })
      await flushMicrotasks()
      expect(rp.returnPoint()).toBeUndefined()
      dispose()
    })
  })

  it('defers the initial visit while the document is hidden and flushes trailing reports when hidden', async () => {
    vi.useFakeTimers()
    let clock = t0 + READ_AWAY_MS
    let seen = 5n
    Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
    const get = vi.fn().mockResolvedValue({ seq: 3n, readAtMs: t0 })
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => seen,
        maxSeq: () => 10n,
        enabled,
        shown,
        now: () => clock,
      })
      await flushMicrotasks()
      expect(get).not.toHaveBeenCalled()

      Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
      await flushMicrotasks()
      expect(get).toHaveBeenCalledTimes(1)
      expect(rp.returnPoint()).toEqual({ seq: 3n, atMs: t0 })

      // Immediate report, then a trailing report within the throttle interval.
      rp.noteInput()
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(1)
      expect(advance).toHaveBeenLastCalledWith(5n)

      clock += 1000
      seen = 8n
      rp.noteInput()
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(1)

      // Switching tabs hides the document and flushes the trailing report without waiting 5s.
      Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(2)
      expect(advance).toHaveBeenLastCalledWith(8n)
      dispose()
    })
  })

  it('keeps the highest buffered sequence when scrolling up during the report throttle window', async () => {
    vi.useFakeTimers()
    let clock = t0
    let seen = 5n
    const get = vi.fn().mockResolvedValue({ seq: 5n, readAtMs: t0 })
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => seen,
        maxSeq: () => 20n,
        enabled,
        shown,
        now: () => clock,
      })
      await flushMicrotasks()

      rp.noteInput()
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledWith(5n)

      // Within the 5s throttle window, scroll down to 12n then back up to 6n.
      clock += 1000
      seen = 12n
      rp.noteInput()

      clock += 1000
      seen = 6n
      rp.noteInput()

      clock += READ_REPORT_INTERVAL_MS
      await vi.advanceTimersByTimeAsync(READ_REPORT_INTERVAL_MS)
      await flushMicrotasks()
      expect(advance).toHaveBeenCalledTimes(2)
      expect(advance).toHaveBeenLastCalledWith(12n)
      dispose()
    })
  })

  it('sets the return point when maxSeq catches up after a reconnect visit, and does not advance lastActivityMs on a failed get', async () => {
    let clock = t0 + READ_AWAY_MS
    const [maxSeq, setMaxSeq] = createSignal(5n)
    const get = vi.fn<() => Promise<StoredReadPosition>>()
      .mockResolvedValueOnce({ seq: 5n, readAtMs: t0 })
      .mockRejectedValueOnce(new Error('offline'))
      .mockResolvedValueOnce({ seq: 5n, readAtMs: t0 })
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => maxSeq(),
        maxSeq,
        enabled,
        shown,
        now: () => clock,
      })
      await flushMicrotasks()
      // At visit time, maxSeq is still 5n (before reconnect catch-up).
      expect(rp.returnPoint()).toBeUndefined()

      // Reconnect catch-up delivers new messages raising maxSeq to 12n.
      setMaxSeq(12n)
      await flushMicrotasks()
      expect(rp.returnPoint()).toEqual({ seq: 5n, atMs: t0 })

      // After another 10-minute absence, a failing visit must not reset lastActivityMs.
      rp.dismiss()
      await flushMicrotasks()
      clock += READ_AWAY_MS
      Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
      document.dispatchEvent(new Event('visibilitychange'))
      await flushMicrotasks()
      expect(get).toHaveBeenCalledTimes(2)

      // Next input sees >= READ_AWAY_MS since the last successful activity and triggers a read before advance.
      rp.noteInput()
      await flushMicrotasks()
      expect(get).toHaveBeenCalledTimes(3)
      dispose()
    })
  })

  it('advances and clears the unread divider reactively from synced remote readSeq without moving backward', async () => {
    const initialAt = t0
    const visitNow = t0 + READ_AWAY_MS
    const [synced, setSynced] = createSignal<StoredReadPosition | undefined>({ seq: 5n, readAtMs: initialAt })
    const get = vi.fn(async () => synced() ?? { seq: 0n, readAtMs: undefined })
    const advance = vi.fn().mockResolvedValue(undefined)

    await createRoot(async (dispose) => {
      const [enabled] = createSignal(true)
      const [shown] = createSignal(true)
      const rp = createReadPosition({
        get,
        advance,
        seenSeq: () => 5n,
        maxSeq: () => 20n,
        enabled,
        shown,
        synced,
        now: () => visitNow,
      })
      await flushMicrotasks()
      expect(rp.returnPoint()).toEqual({ seq: 5n, atMs: initialAt })

      // Remote device advances readSeq from 5 to 12.
      const remoteAt = visitNow + 1000
      setSynced({ seq: 12n, readAtMs: remoteAt })
      await flushMicrotasks()
      expect(rp.returnPoint()).toEqual({ seq: 12n, atMs: remoteAt })

      // Stale remote readSeq=8 must not move the divider backward.
      setSynced({ seq: 8n, readAtMs: initialAt })
      await flushMicrotasks()
      expect(rp.returnPoint()).toEqual({ seq: 12n, atMs: remoteAt })

      // Remote device catches up past maxSeq -> divider clears completely.
      setSynced({ seq: 20n, readAtMs: remoteAt + 1000 })
      await flushMicrotasks()
      expect(rp.returnPoint()).toBeUndefined()
      dispose()
    })
  })
})
