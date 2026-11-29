import type { TrustScopedConfirm, TrustScopedConfirmOptions } from './createTrustScopedConfirm'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { createRoot, createSignal } from 'solid-js'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '~/test-support/async'
import { createTrustScopedConfirm } from './createTrustScopedConfirm'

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

interface Selection { id: string }

type Options = Partial<TrustScopedConfirmOptions<Selection>>

let disposeRoot: (() => void) | undefined

/** Create the hook in a root that the test can dispose. */
function mount(opts: Options = {}): { confirm: TrustScopedConfirm<Selection>, dispose: () => void } {
  return createRoot((dispose) => {
    disposeRoot = dispose
    const confirm = createTrustScopedConfirm<Selection>({
      run: opts.run ?? (() => Promise.resolve()),
      errorFallback: opts.errorFallback ?? 'Could not do it. Try again.',
      ...(opts.stillValid
        ? { stillValid: opts.stillValid }
        : {}),
    })
    return { confirm, dispose }
  })
}

/** Open the dialog for `id` and return its target. */
function openTarget(confirm: TrustScopedConfirm<Selection>, id = 'x') {
  confirm.open({ id })
  const target = confirm.target()
  if (!target)
    throw new Error('expected an open confirmation')
  return target
}

beforeEach(() => {
  authState.setUserId?.('user-1')
})

afterEach(() => {
  disposeRoot?.()
  disposeRoot = undefined
})

describe('createTrustScopedConfirm', () => {
  it('opens a confirmation under the live account scope', () => {
    const { confirm } = mount()

    const target = openTarget(confirm)

    expect(target.id).toBe('x')
    expect(target.scope).toBe(authState.scope!())
    expect(confirm.error()).toBeNull()
    expect(confirm.busy()).toBe(false)
  })

  it('opens no confirmation without an account', () => {
    const { confirm } = mount()
    authState.setUserId?.(undefined)

    confirm.open({ id: 'x' })

    expect(confirm.target()).toBeNull()
  })

  it('closes the confirmation when the account changes', async () => {
    const run = vi.fn(() => Promise.resolve())
    const { confirm } = mount({ run })
    const target = openTarget(confirm)

    authState.setUserId?.('user-2')

    await vi.waitFor(() => expect(confirm.target()).toBeNull())
    await confirm.confirm(target)
    expect(run).not.toHaveBeenCalled()
  })

  it('closes the confirmation when its target is no longer valid', async () => {
    const [valid, setValid] = createSignal(true)
    const run = vi.fn(() => Promise.resolve())
    const { confirm } = mount({
      run,
      stillValid: () => valid(),
    })
    const target = openTarget(confirm)

    setValid(false)

    await vi.waitFor(() => expect(confirm.target()).toBeNull())
    await confirm.confirm(target)
    expect(run).not.toHaveBeenCalled()
  })

  it('runs the action with the target and closes when it succeeds', async () => {
    const run = vi.fn<(target: Selection & { scope: WorkerTrustScope }) => Promise<void>>(() => Promise.resolve())
    const { confirm } = mount({ run })
    const target = openTarget(confirm)

    await confirm.confirm(target)

    expect(run).toHaveBeenCalledExactlyOnceWith(target)
    expect(confirm.target()).toBeNull()
    expect(confirm.busy()).toBe(false)
  })

  it('keeps the confirmation open with the message of a failure', async () => {
    const { confirm } = mount({
      run: () => Promise.reject(new Error('the worker is offline')),
    })
    const target = openTarget(confirm)

    await confirm.confirm(target)

    expect(confirm.target()).toBe(target)
    expect(confirm.error()).toBe('the worker is offline')
    expect(confirm.busy()).toBe(false)
  })

  it('shows the fallback text for a failure that is not an error', async () => {
    const { confirm } = mount({
      // eslint-disable-next-line prefer-promise-reject-errors -- the test needs a rejection reason that is not an Error
      run: () => Promise.reject('offline'),
      errorFallback: 'Could not stop it.',
    })
    const target = openTarget(confirm)

    await confirm.confirm(target)

    expect(confirm.error()).toBe('Could not stop it.')
  })

  it('clears the failure of the last confirm when it opens again', async () => {
    const { confirm } = mount({
      run: () => Promise.reject(new Error('the worker is offline')),
    })
    const target = openTarget(confirm)
    await confirm.confirm(target)
    confirm.close(target)

    openTarget(confirm, 'y')

    expect(confirm.error()).toBeNull()
  })

  it('runs one action while an action runs', async () => {
    const pending = deferred<void>()
    const run = vi.fn(() => pending.promise)
    const { confirm } = mount({ run })
    const target = openTarget(confirm)

    const first = confirm.confirm(target)
    expect(confirm.busy()).toBe(true)
    await confirm.confirm(target)
    confirm.open({ id: 'y' })
    pending.resolve()
    await first

    expect(run).toHaveBeenCalledOnce()
    expect(confirm.target()).toBeNull()
  })

  it('ignores a close of a confirmation that is no longer open', () => {
    const { confirm } = mount()
    const old = openTarget(confirm, 'x')
    confirm.close(old)
    const current = openTarget(confirm, 'y')

    confirm.close(old)

    expect(confirm.target()).toBe(current)
  })

  // The answer of an action that the old account started must not change a
  // confirmation of the new account.
  it('ignores the result of an action after the account changed', async () => {
    const pending = deferred<void>()
    const { confirm } = mount({
      run: () => pending.promise,
    })
    const target = openTarget(confirm)
    const running = confirm.confirm(target)
    authState.setUserId?.('user-2')
    await vi.waitFor(() => expect(confirm.target()).toBeNull())
    const next = openTarget(confirm, 'y')

    pending.reject(new Error('late failure'))
    await running

    expect(confirm.target()).toBe(next)
    expect(confirm.error()).toBeNull()
    expect(confirm.busy()).toBe(false)
  })

  it('ignores the result of an action after its owner is disposed', async () => {
    const pending = deferred<void>()
    const { confirm, dispose } = mount({
      run: () => pending.promise,
    })
    const target = openTarget(confirm)
    const running = confirm.confirm(target)

    dispose()
    pending.reject(new Error('late failure'))
    await running

    // Nothing changes: the state stays as the dispose left it.
    expect(confirm.error()).toBeNull()
    expect(confirm.busy()).toBe(true)
  })
})
