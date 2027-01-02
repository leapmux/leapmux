import { createSignal } from 'solid-js'

/**
 * Whether the stream of a pane runs. After `error`, the stream tries again by
 * itself. After `refused`, nothing tries again: the server closed the
 * connection for a reason that a new try cannot change, and the error says what
 * the user can do.
 */
export type StreamConnection = 'idle' | 'connecting' | 'open' | 'error' | 'refused'

/**
 * The right of one stream to write a tab's connection.
 *
 * A pane that remounts opens its new stream before Solid disposes the old
 * one, or after it -- the order is Solid's to choose. Each stream writes
 * through its own lease, and a lease that a newer one replaced writes
 * nothing, so the old stream's close cannot mark the new stream idle.
 */
export interface ConnectionLease {
  set: (connection: Exclude<StreamConnection, 'idle'>, error?: string) => void
  /** Mark the tab idle, unless a newer lease took over. */
  end: () => void
}

export interface LeasedConnection {
  status: () => StreamConnection
  /** Why the last stream failed; undefined unless the status is `error` or `refused`. */
  error: () => string | undefined
  /** Take the right to write the connection. */
  lease: () => ConnectionLease
  /** Mark the connection idle, and end the right of the present lease. */
  clear: () => void
}

const IDLE = { status: 'idle', error: undefined } as const

/** The connection of one tab's stream, which only its newest lease can write. */
export function createLeasedConnection(): LeasedConnection {
  const [connection, setConnection] = createSignal<{ status: StreamConnection, error: string | undefined }>(IDLE, {
    equals: (a, b) => a.status === b.status && a.error === b.error,
  })
  let current: object | undefined
  const clear = () => {
    current = undefined
    setConnection(IDLE)
  }
  return {
    status: () => connection().status,
    error: () => connection().error,
    lease() {
      const token = {}
      current = token
      return {
        set: (status, error) => {
          if (current === token) {
            setConnection({
              status,
              error: status === 'error' || status === 'refused'
                ? error
                : undefined,
            })
          }
        },
        end: () => {
          if (current === token)
            clear()
        },
      }
    },
    clear,
  }
}
