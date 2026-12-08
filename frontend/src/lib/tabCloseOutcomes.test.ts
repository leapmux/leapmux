import { create } from '@bufbuild/protobuf'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { TAB_CLOSE_CLIENT_WAIT_MS } from '~/generated/contracts/tab-close'
import { TabCloseOutcomeSchema, TabTeardownState } from '~/generated/proto/leapmux/v1/worker_tab_pb'

let identity = new AbortController()
let pool = new AbortController()
let signedIn = true

// The real open scope: its signal also aborts when the channel pool closes,
// as a WebSocket reconnect does, and only its identity signal follows the
// account.
vi.mock('~/api/workerRpc', () => ({
  channelManager: {
    captureOpenScope: () => signedIn
      ? {
          identity: { signal: identity.signal },
          signal: AbortSignal.any([pool.signal, identity.signal]),
        }
      : { identity: undefined, signal: pool.signal },
  },
}))

const { awaitTabCloseOutcome, deliverTabCloseOutcome, pendingTabCloseWorkers } = await import('./tabCloseOutcomes')

const confirmed = create(TabCloseOutcomeSchema, { teardownState: TabTeardownState.CONFIRMED })

/** Settles a promise into a value that the test can read synchronously. */
function track<T>(promise: Promise<T>) {
  const state: { settled: boolean, value?: T } = { settled: false }
  void promise.then((value) => {
    state.settled = true
    state.value = value
  })
  return state
}

describe('awaitTabCloseOutcome', () => {
  beforeEach(() => {
    identity = new AbortController()
    pool = new AbortController()
    signedIn = true
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('resolves with the outcome delivered under its close id on its worker', async () => {
    const waiter = awaitTabCloseOutcome('w-1')
    expect(waiter.closeId).not.toBe('')

    deliverTabCloseOutcome('w-1', waiter.closeId, confirmed)

    await expect(waiter.outcome).resolves.toBe(confirmed)
  })

  it('stays pending for an outcome of another close id or another worker', async () => {
    const waiter = awaitTabCloseOutcome('w-1')
    const state = track(waiter.outcome)

    deliverTabCloseOutcome('w-1', 'another-close', confirmed)
    deliverTabCloseOutcome('w-2', waiter.closeId, confirmed)
    await Promise.resolve()
    await Promise.resolve()

    expect(state.settled).toBe(false)
    waiter.cancel()
    await expect(waiter.outcome).resolves.toBeUndefined()
  })

  it('resolves undefined when the client wait passes', async () => {
    vi.useFakeTimers()
    const waiter = awaitTabCloseOutcome('w-1')
    const state = track(waiter.outcome)

    await vi.advanceTimersByTimeAsync(TAB_CLOSE_CLIENT_WAIT_MS - 1)
    expect(state.settled).toBe(false)
    await vi.advanceTimersByTimeAsync(1)

    expect(state.settled).toBe(true)
    expect(state.value).toBeUndefined()
  })

  it('resolves undefined on cancel, and ignores a later delivery', async () => {
    const waiter = awaitTabCloseOutcome('w-1')

    waiter.cancel()
    deliverTabCloseOutcome('w-1', waiter.closeId, confirmed)

    await expect(waiter.outcome).resolves.toBeUndefined()
  })

  it('keeps waiting when the channel pool closes for a reconnect', async () => {
    const waiter = awaitTabCloseOutcome('w-1')
    const state = track(waiter.outcome)

    // The new subscription replays the outcome after the reconnect.
    pool.abort()
    await Promise.resolve()
    await Promise.resolve()
    expect(state.settled).toBe(false)

    deliverTabCloseOutcome('w-1', waiter.closeId, confirmed)
    await expect(waiter.outcome).resolves.toBe(confirmed)
  })

  it('still resolves undefined when the identity ends after a reconnect', async () => {
    const waiter = awaitTabCloseOutcome('w-1')

    pool.abort()
    identity.abort()

    await expect(waiter.outcome).resolves.toBeUndefined()
    expect(pendingTabCloseWorkers()().has('w-1')).toBe(false)
  })

  it('keeps waiting through a pool close without an identity', async () => {
    signedIn = false
    const waiter = awaitTabCloseOutcome('w-1')
    const state = track(waiter.outcome)

    pool.abort()
    await Promise.resolve()
    await Promise.resolve()
    expect(state.settled).toBe(false)

    deliverTabCloseOutcome('w-1', waiter.closeId, confirmed)
    await expect(waiter.outcome).resolves.toBe(confirmed)
  })

  it('resolves undefined when the identity of the open scope ends', async () => {
    const waiter = awaitTabCloseOutcome('w-1')

    identity.abort()

    await expect(waiter.outcome).resolves.toBeUndefined()
  })

  it('resolves undefined at once when the identity already ended', async () => {
    identity.abort()

    const waiter = awaitTabCloseOutcome('w-1')

    await expect(waiter.outcome).resolves.toBeUndefined()
    expect(pendingTabCloseWorkers()().has('w-1')).toBe(false)
  })

  it('lists a worker while a waiter for it exists', async () => {
    const pending = pendingTabCloseWorkers()
    expect(pending().has('w-3')).toBe(false)

    const first = awaitTabCloseOutcome('w-3')
    const second = awaitTabCloseOutcome('w-3')
    expect(pending().has('w-3')).toBe(true)

    deliverTabCloseOutcome('w-3', first.closeId, confirmed)
    await first.outcome
    expect(pending().has('w-3'), 'the second waiter still holds the worker').toBe(true)

    second.cancel()
    await second.outcome
    expect(pending().has('w-3')).toBe(false)
  })
})
