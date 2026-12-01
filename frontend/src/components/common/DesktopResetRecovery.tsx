import type { Component } from 'solid-js'
import { createSignal, Show } from 'solid-js'
import { useAuth } from '~/context/AuthContext'

/** Recovery for an outgoing desktop session whose tunnel or local Worker reset failed. */
export const DesktopResetRecovery: Component = () => {
  const auth = useAuth()
  const [retrying, setRetrying] = createSignal(false)

  const retry = async () => {
    if (retrying())
      return
    setRetrying(true)
    try {
      await auth.retryDesktopReset?.()
    }
    catch {
      // AuthContext retains the actionable error for this surface.
    }
    finally {
      setRetrying(false)
    }
  }

  return (
    <Show when={auth.desktopResetError?.()}>
      {message => (
        <div role="alert" data-testid="desktop-reset-recovery">
          <p>{message()}</p>
          <button type="button" disabled={retrying()} onClick={() => { void retry() }}>
            {retrying()
              ? 'Retrying...'
              : 'Retry desktop cleanup'}
          </button>
        </div>
      )}
    </Show>
  )
}
