import type { ComputerAvailability, ComputerState } from '~/generated/proto/leapmux/v1/computer_pb'
import type { ComputerConnection } from '~/stores/computer.store'
import { ComputerController, ComputerPolicyMode, ComputerSessionMode, ComputerSessionStatus } from '~/generated/proto/leapmux/v1/computer_pb'
import { asSentence } from '~/lib/asSentence'
import { isClearedComputerStatus } from '~/lib/computerStatus'

/**
 * What a Computer pane permits and shows, derived from the last state of the session.
 *
 * The pane, the control banner, the status view, the toolbar and the picker all
 * read this one derivation, so two of them cannot disagree about a permission.
 */

export const ARCHIVED_COMPUTER_REASON = 'This workspace is archived. Unarchive it to use this computer.'

export interface ComputerSessionFacts {
  state: ComputerState | undefined
  availability: ComputerAvailability | undefined
  connection: ComputerConnection
  connectionError: string | undefined
  archived: boolean
  /** The ID that this pane sends with each request for control. */
  viewerId: string
}

export interface ComputerSessionView {
  status: ComputerSessionStatus
  controller: ComputerController
  /**
   * Who has the control when no agent and no viewer has it: the person at the machine, or
   * nobody on a virtual desktop. The agent of the tab can then start there by itself.
   */
  idleController: ComputerController.LOCAL | ComputerController.NOBODY
  sessionGeneration: bigint
  privateEntry: boolean
  policyDisabled: boolean
  observeOnly: boolean
  /** This viewer holds the control, and the session can take input. A reconnect does not change it. */
  holdsControl: boolean
  viewerOwnsControl: boolean
  /** The pane covers the desktop and draws no frame. */
  cleared: boolean
  /**
   * Why the desktop is covered; undefined while it is not. Empty for a paused session,
   * because the line above the desktop gives the reason.
   */
  clearedMessage: string | undefined
  /**
   * Why the system gives no picture or takes no input for a time; undefined otherwise. The
   * pane keeps the last picture below this message, and the session continues by itself.
   */
  interruption: string | undefined
  canSendInput: boolean
  /** Point & Ask, screenshots and audio can run. */
  canInteractLive: boolean
  canRecord: boolean
  /** Why the user cannot resume a paused session; undefined when the user can. */
  resumeDisabledReason: string | undefined
  /** Why the user cannot take or hand back the control; undefined when the user can. */
  controlDisabledReason: string | undefined
  /**
   * Why the user cannot select the display; undefined when the user can. Every viewer sees
   * the same display, so the viewer that controls the computer selects it.
   */
  displayDisabledReason: string | undefined
  /** The session did not start, and a check of the host explains why. */
  hostCheckFailed: boolean
  /**
   * The Hub refused the stream, and nothing tries again. False in a paused session,
   * because the pane then shows the reason of the pause.
   */
  connectionRefused: boolean
}

/**
 * The policy of the Worker now. The stream reports each change of it, so a live
 * state decides. Without one, the availability is newer than the last state,
 * because the pane reads it again when the Worker refuses the stream.
 * `blockedReason` never decides: it says why the session paused, and it stays
 * until the handback, also after the owner enabled Computer Use again.
 */
function presentPolicy({ state, availability, connection }: ComputerSessionFacts): ComputerPolicyMode {
  const live = connection === 'open'
    ? state?.effectivePolicy
    : undefined
  return live || availability?.effectivePolicy || state?.effectivePolicy || ComputerPolicyMode.UNSPECIFIED
}

/** Whether a check fails that LeapMux Computer Use needs to start a physical session on this OS. */
function hostCheckFails(availability: ComputerAvailability | undefined): boolean {
  if (!availability?.companionConnected)
    return false
  const os = availability.os.toLowerCase()
  return (os === 'darwin' || os === 'windows')
    && !(availability.screenRecordingGranted && availability.accessibilityGranted)
}

function clearedMessageOf(facts: ComputerSessionFacts, otherViewerInPrivateEntry: boolean): string | undefined {
  const { state, connection, connectionError, archived } = facts
  if (archived)
    return ARCHIVED_COMPUTER_REASON
  if (state?.status === ComputerSessionStatus.AWAITING_HANDBACK)
    return ''
  if (state && isClearedComputerStatus(state.status))
    return state.blockedMessage ? asSentence(state.blockedMessage) : 'The computer session does not run.'
  if (connection !== 'open')
    return connectionError || 'Connecting to the computer session…'
  return otherViewerInPrivateEntry
    ? 'Another viewer is in Private Entry.'
    : undefined
}

export function deriveComputerSessionView(facts: ComputerSessionFacts): ComputerSessionView {
  const { state, archived, viewerId } = facts
  const status = state?.status ?? ComputerSessionStatus.UNSPECIFIED
  const controller = state?.controller ?? ComputerController.UNSPECIFIED
  const sessionGeneration = state?.sessionGeneration ?? 0n
  const privateEntry = state?.privateEntry === true
  const policy = presentPolicy(facts)
  const policyDisabled = policy === ComputerPolicyMode.OFF
  const observeOnly = policy === ComputerPolicyMode.OBSERVE
  const viewerOwnsControl = controller === ComputerController.VIEWER && state?.leaseHolderId === viewerId
  const clearedMessage = clearedMessageOf(facts, privateEntry && !viewerOwnsControl)
  const cleared = clearedMessage !== undefined
  const interruption = !cleared && state?.interruption ? asSentence(state.interruption) : undefined
  const holdsControl = !archived
    && !policyDisabled
    && !observeOnly
    && status === ComputerSessionStatus.ACTIVE
    && viewerOwnsControl
    && sessionGeneration > 0n
  const canInteractLive = !archived
    && !policyDisabled
    && !privateEntry
    && (status === ComputerSessionStatus.ACTIVE || status === ComputerSessionStatus.READY)
  const resumeDisabledReason = policyDisabled
    ? 'Enable Computer Use on the Worker machine first.'
    : sessionGeneration === 0n
      ? 'Waiting for the computer session to connect.'
      : undefined
  return {
    status,
    controller,
    idleController: state?.mode === ComputerSessionMode.VIRTUAL
      ? ComputerController.NOBODY
      : ComputerController.LOCAL,
    sessionGeneration,
    privateEntry,
    policyDisabled,
    observeOnly,
    holdsControl,
    viewerOwnsControl,
    cleared,
    clearedMessage,
    interruption,
    canSendInput: holdsControl && !cleared && interruption === undefined,
    canInteractLive,
    canRecord: !archived
      && !policyDisabled
      && !observeOnly
      && sessionGeneration > 0n
      && (state?.recording === true || canInteractLive),
    resumeDisabledReason,
    controlDisabledReason: resumeDisabledReason ?? (observeOnly
      ? 'Enable Control mode on the Worker machine to take or hand back control.'
      : undefined),
    displayDisabledReason: !archived && controller === ComputerController.VIEWER && !viewerOwnsControl
      ? 'Another viewer controls this computer. Take control to select the display.'
      : undefined,
    connectionRefused: facts.connection === 'refused' && !isClearedComputerStatus(status),
    hostCheckFailed: state === undefined && facts.connection === 'error' && hostCheckFails(facts.availability),
  }
}
