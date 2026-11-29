import type { TrustScopeGuard } from './createTrustScopeGuard'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { createRoot } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createTrustScopeGuard } from './createTrustScopeGuard'

const authState = vi.hoisted(() => ({
  setUserId: undefined as undefined | ((id: string | undefined) => void),
  scope: undefined as undefined | (() => WorkerTrustScope),
}))
vi.mock('~/context/AuthContext', async () => {
  const { createTestWorkerTrustState } = await import('~/test-support/workerTrust')
  const state = createTestWorkerTrustState()
  authState.scope = state.scope
  authState.setUserId = state.setUserId
  return {
    useAuth: () => ({ workerTrustScope: state.scope }),
  }
})

let disposeRoot: (() => void) | undefined

/** Create the guard in a root that the test can dispose. */
function mount(): { guard: TrustScopeGuard, dispose: () => void } {
  return createRoot((dispose) => {
    disposeRoot = dispose
    return {
      guard: createTrustScopeGuard(),
      dispose,
    }
  })
}

beforeEach(() => {
  authState.setUserId?.('user-1')
})

afterEach(() => {
  disposeRoot?.()
  disposeRoot = undefined
})

describe('createTrustScopeGuard', () => {
  it('holds the live scope while its owner lives', () => {
    const { guard } = mount()

    expect(guard.isLive(authState.scope!())).toBe(true)
    expect(guard.disposed()).toBe(false)
  })

  it('drops a scope that a new account replaced', () => {
    const { guard } = mount()
    const outgoing = authState.scope!()

    authState.setUserId?.('user-2')

    expect(guard.isLive(outgoing)).toBe(false)
    expect(guard.isLive(authState.scope!())).toBe(true)
  })

  // The guard compares the scope itself, not its user: a new lifetime of the
  // same account is a new scope.
  it('drops a scope that a new lifetime of the same account replaced', () => {
    const { guard } = mount()
    const outgoing = authState.scope!()

    authState.setUserId?.('user-1')

    expect(authState.scope!().userId).toBe(outgoing.userId)
    expect(guard.isLive(outgoing)).toBe(false)
    expect(guard.isLive(authState.scope!())).toBe(true)
  })

  // The account aborts the signal of a scope before it publishes the next
  // scope, and an abort listener runs in between.
  it('drops a scope once its signal aborts, before the account replaces it', () => {
    const { guard } = mount()
    const outgoing = authState.scope!()
    let currentDuringAbort: boolean | undefined
    let liveDuringAbort: boolean | undefined
    outgoing.signal.addEventListener('abort', () => {
      currentDuringAbort = authState.scope!() === outgoing
      liveDuringAbort = guard.isLive(outgoing)
    })

    authState.setUserId?.('user-2')

    expect(currentDuringAbort).toBe(true)
    expect(liveDuringAbort).toBe(false)
  })

  it('drops every scope once its owner is disposed', () => {
    const { guard, dispose } = mount()
    const scope = authState.scope!()

    dispose()

    expect(guard.disposed()).toBe(true)
    expect(guard.isLive(scope)).toBe(false)
    expect(authState.scope!()).toBe(scope)
  })
})
