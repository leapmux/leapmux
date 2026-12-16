import { createSignal } from 'solid-js'

/**
 * activeClientStore tracks the single user-wide active client ID fed by
 * PresenceUpdate events arriving over the `/ws/userevents` WebSocket.
 * AppShell's `useAgentSettled` reads this so only the active client plays the
 * turn-end ding-dong sound, regardless of which workspace each client views.
 */
export function createActiveClientStore() {
  const [active, setActive] = createSignal('')

  return {
    /** Active client id for this user, or `''` when unknown or disconnected. */
    active,

    /** Apply a PresenceUpdate from the `/ws/userevents` stream. */
    update(activeClientId: string): void {
      setActive(activeClientId)
    },

    /** Clear the active client on disconnect, logout, or account switch. */
    clear(): void {
      setActive('')
    },
  }
}

export type ActiveClientStore = ReturnType<typeof createActiveClientStore>
