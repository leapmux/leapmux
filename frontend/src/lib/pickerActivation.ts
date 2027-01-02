import type { Accessor } from 'solid-js'
import { createEffect, createSignal, on, onCleanup } from 'solid-js'
import { randomUUID } from '~/lib/idGenerator'

export interface PickerActivationRequest {
  workerId: string
  tabId: string
  active: boolean
  activationId: string
}

export interface PickerActivationOptions {
  workerId: Accessor<string>
  tabId: Accessor<string>
  /** The pane is on screen. The picker of a pane that is not has no user. */
  onScreen: Accessor<boolean>
  /** The activation that the Worker reports, of this pane or of another client; empty while the picker is off. */
  reportedActivationId: Accessor<string>
  /** Whether the picker can start now. */
  canStart: () => boolean
  setPicker: (request: PickerActivationRequest) => Promise<unknown>
  onError: (starting: boolean, err: unknown) => void
}

export interface PickerActivation {
  /** The picker runs, for this pane or for another client. */
  active: Accessor<boolean>
  /** A call to start or to stop is on its way. */
  busy: Accessor<boolean>
  /** Start the picker, or stop it. During a call, this toggles what the user asked for last. */
  toggle: () => void
  /** Stop the picker that runs or starts. */
  stop: () => void
}

/**
 * Owns the picker activation of one pane.
 *
 * - The state of the Worker can report the picker on before the reply to its start
 *   arrives. A stop in between waits for that reply. Without the wait, the pane would
 *   consume an Esc and leave the picker on.
 * - The pane stops its own activation when it leaves the screen or goes away, also
 *   when the start still runs. It never stops the activation of another client then.
 */
export function createPickerActivation(opts: PickerActivationOptions): PickerActivation {
  const [busy, setBusy] = createSignal(false)
  const active = () => opts.reportedActivationId() !== ''

  // The last request that arrived during a call.
  let wanted: { active: boolean, stopActivationId: string } | undefined
  // What the call on its way asks for.
  let requestedActive = false
  let owned: {
    workerId: string
    tabId: string
    activationId: string
    start: Promise<unknown>
    /** The Worker reported this activation, so its absence from a later state ends it. */
    reported: boolean
  } | undefined

  const request = (next: boolean, stopActivationId = opts.reportedActivationId()) => {
    const workerId = opts.workerId()
    const tabId = opts.tabId()
    if (!workerId || !tabId || !opts.onScreen())
      return
    if (busy()) {
      wanted = { active: next, stopActivationId }
      return
    }
    const activationId = next
      ? randomUUID()
      : stopActivationId
    if (!activationId)
      return
    requestedActive = next
    setBusy(true)
    const call = opts.setPicker({ workerId, tabId, active: next, activationId })
    if (next)
      owned = { workerId, tabId, activationId, start: call, reported: false }
    void call.then(() => {
      if (!next && owned?.activationId === activationId)
        owned = undefined
      return true
    }, (err: unknown) => {
      if (next && owned?.activationId === activationId)
        owned = undefined
      opts.onError(next, err)
      return false
    }).then((succeeded) => {
      setBusy(false)
      const later = wanted
      wanted = undefined
      if (!later || workerId !== opts.workerId() || tabId !== opts.tabId())
        return
      // A second start is unnecessary while the picker runs.
      const runs = succeeded
        ? next
        : active()
      if (!later.active || !runs)
        request(later.active, later.stopActivationId)
    })
  }

  /** The activation that a stop ends: the one that starts now, or the one that runs. */
  const activationToStop = () => busy() && requestedActive
    ? owned?.activationId
    : opts.reportedActivationId()

  createEffect(on(opts.reportedActivationId, (reported) => {
    if (!owned)
      return
    if (owned.activationId === reported)
      owned.reported = true
    else if (owned.reported)
      owned = undefined
  }))

  createEffect(on([opts.workerId, opts.tabId, opts.onScreen], ([, , visible]) => {
    if (!visible)
      return
    onCleanup(() => {
      const mine = owned
      owned = undefined
      wanted = undefined
      if (!mine)
        return
      const { workerId, tabId, activationId, start } = mine
      void start.then(
        () => opts.setPicker({ workerId, tabId, active: false, activationId }),
        () => {},
      ).catch((err: unknown) => opts.onError(false, err))
    })
  }))

  return {
    active,
    busy,
    toggle: () => {
      const on = busy()
        ? wanted?.active ?? requestedActive
        : active()
      if (on)
        request(false, activationToStop())
      else if (opts.canStart())
        request(true)
    },
    stop: () => request(false, activationToStop()),
  }
}
