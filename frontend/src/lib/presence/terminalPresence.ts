import { createMemo } from 'solid-js'

export interface TerminalPresenceOpts {
  /** Whether `/ws/userevents` has completed its bootstrap and is live. */
  bootstrapped: () => boolean
  /** Hub-reported user-wide active client ID, or `''` when unknown. */
  activeClientId: () => string
  /** This client's Hub-assigned subscriber ID, or `''` before bootstrap. */
  effectiveClientId: () => string
}

export interface TerminalPresence {
  /**
   * Whether this client may report terminal PTY sizes to the Worker.
   *
   * False only when `/ws/userevents` presence is live and another client
   * explicitly leads, so background windows never steal PTY dimensions from
   * the device the user is currently using.
   */
  active: () => boolean
  /**
   * Monotonically increasing generation bumped whenever this client yields
   * presence to another client or disconnects after being live. Visible
   * terminals compare their last synced epoch against this value so regaining
   * presence (or revealing a hidden terminal afterward) forces a PTY resize
   * even when local xterm columns and rows did not change.
   */
  epoch: () => number
}

export function createTerminalPresence(opts: TerminalPresenceOpts): TerminalPresence {
  const state = createMemo(
    (prev: { wasBootstrapped: boolean, active: boolean, epoch: number }) => {
      const live = opts.bootstrapped()
      const leader = opts.activeClientId()
      const self = opts.effectiveClientId()
      const active = !live || leader === '' || self === '' || leader === self
      const disconnected = prev.wasBootstrapped && !live
      const yielded = prev.active && !active
      return {
        wasBootstrapped: live,
        active,
        epoch: disconnected || yielded
          ? prev.epoch + 1
          : prev.epoch,
      }
    },
    { wasBootstrapped: false, active: true, epoch: 0 },
  )

  return {
    active: () => state().active,
    epoch: () => state().epoch,
  }
}
