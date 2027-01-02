import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ComputerSessionFacts } from './computerSessionView'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import {
  ComputerAvailabilitySchema,
  ComputerBlockedReason,
  ComputerController,
  ComputerPolicyMode,
  ComputerSessionMode,
  ComputerSessionStatus,
  ComputerStateSchema,
} from '~/generated/proto/leapmux/v1/computer_pb'
import { deriveComputerSessionView } from './computerSessionView'

const { OFF, OBSERVE, CONTROL } = ComputerPolicyMode
const { ACTIVE, READY, OFFLINE, AWAITING_HANDBACK } = ComputerSessionStatus

function stateOf(overrides: MessageInitShape<typeof ComputerStateSchema> = {}) {
  return create(ComputerStateSchema, {
    status: ACTIVE,
    controller: ComputerController.VIEWER,
    leaseHolderId: 'viewer-1',
    sessionGeneration: 4n,
    effectivePolicy: CONTROL,
    ...overrides,
  })
}

function availabilityOf(overrides: MessageInitShape<typeof ComputerAvailabilitySchema> = {}) {
  return create(ComputerAvailabilitySchema, {
    os: 'darwin',
    companionConnected: true,
    screenRecordingGranted: true,
    accessibilityGranted: true,
    effectivePolicy: CONTROL,
    ...overrides,
  })
}

function view(facts: Partial<ComputerSessionFacts> = {}) {
  return deriveComputerSessionView({
    state: stateOf(),
    availability: availabilityOf(),
    connection: 'open',
    connectionError: undefined,
    archived: false,
    viewerId: 'viewer-1',
    ...facts,
  })
}

describe('deriveComputerSessionView', () => {
  it('permits input for the controlling viewer of an active session', () => {
    expect(view()).toMatchObject({
      canSendInput: true,
      holdsControl: true,
      canInteractLive: true,
      canRecord: true,
      cleared: false,
      clearedMessage: undefined,
      controlDisabledReason: undefined,
    })
  })

  it.each([
    ['another viewer', { state: stateOf({ leaseHolderId: '' }) }],
    ['an agent', { state: stateOf({ controller: ComputerController.AGENT, leaseHolderId: 'agent-1' }) }],
    ['a virtual desktop that nobody controls', { state: stateOf({ mode: ComputerSessionMode.VIRTUAL, controller: ComputerController.NOBODY, leaseHolderId: '' }) }],
    ['a paused session', { state: stateOf({ status: AWAITING_HANDBACK }) }],
    ['a session without a generation', { state: stateOf({ sessionGeneration: 0n }) }],
    ['the observe policy', { state: stateOf({ effectivePolicy: OBSERVE }) }],
    ['an archived workspace', { archived: true }],
    ['a session without a state', { state: undefined }],
  ] satisfies Array<[string, Partial<ComputerSessionFacts>]>)('refuses input for %s', (_name, facts) => {
    expect(view(facts)).toMatchObject({ canSendInput: false, holdsControl: false })
  })

  it('keeps the control across a dropped stream, and refuses input until the stream returns', () => {
    expect(view({ connection: 'error', connectionError: 'The stream ended' })).toMatchObject({
      holdsControl: true,
      canSendInput: false,
      cleared: true,
      clearedMessage: 'The stream ended',
    })
  })

  // The state decides while the stream is open. Otherwise, the availability is newer.
  it.each([
    ['open', OFF, CONTROL, false],
    ['open', CONTROL, OFF, true],
    ['error', OFF, CONTROL, true],
    ['error', CONTROL, OFF, false],
    ['idle', undefined, OFF, true],
  ] as const)('reads the policy on a stream that is %s with availability %s and state %s as disabled=%s', (connection, available, session, disabled) => {
    expect(view({
      connection,
      availability: available === undefined ? undefined : availabilityOf({ effectivePolicy: available }),
      state: stateOf({ effectivePolicy: session }),
    }).policyDisabled).toBe(disabled)
  })

  it('ignores the reason of a past pause for the present policy', () => {
    expect(view({ state: stateOf({ status: AWAITING_HANDBACK, blockedReason: ComputerBlockedReason.POLICY_DISABLED }) })).toMatchObject({
      policyDisabled: false,
      resumeDisabledReason: undefined,
    })
  })

  it('states why the desktop is covered, the pause first', () => {
    const stopped = stateOf({ status: AWAITING_HANDBACK, blockedMessage: 'The stop shortcut was pressed' })
    // The line above the desktop gives the reason of a pause.
    expect(view({ state: stopped })).toMatchObject({ cleared: true, clearedMessage: '' })
    expect(view({ state: stopped, connection: 'error', connectionError: 'gone' })).toMatchObject({ cleared: true, clearedMessage: '' })
    expect(view({ state: stateOf({ status: OFFLINE, blockedMessage: 'LeapMux Computer Use is not connected to this Worker' }) }).clearedMessage).toBe('LeapMux Computer Use is not connected to this Worker.')
    expect(view({ state: stateOf({ status: OFFLINE }) }).clearedMessage).toBe('The computer session does not run.')
    expect(view({ connection: 'connecting' }).clearedMessage).toBe('Connecting to the computer session…')
    expect(view({ state: stopped, archived: true }).clearedMessage).toBe('This workspace is archived. Unarchive it to use this computer.')
  })

  it('covers the desktop for every viewer except the owner of Private Entry', () => {
    expect(view({ state: stateOf({ privateEntry: true }) })).toMatchObject({ cleared: false, canSendInput: true, canInteractLive: false, canRecord: false })
    expect(view({ state: stateOf({ privateEntry: true, leaseHolderId: '' }) })).toMatchObject({
      cleared: true,
      clearedMessage: 'Another viewer is in Private Entry.',
      canInteractLive: false,
    })
  })

  it('reports an interruption of a live session, and keeps the control without the input', () => {
    const interruption = 'The display of this Mac sleeps.'
    expect(view()).toMatchObject({ interruption: undefined })
    expect(view({ state: stateOf({ interruption }) })).toMatchObject({
      interruption,
      cleared: false,
      canSendInput: false,
      holdsControl: true,
      canInteractLive: true,
      canRecord: true,
      controlDisabledReason: undefined,
    })
  })

  it.each([
    ['a pause', { state: stateOf({ status: AWAITING_HANDBACK, interruption: 'sleeps' }) }],
    ['a dropped stream', { state: stateOf({ interruption: 'sleeps' }), connection: 'error' }],
    ['the Private Entry of another viewer', { state: stateOf({ privateEntry: true, leaseHolderId: '', interruption: 'sleeps' }) }],
  ] satisfies Array<[string, Partial<ComputerSessionFacts>]>)('gives %s before an interruption', (_name, facts) => {
    expect(view(facts)).toMatchObject({ cleared: true, interruption: undefined })
  })

  it('lets only the controlling viewer select the display, and every viewer while no viewer controls', () => {
    expect(view().displayDisabledReason).toBeUndefined()
    expect(view({ state: stateOf({ leaseHolderId: '' }) }).displayDisabledReason).toMatch(/^Another viewer controls this computer\./)
    for (const controller of [ComputerController.AGENT, ComputerController.LOCAL, ComputerController.NOBODY])
      expect(view({ state: stateOf({ controller, leaseHolderId: '' }) }).displayDisabledReason).toBeUndefined()
    // The last state of an archived session is history.
    expect(view({ state: stateOf({ leaseHolderId: '' }), archived: true }).displayDisabledReason).toBeUndefined()
    expect(view({ state: undefined }).displayDisabledReason).toBeUndefined()
  })

  it('leaves a virtual desktop to nobody, and a physical one to the person at the machine', () => {
    expect(view({ state: stateOf({ mode: ComputerSessionMode.VIRTUAL }) }).idleController).toBe(ComputerController.NOBODY)
    expect(view({ state: stateOf({ mode: ComputerSessionMode.PHYSICAL }) }).idleController).toBe(ComputerController.LOCAL)
    expect(view({ state: undefined }).idleController).toBe(ComputerController.LOCAL)
  })

  it('lets the user stop a recording that runs in a session that is not live', () => {
    expect(view({ state: stateOf({ status: AWAITING_HANDBACK, recording: true }) }).canRecord).toBe(true)
    expect(view({ state: stateOf({ status: READY }) }).canRecord).toBe(true)
    expect(view({ state: stateOf({ status: AWAITING_HANDBACK }) }).canRecord).toBe(false)
  })

  it.each([
    [{ state: stateOf({ effectivePolicy: OFF }) }, /Enable Computer Use/, /Enable Computer Use/],
    [{ state: undefined }, /Waiting for the computer session/, /Waiting for the computer session/],
    [{ state: stateOf({ effectivePolicy: OBSERVE }) }, undefined, /Control mode/],
  ] satisfies Array<[Partial<ComputerSessionFacts>, RegExp | undefined, RegExp | undefined]>)('gives the reason of a disabled control button for %#', (facts, resume, control) => {
    const { resumeDisabledReason, controlDisabledReason } = view(facts)
    if (resume)
      expect(resumeDisabledReason).toMatch(resume)
    else
      expect(resumeDisabledReason).toBeUndefined()
    expect(controlDisabledReason).toMatch(control)
  })

  it.each([
    ['darwin', { screenRecordingGranted: false }, true],
    ['darwin', { accessibilityGranted: false }, true],
    ['darwin', {}, false],
    ['windows', { accessibilityGranted: false }, true],
    ['linux', { screenRecordingGranted: false }, false],
    ['darwin', { screenRecordingGranted: false, companionConnected: false }, false],
  ])('reports a failed host check on %s with %o as %s', (os, checks, failed) => {
    const availability = availabilityOf({ os, ...checks })
    expect(view({ state: undefined, connection: 'error', availability }).hostCheckFailed).toBe(failed)
    // A session that runs proves that the host permits it.
    expect(view({ availability }).hostCheckFailed).toBe(false)
    expect(view({ state: undefined, connection: 'connecting', availability }).hostCheckFailed).toBe(false)
  })
})
