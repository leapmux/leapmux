import type { Accessor } from 'solid-js'
import type { WorkerTrustScope } from '~/context/AuthContext'
import { createEffect, createSignal } from 'solid-js'
import { useAuth } from '~/context/AuthContext'
import { createTrustScopeGuard } from '~/hooks/createTrustScopeGuard'
import { formatErrorMessage } from '~/lib/errors'

/** What a confirmation asks about, and the account scope that opened it. */
export type TrustScopedTarget<S> = S & { scope: WorkerTrustScope }

export interface TrustScopedConfirmOptions<S> {
  /** Do the confirmed action. A rejection shows in the dialog. */
  run: (target: TrustScopedTarget<S>) => Promise<void>
  /** The text of a rejection that carries no message. */
  errorFallback: string
  /**
   * Whether the thing that the dialog asks about still exists. The dialog
   * closes, and confirms nothing, once it does not. Always true when absent.
   */
  stillValid?: (target: TrustScopedTarget<S>) => boolean
}

/** The state and the actions of one confirmation dialog. */
export interface TrustScopedConfirm<S> {
  /** The open confirmation, or null. */
  target: Accessor<TrustScopedTarget<S> | null>
  /** The failure of the last confirm, or null. */
  error: Accessor<string | null>
  /** Whether a confirmed action runs. */
  busy: Accessor<boolean>
  /** Open the dialog for `selection` under the live account scope. */
  open: (selection: S) => void
  /** Close the dialog of `target`, when it is still the open one. */
  close: (target: TrustScopedTarget<S>) => void
  /** Run the action of `target`, and close the dialog when it succeeds. */
  confirm: (target: TrustScopedTarget<S>) => Promise<void>
}

/**
 * A confirmation dialog that belongs to the account that opened it.
 *
 * The dialog closes when the account changes. A result that arrives after the
 * account changed, the dialog closed, or the component unmounted changes
 * nothing. Call it while the component sets up.
 */
export function createTrustScopedConfirm<S extends object>(opts: TrustScopedConfirmOptions<S>): TrustScopedConfirm<S> {
  const auth = useAuth()
  const scopeGuard = createTrustScopeGuard()
  const [target, setTarget] = createSignal<TrustScopedTarget<S> | null>(null)
  const [error, setError] = createSignal<string | null>(null)
  const [busy, setBusy] = createSignal(false)

  function isValid(open: TrustScopedTarget<S>): boolean {
    return opts.stillValid?.(open) ?? true
  }

  function close(open: TrustScopedTarget<S>): void {
    if (target() !== open)
      return
    setTarget(null)
    setError(null)
    setBusy(false)
  }

  function openFor(selection: S): void {
    const scope = auth.workerTrustScope()
    if (!scope.userId || !scopeGuard.isLive(scope) || busy())
      return
    setError(null)
    setTarget(() => ({ ...selection, scope }))
  }

  createEffect(() => {
    const open = target()
    if (open && (!scopeGuard.isLive(open.scope) || !isValid(open)))
      close(open)
  })

  async function confirm(open: TrustScopedTarget<S>): Promise<void> {
    if (target() !== open || !scopeGuard.isLive(open.scope) || busy() || !isValid(open))
      return
    const isCurrent = () => scopeGuard.isLive(open.scope) && target() === open
    setBusy(true)
    setError(null)
    try {
      await opts.run(open)
      if (isCurrent())
        close(open)
    }
    catch (err) {
      if (isCurrent())
        setError(formatErrorMessage(err, opts.errorFallback))
    }
    finally {
      if (isCurrent())
        setBusy(false)
    }
  }

  return {
    target,
    error,
    busy,
    open: openFor,
    close,
    confirm,
  }
}
